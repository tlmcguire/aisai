package audit

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/tlmcguire/aisai/internal/config"
	"github.com/tlmcguire/aisai/internal/model"
	"github.com/tlmcguire/aisai/internal/registry"
)

type pythonHistoryFixture struct {
	registry.Registry
	fail error
}

func (*pythonHistoryFixture) ID() string { return registry.PyPI }
func (*pythonHistoryFixture) Timeline(context.Context, string) ([]registry.Release, error) {
	return []registry.Release{
		{Version: "7.1.2", Published: time.Date(2020, 5, 1, 0, 0, 0, 0, time.UTC)},
		{Version: "8.0.0", Published: time.Date(2021, 6, 1, 0, 0, 0, 0, time.UTC)},
	}, nil
}
func (h *pythonHistoryFixture) Requirements(_ context.Context, name, _ string) ([]registry.Req, []string, error) {
	if h.fail != nil {
		return nil, nil, h.fail
	}
	if name == "flask" {
		return []registry.Req{{Name: "click", Spec: ">=7.1.2"}}, nil, nil
	}
	return nil, nil, nil
}

func TestHistoricalFlaskCutoffAndOfflineFallback(t *testing.T) {
	ctx := context.Background()
	history := &pythonHistoryFixture{}
	m := NewManager(Deps{Config: &config.Config{Workspace: t.TempDir()}, Registries: registry.NewSet(history)})
	id := "history-fallback"
	root := model.Package{PURL: "pkg:pypi/flask@2.0.0", Name: "flask", Version: "2.0.0", Ecosystem: registry.PyPI, Direct: true}
	current := model.Package{PURL: "pkg:pypi/click@8.0.0", Name: "click", Version: "8.0.0", Ecosystem: registry.PyPI}
	m.audits[id] = &Audit{ID: id, Package: root.Name, Version: root.Version, ecosystem: registry.PyPI, source: sourcePyPI,
		packages: []model.Package{root, current}, edges: []model.GraphEdge{{Source: root.PURL, Target: current.PURL}}}
	cutoff := time.Date(2021, 5, 11, 0, 0, 0, 0, time.UTC)
	if _, err := m.ResolveHistorical(ctx, id, cutoff); err != nil {
		t.Fatal(err)
	}
	assertGraph := func(version, resolution string) {
		t.Helper()
		graph, err := m.Graph(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		if len(graph.Nodes) != 2 || len(graph.Edges) != 1 {
			t.Fatalf("unexpected graph %+v", graph)
		}
		for _, n := range graph.Nodes {
			if n.Resolution != resolution || (n.Name == "click" && n.Version != version) {
				t.Fatalf("unexpected node %+v", n)
			}
		}
	}
	assertGraph("7.1.2", "historical")
	history.fail = errors.New("registry unavailable")
	if _, err := m.ResolveHistorical(ctx, id, cutoff); !errors.Is(err, history.fail) {
		t.Fatalf("got %v", err)
	}
	assertGraph("8.0.0", "current")
	snapshot, err := m.Snapshot(id)
	if err != nil || snapshot.HistoricalCutoff != "" || !strings.HasPrefix(snapshot.HistoricalNote, "current, not historical:") {
		t.Fatalf("fallback = %+v, %v", snapshot, err)
	}
}

type delistingHistoryFixture struct {
	registry.Registry
	removed bool
}

func (*delistingHistoryFixture) ID() string { return registry.PyPI }

func (f *delistingHistoryFixture) Timeline(_ context.Context, name string) ([]registry.Release, error) {
	if f.removed && name == "delisted" {
		return nil, registry.ErrNotFound
	}
	return []registry.Release{{Version: "1.0", Published: time.Date(2020, 5, 1, 0, 0, 0, 0, time.UTC)}}, nil
}

func (f *delistingHistoryFixture) Requirements(_ context.Context, name, _ string) ([]registry.Req, []string, error) {
	switch name {
	case "root":
		return []registry.Req{{Name: "delisted", Spec: ">=1"}}, nil, nil
	case "delisted":
		if f.removed {
			return nil, nil, registry.ErrNotFound
		}
		return []registry.Req{{Name: "transitive", Spec: ">=1"}}, nil, nil
	default:
		return nil, nil, nil
	}
}

func TestHistoricalKeepsDatedDeletedReleaseAndItsObservedRequirements(t *testing.T) {
	ctx := context.Background()
	history := &delistingHistoryFixture{}
	m := NewManager(Deps{Config: &config.Config{Workspace: t.TempDir()}, Registries: registry.NewSet(history)})
	const id = "history-evidence"
	root := model.Package{PURL: "pkg:pypi/root@1.0", Name: "root", Version: "1.0", Ecosystem: registry.PyPI, Direct: true}
	m.audits[id] = &Audit{ID: id, Package: root.Name, Version: root.Version, ecosystem: registry.PyPI, source: sourcePyPI, packages: []model.Package{root}}
	cutoff := time.Date(2021, 1, 1, 0, 0, 0, 0, time.UTC)
	if _, err := m.ResolveHistorical(ctx, id, cutoff); err != nil {
		t.Fatal(err)
	}
	if err := m.ClearHistorical(id); err != nil {
		t.Fatal(err)
	}

	history.removed = true
	tree, err := m.ResolveHistorical(ctx, id, cutoff.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if len(tree.Nodes) != 2 || tree.Nodes[0].Name != "delisted" || !tree.Nodes[0].Removed ||
		tree.Nodes[1].Parent != "delisted@1.0" ||
		!strings.Contains(strings.Join(tree.Notes, "\n"), "requirements recorded before the registry stopped serving this release") {
		t.Fatalf("unexpected historical tree after deletion: %+v", tree)
	}
}
