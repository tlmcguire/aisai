package server

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/tlmcguire/aisai/internal/audit"
	"github.com/tlmcguire/aisai/internal/config"
	"github.com/tlmcguire/aisai/internal/findings"
	"github.com/tlmcguire/aisai/internal/model"
)

func TestChecksLocalOnlyEnforcement(t *testing.T) {
	ws := t.TempDir()
	store, err := findings.Open(filepath.Join(ws, "findings.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	cfg := &config.Config{Workspace: ws}
	srv := New(Options{Config: cfg, Store: store})
	mgr := audit.NewManager(audit.Options{Workspace: ws, Store: store, Emit: srv.Hub().Broadcast})
	srv.SetManager(mgr)
	h := srv.Handler()

	// Create a non-local (PyPI) audit and verify pre-prod checks are refused with 403 not_local.
	pypiAudit, err := mgr.CreateFor(context.Background(), "pypi", "flask", "2.0.0")
	if err != nil {
		t.Fatal(err)
	}
	if rec, _ := do(t, h, http.MethodGet, "/api/audits/"+pypiAudit.ID+"/checks", ""); rec.Code != http.StatusForbidden {
		t.Fatalf("GET checks on PyPI audit = %d, want 403", rec.Code)
	}
	if rec, _ := do(t, h, http.MethodPost, "/api/audits/"+pypiAudit.ID+"/checks/run", `{}`); rec.Code != http.StatusForbidden {
		t.Fatalf("POST checks/run on PyPI audit = %d, want 403", rec.Code)
	}

	// Create a non-local (npm) audit and verify refusal.
	npmAudit, err := mgr.CreateFor(context.Background(), "npm", "lodash", "4.17.21")
	if err != nil {
		t.Fatal(err)
	}
	if rec, _ := do(t, h, http.MethodPost, "/api/audits/"+npmAudit.ID+"/checks/run", `{}`); rec.Code != http.StatusForbidden {
		t.Fatalf("POST checks/run on npm audit = %d, want 403", rec.Code)
	}

	// Create a local folder audit with a Go file and verify checks work.
	localDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(localDir, "go.mod"), []byte("module example.com/local\n\ngo 1.22\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(localDir, "main.go"), []byte("package main\nfunc main() {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	localAudit, err := mgr.CreateLocal(context.Background(), localDir)
	if err != nil {
		t.Fatal(err)
	}
	if err := mgr.Run(context.Background(), localAudit.ID); err != nil {
		t.Fatal(err)
	}

	rec, body := do(t, h, http.MethodGet, "/api/audits/"+localAudit.ID+"/checks", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET checks on local audit = %d: %s", rec.Code, string(body))
	}
	var got struct {
		Commands []map[string]any `json:"commands"`
	}
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Commands) == 0 {
		t.Fatalf("expected auto-detected Go check commands for local project, got none")
	}

	// Parse diagnostics endpoint works on local audit and refuses non-local.
	if rec, _ := do(t, h, http.MethodPost, "/api/audits/"+pypiAudit.ID+"/diagnostics/parse", `{"output":"a.go:1:1: err"}`); rec.Code != http.StatusForbidden {
		t.Fatalf("POST diagnostics/parse on PyPI audit = %d, want 403", rec.Code)
	}
	rec, body = do(t, h, http.MethodPost, "/api/audits/"+localAudit.ID+"/diagnostics/parse",
		`{"output":"main.go:2:5: undefined: foo","command":"go test","kind":"terminal","exitCode":1,"record":true}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST diagnostics/parse on local audit = %d: %s", rec.Code, string(body))
	}
	if !containsSubstr(string(body), `"undefined: foo"`) {
		t.Fatalf("expected parsed diagnostic in response, got %s", string(body))
	}
	_ = model.EventCheckDone
}

func containsSubstr(s, sub string) bool {
	return len(s) >= len(sub) && (s == sub || len(sub) == 0 || indexStr(s, sub) >= 0)
}

func indexStr(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}
