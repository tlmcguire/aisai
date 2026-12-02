package audit

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tlmcguire/aisai/internal/advisory"
	"github.com/tlmcguire/aisai/internal/config"
	"github.com/tlmcguire/aisai/internal/deps"
	"github.com/tlmcguire/aisai/internal/findings"
	"github.com/tlmcguire/aisai/internal/model"
	"github.com/tlmcguire/aisai/internal/registry"
	"github.com/tlmcguire/aisai/internal/sast"
)

func TestRubyGemsAuditWithPublishedReleaseFixture(t *testing.T) {
	const name, version = "power_assert", "1.1.3"
	const digest = "7053071589d942d18eaad8ef6990348ef86421543820df94b2eaa889aa63b8f4"
	const advisoryID = "AISAI-TEST-GEM-FIXTURE"
	archive, err := os.ReadFile("testdata/gem/power_assert-1.1.3.gem")
	if err != nil {
		t.Fatal(err)
	}
	transport := registryFixtureTransport(func(req *http.Request) (*http.Response, error) {
		var body io.Reader
		switch req.URL.Host + req.URL.Path {
		case "rubygems.org/api/v2/rubygems/" + name + "/versions/" + version + ".json":
			body = strings.NewReader(fmt.Sprintf(`{"name":%q,"version":%q,"platform":"ruby","sha":%q,"licenses":["BSD-2-Clause","Ruby"],"dependencies":{"runtime":[]}}`, name, version, digest))
		case "rubygems.org/gems/" + name + "-" + version + ".gem":
			body = bytes.NewReader(archive)
		default:
			t.Errorf("unexpected request: %s", req.URL)
			return nil, fmt.Errorf("unexpected fixture request: %s", req.URL)
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(body)}, nil
	})
	reg, err := registry.NewGem(registry.GemOptions{Transport: transport})
	if err != nil {
		t.Fatal(err)
	}
	workspace := t.TempDir()
	store, err := findings.Open(filepath.Join(workspace, "findings.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	snapshot := filepath.Join(workspace, "osv")
	writeFile(t, snapshot, "RubyGems/power_assert.json", fmt.Sprintf(`{"vulns":[{"id":%q,"affected":[{"package":{"ecosystem":"RubyGems","name":%q},"versions":[%q]}]}]}`, advisoryID, name, version))
	checked := make(chan model.Event, 1)
	manager := NewManager(Deps{
		Config:     &config.Config{Workspace: workspace},
		Registries: registry.NewSet(reg),
		Resolver:   deps.NewResolver(deps.Options{Transport: transport}),
		Store:      store,
		SAST:       sast.NewEngine(),
		Advisory:   advisory.New(advisory.Options{OfflineDBPath: snapshot}),
		Emit: func(event model.Event) {
			if event.Type == model.EventAdvisories || event.Phase == "advisories" && event.Error != "" {
				checked <- event
			}
		},
	})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	a, err := manager.CreateFor(ctx, registry.Gem, name, version)
	if err != nil {
		t.Fatal(err)
	}
	if err := manager.Run(ctx, a.ID); err != nil {
		t.Fatal(err)
	}
	public, err := manager.Snapshot(a.ID)
	if err != nil || public.Status != model.AuditReady || public.ResolutionSource != deps.SourceGemRegistry {
		t.Fatalf("audit = %+v, error = %v", public, err)
	}
	if _, err := os.Stat(filepath.Join(a.Root, "pkgs", safePackageDirName(name, version, registry.Gem), "lib", "power_assert.rb")); err != nil {
		t.Fatalf("release source missing: %v", err)
	}
	if _, err := manager.Scan(ctx, a.ID); err != nil {
		t.Fatal(err)
	}
	select {
	case event := <-checked:
		if event.Error != "" {
			t.Fatal(event.Error)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	identity := model.PackageURLFor(registry.Gem, name, version)
	graph, err := manager.Graph(ctx, a.ID)
	if err != nil || len(graph.Nodes) != 1 || graph.Nodes[0].ID != identity || graph.Nodes[0].VulnCount != 1 {
		t.Fatalf("graph = %+v, error = %v", graph, err)
	}
	records, err := manager.Advisories(a.ID)
	if err != nil || len(records) != 1 || records[0].ID != advisoryID || records[0].Package != identity {
		t.Fatalf("advisories = %+v, error = %v", records, err)
	}
}
