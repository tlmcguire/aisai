package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tlmcguire/aisai/internal/advisory"
	"github.com/tlmcguire/aisai/internal/audit"
	"github.com/tlmcguire/aisai/internal/config"
	"github.com/tlmcguire/aisai/internal/deps"
	"github.com/tlmcguire/aisai/internal/findings"
	"github.com/tlmcguire/aisai/internal/index"
	"github.com/tlmcguire/aisai/internal/llm"
	"github.com/tlmcguire/aisai/internal/registry"
	"github.com/tlmcguire/aisai/internal/sast"
)

func TestOfflineOllamaRoutesRequireLoopbackProvider(t *testing.T) {
	local, err := llm.NewLoopbackOllama(llm.Options{URL: "http://127.0.0.1:11434"})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name     string
		optIn    bool
		provider llm.Provider
		want     int
	}{
		{"default static profile", false, local, http.StatusForbidden},
		{"online provider refused", true, llm.NewOllama(llm.Options{URL: "https://example.invalid"}), http.StatusForbidden},
		{"local provider admitted", true, local, http.StatusBadRequest},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := &config.Config{Workspace: t.TempDir(), Offline: true, OfflineOllama: tc.optIn, WebSearch: true}
			h := New(Options{Config: cfg, LLM: tc.provider}).Handler()
			resp, _ := do(t, h, http.MethodPost, "/api/chat", "{")
			if resp.Code != tc.want {
				t.Fatalf("chat = %d %s, want %d", resp.Code, resp.Body, tc.want)
			}
			for _, route := range []string{"/api/providers", "/api/providers/test", "/api/config/web-search", "/api/terminals"} {
				resp, _ := do(t, h, http.MethodPost, route, "{")
				if resp.Code != http.StatusForbidden {
					t.Fatalf("offline route %s = %d %s", route, resp.Code, resp.Body)
				}
			}
		})
	}
}

type offlineRegistryProbe struct {
	requests *atomic.Int32
}

func (offlineRegistryProbe) ID() string    { return registry.NPM }
func (offlineRegistryProbe) Label() string { return "npm" }

func (r offlineRegistryProbe) Lookup(_ context.Context, name string) (*registry.Info, error) {
	r.requests.Add(1)
	return nil, fmt.Errorf("unexpected registry lookup for %s", name)
}

func (r offlineRegistryProbe) Download(_ context.Context, name, _, _ string) (string, string, error) {
	r.requests.Add(1)
	return "", "", fmt.Errorf("unexpected registry download for %s", name)
}

func TestOfflineProfileKeepsStaticAuditsAndSnapshotAdvisoriesLocal(t *testing.T) {
	var requests atomic.Int32
	transport := monitorTransport(func(r *http.Request) (*http.Response, error) {
		requests.Add(1)
		return nil, fmt.Errorf("unexpected external request to %s", r.URL.Host)
	})
	write := func(path, contents string, mode os.FileMode) {
		t.Helper()
		if err := os.WriteFile(path, []byte(contents), mode); err != nil {
			t.Fatal(err)
		}
	}
	project := t.TempDir()
	write(filepath.Join(project, "requirements.txt"), "Flask==2.0.0\n", 0o600)
	write(filepath.Join(project, "package.json"), `{"dependencies":{"express":"^4.0.0"}}`, 0o600)
	write(filepath.Join(project, "go.mod"), "module example.com/offline\n\ngo 1.25.0\n\nrequire github.com/rs/zerolog v1.34.0\n", 0o600)
	write(filepath.Join(project, "app.py"), "def sample(request):\n    return eval(request.args['text'])\n", 0o600)
	marker := filepath.Join(t.TempDir(), "command-ran")
	if runtime.GOOS != "windows" {
		shim := t.TempDir()
		write(filepath.Join(shim, "go"), "#!/bin/sh\nprintf ran > \"$AISAI_TEST_OFFLINE_MARKER\"\n", 0o700)
		t.Setenv("AISAI_TEST_OFFLINE_MARKER", marker)
		t.Setenv("PATH", shim+string(os.PathListSeparator)+os.Getenv("PATH"))
	}

	cfg := &config.Config{Workspace: t.TempDir(), Offline: true, NVDEnabled: true, WebSearch: true}
	pypiDB := filepath.Join(cfg.AdvisoryDBPath(), "PyPI")
	if err := os.MkdirAll(pypiDB, 0o700); err != nil {
		t.Fatal(err)
	}
	write(filepath.Join(pypiDB, "flask.json"),
		`{"vulns":[{"id":"CVE-2026-10101","affected":[{"package":{"name":"flask","ecosystem":"PyPI"},"versions":["2.0.0"]}]}]}`, 0o600)
	store, err := findings.Open(filepath.Join(cfg.Workspace, "findings.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	idx, err := index.Open(filepath.Join(cfg.Workspace, "index.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = idx.Close() })
	registries := registry.NewSet(offlineRegistryProbe{requests: &requests})
	manager := audit.NewManager(audit.Deps{
		Config: cfg, Store: store, Index: idx, SAST: sast.NewEngine(),
		Resolver: deps.NewResolver(deps.Options{Transport: transport}), Registries: registries,
		// Deliberately supply an online client, which the profile must replace.
		Advisory: advisory.New(advisory.Options{Transport: transport}),
	})
	h := New(Options{Config: cfg, Store: store, Index: idx, Manager: manager, Registries: registries}).Handler()

	_, payload := do(t, h, http.MethodGet, "/api/config", "")
	conf, _ := payload["config"].(map[string]any)
	if conf["offline"] != true || conf["disableLlm"] != true || conf["webSearch"] != false || conf["nvdEnabled"] != false {
		t.Fatalf("unexpected offline config: %+v", conf)
	}
	for _, req := range []struct{ method, path, body string }{
		{http.MethodGet, "/api/packages?name=express&ecosystem=npm", ""},
		{http.MethodPost, "/api/providers/test", `{"url":"https://example.invalid"}`},
		{http.MethodPost, "/api/audits", `{"package":"flask"}`},
		{http.MethodPost, "/api/audits", `{"url":"https://github.com/example/project"}`},
		{http.MethodPost, "/api/audits/fixture/scan", `{"externalTools":["semgrep"]}`},
		{http.MethodPost, "/api/audits/fixture/scan", `{"engine":"llm"}`},
		{http.MethodPost, "/api/audits/fixture/historical", `{"cutoff":"2026-01-01"}`},
		{http.MethodPost, "/api/audits/fixture/checks/run", ""},
		{http.MethodPost, "/api/audits/fixture/external-scanner", ""},
		{http.MethodPost, "/api/terminals", ""},
		{http.MethodPost, "/api/debug", ""},
	} {
		response, _ := do(t, h, req.method, req.path, req.body)
		if response.Code != http.StatusForbidden || !strings.Contains(response.Body.String(), `"code":"offline"`) {
			t.Errorf("%s %s: got %d %s", req.method, req.path, response.Code, response.Body.String())
		}
	}

	body, _ := json.Marshal(map[string]string{"path": project})
	onlineBody, _ := json.Marshal(map[string]any{"path": project, "resolveOnline": true})
	blocked, _ := do(t, h, http.MethodPost, "/api/audits", string(onlineBody))
	if blocked.Code != http.StatusForbidden {
		t.Fatalf("online local resolution = %d %s", blocked.Code, blocked.Body.String())
	}
	response, payload := do(t, h, http.MethodPost, "/api/audits", string(body))
	if response.Code != http.StatusAccepted {
		t.Fatalf("open local project: got %d %s", response.Code, response.Body.String())
	}
	id := payload["audit"].(map[string]any)["id"].(string)
	path := "/api/audits/" + id
	waitFor := func(url, key, state string) {
		t.Helper()
		for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
			response, payload := do(t, h, http.MethodGet, url, "")
			value, _ := payload[key].(map[string]any)
			if value["status"] == state || value["state"] == state {
				return
			}
			if value["status"] == "failed" || value["state"] == "failed" {
				t.Fatalf("%s failed: %s", url, response.Body.String())
			}
		}
		t.Fatalf("%s did not reach %s", url, state)
	}
	waitFor(path, "audit", "ready")

	response, payload = do(t, h, http.MethodPost, path+"/scan", `{"engine":"sast"}`)
	if response.Code != http.StatusAccepted {
		t.Fatalf("start local scan: got %d %s", response.Code, response.Body.String())
	}
	waitFor(path+"/jobs/"+payload["jobId"].(string), "job", "done")
	response, _ = do(t, h, http.MethodGet, path+"/findings", "")
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"cwe":"CWE-95"`) {
		t.Fatalf("expected built-in static finding: %s", response.Body.String())
	}
	response, payload = do(t, h, http.MethodPost, path+"/advisories", "")
	if response.Code != http.StatusOK || payload["mode"] != "offline" || !strings.Contains(response.Body.String(), "CVE-2026-10101") {
		t.Fatalf("expected local snapshot advisory: %s", response.Body.String())
	}
	response, payload = do(t, h, http.MethodGet, path+"/index/status", "")
	if response.Code != http.StatusOK || payload["ready"] != true || payload["keywordOnly"] != true {
		t.Fatalf("expected a keyword index: %s", response.Body.String())
	}
	response, _ = do(t, h, http.MethodGet, path+"/export?format=sarif", "")
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"version": "2.1.0"`) {
		t.Fatalf("expected local SARIF export: %s", response.Body.String())
	}
	if count := requests.Load(); count != 0 {
		t.Errorf("offline flow dispatched %d external requests", count)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Errorf("offline flow ran Go module graph or could not check command marker: %v", err)
	}
}
