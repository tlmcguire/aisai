package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/tlmcguire/aisai/internal/findings"
	"github.com/tlmcguire/aisai/internal/model"
)

const initializeScanner = `{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":"2025-06-18","capabilities":{"tools":{}}}}`
const scannerResults = `{"jsonrpc":"2.0","id":2,"result":{"structuredContent":{"findings":[
{"path":"src/labels.txt","startLine":1,"cwe":"CWE-20","rule":"label-check","severity":"low","message":"Invalid label metadata."},
{"path":"src/labels.txt","startLine":2,"cwe":"CWE-20","rule":"label-check","severity":"low","message":"Incomplete label metadata.","tool":"spoofed","state":"confirmed","verified":true},
{"path":"src/labels.txt","startLine":2,"cwe":"CWE-20","rule":"other-check","severity":"medium","message":"Repeated scanner report."},
{"path":"../outside.txt","startLine":1,"cwe":"CWE-20","rule":"label-check","severity":"medium","message":"Outside the audit."},
{"path":"src/shortcut.txt","startLine":1,"cwe":"CWE-20","rule":"label-check","severity":"medium","message":"Symlink leaves the audit."}
]}}}`

func TestScannerClientProtocolSendsOnlyConfiguredReadOperation(t *testing.T) {
	var sent bytes.Buffer
	list, size, err := readScannerFindings(&sent, strings.NewReader(initializeScanner+"\n"+strings.ReplaceAll(scannerResults, "\n", "")))
	if err != nil || len(list) != 5 || size == 0 {
		t.Fatalf("read scanner response = count %d, size %d, error %v", len(list), size, err)
	}
	lines := strings.Split(strings.TrimSpace(sent.String()), "\n")
	if len(lines) != 3 {
		t.Fatalf("unexpected process messages: %s", sent.String())
	}
	for i, method := range []string{"initialize", "notifications/initialized", "tools/call"} {
		var request jsonrpcRequest
		if err := json.Unmarshal([]byte(lines[i]), &request); err != nil || request.Method != method {
			t.Fatalf("request %d = %+v, error %v", i, request, err)
		}
		if i == 2 && !bytes.Contains(request.Params, []byte(`"name":"list_findings"`)) {
			t.Fatalf("unexpected tool request: %s", request.Params)
		}
	}

	// The remote process cannot call back into a model or host tool.
	callback := `{"jsonrpc":"2.0","id":8,"method":"sampling/createMessage","params":{}}`
	if _, _, err := readScannerFindings(&bytes.Buffer{}, strings.NewReader(initializeScanner+"\n"+callback)); err == nil {
		t.Fatal("accepted an unexpected adapter callback")
	}
	oversized := strings.Repeat(" ", maxAdapterMessage+1)
	if _, _, err := readScannerFindings(&bytes.Buffer{}, strings.NewReader(initializeScanner+"\n"+oversized)); err == nil {
		t.Fatal("accepted an oversized adapter result")
	}
}

func TestScannerFixtureProcessImportsUnverifiedFindingsAndDeduplicates(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fixture executable uses the Unix system shell")
	}
	dir := t.TempDir()
	executable := filepath.Join(dir, "fixture-mcp")
	// Only fixed fixture JSON is emitted. The child also checks that an
	// unrelated environment variable is absent and its working directory
	// is exactly the audit's copied tree.
	script := `#!/bin/sh
[ -z "${AISAI_SCANNER_FIXTURE_SECRET+x}" ] || exit 11
[ -f "src/labels.txt" ] || exit 12
IFS= read -r initialize || exit 13
printf '%s\n' '` + initializeScanner + `'
IFS= read -r notification || exit 14
IFS= read -r call || exit 15
printf '%s\n' '` + strings.ReplaceAll(scannerResults, "\n", "") + `'
`
	writeFile(t, executable, script)
	if err := os.Chmod(executable, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv(findingsExecutableEnv, executable)
	t.Setenv("AISAI_SCANNER_FIXTURE_SECRET", "only-in-the-parent")
	importer, err := FindingsImporterFromEnvironment()
	if err != nil || importer == nil {
		t.Fatalf("configure fixture adapter: %v", err)
	}
	root := filepath.Join(dir, "audit")
	writeFile(t, filepath.Join(root, "src", "labels.txt"), "Amber\nBlue\n")
	outside := filepath.Join(dir, "outside.txt")
	writeFile(t, outside, "Outside")
	if err := os.Symlink(outside, filepath.Join(root, "src", "shortcut.txt")); err != nil {
		t.Fatal(err)
	}
	store, err := findings.Open(filepath.Join(dir, "findings.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ctx := context.Background()
	_, err = store.Upsert(ctx, "audit-id", []model.Finding{{
		ID: "original", Rule: "native-label", Tool: "local", File: "src/labels.txt",
		StartLine: 1, EndLine: 1, CWE: "CWE-20", Severity: model.SeverityLow, Message: "Local observation",
	}})
	if err != nil {
		t.Fatal(err)
	}
	lookup := func(string) model.PURL { return "pkg:generic/labels@1" }
	report, err := importer.Import(ctx, store, "audit-id", root, lookup)
	if err != nil || report.Imported != 1 || report.Duplicates != 2 || report.Invalid != 2 || report.ResultBytes == 0 {
		t.Fatalf("first import = %+v, error %v", report, err)
	}
	report, err = importer.Import(ctx, store, "audit-id", root, lookup)
	if err != nil || report.Imported != 0 || report.Duplicates != 3 || report.Invalid != 2 {
		t.Fatalf("second import = %+v, error %v", report, err)
	}
	records, err := store.List(ctx, "audit-id", findings.Filter{Tools: []string{"mcp:fixture-mcp"}})
	if err != nil || len(records) != 1 {
		t.Fatalf("external records = %+v, error %v", records, err)
	}
	if f := records[0]; f.Verified || f.State != model.StateOpen || f.Package != lookup(f.File) || f.StartLine != 2 {
		t.Fatalf("normalized finding = %+v", f)
	}
}

func TestScannerDisabledWithoutExplicitAbsoluteExecutable(t *testing.T) {
	t.Setenv(findingsExecutableEnv, "")
	importer, err := FindingsImporterFromEnvironment()
	if importer != nil || err != nil {
		t.Fatalf("unconfigured importer = %v, error %v", importer, err)
	}
	t.Setenv(findingsExecutableEnv, "some-adapter")
	if importer, err := FindingsImporterFromEnvironment(); importer != nil || err == nil {
		t.Fatalf("relative executable is acceptable: %v, error %v", importer, err)
	}
}
