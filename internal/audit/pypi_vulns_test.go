package audit

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/tlmcguire/aisai/internal/advisory"
	"github.com/tlmcguire/aisai/internal/config"
	"github.com/tlmcguire/aisai/internal/model"
	"github.com/tlmcguire/aisai/internal/pypi"
)

// A PyPI release's own vulnerability record and OSV's record for the same CVE
// are shown once, with both sources listed (W15 acceptance).
func TestPyPIAndOSVRecordsMergeByAlias(t *testing.T) {
	osv := osvServer(t, map[string][]map[string]any{
		"flask": {{
			"id":      "GHSA-xxxx-yyyy-zzzz",
			"summary": "Flask session cookie disclosure",
			"aliases": []string{"CVE-2023-30861"},
		}},
	})
	pypiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/pypi/flask/2.0.0/json" {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"info": map[string]any{"name": "flask", "version": "2.0.0"},
			"vulnerabilities": []map[string]any{{
				"id":       "PYSEC-2023-62",
				"aliases":  []string{"CVE-2023-30861"},
				"summary":  "session cookie disclosure",
				"link":     "https://osv.dev/vulnerability/PYSEC-2023-62",
				"fixed_in": []string{"2.2.5"},
			}},
		})
	}))
	t.Cleanup(pypiSrv.Close)

	adv := advisory.New(advisory.Options{BaseURL: osv.URL})
	m := NewManager(Deps{
		Config:   &config.Config{Workspace: t.TempDir()},
		Advisory: adv,
		PyPI:     pypi.NewClient(pypi.ClientOptions{BaseURL: pypiSrv.URL}),
	})
	pkg := model.Package{PURL: "pkg:pypi/flask@2.0.0", Name: "flask", Version: "2.0.0", Ecosystem: "PyPI", Direct: true}
	m.audits["a"] = &Audit{ID: "a", Package: "flask", Version: "2.0.0", status: model.AuditReady, packages: []model.Package{pkg}}

	list, err := m.FetchAdvisories(context.Background(), "a", false)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 {
		t.Fatalf("got %d advisories, want the CVE once: %+v", len(list), list)
	}
	got := list[0]
	if len(got.Sources) != 2 {
		t.Errorf("sources = %v, want osv and pypi", got.Sources)
	}
	if len(got.FixedIn) != 1 || got.FixedIn[0] != "2.2.5" {
		t.Errorf("fixedIn = %v, want 2.2.5 from the PyPI record", got.FixedIn)
	}
}
