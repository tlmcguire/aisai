package sast

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/tlmcguire/aisai/internal/ast"
	"github.com/tlmcguire/aisai/internal/model"
)

// ExternalToolNames validates an opt-in request without launching commands.
func ExternalToolNames(names []string) ([]string, error) {
	for _, name := range names {
		if name != "bandit" && name != "semgrep" {
			return nil, fmt.Errorf("unsupported external static scanner %q", name)
		}
	}
	out := slices.Clone(names)
	slices.Sort(out)
	return slices.Compact(out), nil
}

// ScanExternal runs selected static analyzers against the parsed source of
// each package. The subprocess receives a snapshot rather than the original
// directory, so it cannot load rules or tool configuration from the audit.
func ScanExternal(ctx context.Context, names []string, packages map[model.PURL][]*ast.File, auditRoots ...string) ([]model.Finding, error) {
	names, err := ExternalToolNames(names)
	if err != nil || len(names) == 0 {
		return nil, err
	}
	var roots []string
	for _, root := range auditRoots {
		if root == "" {
			continue
		}
		absolute, err := filepath.Abs(root)
		if err != nil {
			return nil, err
		}
		canonical, err := filepath.EvalSymlinks(absolute)
		if err != nil {
			// The original source folder may no longer exist. An existing
			// executable under its former spelling is still excluded.
			canonical = absolute
		}
		roots = append(roots, canonical)
	}
	var path []string
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		if filepath.IsAbs(dir) && trustedScannerPath(dir, roots) {
			path = append(path, dir)
		}
	}

	ids := make([]model.PURL, 0, len(packages))
	for id := range packages {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	var findings []model.Finding
	var problems []error
	for _, name := range names {
		binary, err := exec.LookPath(name)
		if err != nil || !filepath.IsAbs(binary) || !trustedScannerPath(binary, roots) {
			problems = append(problems, fmt.Errorf("%s: install the scanner on the desktop PATH outside the audited project", name))
			continue
		}
		for _, id := range ids {
			if err := ctx.Err(); err != nil {
				return findings, errors.Join(append(problems, err)...)
			}
			results, err := scanExternalPackage(ctx, name, binary, strings.Join(path, string(os.PathListSeparator)), id, packages[id])
			findings = append(findings, results...)
			if err != nil {
				problems = append(problems, fmt.Errorf("%s (%s): %w", name, id, err))
			}
		}
	}
	return findings, errors.Join(problems...)
}

func trustedScannerPath(path string, roots []string) bool {
	canonical, err := filepath.EvalSymlinks(path)
	if err != nil {
		return false
	}
	for _, root := range roots {
		for _, candidate := range []string{path, canonical} {
			rel, err := filepath.Rel(root, candidate)
			if err == nil && filepath.IsLocal(rel) {
				return false
			}
		}
	}
	return true
}

func scanExternalPackage(ctx context.Context, name, binary, path string, pkg model.PURL, files []*ast.File) ([]model.Finding, error) {
	work, err := os.MkdirTemp("", "aisai-static-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(work)
	copied := map[string]*ast.File{}
	for _, file := range files {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if file == nil || (name == "bandit" && file.Language != "python") {
			continue
		}
		// Only recognized source extensions can reach the scanner. In
		// particular manifests and hidden configuration are excluded.
		local, err := filepath.Localize(file.Path)
		if err != nil || filepath.Ext(local) == "" || strings.Contains("/"+filepath.ToSlash(local), "/.") {
			continue
		}
		target := filepath.Join("src", local)
		full := filepath.Join(work, target)
		if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			return nil, err
		}
		if err := os.WriteFile(full, []byte(file.Content), 0o600); err != nil {
			return nil, err
		}
		copied[target] = file
	}
	if len(copied) == 0 {
		return nil, nil
	}
	args := []string{"-q", "--exit-zero", "-f", "json", "-r", "src"}
	if name == "semgrep" {
		if err := os.WriteFile(filepath.Join(work, "rules.yml"), []byte(semgrepLocalRules), 0o600); err != nil {
			return nil, err
		}
		args = []string{"scan", "--quiet", "--json", "--config", "rules.yml", "--metrics", "off", "--disable-version-check", "--no-git-ignore", "--oss-only", "src"}
	}
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, binary, args...)
	cmd.Dir = work
	cmd.WaitDelay = 2 * time.Second
	cmd.Env = []string{
		"PATH=" + path, "HOME=" + work, "USERPROFILE=" + work, "TMPDIR=" + work, "TMP=" + work, "TEMP=" + work,
		"PYTHONSAFEPATH=1", "GIT_CONFIG_NOSYSTEM=1", "LANG=C.UTF-8",
	}
	if windowsRoot := os.Getenv("SystemRoot"); windowsRoot != "" {
		cmd.Env = append(cmd.Env, "SystemRoot="+windowsRoot)
	}
	var out externalOutput
	cmd.Stdout = &out
	cmd.Stderr = &externalOutput{}
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("scanner process failed: %w", err)
	}
	return parseExternalReport(name, out.Bytes(), pkg, func(path string) *ast.File {
		if filepath.IsAbs(path) {
			var err error
			path, err = filepath.Rel(work, path)
			if err != nil {
				return nil
			}
		}
		return copied[filepath.Clean(filepath.FromSlash(path))]
	})
}

type externalOutput struct{ bytes.Buffer }

func (b *externalOutput) Write(p []byte) (int, error) {
	if b.Len()+len(p) > 8<<20 {
		return 0, errors.New("static scanner output exceeds 8 MiB")
	}
	return b.Buffer.Write(p)
}

type banditResult struct {
	Rule       string `json:"test_id"`
	Filename   string
	Line       int              `json:"line_number"`
	LineRange  []int            `json:"line_range"`
	Severity   string           `json:"issue_severity"`
	Confidence string           `json:"issue_confidence"`
	Text       string           `json:"issue_text"`
	CWE        struct{ ID int } `json:"issue_cwe"`
}

type semgrepResult struct {
	Rule       string `json:"check_id"`
	Path       string
	Start, End struct{ Line int }
	Extra      struct {
		Message, Severity string
		Metadata          struct{ CWE string }
	}
}

func parseExternalReport(name string, raw []byte, pkg model.PURL, source func(string) *ast.File) ([]model.Finding, error) {
	var out []model.Finding
	add := func(path, rule, cwe, level, message string, start, end int, confidence float64) {
		file := source(path)
		if file == nil || rule == "" || message == "" || start < 1 {
			return
		}
		last := strings.Count(file.Content, "\n") + 1
		if start > last {
			return
		}
		rule = name + ":" + rule
		out = append(out, model.Finding{
			ID: model.FindingID(file.Path, start, cwe, rule), Rule: rule, Tool: name, CWE: cwe,
			Severity: externalSeverity(level), Confidence: confidence, File: file.Path, StartLine: start,
			EndLine: min(last, max(start, end)), Message: message, Package: pkg, State: model.StateOpen,
		})
	}
	var report struct {
		Results json.RawMessage
		Errors  []json.RawMessage
	}
	if err := json.Unmarshal(raw, &report); err != nil {
		return nil, fmt.Errorf("read JSON report: %w", err)
	}
	switch name {
	case "bandit":
		var results []banditResult
		if err := json.Unmarshal(report.Results, &results); err != nil {
			return nil, fmt.Errorf("read Bandit results: %w", err)
		}
		for _, hit := range results {
			confidence := map[string]float64{"LOW": 0.4, "MEDIUM": 0.65, "HIGH": 0.9}[strings.ToUpper(hit.Confidence)]
			end := hit.Line
			for _, line := range hit.LineRange {
				end = max(end, line)
			}
			add(hit.Filename, hit.Rule, banditCWE(hit), hit.Severity, hit.Text, hit.Line, end, max(0.35, confidence))
		}
	case "semgrep":
		var results []semgrepResult
		if err := json.Unmarshal(report.Results, &results); err != nil {
			return nil, fmt.Errorf("read Semgrep results: %w", err)
		}
		for _, hit := range results {
			add(hit.Path, hit.Rule, hit.Extra.Metadata.CWE, hit.Extra.Severity, hit.Extra.Message, hit.Start.Line, hit.End.Line, 0.7)
		}
	}
	if len(report.Errors) > 0 {
		return out, fmt.Errorf("tool reported %d scan errors; results may be incomplete", len(report.Errors))
	}
	return out, nil
}

func externalSeverity(level string) model.Severity {
	switch strings.ToUpper(level) {
	case "CRITICAL":
		return model.SeverityCritical
	case "HIGH", "ERROR":
		return model.SeverityHigh
	case "MEDIUM", "WARNING":
		return model.SeverityMedium
	case "LOW", "INFO":
		return model.SeverityLow
	default:
		return model.SeverityInfo
	}
}

func banditCWE(hit banditResult) string {
	if hit.CWE.ID > 0 {
		return "CWE-" + strconv.Itoa(hit.CWE.ID)
	}
	switch hit.Rule {
	case "B301", "B506":
		return "CWE-502"
	case "B303", "B304", "B324":
		return "CWE-327"
	case "B307":
		return "CWE-95"
	case "B501":
		return "CWE-295"
	case "B602", "B605":
		return "CWE-78"
	default:
		return ""
	}
}

const semgrepLocalRules = `
rules:
  - id: aisai-python-tls-verification-disabled
    languages: [python]
    message: Keep certificate verification enabled on HTTPS requests.
    severity: ERROR
    metadata:
      cwe: CWE-295
    pattern-either:
      - pattern: requests.get(..., verify=False, ...)
      - pattern: requests.post(..., verify=False, ...)
      - pattern: requests.request(..., verify=False, ...)
  - id: aisai-python-weak-digest
    languages: [python]
    message: Review whether this digest is used for a security decision.
    severity: WARNING
    metadata:
      cwe: CWE-327
    pattern-either:
      - pattern: hashlib.md5(...)
      - pattern: hashlib.sha1(...)
`
