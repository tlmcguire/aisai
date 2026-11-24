package reach

import (
	"strings"
	"testing"

	"github.com/tlmcguire/aisai/internal/model"
)

func goPkg() model.Package {
	return model.Package{Name: "example.com/vuln", Ecosystem: "Go"}
}

func goAdv(symbols ...string) model.Advisory {
	return model.Advisory{ID: "GO-TEST-1", Symbols: symbols}
}

func goFile(path, content string) SourceFile {
	return SourceFile{Path: path, Language: "go", Content: content}
}

func analyzeGo(t *testing.T, pkg model.Package, adv model.Advisory, files ...SourceFile) *model.AdvisoryReach {
	t.Helper()
	r := Analyze(files, pkg, adv, Options{})
	if r == nil {
		t.Fatal("Analyze returned nil")
	}
	return r
}

// Acceptance: imports the vulnerable package but calls only a safe function.
func TestGoImportedButSafeFunctionIsUnreachable(t *testing.T) {
	main := goFile("main.go", `package main

import "example.com/vuln"

func Main() {
	vuln.Safe()
}
`)
	r := analyzeGo(t, goPkg(), goAdv("example.com/vuln.Dangerous"), main)
	if r.Status != "unreachable" {
		t.Fatalf("want unreachable, got %s (%s)", r.Status, r.Reason)
	}
}

// Acceptance: the vulnerable function is called from an exported entry point
// through a helper; the path must name the entry and every intermediate call.
func TestGoCallPathThroughHelperIsReachable(t *testing.T) {
	main := goFile("app/app.go", `package app

import "example.com/vuln"

func Handle() {
	helper()
}

func helper() {
	vuln.Dangerous()
}
`)
	r := analyzeGo(t, goPkg(), goAdv("example.com/vuln.Dangerous"), main)
	if r.Status != "reachable" {
		t.Fatalf("want reachable, got %s (%s)", r.Status, r.Reason)
	}
	joined := strings.Join(r.CallPath, " -> ")
	for _, want := range []string{"Handle", "helper", "Dangerous"} {
		if !strings.Contains(joined, want) {
			t.Errorf("call path %q missing %s", joined, want)
		}
	}
}

// Soundness: a method call on a value (not a package selector) must not be
// dropped, or the analysis would claim a false "unreachable".
func TestGoMethodCallOnValueIsNotMissed(t *testing.T) {
	main := goFile("main.go", `package main

import "example.com/vuln"

func Main() {
	c := vuln.New()
	c.Dangerous()
}
`)
	r := analyzeGo(t, goPkg(), goAdv("example.com/vuln.Dangerous"), main)
	if r.Status == "unreachable" {
		t.Fatalf("method call on a value was missed: got unreachable")
	}
}

// Soundness: a function value taken from the package and called later.
func TestGoFunctionValueReferenceIsNotMissed(t *testing.T) {
	main := goFile("main.go", `package main

import "example.com/vuln"

func Main() {
	f := vuln.Dangerous
	f()
}
`)
	r := analyzeGo(t, goPkg(), goAdv("example.com/vuln.Dangerous"), main)
	if r.Status == "unreachable" {
		t.Fatalf("function value reference was missed: got unreachable")
	}
}

// Soundness: a package-level variable initialiser runs at init time and must
// count as an entry point.
func TestGoPackageLevelInitIsNotMissed(t *testing.T) {
	main := goFile("main.go", `package main

import "example.com/vuln"

var configured = vuln.Dangerous()

func main() {}
`)
	r := analyzeGo(t, goPkg(), goAdv("example.com/vuln.Dangerous"), main)
	if r.Status == "unreachable" {
		t.Fatalf("package-level initialiser was missed: got unreachable")
	}
}

// Soundness: reflection prevents proving unreachability.
func TestGoReflectionYieldsUnknown(t *testing.T) {
	main := goFile("main.go", `package main

import (
	"reflect"

	"example.com/vuln"
)

func Main() {
	_ = reflect.ValueOf(vuln.Safe)
}
`)
	r := analyzeGo(t, goPkg(), goAdv("example.com/vuln.Dangerous"), main)
	if r.Status != "unknown" {
		t.Fatalf("want unknown, got %s", r.Status)
	}
}

// Acceptance: a dynamic call into the package yields unknown, never unreachable.
func TestPythonDynamicCallYieldsUnknown(t *testing.T) {
	src := SourceFile{Path: "app.py", Language: "python", Content: `import vulnpkg
name = "Dangerous"
getattr(vulnpkg, name)()
`}
	pkg := model.Package{Name: "vulnpkg", Ecosystem: "PyPI"}
	r := analyzeGo(t, pkg, goAdv("Dangerous"), src)
	if r.Status == "unreachable" {
		t.Fatalf("dynamic getattr yielded unreachable")
	}
	if r.Status != "unknown" {
		t.Fatalf("want unknown, got %s", r.Status)
	}
}

// Level 2: imported, but the vulnerable symbol is never named.
func TestPythonImportedNotReferenced(t *testing.T) {
	src := SourceFile{Path: "app.py", Language: "python", Content: `import vulnpkg
vulnpkg.safe()
`}
	pkg := model.Package{Name: "vulnpkg", Ecosystem: "PyPI"}
	r := analyzeGo(t, pkg, model.Advisory{ID: "PYSEC-1", Symbols: []string{"Dangerous"}}, src)
	if r.Status != "not-referenced" {
		t.Fatalf("want not-referenced, got %s (%s)", r.Status, r.Reason)
	}
}

func TestVEXStateMapping(t *testing.T) {
	cases := map[string]string{
		"unreachable":    "not_affected",
		"not-referenced": "not_affected",
		"reachable":      "exploitable",
		"referenced":     "in_triage",
		"imported":       "in_triage",
		"unknown":        "in_triage",
	}
	for status, want := range cases {
		if got := VEXState(&model.AdvisoryReach{Status: status}); got != want {
			t.Errorf("VEXState(%s) = %s, want %s", status, got, want)
		}
	}
}

// Soundness: a blank import runs the package's init code without naming any of
// its symbols, so it must not be reported as unreachable.
func TestGoBlankImportYieldsUnknown(t *testing.T) {
	main := goFile("main.go", `package main

import _ "example.com/vuln"

func Main() {}
`)
	r := analyzeGo(t, goPkg(), goAdv("example.com/vuln.Dangerous"), main)
	if r.Status != "unknown" {
		t.Fatalf("want unknown for blank import, got %s (%s)", r.Status, r.Reason)
	}
}

// Level 3: the symbol is named, but only inside a function no entry point calls.
func TestPythonDeadFunctionIsUnreachable(t *testing.T) {
	src := SourceFile{Path: "app.py", Language: "python", Content: `import vulnpkg

def _unused():
    vulnpkg.Dangerous()

def main():
    print("hi")
`}
	pkg := model.Package{Name: "vulnpkg", Ecosystem: "PyPI"}
	r := analyzeGo(t, pkg, goAdv("Dangerous"), src)
	if r.Status != "unreachable" {
		t.Fatalf("want unreachable, got %s (%s)", r.Status, r.Reason)
	}
}

// Level 3: a function passed as a value (a callback) is a reference, not a call.
func TestPythonCallbackReferenceIsReachable(t *testing.T) {
	src := SourceFile{Path: "app.py", Language: "python", Content: `import vulnpkg

def _run(cb):
    cb()

def main():
    _run(vulnpkg.Dangerous)
`}
	pkg := model.Package{Name: "vulnpkg", Ecosystem: "PyPI"}
	r := analyzeGo(t, pkg, goAdv("Dangerous"), src)
	if r.Status != "reachable" {
		t.Fatalf("want reachable, got %s (%s)", r.Status, r.Reason)
	}
}

// Soundness: top-level JS code after an unexported function must not be hidden
// inside that function.
func TestJSTopLevelAfterUnexportedFunctionIsReachable(t *testing.T) {
	src := SourceFile{Path: "app.js", Language: "javascript", Content: `import { Dangerous } from "vulnpkg";

function helper() {
  return 1;
}

Dangerous();
`}
	pkg := model.Package{Name: "vulnpkg", Ecosystem: "npm"}
	r := analyzeGo(t, pkg, goAdv("Dangerous"), src)
	if r.Status != "reachable" {
		t.Fatalf("want reachable, got %s (%s)", r.Status, r.Reason)
	}
}

// Soundness: a mention in a language the script graph does not read keeps the
// result at unknown instead of unreachable.
func TestScriptMentionInOtherLanguageIsUnknown(t *testing.T) {
	py := SourceFile{Path: "app.py", Language: "python", Content: `import vulnpkg

def main():
    print("hi")
`}
	rs := SourceFile{Path: "lib.rs", Language: "rust", Content: "fn x() { Dangerous(); }\n"}
	pkg := model.Package{Name: "vulnpkg", Ecosystem: "PyPI"}
	r := analyzeGo(t, pkg, goAdv("Dangerous"), py, rs)
	if r.Status != "unknown" {
		t.Fatalf("want unknown, got %s (%s)", r.Status, r.Reason)
	}
}
