package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tlmcguire/aisai/internal/audit"
	"github.com/tlmcguire/aisai/internal/config"
	"github.com/tlmcguire/aisai/internal/diagnostics"
	"github.com/tlmcguire/aisai/internal/findings"
	"github.com/tlmcguire/aisai/internal/gitsrc"
	"github.com/tlmcguire/aisai/internal/patch"
	"github.com/tlmcguire/aisai/internal/registry"
	"github.com/tlmcguire/aisai/internal/sast"
)

func TestChecksLocalOnlyEnforcement(t *testing.T) {
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("Go is required for the local check fixture")
	}
	ws := t.TempDir()
	store, err := findings.Open(filepath.Join(ws, "findings.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	cfg := &config.Config{Workspace: ws}
	srv := New(Options{Config: cfg, Store: store, Patches: patch.NewApplier()})
	mgr := audit.NewManager(audit.Deps{Config: cfg, Store: store, SAST: sast.NewEngine(), Registries: registry.NewSet(registry.NewNPM(registry.NPMOptions{})), Emit: srv.Hub().Broadcast})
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

	gitAudit, err := mgr.CreateRepo(context.Background(), gitsrc.Repo{Name: "demo", CloneURL: "https://github.com/example/demo.git"})
	if err != nil {
		t.Fatal(err)
	}
	if rec, _ := do(t, h, http.MethodPost, "/api/audits/"+gitAudit.ID+"/checks/run", `{}`); rec.Code != http.StatusForbidden {
		t.Fatalf("POST checks/run on Git audit = %d, want 403", rec.Code)
	}

	// Create a local folder audit with a Go file and verify checks work.
	localDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(localDir, "go.mod"), []byte("module example.com/local\n\ngo 1.22\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(localDir, "main.go"), []byte("package main\nfunc main() { _ = unknownIdentifier }\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	localAudit, err := mgr.CreateLocal(context.Background(), localDir)
	if err != nil {
		t.Fatal(err)
	}
	if err := mgr.Run(context.Background(), localAudit.ID); err != nil {
		t.Fatal(err)
	}

	base := "/api/audits/" + localAudit.ID
	rec, _ := do(t, h, http.MethodGet, base+"/checks", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET checks on local audit = %d: %s", rec.Code, rec.Body.String())
	}
	var got struct {
		Commands []map[string]any `json:"commands"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Commands) == 0 {
		t.Fatalf("expected auto-detected Go check commands for local project, got none")
	}

	// Parse diagnostics endpoint works on local audit and refuses non-local.
	if rec, _ := do(t, h, http.MethodPost, "/api/audits/"+pypiAudit.ID+"/diagnostics/parse", `{"output":"a.go:1:1: err"}`); rec.Code != http.StatusForbidden {
		t.Fatalf("POST diagnostics/parse on PyPI audit = %d, want 403", rec.Code)
	}
	rec, _ = do(t, h, http.MethodPost, "/api/audits/"+localAudit.ID+"/diagnostics/parse",
		`{"output":"main.go:2:5: undefined: foo","command":"go test","kind":"terminal","exitCode":1,"record":true}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST diagnostics/parse on local audit = %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"undefined: foo"`) {
		t.Fatalf("expected parsed diagnostic in response, got %s", rec.Body.String())
	}
	runChecks := func() diagnostics.RunReport {
		t.Helper()
		rec, _ := do(t, h, http.MethodPost, base+"/checks/run", `{}`)
		if rec.Code != http.StatusOK {
			t.Fatalf("run checks: %d %s", rec.Code, rec.Body.String())
		}
		var response struct {
			Report diagnostics.RunReport `json:"report"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil {
			t.Fatal(err)
		}
		return response.Report
	}
	broken := runChecks()
	if broken.Passed || len(broken.Diagnostics) == 0 || !strings.HasPrefix(broken.Diagnostics[0].File, "pkgs/") || filepath.Base(broken.Diagnostics[0].File) != "main.go" || broken.Diagnostics[0].Line != 2 {
		t.Fatalf("expected a diagnostic at main.go line 2: %+v", broken)
	}
	failingFile := broken.Diagnostics[0].File
	file, _ := do(t, h, http.MethodGet, base+"/file?path="+url.QueryEscape(failingFile), "")
	var opened struct {
		File struct{ Lines []string } `json:"file"`
	}
	if err := json.Unmarshal(file.Body.Bytes(), &opened); err != nil || file.Code != http.StatusOK ||
		len(opened.File.Lines) < 2 || !strings.Contains(opened.File.Lines[1], "unknownIdentifier") {
		t.Fatalf("diagnostic did not open the broken line: %d %s, %v", file.Code, file.Body, err)
	}
	edit, err := json.Marshal(map[string]string{"path": failingFile, "content": "package main\nfunc main() {}\n"})
	if err != nil {
		t.Fatal(err)
	}
	save, body := do(t, h, http.MethodPut, base+"/file", string(edit))
	if save.Code != http.StatusOK || body["saved"] != true || body["changed"] != true || body["error"] != nil {
		t.Fatalf("save corrected source: %d %s", save.Code, save.Body)
	}
	fixed := runChecks()
	if !fixed.Passed || len(fixed.Diagnostics) != 0 {
		t.Fatalf("expected the corrected audit copy to pass with no diagnostics: %+v", fixed)
	}
	rec, _ = do(t, h, http.MethodGet, base+"/checks", "")
	if !strings.Contains(rec.Body.String(), fixed.ID) || strings.Contains(rec.Body.String(), broken.ID) {
		t.Fatalf("latest report did not replace the failed run: %s", rec.Body.String())
	}
}
