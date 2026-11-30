package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/tlmcguire/aisai/internal/audit"
	"github.com/tlmcguire/aisai/internal/config"
	"github.com/tlmcguire/aisai/internal/findings"
	"github.com/tlmcguire/aisai/internal/mcp"
	"github.com/tlmcguire/aisai/internal/model"
)

type scannerImportFunc func(context.Context, *findings.Store, string, string, func(string) model.PURL) (mcp.ScannerImport, error)

func (f scannerImportFunc) Import(ctx context.Context, store *findings.Store, id, root string, lookup func(string) model.PURL) (mcp.ScannerImport, error) {
	return f(ctx, store, id, root, lookup)
}

func TestScannerImportMergesLocalMCPFindingsThroughAPI(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fixture executable uses the Unix system shell")
	}
	ctx := context.Background()
	root := t.TempDir()
	executable := filepath.Join(root, "fixture-mcp")
	const script = `#!/bin/sh
[ -f pkgs/project/labels.txt ] || exit 1
IFS= read -r initialize || exit 2
printf '%s\n' '{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":"2025-06-18","capabilities":{"tools":{}}}}'
IFS= read -r notification || exit 3
IFS= read -r call || exit 4
case "$call" in *'"name":"list_findings"'*) ;; *) exit 5 ;; esac
printf '%s\n' '{"jsonrpc":"2.0","id":2,"result":{"structuredContent":{"findings":[{"path":"pkgs/project/labels.txt","startLine":1,"cwe":"CWE-20","rule":"labels","severity":"low","message":"Already recorded."},{"path":"pkgs/project/labels.txt","startLine":2,"cwe":"CWE-20","rule":"labels","severity":"low","message":"Missing label metadata."}]}}}'
`
	if err := os.WriteFile(executable, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AISAI_MCP_FINDINGS_EXECUTABLE", executable)
	importer, err := mcp.FindingsImporterFromEnvironment()
	if err != nil || importer == nil {
		t.Fatalf("configure MCP adapter: %v", err)
	}
	project := filepath.Join(root, "project")
	if err := os.Mkdir(project, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(project, "labels.txt"), []byte("Amber\nBlue\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{Workspace: filepath.Join(root, "workspace")}
	store, err := findings.Open(filepath.Join(cfg.Workspace, "findings.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	mgr := audit.NewManager(audit.Deps{Config: cfg, Store: store})
	a, err := mgr.CreateLocal(ctx, project)
	if err != nil {
		t.Fatal(err)
	}
	if err := mgr.Run(ctx, a.ID); err != nil {
		t.Fatal(err)
	}
	_, err = store.Upsert(ctx, a.ID, []model.Finding{{
		ID: "local", Rule: "native-label-check", Tool: "local", CWE: "CWE-20",
		Severity: model.SeverityLow, File: "pkgs/project/labels.txt", StartLine: 1, EndLine: 1,
	}})
	if err != nil {
		t.Fatal(err)
	}
	h := New(Options{Config: cfg, Manager: mgr, Store: store, Scanner: importer}).Handler()
	path := "/api/audits/" + a.ID
	for _, want := range []struct{ added, duplicates float64 }{{1, 1}, {0, 2}} {
		rec, body := do(t, h, http.MethodPost, path+"/external-scanner", "")
		if rec.Code != http.StatusOK || body["imported"] != want.added || body["duplicates"] != want.duplicates {
			t.Fatalf("import = %d %s, want %+v", rec.Code, rec.Body, want)
		}
	}
	rec, body := do(t, h, http.MethodGet, path+"/findings", "")
	if rec.Code != http.StatusOK || body["total"] != float64(2) ||
		!strings.Contains(rec.Body.String(), `"tool":"mcp:fixture-mcp"`) ||
		!strings.Contains(rec.Body.String(), `"message":"Missing label metadata."`) {
		t.Fatalf("merged findings = %d %s", rec.Code, rec.Body)
	}
}

func TestScannerImportRequiresEnabledReadyAuditAndRecordsActivity(t *testing.T) {
	ctx := context.Background()
	cfg := &config.Config{Workspace: t.TempDir()}
	store, err := findings.Open(filepath.Join(cfg.Workspace, "findings.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	mgr := audit.NewManager(audit.Deps{Config: cfg, Store: store})
	source := t.TempDir()
	if err := os.WriteFile(filepath.Join(source, "labels.txt"), []byte("Amber\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	a, err := mgr.CreateLocal(ctx, source)
	if err != nil {
		t.Fatal(err)
	}
	route := "/api/audits/" + a.ID + "/external-scanner"
	disabled := New(Options{Config: cfg, Manager: mgr, Store: store}).Handler()
	if rec, _ := do(t, disabled, http.MethodGet, route, ""); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"enabled":false`) {
		t.Fatalf("disabled status = %d %s", rec.Code, rec.Body)
	}
	if rec, _ := do(t, disabled, http.MethodPost, route, ""); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("disabled import = %d %s", rec.Code, rec.Body)
	}
	calls := 0
	adapter := scannerImportFunc(func(_ context.Context, passedStore *findings.Store, id, root string, _ func(string) model.PURL) (mcp.ScannerImport, error) {
		calls++
		if id != a.ID || root != a.Root || passedStore != store {
			t.Fatalf("import scope = %q %q %p", id, root, passedStore)
		}
		return mcp.ScannerImport{Tool: "mcp:test", Imported: 1, ResultBytes: 123}, nil
	})
	h := New(Options{Config: cfg, Manager: mgr, Store: store, Scanner: adapter}).Handler()
	if rec, _ := do(t, h, http.MethodPost, route, ""); rec.Code != http.StatusConflict || calls != 0 {
		t.Fatalf("premature import = %d %s, %d calls", rec.Code, rec.Body, calls)
	}
	if err := mgr.Run(ctx, a.ID); err != nil {
		t.Fatal(err)
	}
	browser := httptest.NewRequest(http.MethodPost, route, nil)
	browser.Header.Set("Origin", "https://example.org")
	browserResponse := httptest.NewRecorder()
	h.ServeHTTP(browserResponse, browser)
	if browserResponse.Code != http.StatusForbidden || calls != 0 {
		t.Fatalf("browser import = %d, %d calls", browserResponse.Code, calls)
	}

	if rec, _ := do(t, h, http.MethodPost, route, ""); rec.Code != http.StatusOK || calls != 1 {
		t.Fatalf("ready import = %d %s, %d calls", rec.Code, rec.Body, calls)
	}
	rec, _ := do(t, h, http.MethodGet, route, "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"resultBytes":123`) || !strings.Contains(rec.Body.String(), `"tool":"mcp:test"`) {
		t.Fatalf("recorded status = %d %s", rec.Code, rec.Body)
	}
}
