package diagnostics

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// CheckKind categorizes a pre-prod verification step.
type CheckKind string

const (
	// KindCompile builds or syntax-checks the project.
	KindCompile CheckKind = "compile"
	// KindTypecheck runs static type verification.
	KindTypecheck CheckKind = "typecheck"
	// KindLint runs style and static-analysis linters.
	KindLint CheckKind = "lint"
	// KindTest runs the project's test suite.
	KindTest CheckKind = "test"
)

// CheckCommand describes one auto-detected pre-prod check step.
type CheckCommand struct {
	ID      string    `json:"id"`
	Label   string    `json:"label"`
	Kind    CheckKind `json:"kind"`
	Command string    `json:"command"`
	Args    []string  `json:"args,omitempty"`
	Dir     string    `json:"dir,omitempty"`
}

// StepResult is the outcome of running a single CheckCommand.
type StepResult struct {
	Command     CheckCommand `json:"command"`
	Status      string       `json:"status"` // "pass" | "fail" | "error"
	ExitCode    int          `json:"exitCode"`
	Stdout      string       `json:"stdout,omitempty"`
	Stderr      string       `json:"stderr,omitempty"`
	DurationMs  int64        `json:"durationMs"`
	Diagnostics []Diagnostic `json:"diagnostics,omitempty"`
}

// RunReport is the structured result of a full pre-prod check run.
type RunReport struct {
	ID           string       `json:"id"`
	AuditID      string       `json:"auditId"`
	Timestamp    time.Time    `json:"timestamp"`
	Passed       bool         `json:"passed"`
	Steps        []StepResult `json:"steps"`
	Diagnostics  []Diagnostic `json:"diagnostics"`
	ErrorCount   int          `json:"errorCount"`
	WarningCount int          `json:"warningCount"`
	InfoCount    int          `json:"infoCount"`
}

// RuntimeLogEntry records one check or runtime execution for comparison across fix cycles.
type RuntimeLogEntry struct {
	Timestamp    time.Time `json:"timestamp"`
	Command      string    `json:"command"`
	Kind         string    `json:"kind"` // "preprod" | "debug" | "terminal"
	ExitCode     int       `json:"exitCode"`
	ErrorCount   int       `json:"errorCount"`
	WarningCount int       `json:"warningCount"`
}

const (
	defaultStepTimeout = 90 * time.Second
	maxOutputBytes     = 256 * 1024
	maxRuntimeLog      = 30
)

// DetectChecks inspects a local project directory and returns available
// compile, typecheck, lint, and test commands.
func DetectChecks(projectDir string) []CheckCommand {
	if projectDir == "" {
		return nil
	}
	var cmds []CheckCommand
	seen := make(map[string]struct{})
	add := func(c CheckCommand) {
		if _, dup := seen[c.ID]; dup {
			return
		}
		seen[c.ID] = struct{}{}
		cmds = append(cmds, c)
	}

	// Go project.
	if fileExists(filepath.Join(projectDir, "go.mod")) {
		if goBin, err := exec.LookPath("go"); err == nil {
			add(CheckCommand{
				ID:      "go-vet",
				Label:   "go vet ./...",
				Kind:    KindLint,
				Command: goBin,
				Args:    []string{"vet", "./..."},
			})
			add(CheckCommand{
				ID:      "go-test",
				Label:   "go test ./...",
				Kind:    KindTest,
				Command: goBin,
				Args:    []string{"test", "./..."},
			})
		}
	}

	// Node / TypeScript project.
	pkgPath := filepath.Join(projectDir, "package.json")
	if data, err := os.ReadFile(pkgPath); err == nil {
		var pkg struct {
			Scripts map[string]string `json:"scripts"`
		}
		_ = json.Unmarshal(data, &pkg)
		npmBin, npmErr := exec.LookPath("npm")
		if fileExists(filepath.Join(projectDir, "tsconfig.json")) {
			localTsc := filepath.Join(projectDir, "node_modules", ".bin", "tsc")
			if fileExists(localTsc) {
				add(CheckCommand{
					ID:      "tsc",
					Label:   "tsc --noEmit",
					Kind:    KindTypecheck,
					Command: localTsc,
					Args:    []string{"--noEmit"},
				})
			} else if npmErr == nil && pkg.Scripts["typecheck"] != "" {
				add(CheckCommand{
					ID:      "npm-typecheck",
					Label:   "npm run typecheck",
					Kind:    KindTypecheck,
					Command: npmBin,
					Args:    []string{"run", "typecheck"},
				})
			}
		}
		if npmErr == nil && pkg.Scripts["lint"] != "" {
			add(CheckCommand{
				ID:      "npm-lint",
				Label:   "npm run lint",
				Kind:    KindLint,
				Command: npmBin,
				Args:    []string{"run", "lint"},
			})
		}
		if npmErr == nil && pkg.Scripts["test"] != "" && !strings.Contains(pkg.Scripts["test"], "no test specified") {
			add(CheckCommand{
				ID:      "npm-test",
				Label:   "npm test",
				Kind:    KindTest,
				Command: npmBin,
				Args:    []string{"test"},
			})
		}
	}

	// Python project.
	if hasPythonProject(projectDir) {
		if bin := findPythonTool(projectDir, "ruff"); bin != "" {
			add(CheckCommand{
				ID:      "ruff",
				Label:   "ruff check .",
				Kind:    KindLint,
				Command: bin,
				Args:    []string{"check", "."},
			})
		}
		if bin := findPythonTool(projectDir, "mypy"); bin != "" {
			add(CheckCommand{
				ID:      "mypy",
				Label:   "mypy .",
				Kind:    KindTypecheck,
				Command: bin,
				Args:    []string{"."},
			})
		}
		if bin := findPythonTool(projectDir, "pytest"); bin != "" {
			add(CheckCommand{
				ID:      "pytest",
				Label:   "pytest",
				Kind:    KindTest,
				Command: bin,
			})
		}
	}

	// Rust / Cargo project.
	if fileExists(filepath.Join(projectDir, "Cargo.toml")) {
		if cargoBin, err := exec.LookPath("cargo"); err == nil {
			add(CheckCommand{
				ID:      "cargo-check",
				Label:   "cargo check",
				Kind:    KindCompile,
				Command: cargoBin,
				Args:    []string{"check"},
			})
			add(CheckCommand{
				ID:      "cargo-test",
				Label:   "cargo test",
				Kind:    KindTest,
				Command: cargoBin,
				Args:    []string{"test"},
			})
		}
	}

	return cmds
}

// RunChecks executes the supplied commands inside projectDir, captures stdout,
// stderr, and exit codes, parses structured diagnostics, and returns a RunReport.
func RunChecks(ctx context.Context, projectDir, auditID string, cmds []CheckCommand, onStep func(StepResult)) RunReport {
	report := RunReport{
		ID:        fmt.Sprintf("check-%d", time.Now().UnixNano()),
		AuditID:   auditID,
		Timestamp: time.Now().UTC(),
		Passed:    true,
		Steps:     make([]StepResult, 0, len(cmds)),
	}
	seen := make(map[string]struct{})

	for _, c := range cmds {
		if ctx.Err() != nil {
			report.Passed = false
			break
		}
		step := runOne(ctx, projectDir, c)
		if step.Status != "pass" {
			report.Passed = false
		}
		report.Steps = append(report.Steps, step)
		for _, d := range step.Diagnostics {
			if _, dup := seen[d.ID]; dup {
				continue
			}
			seen[d.ID] = struct{}{}
			report.Diagnostics = append(report.Diagnostics, d)
			switch d.Severity {
			case SeverityError:
				report.ErrorCount++
			case SeverityWarning:
				report.WarningCount++
			default:
				report.InfoCount++
			}
		}
		if onStep != nil {
			onStep(step)
		}
	}
	return report
}

func runOne(ctx context.Context, projectDir string, c CheckCommand) StepResult {
	stepCtx, cancel := context.WithTimeout(ctx, defaultStepTimeout)
	defer cancel()

	dir := projectDir
	if c.Dir != "" {
		dir = filepath.Join(projectDir, c.Dir)
	}

	start := time.Now()
	cmd := exec.CommandContext(stepCtx, c.Command, c.Args...)
	cmd.Dir = dir
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &limitedWriter{buf: &stdout, max: maxOutputBytes}
	cmd.Stderr = &limitedWriter{buf: &stderr, max: maxOutputBytes}

	err := cmd.Run()
	elapsed := time.Since(start).Milliseconds()

	exitCode := 0
	status := "pass"
	if err != nil {
		status = "fail"
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			exitCode = exitErr.ExitCode()
		} else {
			status = "error"
			exitCode = -1
			if stderr.Len() == 0 {
				stderr.WriteString(err.Error())
			}
		}
	}

	combined := stdout.String()
	if stderr.Len() > 0 {
		if combined != "" && !strings.HasSuffix(combined, "\n") {
			combined += "\n"
		}
		combined += stderr.String()
	}
	diags := ParseOutput(combined, projectDir)

	return StepResult{
		Command:     c,
		Status:      status,
		ExitCode:    exitCode,
		Stdout:      stdout.String(),
		Stderr:      stderr.String(),
		DurationMs:  elapsed,
		Diagnostics: diags,
	}
}

type limitedWriter struct {
	buf *bytes.Buffer
	max int
}

func (w *limitedWriter) Write(p []byte) (int, error) {
	rem := w.max - w.buf.Len()
	if rem > 0 {
		if len(p) > rem {
			w.buf.Write(p[:rem])
		} else {
			w.buf.Write(p)
		}
	}
	return len(p), nil
}

// Store persists the latest RunReport and runtime diagnostic log per audit.
type Store struct {
	mu      sync.RWMutex
	reports map[string]RunReport
	logs    map[string][]RuntimeLogEntry
	dir     string
}

// NewStore creates a diagnostic Store; if dir is non-empty, reports are also
// persisted as JSON under dir.
func NewStore(dir string) *Store {
	return &Store{
		reports: make(map[string]RunReport),
		logs:    make(map[string][]RuntimeLogEntry),
		dir:     dir,
	}
}

// SaveReport stores the latest RunReport for auditID and appends a runtime log entry.
func (s *Store) SaveReport(r RunReport) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reports[r.AuditID] = r
	exitCode := 0
	for _, st := range r.Steps {
		if st.ExitCode != 0 {
			exitCode = st.ExitCode
			break
		}
	}
	labels := make([]string, 0, len(r.Steps))
	for _, st := range r.Steps {
		labels = append(labels, st.Command.Label)
	}
	cmdSummary := strings.Join(labels, " && ")
	if cmdSummary == "" {
		cmdSummary = "pre-prod check"
	}
	entry := RuntimeLogEntry{
		Timestamp:    r.Timestamp,
		Command:      cmdSummary,
		Kind:         "preprod",
		ExitCode:     exitCode,
		ErrorCount:   r.ErrorCount,
		WarningCount: r.WarningCount,
	}
	s.appendLogLocked(r.AuditID, entry)
	if s.dir != "" {
		_ = os.MkdirAll(s.dir, 0o755)
		if data, err := json.MarshalIndent(r, "", "  "); err == nil {
			_ = os.WriteFile(filepath.Join(s.dir, r.AuditID+".json"), data, 0o600)
		}
	}
}

// RecordRuntime appends a structured runtime diagnostic log entry (from debug or terminal).
func (s *Store) RecordRuntime(auditID string, entry RuntimeLogEntry) {
	if entry.Timestamp.IsZero() {
		entry.Timestamp = time.Now().UTC()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.appendLogLocked(auditID, entry)
}

func (s *Store) appendLogLocked(auditID string, entry RuntimeLogEntry) {
	list := append(s.logs[auditID], entry)
	if len(list) > maxRuntimeLog {
		list = list[len(list)-maxRuntimeLog:]
	}
	s.logs[auditID] = list
}

// LatestReport returns the most recent RunReport for auditID, loading from disk
// if not yet cached in memory.
func (s *Store) LatestReport(auditID string) (RunReport, bool) {
	s.mu.RLock()
	r, ok := s.reports[auditID]
	s.mu.RUnlock()
	if ok {
		return r, true
	}
	if s.dir == "" {
		return RunReport{}, false
	}
	data, err := os.ReadFile(filepath.Join(s.dir, auditID+".json"))
	if err != nil {
		return RunReport{}, false
	}
	if err := json.Unmarshal(data, &r); err != nil {
		return RunReport{}, false
	}
	s.mu.Lock()
	s.reports[auditID] = r
	s.mu.Unlock()
	return r, true
}

// RuntimeLog returns the recorded runtime diagnostic log entries for auditID.
func (s *Store) RuntimeLog(auditID string) []RuntimeLogEntry {
	s.mu.RLock()
	defer s.mu.RUnlock()
	src := s.logs[auditID]
	out := make([]RuntimeLogEntry, len(src))
	copy(out, src)
	return out
}

func fileExists(p string) bool {
	info, err := os.Stat(p)
	return err == nil && !info.IsDir()
}

func hasPythonProject(dir string) bool {
	for _, name := range []string{"pyproject.toml", "pytest.ini", "setup.py", "requirements.txt"} {
		if fileExists(filepath.Join(dir, name)) {
			return true
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".py") {
			return true
		}
	}
	return false
}

func findPythonTool(projectDir, name string) string {
	for _, venv := range []string{".venv", "venv"} {
		candidate := filepath.Join(projectDir, venv, "bin", name)
		if fileExists(candidate) {
			return candidate
		}
	}
	if p, err := exec.LookPath(name); err == nil {
		return p
	}
	return ""
}
