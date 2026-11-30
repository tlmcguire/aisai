// Package malicious implements W12 malicious-package signals: install-time
// execution checks (PyPI, npm, Cargo), obfuscation and exfiltration pattern
// detection, publishing/provenance/yanked checks, source-to-artifact diffing,
// typosquatting near-match detection, and OpenSSF Scorecard parsing.
//
// Signals are cautious by design: every signal records exact file/line
// evidence and an explicit false-positive note, and separates benign build
// scripts (info note) from suspicious behaviour (high/critical signal).
package malicious

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/tlmcguire/aisai/internal/model"
)

// Signal is one malicious-package or supply-chain observation.
type Signal struct {
	Rule              string                   `json:"rule"`
	Severity          model.Severity           `json:"severity"`
	Summary           string                   `json:"summary"`
	Evidence          []model.AdvisoryEvidence `json:"evidence,omitempty"`
	FalsePositiveNote string                   `json:"falsePositiveNote"`
}

// ToAdvisory converts a Signal into a model.Advisory with Kind="malicious"
// so it stays visually separated from CVEs and code findings.
func (s Signal) ToAdvisory(pkg model.PURL) model.Advisory {
	return model.Advisory{
		ID:       s.Rule,
		Source:   "aisai-signals",
		Sources:  []string{"aisai-signals"},
		Summary:  s.Summary + " (" + s.FalsePositiveNote + ")",
		Severity: s.Severity,
		Package:  pkg,
		Kind:     "malicious",
		Evidence: s.Evidence,
	}
}

// SortAdvisories places MAL- and Kind="malicious" advisories at the top of the
// list while preserving severity order within each group.
func SortAdvisories(list []model.Advisory) {
	sort.SliceStable(list, func(i, j int) bool {
		im := isMalicious(list[i])
		jm := isMalicious(list[j])
		if im != jm {
			return im
		}
		return list[i].Severity.Rank() > list[j].Severity.Rank()
	})
}

func isMalicious(a model.Advisory) bool {
	return a.Kind == "malicious" || strings.HasPrefix(a.ID, "MAL-")
}

/* ------------------------------------------- Install-time code execution */

var standardPyBackends = map[string]bool{
	"setuptools.build_meta":            true,
	"setuptools.build_meta:__legacy__": true,
	"flit_core.buildapi":               true,
	"poetry.core.masonry.api":          true,
	"hatchling.build":                  true,
	"pdm.backend":                      true,
	"maturin":                          true,
	"scikit_build_core.build":          true,
	"mesonpy":                          true,
	"whey":                             true,
	"cython":                           true,
	"sipbuild.api":                     true,
}

var (
	suspiciousExecRe  = regexp.MustCompile(`(?i)(curl\s+[^|\n]*\|\s*(sh|bash)|wget\s+[^|\n]*\|\s*(sh|bash)|base64\s+(-d|--decode)|powershell\s+.*-enc|os\.system\s*\(|subprocess\.(Popen|run|call|check_output)\s*\(|exec\s*\(\s*base64|eval\s*\(\s*Buffer\.from|new\s+Function\s*\()`)
	networkCallRe     = regexp.MustCompile(`(?i)(https?://|urllib\.request|requests\.(get|post)|http\.client|socket\.connect|fetch\s*\(|axios\.|curl\s+|wget\s+|reqwest::|TcpStream::connect)`)
	credReadRe        = regexp.MustCompile(`(?i)(os\.environ|process\.env|\.ssh/|\.aws/|\.npmrc|\.pypirc|id_rsa|AWS_SECRET|GITHUB_TOKEN)`)
	pyBackendRe       = regexp.MustCompile(`^\s*build-backend\s*=\s*"([^"]+)"`)
	cargoProcMacroRe  = regexp.MustCompile(`^\s*proc-macro\s*=\s*true\b`)
	cargoExecRe       = regexp.MustCompile(`Command::new\s*\(|std::process::Command`)
	benignNpmScriptRe = regexp.MustCompile(`^(husky(\s+install)?|tsc(\b.*)?|patch-package|node-gyp\s+rebuild|prebuild-install|is-ci\b|rimraf\b|npm\s+run\s+build)`)
)

// ScanInstallHooks inspects an extracted package directory for install-time
// execution hooks, obfuscated payloads, and credential exfiltration patterns.
func ScanInstallHooks(dir, ecosystem string) []Signal {
	var out []Signal
	eco := strings.ToLower(ecosystem)

	// 1. PyPI: setup.py, pyproject.toml build-backend, and .pth files.
	if eco == "" || eco == "pypi" || eco == "local" || eco == "git" {
		if data, err := os.ReadFile(filepath.Join(dir, "setup.py")); err == nil {
			out = append(out, scanSetupPy("setup.py", string(data))...)
		}
		if data, err := os.ReadFile(filepath.Join(dir, "pyproject.toml")); err == nil {
			out = append(out, scanPyprojectBackend("pyproject.toml", string(data))...)
		}
		_ = filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
			if err != nil || !d.Type().IsRegular() || !strings.HasSuffix(d.Name(), ".pth") {
				return nil
			}
			if signal, ok := scanPythonStartupHook(dir, p); ok {
				out = append(out, signal)
			}
			return nil
		})
	}

	// 2. npm: package.json lifecycle scripts & bin entries.
	if eco == "" || eco == "npm" || eco == "local" || eco == "git" {
		if data, err := os.ReadFile(filepath.Join(dir, "package.json")); err == nil {
			out = append(out, scanPackageJSONHooks(dir, "package.json", data)...)
		}
	}

	// 3. Cargo: build.rs and proc-macro crates.
	if eco == "" || eco == "cargo" || eco == "local" || eco == "git" {
		if data, err := os.ReadFile(filepath.Join(dir, "build.rs")); err == nil {
			out = append(out, scanCargoBuildRS("build.rs", string(data))...)
		}
		if data, err := os.ReadFile(filepath.Join(dir, "Cargo.toml")); err == nil {
			for i, line := range strings.Split(string(data), "\n") {
				if cargoProcMacroRe.MatchString(line) {
					out = append(out, Signal{
						Rule:              "AISAI-MAL-CARGO-PROCMACRO",
						Severity:          model.SeverityInfo,
						Summary:           "Crate defines a Rust proc-macro (executes arbitrary Rust code at compile time)",
						Evidence:          []model.AdvisoryEvidence{{File: "Cargo.toml", Line: i + 1, Note: strings.TrimSpace(line)}},
						FalsePositiveNote: "Many legitimate crates (serde_derive, tokio-macros) use proc-macros; review the macro source if unexpected.",
					})
					break
				}
			}
		}
	}

	return append(out, scanMoreInstallHooks(dir, eco)...)
}

func scanPythonStartupHook(root, path string) (Signal, bool) {
	file, err := os.Open(path)
	if err != nil {
		return Signal{}, false
	}
	defer file.Close()
	rel, err := filepath.Rel(root, path)
	if err != nil {
		return Signal{}, false
	}
	rel = filepath.ToSlash(rel)
	lines := bufio.NewScanner(file)
	for line := 1; lines.Scan(); line++ {
		text := lines.Text()
		if line == 1 {
			text = strings.TrimPrefix(text, "\ufeff")
		}
		if strings.HasPrefix(text, "import ") || strings.HasPrefix(text, "import\t") {
			return Signal{
				Rule:              "AISAI-MAL-PY-PTH",
				Severity:          model.SeverityHigh,
				Summary:           fmt.Sprintf("%s contains an import line that Python runs when processing the file at site initialization", rel),
				Evidence:          []model.AdvisoryEvidence{{File: rel, Line: line, Note: "executable import line in a Python startup file"}},
				FalsePositiveNote: "Editable installs and namespace packages may legitimately run imports during site initialization.",
			}, true
		}
	}
	return Signal{}, false
}

func scanSetupPy(file, text string) []Signal {
	var out []Signal
	lines := strings.Split(text, "\n")
	hasExec := false
	hasNet := false
	hasCred := false
	execLine, netLine, credLine := 1, 1, 1
	for i, line := range lines {
		if suspiciousExecRe.MatchString(line) {
			hasExec = true
			execLine = i + 1
		}
		if networkCallRe.MatchString(line) {
			hasNet = true
			netLine = i + 1
		}
		if credReadRe.MatchString(line) {
			hasCred = true
			credLine = i + 1
		}
	}
	if hasCred && hasNet {
		out = append(out, Signal{
			Rule:     "AISAI-MAL-EXFIL-HOOK",
			Severity: model.SeverityCritical,
			Summary:  "setup.py contains both a credential-read pattern and a network pattern",
			Evidence: []model.AdvisoryEvidence{
				{File: file, Line: credLine, Note: "environment or credential-read pattern"},
				{File: file, Line: netLine, Note: "network pattern in the same file; value flow is unverified"},
			},
			FalsePositiveNote: "The read and network operation may be unrelated, or the script may legitimately authenticate to a build server.",
		})
	} else if hasExec {
		out = append(out, Signal{
			Rule:              "AISAI-MAL-PY-SETUP-EXEC",
			Severity:          model.SeverityHigh,
			Summary:           "setup.py executes external commands or encoded payloads at install time",
			Evidence:          []model.AdvisoryEvidence{{File: file, Line: execLine, Note: strings.TrimSpace(lines[execLine-1])}},
			FalsePositiveNote: "Native extensions sometimes invoke a compiler or CMake in setup.py; verify the command is benign.",
		})
	} else if strings.Contains(text, "setup(") {
		out = append(out, Signal{
			Rule:              "AISAI-MAL-PY-SETUP-NOTE",
			Severity:          model.SeverityInfo,
			Summary:           "Package uses a legacy setup.py build script (no suspicious execution detected)",
			Evidence:          []model.AdvisoryEvidence{{File: file, Line: 1, Note: "standard setup.py present"}},
			FalsePositiveNote: "Benign legacy Python packages use setup.py for packaging metadata.",
		})
	}
	return out
}

func scanPyprojectBackend(file, text string) []Signal {
	for i, line := range strings.Split(text, "\n") {
		if m := pyBackendRe.FindStringSubmatch(line); m != nil {
			if !standardPyBackends[m[1]] {
				return []Signal{{
					Rule:              "AISAI-MAL-PY-BACKEND",
					Severity:          model.SeverityMedium,
					Summary:           fmt.Sprintf("Non-standard pyproject.toml build-backend %q runs at install time", m[1]),
					Evidence:          []model.AdvisoryEvidence{{File: file, Line: i + 1, Note: strings.TrimSpace(line)}},
					FalsePositiveNote: "Custom in-tree build backends are sometimes used by scientific or C-extension packages.",
				}}
			}
		}
	}
	return nil
}

var npmLifecycleHooks = [...]string{"preinstall", "install", "postinstall", "prepare"}

func scanPackageJSONHooks(dir, file string, data []byte) []Signal {
	var pkg struct {
		Scripts map[string]string `json:"scripts"`
	}
	if err := json.Unmarshal(data, &pkg); err != nil {
		return nil
	}
	lines := strings.Split(string(data), "\n")
	findLine := func(key string) int {
		needle := `"` + key + `"`
		for i, l := range lines {
			if strings.Contains(l, needle) {
				return i + 1
			}
		}
		return 1
	}

	var out []Signal
	for _, hook := range npmLifecycleHooks {
		cmd, ok := pkg.Scripts[hook]
		if !ok || strings.TrimSpace(cmd) == "" {
			continue
		}
		ln := findLine(hook)
		switch {
		case credReadRe.MatchString(cmd) && networkCallRe.MatchString(cmd):
			out = append(out, Signal{
				Rule:              "AISAI-MAL-EXFIL-HOOK",
				Severity:          model.SeverityCritical,
				Summary:           fmt.Sprintf("npm %s script accesses environment/credentials and contacts the network", hook),
				Evidence:          []model.AdvisoryEvidence{{File: file, Line: ln, Note: fmt.Sprintf("%s: %s", hook, cmd)}},
				FalsePositiveNote: "Inspect whether the script downloads prebuilt binaries from an official release host.",
			})
		case suspiciousExecRe.MatchString(cmd) || (networkCallRe.MatchString(cmd) && !benignNpmScriptRe.MatchString(strings.TrimSpace(cmd))):
			out = append(out, Signal{
				Rule:              "AISAI-MAL-NPM-INSTALL-EXEC",
				Severity:          model.SeverityHigh,
				Summary:           fmt.Sprintf("npm %s script fetches or executes remote/encoded content", hook),
				Evidence:          []model.AdvisoryEvidence{{File: file, Line: ln, Note: fmt.Sprintf("%s: %s", hook, cmd)}},
				FalsePositiveNote: "Some legitimate packages download platform binaries during install; verify the host and checksum.",
			})
		default:
			out = append(out, Signal{
				Rule:              "AISAI-MAL-NPM-HOOK-NOTE",
				Severity:          model.SeverityInfo,
				Summary:           fmt.Sprintf("npm %s lifecycle script runs during install (appears benign)", hook),
				Evidence:          []model.AdvisoryEvidence{{File: file, Line: ln, Note: fmt.Sprintf("%s: %s", hook, cmd)}},
				FalsePositiveNote: "Common build tools (husky, tsc, node-gyp) use lifecycle scripts legitimately.",
			})
		}
	}
	return append(out, scanNodeLifecycleFlows(dir, pkg.Scripts)...)
}

func scanCargoBuildRS(file, text string) []Signal {
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		if networkCallRe.MatchString(line) || suspiciousExecRe.MatchString(line) {
			return []Signal{{
				Rule:              "AISAI-MAL-CARGO-BUILD-EXEC",
				Severity:          model.SeverityHigh,
				Summary:           "build.rs performs network access or suspicious command execution at compile time",
				Evidence:          []model.AdvisoryEvidence{{File: file, Line: i + 1, Note: strings.TrimSpace(line)}},
				FalsePositiveNote: "Verify whether the build script legitimately fetches a vendored C library.",
			}}
		}
		if cargoExecRe.MatchString(line) {
			return []Signal{{
				Rule:              "AISAI-MAL-CARGO-BUILD-CMD",
				Severity:          model.SeverityMedium,
				Summary:           "build.rs invokes an external command via std::process::Command at compile time",
				Evidence:          []model.AdvisoryEvidence{{File: file, Line: i + 1, Note: strings.TrimSpace(line)}},
				FalsePositiveNote: "Native -sys crates commonly run pkg-config or cc in build.rs.",
			}}
		}
	}
	return []Signal{{
		Rule:              "AISAI-MAL-CARGO-BUILD-NOTE",
		Severity:          model.SeverityInfo,
		Summary:           "Crate includes a build.rs script (no command execution or network calls detected)",
		Evidence:          []model.AdvisoryEvidence{{File: file, Line: 1, Note: "benign build.rs present"}},
		FalsePositiveNote: "Standard cargo:rustc-cfg / codegen build scripts are normal in Rust.",
	}}
}

/* --------------------------------- Publishing, provenance & yanked checks */

// ReleaseMetadata carries registry publishing facts for W12 provenance checks.
type ReleaseMetadata struct {
	FirstReleaseAt   time.Time
	LatestReleaseAt  time.Time
	DependentCount   int
	PrevPublisher    string
	CurrentPublisher string
	HasAttestation   bool
	HasNpmProvenance bool
	Yanked           bool
	Ecosystem        string
}

// CheckReleaseMetadata evaluates publishing history, publisher changes,
// attestation presence, and yanked status.
func CheckReleaseMetadata(meta ReleaseMetadata, now time.Time) []Signal {
	var out []Signal
	if meta.Yanked {
		out = append(out, Signal{
			Rule:              "AISAI-MAL-YANKED",
			Severity:          model.SeverityMedium,
			Summary:           "Audited version is marked yanked on the registry",
			Evidence:          []model.AdvisoryEvidence{{Note: fmt.Sprintf("%s release metadata reports yanked=true", meta.Ecosystem)}},
			FalsePositiveNote: "Versions are yanked for regressions as well as security issues; check the registry release notes.",
		})
	}
	if !meta.FirstReleaseAt.IsZero() && !meta.FirstReleaseAt.After(now) && now.Sub(meta.FirstReleaseAt) < 30*24*time.Hour && meta.DependentCount >= 100 {
		out = append(out, Signal{
			Rule:              "AISAI-MAL-RECENT-HIGH-DEPS",
			Severity:          model.SeverityMedium,
			Summary:           fmt.Sprintf("Package first published recently (%s) yet already has %d dependents — verify against name takeover", meta.FirstReleaseAt.Format("2006-01-02"), meta.DependentCount),
			Evidence:          []model.AdvisoryEvidence{{Note: fmt.Sprintf("First release: %s; recorded dependents: %d", meta.FirstReleaseAt.UTC().Format(time.RFC3339), meta.DependentCount)}},
			FalsePositiveNote: "New packages from established organizations can gain dependents quickly.",
		})
	}
	if meta.PrevPublisher != "" && meta.CurrentPublisher != "" && !strings.EqualFold(meta.PrevPublisher, meta.CurrentPublisher) {
		out = append(out, Signal{
			Rule:              "AISAI-MAL-PUBLISHER-CHANGE",
			Severity:          model.SeverityMedium,
			Summary:           fmt.Sprintf("Publisher changed from %q to %q in this release", meta.PrevPublisher, meta.CurrentPublisher),
			Evidence:          []model.AdvisoryEvidence{{Note: fmt.Sprintf("Registry publisher fields: %q → %q", meta.PrevPublisher, meta.CurrentPublisher)}},
			FalsePositiveNote: "Maintainer handoffs and CI bot switches cause legitimate publisher changes.",
		})
	}
	eco := strings.ToLower(meta.Ecosystem)
	if (eco == "pypi" && !meta.HasAttestation) || (eco == "npm" && !meta.HasNpmProvenance) {
		out = append(out, Signal{
			Rule:              "AISAI-MAL-NO-PROVENANCE",
			Severity:          model.SeverityInfo,
			Summary:           "Release does not carry a cryptographic provenance/attestation statement",
			Evidence:          []model.AdvisoryEvidence{{Note: fmt.Sprintf("Provided %s release metadata contains no provenance statement", eco)}},
			FalsePositiveNote: "Many legitimate packages have not yet enabled Trusted Publishing / npm provenance.",
		})
	}
	return out
}

/* --------------------------------------- Source-to-artifact comparison */

// ArtifactAllowlist lists expected build outputs ignored during source-to-artifact
// comparison. Recorded in DiffReport so the user can see what was excluded.
var ArtifactAllowlist = []string{
	"*.egg-info",
	"*.dist-info",
	"PKG-INFO",
	"setup.cfg",
	"*_pb2.py",
	"*.min.js",
	"*.map",
	"dist",
	".git",
}

// DiffReport is the result of comparing an extracted published artifact against
// its tagged repository source.
type DiffReport struct {
	ArtifactOnly []string `json:"artifactOnly,omitempty"`
	Modified     []string `json:"modified,omitempty"`
	Allowlist    []string `json:"allowlist"`
}

// CompareArtifactToSource compares files in artifactDir against sourceDir,
// ignoring expected build outputs in ArtifactAllowlist.
func CompareArtifactToSource(artifactDir, sourceDir string) (*DiffReport, []Signal, error) {
	artFiles, err := hashTree(artifactDir)
	if err != nil {
		return nil, nil, err
	}
	srcFiles, err := hashTree(sourceDir)
	if err != nil {
		return nil, nil, err
	}

	rep := &DiffReport{Allowlist: append([]string(nil), ArtifactAllowlist...)}
	for rel, h := range artFiles {
		srcH, ok := srcFiles[rel]
		if !ok {
			rep.ArtifactOnly = append(rep.ArtifactOnly, rel)
			continue
		}
		if srcH != h {
			rep.Modified = append(rep.Modified, rel)
		}
	}
	sort.Strings(rep.ArtifactOnly)
	sort.Strings(rep.Modified)

	var sigs []Signal
	if len(rep.ArtifactOnly) > 0 || len(rep.Modified) > 0 {
		var ev []model.AdvisoryEvidence
		for _, f := range rep.ArtifactOnly {
			ev = append(ev, model.AdvisoryEvidence{File: f, Note: "present in published artifact, missing from tagged source"})
		}
		for _, f := range rep.Modified {
			ev = append(ev, model.AdvisoryEvidence{File: f, Note: "content differs between published artifact and tagged source"})
		}
		sigs = append(sigs, Signal{
			Rule:              "AISAI-MAL-ARTIFACT-DRIFT",
			Severity:          model.SeverityHigh,
			Summary:           fmt.Sprintf("Published artifact differs from tagged source (%d extra file(s), %d modified file(s))", len(rep.ArtifactOnly), len(rep.Modified)),
			Evidence:          ev,
			FalsePositiveNote: "Generated build artifacts not on the allowlist (e.g. compiled assets or version stamps) can cause benign drift.",
		})
	}
	return rep, sigs, nil
}

func hashTree(root string) (map[string]string, error) {
	out := map[string]string{}
	files, err := os.OpenRoot(root)
	if err != nil {
		return nil, err
	}
	defer files.Close()
	err = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if rel == "." {
			if !d.IsDir() {
				return fmt.Errorf("comparison root %q must be a directory", root)
			}
			return nil
		}
		if isAllowlisted(rel) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		file, err := files.Open(filepath.FromSlash(rel))
		if err != nil {
			return err
		}
		hash := sha256.New()
		_, readErr := io.Copy(hash, file)
		closeErr := file.Close()
		if readErr != nil {
			return readErr
		}
		if closeErr != nil {
			return closeErr
		}
		out[rel] = hex.EncodeToString(hash.Sum(nil))
		return nil
	})
	return out, err
}

func isAllowlisted(rel string) bool {
	parts := strings.Split(rel, "/")
	for _, seg := range parts {
		for _, pat := range ArtifactAllowlist {
			if ok, _ := filepath.Match(pat, seg); ok {
				return true
			}
		}
	}
	return false
}

/* ------------------------------------------ Typosquatting & name checks */

// TopPackagesSnapshotDate records when the bundled top-packages list was curated.
const TopPackagesSnapshotDate = "2026-11-23"

// TopPackagesSource records the origin of the bundled popular package names.
const TopPackagesSource = "curated top PyPI/npm/crates.io packages"

var topPackages = map[string][]string{
	"pypi": {
		"requests", "urllib3", "boto3", "botocore", "numpy", "pandas", "flask",
		"django", "fastapi", "pydantic", "cryptography", "pyyaml", "pillow",
		"setuptools", "certifi", "idna", "charset-normalizer", "click", "jinja2",
		"werkzeug", "pytest", "sqlalchemy", "scipy", "scikit-learn", "torch",
	},
	"npm": {
		"lodash", "express", "react", "react-dom", "axios", "typescript", "chalk",
		"commander", "debug", "moment", "uuid", "dotenv", "webpack", "eslint",
		"prettier", "next", "vue", "svelte", "zod", "semver", "minimatch", "qs",
	},
	"cargo": {
		"serde", "serde_json", "tokio", "rand", "clap", "regex", "log", "syn",
		"quote", "proc-macro2", "libc", "anyhow", "thiserror", "reqwest", "chrono",
		"hyper", "futures", "bytes", "tracing", "itertools", "uuid",
	},
}

// CheckTyposquat flags a package name that is suspiciously close (Levenshtein
// distance 1..2 or normalized punctuation collision) to a top package in the
// same ecosystem. Exact matches are never flagged.
func CheckTyposquat(ecosystem, name string) []Signal {
	eco := strings.ToLower(ecosystem)
	list := topPackages[eco]
	if len(list) == 0 {
		return nil
	}
	raw := strings.ToLower(strings.TrimSpace(name))
	norm := normalizePkgName(raw)

	for _, popular := range list {
		popLow := strings.ToLower(popular)
		if raw == popLow {
			return nil // exact match to the popular package itself
		}
	}
	for _, popular := range list {
		popLow := strings.ToLower(popular)
		popNorm := normalizePkgName(popLow)
		if norm == popNorm && raw != popLow {
			return []Signal{{
				Rule:              "AISAI-MAL-TYPOSQUAT",
				Severity:          model.SeverityMedium,
				Summary:           fmt.Sprintf("Package %q normalizes identically to popular %s package %q — verify spelling", name, eco, popular),
				Evidence:          []model.AdvisoryEvidence{{Note: fmt.Sprintf("Local %s package-name reference: %q and %q both normalize to %q", eco, name, popular, norm)}},
				FalsePositiveNote: "A near-match is a signal to verify, not a confirmed attack; legitimate forks or plugins often share similar names.",
			}}
		}
		if d := levenshtein(norm, popNorm); d >= 1 && d <= 2 && len(popNorm) >= 4 {
			return []Signal{{
				Rule:              "AISAI-MAL-TYPOSQUAT",
				Severity:          model.SeverityMedium,
				Summary:           fmt.Sprintf("Package %q is edit-distance %d from popular %s package %q — verify spelling", name, d, eco, popular),
				Evidence:          []model.AdvisoryEvidence{{Note: fmt.Sprintf("Local %s package-name reference: %q differs from %q by %d edits", eco, norm, popNorm, d)}},
				FalsePositiveNote: "A near-match is a signal to verify, not a confirmed attack; check the publisher and homepage.",
			}}
		}
	}
	return nil
}

func normalizePkgName(s string) string {
	s = strings.ToLower(s)
	s = strings.ReplaceAll(s, "_", "-")
	s = strings.ReplaceAll(s, ".", "-")
	return s
}

func levenshtein(a, b string) int {
	ra, rb := []rune(a), []rune(b)
	if len(ra) == 0 {
		return len(rb)
	}
	if len(rb) == 0 {
		return len(ra)
	}
	prev := make([]int, len(rb)+1)
	cur := make([]int, len(rb)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(ra); i++ {
		cur[0] = i
		for j := 1; j <= len(rb); j++ {
			cost := 1
			if ra[i-1] == rb[j-1] {
				cost = 0
			}
			m := prev[j] + 1
			if cur[j-1]+1 < m {
				m = cur[j-1] + 1
			}
			if prev[j-1]+cost < m {
				m = prev[j-1] + cost
			}
			cur[j] = m
		}
		prev, cur = cur, prev
	}
	return prev[len(rb)]
}

/* ------------------------------------------- OpenSSF Scorecard (deps.dev) */

// ScorecardCheck is one check entry from an OpenSSF Scorecard report.
type ScorecardCheck struct {
	Name   string `json:"name"`
	Score  int    `json:"score"`
	Reason string `json:"reason,omitempty"`
}

// Scorecard summarizes the OpenSSF Scorecard returned by deps.dev.
// Per W12, a low Scorecard is surfaced as context only, never turned into a finding.
type Scorecard struct {
	Date         string           `json:"date,omitempty"`
	OverallScore float64          `json:"overallScore"`
	Checks       []ScorecardCheck `json:"checks,omitempty"`
}

// ParseDepsDevScorecard parses the scorecard section of a deps.dev project JSON payload.
func ParseDepsDevScorecard(data []byte) (*Scorecard, error) {
	var doc struct {
		Scorecard *struct {
			Date         string  `json:"date"`
			OverallScore float64 `json:"overallScore"`
			Checks       []struct {
				Name   string `json:"name"`
				Score  int    `json:"score"`
				Reason string `json:"reason"`
			} `json:"checks"`
		} `json:"scorecard"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, err
	}
	if doc.Scorecard == nil {
		return nil, nil
	}
	sc := &Scorecard{
		Date:         doc.Scorecard.Date,
		OverallScore: doc.Scorecard.OverallScore,
	}
	for _, c := range doc.Scorecard.Checks {
		sc.Checks = append(sc.Checks, ScorecardCheck{Name: c.Name, Score: c.Score, Reason: c.Reason})
	}
	return sc, nil
}
