package audit

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/tlmcguire/aisai/internal/config"
	"github.com/tlmcguire/aisai/internal/model"
	"github.com/tlmcguire/aisai/internal/registry"
)

// npmHistoryServer serves an app that depends on left-pad. left-pad has a
// release before and one after 2021-01-01, unless undated is set, in which
// case the registry gives no timestamps at all.
func npmHistoryServer(t *testing.T, undated bool) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/app":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"name":      "app",
				"dist-tags": map[string]string{"latest": "1.0.0"},
				"versions": map[string]any{
					"1.0.0": map[string]any{"version": "1.0.0", "dependencies": map[string]string{"left-pad": "^1.0.0"}},
				},
				"time": map[string]string{"1.0.0": "2020-06-01T00:00:00Z"},
			})
		case "/left-pad":
			doc := map[string]any{
				"name":      "left-pad",
				"dist-tags": map[string]string{"latest": "1.1.0"},
				"versions": map[string]any{
					"1.0.0": map[string]any{"version": "1.0.0"},
					"1.1.0": map[string]any{"version": "1.1.0"},
				},
				"time": map[string]string{"1.0.0": "2020-01-01T00:00:00Z", "1.1.0": "2021-06-01T00:00:00Z"},
			}
			if undated {
				delete(doc, "time")
			}
			_ = json.NewEncoder(w).Encode(doc)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func newNPMHistoryManager(t *testing.T, srv *httptest.Server) (*Manager, string) {
	t.Helper()
	npm := registry.NewNPM(registry.NPMOptions{BaseURL: srv.URL})
	m := NewManager(Deps{
		Config:     &config.Config{Workspace: t.TempDir()},
		Registries: registry.NewSet(npm),
	})
	id := "hist-audit"
	m.audits[id] = &Audit{
		ID:        id,
		Package:   "app",
		Version:   "1.0.0",
		source:    "npm",
		ecosystem: "npm",
		status:    model.AuditReady,
	}
	return m, id
}

// A published package resolves its dependencies at the cutoff, and the audit
// records the cutoff, the strategy and each node's reason.
func TestResolveHistoricalAttachesTreeToAudit(t *testing.T) {
	m, id := newNPMHistoryManager(t, npmHistoryServer(t, false))
	cutoff := time.Date(2021, 1, 1, 0, 0, 0, 0, time.UTC)

	tree, err := m.ResolveHistorical(context.Background(), id, cutoff)
	if err != nil {
		t.Fatalf("ResolveHistorical: %v", err)
	}
	if len(tree.Nodes) != 1 || tree.Nodes[0].Name != "left-pad" || tree.Nodes[0].Version != "1.0.0" {
		t.Fatalf("tree = %+v, want left-pad 1.0.0", tree.Nodes)
	}

	snap, err := m.Snapshot(id)
	if err != nil {
		t.Fatal(err)
	}
	if snap.HistoricalCutoff != "2021-01-01T00:00:00Z" {
		t.Errorf("cutoff = %q", snap.HistoricalCutoff)
	}
	if snap.HistoricalStrategy != registry.StrategyNPM {
		t.Errorf("strategy = %q", snap.HistoricalStrategy)
	}
	if len(snap.HistoricalNodes) != 1 || snap.HistoricalNodes[0].Reason == "" || snap.HistoricalNodes[0].Parent != "app@1.0.0" {
		t.Errorf("nodes = %+v", snap.HistoricalNodes)
	}
	if snap.HistoricalNote != "" {
		t.Errorf("note = %q, want empty for a historical tree", snap.HistoricalNote)
	}
}

// A registry that dates nothing falls back: the audit says "current, not
// historical", and an earlier historical tree is cleared rather than mixed in.
func TestResolveHistoricalFallsBackWhenUndated(t *testing.T) {
	m, id := newNPMHistoryManager(t, npmHistoryServer(t, false))
	if _, err := m.ResolveHistorical(context.Background(), id, time.Date(2021, 1, 1, 0, 0, 0, 0, time.UTC)); err != nil {
		t.Fatal(err)
	}

	// The audit remembers dated releases it has already seen, so an undated
	// reread would reuse them. Forget them to test a registry that never dated
	// anything.
	audit, _ := m.audit(id)
	audit.historicalEvidence.mu.Lock()
	audit.historicalEvidence.releases = nil
	audit.historicalEvidence.requirements = nil
	audit.historicalEvidence.releaseCount, audit.historicalEvidence.requirementWeight = 0, 0
	audit.historicalEvidence.mu.Unlock()

	// The same audit, now against a registry without timestamps.
	m.deps.Registries = registry.NewSet(registry.NewNPM(registry.NPMOptions{BaseURL: npmHistoryServer(t, true).URL}))
	_, err := m.ResolveHistorical(context.Background(), id, time.Date(2021, 1, 1, 0, 0, 0, 0, time.UTC))
	if !errors.Is(err, registry.ErrNoTimestamps) {
		t.Fatalf("err = %v, want ErrNoTimestamps", err)
	}

	snap, _ := m.Snapshot(id)
	if len(snap.HistoricalNodes) != 0 || snap.HistoricalCutoff != "" {
		t.Errorf("earlier historical tree kept after fallback: %+v cutoff=%q", snap.HistoricalNodes, snap.HistoricalCutoff)
	}
	if snap.HistoricalNote == "" || snap.HistoricalNote[:len("current, not historical")] != "current, not historical" {
		t.Errorf("note = %q, want the current-not-historical note", snap.HistoricalNote)
	}
}

// A local folder has no release history, so it is refused.
func TestResolveHistoricalRefusesLocalAudit(t *testing.T) {
	m, id := newNPMHistoryManager(t, npmHistoryServer(t, false))
	m.audits[id].source = sourceLocal
	_, err := m.ResolveHistorical(context.Background(), id, time.Now())
	if !errors.Is(err, ErrHistoricalUnavailable) {
		t.Fatalf("err = %v, want ErrHistoricalUnavailable", err)
	}
}

// The graph follows the historical tree: the dependency is the version that
// was current at the cutoff, marked historical, and an edge links it to the
// audited package. Clearing the historical tree restores the current graph.
func TestHistoricalResolutionRebuildsGraph(t *testing.T) {
	m, id := newNPMHistoryManager(t, npmHistoryServer(t, false))
	a := m.audits[id]
	current := model.Package{PURL: model.PackageURLFor("npm", "app", "1.0.0"), Name: "app", Version: "1.0.0", Ecosystem: "npm", Direct: true, Resolution: "lockfile"}
	dep := model.Package{PURL: model.PackageURLFor("npm", "left-pad", "1.1.0"), Name: "left-pad", Version: "1.1.0", Ecosystem: "npm", Resolution: "registry"}
	a.packages = []model.Package{current, dep}
	a.edges = []model.GraphEdge{{Source: current.PURL, Target: dep.PURL, Kind: "registry"}}

	if _, err := m.ResolveHistorical(context.Background(), id, time.Date(2021, 1, 1, 0, 0, 0, 0, time.UTC)); err != nil {
		t.Fatal(err)
	}
	g, err := m.Graph(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	var lp *model.GraphNode
	for i := range g.Nodes {
		if g.Nodes[i].Name == "left-pad" {
			lp = &g.Nodes[i]
		}
	}
	if lp == nil || lp.Version != "1.0.0" || lp.Resolution != "historical" {
		t.Fatalf("left-pad node = %+v, want historical 1.0.0", lp)
	}
	if len(g.Edges) != 1 || g.Edges[0].Source != current.PURL || g.Edges[0].Target != model.PackageURLFor("npm", "left-pad", "1.0.0") {
		t.Errorf("edges = %+v, want app -> left-pad@1.0.0", g.Edges)
	}

	if err := m.ClearHistorical(id); err != nil {
		t.Fatal(err)
	}
	g, _ = m.Graph(context.Background(), id)
	if len(g.Nodes) != 2 || g.Nodes[1].Version != "1.1.0" || g.Nodes[1].Resolution != "registry" {
		t.Errorf("after clear nodes = %+v, want the current tree", g.Nodes)
	}
}
