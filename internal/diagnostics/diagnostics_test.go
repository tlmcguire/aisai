package diagnostics

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestParseOutputGoCompilerAndPanic(t *testing.T) {
	out := `# example.com/app
./cmd/main.go:14:9: undefined: missingFunc
cmd/main.go:22:2: unreachable code
panic: runtime error: index out of range [3] with length 2

goroutine 1 [running]:
main.run(...)
	/workspace/proj/cmd/main.go:42 +0x1a
`
	diags := ParseOutput(out, "/workspace/proj")
	if len(diags) != 3 {
		t.Fatalf("got %d diagnostics, want 3: %+v", len(diags), diags)
	}
	if diags[0].File != "cmd/main.go" || diags[0].Line != 14 || diags[0].Col != 9 || diags[0].Source != "go" {
		t.Errorf("unexpected first Go diagnostic: %+v", diags[0])
	}
	if diags[2].File != "cmd/main.go" || diags[2].Line != 42 || diags[2].Source != "go-runtime" {
		t.Errorf("unexpected Go panic diagnostic: %+v", diags[2])
	}
}

func TestParseOutputTypeScriptAndESLint(t *testing.T) {
	out := `src/app.ts(18,12): error TS2322: Type 'number' is not assignable to type 'string'.
src/util.ts:9:3 - warning TS6133: 'unused' is declared but its value is never read.

/repo/src/view.ts
  24:7  error    Unexpected any. Specify a different type  @typescript-eslint/no-explicit-any
  30:1  warning  Unexpected console statement              no-console
`
	diags := ParseOutput(out, "/repo")
	if len(diags) != 4 {
		t.Fatalf("got %d diagnostics, want 4: %+v", len(diags), diags)
	}
	if diags[0].Source != "tsc" || diags[0].Code != "TS2322" || diags[0].Line != 18 || diags[0].Col != 12 {
		t.Errorf("unexpected tsc paren diag: %+v", diags[0])
	}
	if diags[1].Source != "tsc" || diags[1].Severity != SeverityWarning || diags[1].Code != "TS6133" {
		t.Errorf("unexpected tsc colon diag: %+v", diags[1])
	}
	if diags[2].Source != "eslint" || diags[2].File != "src/view.ts" || diags[2].Line != 24 || diags[2].Code != "@typescript-eslint/no-explicit-any" {
		t.Errorf("unexpected eslint error diag: %+v", diags[2])
	}
	if diags[3].Severity != SeverityWarning || diags[3].Code != "no-console" {
		t.Errorf("unexpected eslint warning diag: %+v", diags[3])
	}
}

func TestParseOutputPythonTracebackAndRuff(t *testing.T) {
	out := `Traceback (most recent call last):
  File "/proj/app/cli.py", line 10, in main
    run()
  File "/proj/app/worker.py", line 27, in run
    return 1 / 0
ZeroDivisionError: division by zero

app/worker.py:5:1: F401 ` + "`os`" + ` imported but unused
`
	diags := ParseOutput(out, "/proj")
	if len(diags) != 2 {
		t.Fatalf("got %d diagnostics, want 2: %+v", len(diags), diags)
	}
	if diags[0].File != "app/worker.py" || diags[0].Line != 27 || diags[0].Source != "python" {
		t.Errorf("unexpected traceback diag: %+v", diags[0])
	}
	if diags[1].File != "app/worker.py" || diags[1].Line != 5 || diags[1].Code != "F401" || diags[1].Source != "ruff" {
		t.Errorf("unexpected ruff diag: %+v", diags[1])
	}
}

func TestParseOutputRustCargoAndClang(t *testing.T) {
	out := `error[E0308]: mismatched types
  --> src/lib.rs:15:12
   |
15 |     let x: i32 = "hi";

warning: unused variable: ` + "`y`" + `
  --> src/lib.rs:20:9

native/helper.c:7:14: error: expected ';' before '}' token
`
	diags := ParseOutput(out, "")
	if len(diags) != 3 {
		t.Fatalf("got %d diagnostics, want 3: %+v", len(diags), diags)
	}
	if diags[0].Source != "cargo" || diags[0].Code != "E0308" || diags[0].File != "src/lib.rs" || diags[0].Line != 15 {
		t.Errorf("unexpected rust error diag: %+v", diags[0])
	}
	if diags[1].Severity != SeverityWarning || diags[1].Line != 20 {
		t.Errorf("unexpected rust warning diag: %+v", diags[1])
	}
	if diags[2].Source != "clang" || diags[2].File != "native/helper.c" || diags[2].Line != 7 {
		t.Errorf("unexpected clang diag: %+v", diags[2])
	}
}

func TestDetectAndRunChecksOnGoFixture(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/fix\n\ngo 1.22\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	broken := "package fix\n\nfunc Broken() int {\n\treturn unknownIdent\n}\n"
	mainFile := filepath.Join(dir, "fix.go")
	if err := os.WriteFile(mainFile, []byte(broken), 0o600); err != nil {
		t.Fatal(err)
	}

	cmds := DetectChecks(dir)
	if len(cmds) == 0 {
		t.Skip("go toolchain not found on PATH")
	}

	report := RunChecks(context.Background(), dir, "audit-1", cmds[:1], nil)
	if report.Passed {
		t.Fatalf("expected broken Go fixture to fail check, got Passed=true")
	}
	if report.ErrorCount == 0 || len(report.Diagnostics) == 0 {
		t.Fatalf("expected structured Go diagnostics, got %+v", report)
	}
	if report.Diagnostics[0].File != "fix.go" || report.Diagnostics[0].Line != 4 {
		t.Errorf("expected fix.go:4, got %s:%d", report.Diagnostics[0].File, report.Diagnostics[0].Line)
	}

	// Fix the error and re-run -> diagnostics clear.
	fixed := "package fix\n\nfunc Broken() int {\n\treturn 42\n}\n"
	if err := os.WriteFile(mainFile, []byte(fixed), 0o600); err != nil {
		t.Fatal(err)
	}
	report2 := RunChecks(context.Background(), dir, "audit-1", cmds[:1], nil)
	if !report2.Passed || len(report2.Diagnostics) != 0 {
		t.Fatalf("expected fixed Go fixture to pass with 0 diagnostics, got %+v", report2)
	}

	// Verify persistence in Store.
	storeDir := filepath.Join(t.TempDir(), "diag-store")
	store := NewStore(storeDir)
	store.SaveReport(report)
	store.SaveReport(report2)
	got, ok := store.LatestReport("audit-1")
	if !ok || !got.Passed {
		t.Fatalf("expected latest report to be persisted and passed, got ok=%v report=%+v", ok, got)
	}
	if len(store.RuntimeLog("audit-1")) != 2 {
		t.Fatalf("expected 2 runtime log entries, got %d", len(store.RuntimeLog("audit-1")))
	}
}
