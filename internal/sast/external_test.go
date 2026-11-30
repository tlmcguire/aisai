package sast

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/tlmcguire/aisai/internal/ast"
	"github.com/tlmcguire/aisai/internal/model"
)

func TestExternalReportNormalizesKnownRulesAndScopesPaths(t *testing.T) {
	source := func(path string) *ast.File {
		if path != "src/pkgs/demo/app.py" {
			return nil
		}
		return &ast.File{Path: "pkgs/demo/app.py", Content: "value = 1\nprint(value)\n"}
	}
	pkg := model.PURL("pkg:pypi/demo@1")
	bandit := `{"results":[
		{"filename":"src/pkgs/demo/app.py","test_id":"B602","line_number":2,"line_range":[2,3],"issue_text":"fixture","issue_severity":"HIGH","issue_confidence":"MEDIUM"},
		{"filename":"elsewhere.py","test_id":"B602","line_number":2,"issue_text":"outside"}
	],"errors":[]}`
	found, err := parseExternalReport("bandit", []byte(bandit), pkg, source)
	if err != nil || len(found) != 1 {
		t.Fatalf("Bandit findings = %+v, %v", found, err)
	}
	f := found[0]
	if f.Tool != "bandit" || f.CWE != "CWE-78" || f.Rule != "bandit:B602" || f.Package != pkg ||
		f.File != "pkgs/demo/app.py" || f.StartLine != 2 || f.EndLine != 3 || f.Severity != model.SeverityHigh {
		t.Fatalf("normalized finding = %+v", f)
	}

	semgrep := `{"results":[{"path":"src/pkgs/demo/app.py","check_id":"demo","start":{"line":1},"end":{"line":1},
		"extra":{"message":"fixture","severity":"WARNING","metadata":{"cwe":"CWE-295"}}}],"errors":[{}]}`
	found, err = parseExternalReport("semgrep", []byte(semgrep), pkg, source)
	if err == nil || len(found) != 1 || found[0].Tool != "semgrep" || found[0].CWE != "CWE-295" {
		t.Fatalf("Semgrep partial result = %+v, %v", found, err)
	}
}

func TestExternalScannerUsesAnIsolatedSnapshotAndRejectsProjectExecutable(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fixture executable is a POSIX shell script")
	}
	bin := t.TempDir()
	project := t.TempDir()
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("SEMGREP_APP_TOKEN", "fixture-secret")
	write := func(dir string) {
		t.Helper()
		script := `#!/bin/sh
set -eu
test -r src/pkgs/demo/app.py
test ! -e src/.bandit
test "$HOME" -ef .
test "${SEMGREP_APP_TOKEN-unset}" = "unset"
printf '%s\n' '{"results":[{"filename":"src/pkgs/demo/app.py","test_id":"B501","line_number":1,"issue_text":"fixture","issue_severity":"LOW"}],"errors":[]}'
`
		if err := os.WriteFile(filepath.Join(dir, "bandit"), []byte(script), 0700); err != nil {
			t.Fatal(err)
		}
	}
	write(bin)
	packages := map[model.PURL][]*ast.File{"pkg:pypi/demo@1": {
		{Path: "pkgs/demo/app.py", Language: "python", Content: "value = 1\n"},
		{Path: ".bandit", Language: "python", Content: "fixture"},
	}}
	found, err := ScanExternal(context.Background(), []string{"bandit", "bandit"}, packages, project)
	if err != nil || len(found) != 1 || found[0].Tool != "bandit" || found[0].CWE != "CWE-295" {
		t.Fatalf("snapshot scan = %+v, %v", found, err)
	}
	write(project)
	t.Setenv("PATH", project+string(os.PathListSeparator)+bin)
	if _, err := ScanExternal(context.Background(), []string{"bandit"}, packages, project); err == nil ||
		!strings.Contains(err.Error(), "outside the audited project") {
		t.Fatalf("project executable was permitted: %v", err)
	}
	if _, err := ScanExternal(context.Background(), []string{"not-a-scanner"}, packages, project); err == nil {
		t.Fatal("unregistered scanner was permitted")
	}
}
