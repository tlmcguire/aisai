// Package diagnostics parses compiler, linter, typechecker, and runtime
// diagnostics from command output and runs local-only pre-prod checks.
package diagnostics

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// Severity classifies a diagnostic item.
type Severity string

const (
	// SeverityError marks a compilation, type, or runtime failure.
	SeverityError Severity = "error"
	// SeverityWarning marks a lint or non-fatal compiler warning.
	SeverityWarning Severity = "warning"
	// SeverityInfo marks an informational note or hint.
	SeverityInfo Severity = "info"
)

// Diagnostic is a single structured compiler, lint, or runtime error/warning.
type Diagnostic struct {
	ID       string   `json:"id"`
	File     string   `json:"file"`
	Line     int      `json:"line"`
	Col      int      `json:"col,omitempty"`
	Severity Severity `json:"severity"`
	Source   string   `json:"source"`
	Code     string   `json:"code,omitempty"`
	Message  string   `json:"message"`
	Raw      string   `json:"raw,omitempty"`
}

var (
	ansiRe = regexp.MustCompile(`\x1b\[[0-9;]*[a-zA-Z]`)

	// TypeScript tsc: "src/foo.ts(12,5): error TS2322: Type 'string' ..."
	tscParenRe = regexp.MustCompile(`^\s*([^\s:(][^:(]*\.[A-Za-z0-9_]+)\((\d+),(\d+)\):\s+(error|warning)\s+(TS\d+):\s+(.+)$`)
	// TypeScript tsc colon form: "src/foo.ts:12:5 - error TS2322: ..."
	tscColonRe = regexp.MustCompile(`^\s*([^\s:][^:]*\.[A-Za-z0-9_]+):(\d+):(\d+)\s+-\s+(error|warning)\s+(TS\d+):\s+(.+)$`)

	// Rust / Cargo: header "error[E0308]: message" or "warning: message", followed by "  --> src/main.rs:12:5"
	rustHeaderRe = regexp.MustCompile(`^(error|warning)(?:\[([A-Za-z0-9_]+)\])?:\s+(.+)$`)
	rustLocRe    = regexp.MustCompile(`^\s*-->\s+([^:]+):(\d+):(\d+)\s*$`)

	// Python traceback frame: `  File "app/main.py", line 14, in run`
	pyFrameRe = regexp.MustCompile(`^\s*File\s+"([^"]+)",\s+line\s+(\d+)(?:,\s+in\s+(.+))?$`)
	// Python exception line: `ValueError: invalid literal ...` or `AssertionError`
	pyExcRe = regexp.MustCompile(`^([A-Za-z_][A-Za-z0-9_.]*(?:Error|Exception|Warning|Exit|Interrupt))(?::\s*(.*))?$`)

	// ESLint stylish file header: "/abs/path/file.ts" or "src/file.ts"
	eslintFileRe = regexp.MustCompile(`^([^\s].*\.(?:ts|tsx|js|jsx|mjs|cjs|vue|svelte))$`)
	// ESLint stylish item: "  12:5  error  Unexpected any  @typescript-eslint/no-explicit-any"
	eslintItemRe = regexp.MustCompile(`^\s+(\d+):(\d+)\s+(error|warning)\s+(.+?)\s{2,}([\w@/-]+)\s*$`)

	// Go panic stack frame: "\t/path/to/file.go:42 +0x1a"
	goPanicFrameRe = regexp.MustCompile(`^\t([^\s:]+\.go):(\d+)(?:\s+\+0x[0-9a-fA-F]+)?\s*$`)
	goPanicHeadRe  = regexp.MustCompile(`^(panic:\s+.+|fatal error:\s+.+)$`)

	// GCC/Clang/mypy/ruff/Go standard: "path/to/file.go:12:5: message" or "file.c:12:5: error: message"
	colonDiagRe = regexp.MustCompile(`^\s*([^\s:][^:]*\.[A-Za-z0-9_]+):(\d+)(?::(\d+))?:\s*(.+)$`)
)

// StripANSI removes terminal color/style escape sequences from text.
func StripANSI(s string) string {
	return ansiRe.ReplaceAllString(s, "")
}

// NormalizePath converts a raw file path from tool output into a clean,
// workspace-relative slash-separated path when it lies under rootDir.
func NormalizePath(raw, rootDir string) string {
	p := strings.TrimSpace(raw)
	p = strings.TrimPrefix(p, "./")
	p = strings.ReplaceAll(p, "\\", "/")
	if rootDir != "" {
		cleanRoot := strings.TrimSuffix(filepath.ToSlash(filepath.Clean(rootDir)), "/")
		if cleanRoot != "" && strings.HasPrefix(p, cleanRoot+"/") {
			p = strings.TrimPrefix(p, cleanRoot+"/")
		}
	}
	return p
}

// ParseOutput extracts structured diagnostics from compiler, linter, typechecker,
// and runtime output (Go, TypeScript/ESLint, Python tracebacks/ruff/mypy,
// Rust/Cargo, GCC/Clang).
func ParseOutput(text, rootDir string) []Diagnostic {
	cleaned := StripANSI(strings.ReplaceAll(text, "\r\n", "\n"))
	lines := strings.Split(cleaned, "\n")

	var out []Diagnostic
	seen := make(map[string]struct{})

	add := func(d Diagnostic) {
		d.File = NormalizePath(d.File, rootDir)
		d.Message = strings.TrimSpace(d.Message)
		if d.File == "" || d.Line <= 0 || d.Message == "" {
			return
		}
		if d.Severity == "" {
			d.Severity = SeverityError
		}
		d.ID = diagID(d)
		key := fmt.Sprintf("%s:%d:%d:%s:%s", d.File, d.Line, d.Col, d.Severity, d.Message)
		if _, dup := seen[key]; dup {
			return
		}
		seen[key] = struct{}{}
		out = append(out, d)
	}

	var (
		pendingRustSev  Severity
		pendingRustCode string
		pendingRustMsg  string

		eslintFile string

		pyFrames []struct {
			file string
			line int
			fn   string
			raw  string
		}

		panicMsg string
	)

	flushPy := func(excText string) {
		if len(pyFrames) == 0 {
			return
		}
		// Attach the exception to the innermost (last) frame so clicking it jumps
		// straight to the failing line.
		last := pyFrames[len(pyFrames)-1]
		msg := excText
		if msg == "" {
			msg = "Python runtime traceback"
		}
		if last.fn != "" {
			msg = fmt.Sprintf("%s (in %s)", msg, last.fn)
		}
		add(Diagnostic{
			File:     last.file,
			Line:     last.line,
			Severity: SeverityError,
			Source:   "python",
			Message:  msg,
			Raw:      last.raw,
		})
		pyFrames = nil
	}

	for _, line := range lines {
		trimmed := strings.TrimSpace(line)

		// Track Go panic headers.
		if m := goPanicHeadRe.FindStringSubmatch(trimmed); m != nil {
			panicMsg = m[1]
			continue
		}
		if panicMsg != "" {
			if m := goPanicFrameRe.FindStringSubmatch(line); m != nil {
				ln, _ := strconv.Atoi(m[2])
				add(Diagnostic{
					File:     m[1],
					Line:     ln,
					Severity: SeverityError,
					Source:   "go-runtime",
					Message:  panicMsg,
					Raw:      trimmed,
				})
				panicMsg = ""
				continue
			}
		}

		// Python traceback frames & trailing exception.
		if m := pyFrameRe.FindStringSubmatch(line); m != nil {
			ln, _ := strconv.Atoi(m[2])
			pyFrames = append(pyFrames, struct {
				file string
				line int
				fn   string
				raw  string
			}{file: m[1], line: ln, fn: strings.TrimSpace(m[3]), raw: trimmed})
			continue
		}
		if len(pyFrames) > 0 {
			if m := pyExcRe.FindStringSubmatch(trimmed); m != nil {
				exc := m[1]
				if m[2] != "" {
					exc += ": " + m[2]
				}
				flushPy(exc)
				continue
			}
			if trimmed == "" {
				flushPy("")
				continue
			}
		}

		// Rust / Cargo multi-line diagnostics.
		if m := rustHeaderRe.FindStringSubmatch(trimmed); m != nil {
			if m[1] == "warning" {
				pendingRustSev = SeverityWarning
			} else {
				pendingRustSev = SeverityError
			}
			pendingRustCode = m[2]
			pendingRustMsg = m[3]
			continue
		}
		if pendingRustMsg != "" {
			if m := rustLocRe.FindStringSubmatch(line); m != nil {
				ln, _ := strconv.Atoi(m[2])
				col, _ := strconv.Atoi(m[3])
				add(Diagnostic{
					File:     m[1],
					Line:     ln,
					Col:      col,
					Severity: pendingRustSev,
					Source:   "cargo",
					Code:     pendingRustCode,
					Message:  pendingRustMsg,
					Raw:      trimmed,
				})
				pendingRustMsg = ""
				pendingRustCode = ""
				continue
			}
		}

		// TypeScript tsc (both paren and colon styles).
		if m := tscParenRe.FindStringSubmatch(line); m != nil {
			ln, _ := strconv.Atoi(m[2])
			col, _ := strconv.Atoi(m[3])
			add(Diagnostic{
				File:     m[1],
				Line:     ln,
				Col:      col,
				Severity: parseSeverity(m[4]),
				Source:   "tsc",
				Code:     m[5],
				Message:  m[6],
				Raw:      trimmed,
			})
			continue
		}
		if m := tscColonRe.FindStringSubmatch(line); m != nil {
			ln, _ := strconv.Atoi(m[2])
			col, _ := strconv.Atoi(m[3])
			add(Diagnostic{
				File:     m[1],
				Line:     ln,
				Col:      col,
				Severity: parseSeverity(m[4]),
				Source:   "tsc",
				Code:     m[5],
				Message:  m[6],
				Raw:      trimmed,
			})
			continue
		}

		// ESLint stylish formatter.
		if eslintFile != "" {
			if m := eslintItemRe.FindStringSubmatch(line); m != nil {
				ln, _ := strconv.Atoi(m[1])
				col, _ := strconv.Atoi(m[2])
				add(Diagnostic{
					File:     eslintFile,
					Line:     ln,
					Col:      col,
					Severity: parseSeverity(m[3]),
					Source:   "eslint",
					Code:     m[5],
					Message:  m[4],
					Raw:      trimmed,
				})
				continue
			}
			if trimmed == "" {
				eslintFile = ""
				continue
			}
		}
		if !strings.HasPrefix(line, " ") && !strings.HasPrefix(line, "\t") && eslintFileRe.MatchString(trimmed) {
			eslintFile = trimmed
			continue
		}

		// Standard colon-delimited diagnostics (Go, go vet, GCC/Clang, ruff, mypy).
		colonLine := strings.TrimPrefix(line, "vet: ")
		if m := colonDiagRe.FindStringSubmatch(colonLine); m != nil {
			file := m[1]
			ln, _ := strconv.Atoi(m[2])
			col := 0
			if m[3] != "" {
				col, _ = strconv.Atoi(m[3])
			}
			msg := strings.TrimSpace(m[4])
			sev, source, code, cleanMsg := classifyColonDiag(file, msg)
			add(Diagnostic{
				File:     file,
				Line:     ln,
				Col:      col,
				Severity: sev,
				Source:   source,
				Code:     code,
				Message:  cleanMsg,
				Raw:      trimmed,
			})
		}
	}

	if len(pyFrames) > 0 {
		flushPy("")
	}

	return out
}

func parseSeverity(s string) Severity {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "warning", "warn":
		return SeverityWarning
	case "note", "info", "help":
		return SeverityInfo
	default:
		return SeverityError
	}
}

var (
	sevPrefixRe = regexp.MustCompile(`^(error|fatal error|warning|note|info):\s*(.+)$`)
	ruffCodeRe  = regexp.MustCompile(`^([A-Z]{1,4}\d{3,4})\s+(.+)$`)
)

func classifyColonDiag(file, msg string) (Severity, string, string, string) {
	sev := SeverityError
	code := ""
	clean := msg

	if m := sevPrefixRe.FindStringSubmatch(msg); m != nil {
		sev = parseSeverity(m[1])
		clean = strings.TrimSpace(m[2])
	} else if m := ruffCodeRe.FindStringSubmatch(msg); m != nil {
		code = m[1]
		clean = strings.TrimSpace(m[2])
		if strings.HasPrefix(code, "W") || strings.HasPrefix(code, "I") {
			sev = SeverityWarning
		}
	}

	ext := strings.ToLower(filepath.Ext(file))
	source := "compiler"
	switch ext {
	case ".go":
		source = "go"
	case ".py":
		if code != "" {
			source = "ruff"
		} else {
			source = "python"
		}
	case ".c", ".cc", ".cpp", ".cxx", ".h", ".hpp":
		source = "clang"
	case ".rs":
		source = "cargo"
	case ".ts", ".tsx", ".js", ".jsx":
		source = "ts"
	}
	return sev, source, code, clean
}

func diagID(d Diagnostic) string {
	h := sha256.Sum256([]byte(fmt.Sprintf("%s:%d:%d:%s:%s", d.File, d.Line, d.Col, d.Severity, d.Message)))
	return "diag-" + hex.EncodeToString(h[:6])
}
