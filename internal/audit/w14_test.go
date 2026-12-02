package audit

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tlmcguire/aisai/internal/config"
	"github.com/tlmcguire/aisai/internal/deps"
	"github.com/tlmcguire/aisai/internal/model"
	"github.com/tlmcguire/aisai/internal/registry"
)

// fakeRegistry is a registry that answers lookups with fixed data.
type fakeRegistry struct {
	id       string
	versions map[string][]string // name -> versions
}

func (r *fakeRegistry) ID() string    { return r.id }
func (r *fakeRegistry) Label() string { return r.id }
func (r *fakeRegistry) Lookup(ctx context.Context, name string) (*registry.Info, error) {
	vs, ok := r.versions[name]
	if !ok {
		return nil, nil
	}
	latest := vs[0]
	for _, v := range vs {
		if strings.Compare(v, latest) > 0 {
			latest = v
		}
	}
	return &registry.Info{Name: name, Latest: latest, Versions: vs}, nil
}
func (r *fakeRegistry) Download(ctx context.Context, name, version, destDir string) (string, string, error) {
	return "", version, nil
}

func TestGoModGraphWithoutGo(t *testing.T) {
	// Force the without-go path by clearing PATH.
	oldPath := os.Getenv("PATH")
	t.Setenv("PATH", "/nonexistent")
	defer os.Setenv("PATH", oldPath)

	root := model.Package{PURL: "pkg:generic/myapp", Name: "myapp", Ecosystem: "local", Direct: true}
	locked := []lockPkg{
		{Ecosystem: registry.Go, Name: "github.com/a/b", Version: "v1.2.3", Source: "registry", Direct: true},
		{Ecosystem: registry.Go, Name: "golang.org/x/text", Version: "v0.3.0", Source: "registry"},
		{Ecosystem: registry.Go, Name: "github.com/c/d", Version: "v0.1.0", Source: "registry", Direct: true},
	}

	pkgs, edges := goModGraph(root, locked)

	// All packages should have Resolution "lockfile".
	for _, p := range pkgs[1:] {
		if p.Resolution != "lockfile" {
			t.Errorf("%s: Resolution = %q, want lockfile", p.Name, p.Resolution)
		}
	}

	// Direct deps: root→dep edges Kind="manifest" From="go.mod".
	// Indirect deps: root→dep edges Kind="inferred" From="go.mod".
	wantDirect := map[string]bool{
		"github.com/a/b": true,
		"github.com/c/d": true,
	}
	wantInferred := map[string]bool{
		"golang.org/x/text": true,
	}

	for _, e := range edges {
		if e.Source != root.PURL {
			continue
		}
		// Find the target package name.
		for _, p := range pkgs[1:] {
			if p.PURL == e.Target {
				if wantDirect[p.Name] {
					if e.Kind != "manifest" || e.From != "go.mod" {
						t.Errorf("%s: Kind=%q From=%q, want manifest/go.mod", p.Name, e.Kind, e.From)
					}
				} else if wantInferred[p.Name] {
					if e.Kind != "inferred" || e.From != "go.mod" {
						t.Errorf("%s: Kind=%q From=%q, want inferred/go.mod", p.Name, e.Kind, e.From)
					}
				}
			}
		}
	}
}

func TestGoModGraphWithGo(t *testing.T) {
	// Build a go.mod fixture.
	dir := t.TempDir()
	gomod := `module example.com/myapp

go 1.22

require (
	github.com/a/b v1.2.3
	golang.org/x/text v0.3.0 // indirect
)
`
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte(gomod), 0o644); err != nil {
		t.Fatal(err)
	}

	root := model.Package{PURL: "pkg:generic/myapp", Name: "myapp", Ecosystem: "local", Direct: true}
	locked := []lockPkg{
		{Ecosystem: registry.Go, Name: "github.com/a/b", Version: "v1.2.3", Source: "registry", Direct: true},
		{Ecosystem: registry.Go, Name: "golang.org/x/text", Version: "v0.3.0", Source: "registry"},
	}

	_, edges := goModGraph(root, locked)

	// Simulate what goModTree would produce: the real tree edges.
	// go mod graph output for this fixture: the project requires a/b and
	// text directly (the project's go.mod lists both), and a/b also requires
	// text. The text module sits below both the project and a/b.
	fakeGoModOutput := `example.com/myapp github.com/a/b@v1.2.3
example.com/myapp golang.org/x/text@v0.3.0
github.com/a/b@v1.2.3 golang.org/x/text@v0.3.0
`
	realEdges := parseGoModGraph(fakeGoModOutput, "example.com/myapp", root.PURL)

	// Replace synthesized root edges with the real tree edges.
	finalEdges := replaceSynthesizedRootEdges(edges, realEdges)

	a := model.PackageURLFor(registry.Go, "github.com/a/b", "v1.2.3")
	text := model.PackageURLFor(registry.Go, "golang.org/x/text", "v0.3.0")
	rootToA := false
	aToText := false
	for _, e := range finalEdges {
		if e.Source == root.PURL && e.Target == a {
			rootToA = true
			if e.Kind != "manifest" || e.From != "go.mod" {
				t.Errorf("root→a: Kind=%q From=%q, want manifest/go.mod", e.Kind, e.From)
			}
		}
		if e.Source == a && e.Target == text {
			aToText = true
			if e.Kind != "manifest" || e.From != "go.mod" {
				t.Errorf("a→text: Kind=%q From=%q, want manifest/go.mod", e.Kind, e.From)
			}
		}
	}
	if !rootToA {
		t.Error("missing root→github.com/a/b edge")
	}
	if !aToText {
		t.Error("missing github.com/a/b→golang.org/x/text edge")
	}
}

func TestPipfileEnrichment(t *testing.T) {
	// Set up a fake deps.dev server.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// The endpoint is /v3/systems/PYPI/packages/{name}/versions/{version}:dependencies
		w.Header().Set("Content-Type", "application/json")
		// Return dependencies for requests and for flask.
		if strings.Contains(r.URL.Path, "requests") {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"nodes": []map[string]any{
					{
						"versionKey": map[string]any{"name": "requests"},
						"nodes": []map[string]any{
							{"versionKey": map[string]any{"name": "urllib3"}},
							{"versionKey": map[string]any{"name": "charset-normalizer"}},
						},
					},
				},
			})
		} else if strings.Contains(r.URL.Path, "flask") {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"nodes": []map[string]any{
					{
						"versionKey": map[string]any{"name": "flask"},
						"nodes": []map[string]any{
							{"versionKey": map[string]any{"name": "jinja2"}},
							{"versionKey": map[string]any{"name": "werkzeug"}},
						},
					},
				},
			})
		} else {
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)

	resolver := deps.NewResolver(deps.Options{BaseURL: srv.URL})

	m := NewManager(Deps{
		Config:   &config.Config{Workspace: t.TempDir()},
		Resolver: resolver,
	})

	pkgs := []model.Package{
		{PURL: "pkg:generic/app", Name: "app", Ecosystem: "local", Direct: true},
		{PURL: model.PackageURLFor("pypi", "requests", "2.31.0"), Name: "requests", Version: "2.31.0", Ecosystem: "pypi", Direct: true},
		{PURL: model.PackageURLFor("pypi", "flask", "3.0.0"), Name: "flask", Version: "3.0.0", Ecosystem: "pypi", Direct: true},
		{PURL: model.PackageURLFor("pypi", "urllib3", "2.0.0"), Name: "urllib3", Version: "2.0.0", Ecosystem: "pypi"},
		{PURL: model.PackageURLFor("pypi", "jinja2", "3.1.0"), Name: "jinja2", Version: "3.1.0", Ecosystem: "pypi"},
		{PURL: model.PackageURLFor("pypi", "werkzeug", "3.0.1"), Name: "werkzeug", Version: "3.0.1", Ecosystem: "pypi"},
	}

	edges := m.enrichPipfileEdges(context.Background(), pkgs)

	// Expect edges:
	//   requests→urllib3 (Kind=registry, From=deps.dev)
	//   flask→jinja2 (Kind=registry, From=deps.dev)
	//   flask→werkzeug (Kind=registry, From=deps.dev)
	//   requests→charset-normalizer: NOT in locked set, so no edge.

	found := map[string]bool{}
	for _, e := range edges {
		key := string(e.Source) + "→" + string(e.Target)
		found[key] = true
		if e.Kind != "registry" || e.From != "deps.dev" {
			t.Errorf("edge %s: Kind=%q From=%q, want registry/deps.dev", key, e.Kind, e.From)
		}
	}

	req := model.PackageURLFor("pypi", "requests", "2.31.0")
	urllib3 := model.PackageURLFor("pypi", "urllib3", "2.0.0")
	flask := model.PackageURLFor("pypi", "flask", "3.0.0")
	jinja2 := model.PackageURLFor("pypi", "jinja2", "3.1.0")
	werkzeug := model.PackageURLFor("pypi", "werkzeug", "3.0.1")

	if !found[string(req)+"→"+string(urllib3)] {
		t.Error("missing requests→urllib3 edge")
	}
	if !found[string(flask)+"→"+string(jinja2)] {
		t.Error("missing flask→jinja2 edge")
	}
	if !found[string(flask)+"→"+string(werkzeug)] {
		t.Error("missing flask→werkzeug edge")
	}
}

func TestRangeResolution(t *testing.T) {
	// Set up a fake registry.
	fake := &fakeRegistry{
		id: "pypi",
		versions: map[string][]string{
			"requests": {"2.0.0", "2.31.0", "2.32.0", "2.31.5"},
		},
	}
	set := registry.NewSet(fake)

	m := NewManager(Deps{
		Config:     &config.Config{Workspace: t.TempDir()},
		Registries: set,
	})

	pkgs := []model.Package{
		{PURL: "pkg:generic/app", Name: "app", Ecosystem: "local", Direct: true},
		{PURL: model.PackageURLFor("pypi", "requests", ">=2"), Name: "requests", Version: ">=2", Ecosystem: "pypi", Direct: true, Resolution: "manifest"},
	}

	skipped := []model.SkippedNode{
		{
			Ecosystem: "pypi",
			Name:      "requests",
			Version:   ">=2",
			Reason:    "unresolved-range",
		},
	}

	resultSkipped := m.resolveRanges(context.Background(), skipped, pkgs)

	// The range should be resolved: the version should now be an exact version.
	if len(resultSkipped) != 0 {
		t.Errorf("expected no skipped nodes after resolution, got %v", resultSkipped)
	}
	// The package should have Resolution "range" and an exact version.
	if pkgs[1].Resolution != "range" {
		t.Errorf("Resolution = %q, want range", pkgs[1].Resolution)
	}
	if pkgs[1].Version == ">=2" {
		t.Error("version should have been resolved from a range")
	}
}

func TestLocalAuditRegistryResolutionRequiresConsent(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "app.py", "import requests\n")
	writeFile(t, dir, "requirements.txt", "requests>=2\n")
	m := NewManager(Deps{
		Config: &config.Config{Workspace: t.TempDir()},
		Registries: registry.NewSet(&fakeRegistry{
			id: registry.PyPI, versions: map[string][]string{"requests": {"2.32.0"}},
		}),
	})
	ctx := context.Background()
	for _, tc := range []struct {
		create         func(context.Context, string) (*model.Audit, error)
		wantVersion    string
		wantResolution string
	}{
		{m.CreateLocal, ">=2", "manifest"},
		{m.CreateLocalWithRegistryResolution, "2.32.0", "range"},
	} {
		a, err := tc.create(ctx, dir)
		if err != nil {
			t.Fatal(err)
		}
		if err := m.Run(ctx, a.ID); err != nil {
			t.Fatal(err)
		}
		graph, err := m.Graph(ctx, a.ID)
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, pkg := range graph.Nodes {
			if pkg.Name != "requests" {
				continue
			}
			found = pkg.Version == tc.wantVersion && pkg.Resolution == tc.wantResolution
		}
		if !found {
			t.Fatalf("want requests at %s (%s), got %+v", tc.wantVersion, tc.wantResolution, graph.Nodes)
		}
	}
}

func TestSkippedNodesFromLocalGraph(t *testing.T) {
	root := model.Package{PURL: "pkg:generic/app", Name: "app", Ecosystem: "local", Direct: true}
	declared := []localDep{
		{Ecosystem: "pypi", Name: "requests", Version: "2.31.0"},
		{Ecosystem: "pypi", Name: "flask", Version: ">=3.0"},
		{Ecosystem: "pypi", Name: "numpy", Version: ""},
	}

	_, _, skipped := localGraph(root, declared, "requirements.txt")

	// Only flask (>=3.0) and numpy (empty = *) are ranges.
	if len(skipped) != 2 {
		t.Fatalf("expected 2 skipped nodes, got %d: %v", len(skipped), skipped)
	}
	for _, s := range skipped {
		if s.Reason != "unresolved-range" {
			t.Errorf("Reason = %q, want unresolved-range", s.Reason)
		}
	}
}

func TestLocalGraphProvenance(t *testing.T) {
	root := model.Package{PURL: "pkg:generic/app", Name: "app", Ecosystem: "local", Direct: true}
	declared := []localDep{
		{Ecosystem: "pypi", Name: "requests", Version: "2.31.0"},
	}

	pkgs, edges, _ := localGraph(root, declared, "requirements.txt")

	// Nodes should have Resolution "manifest".
	for _, p := range pkgs[1:] {
		if p.Resolution != "manifest" {
			t.Errorf("%s: Resolution = %q, want manifest", p.Name, p.Resolution)
		}
	}

	// Edges should have Kind "manifest" From "requirements.txt".
	for _, e := range edges {
		if e.Kind != "manifest" || e.From != "requirements.txt" {
			t.Errorf("edge: Kind=%q From=%q, want manifest/requirements.txt", e.Kind, e.From)
		}
	}
}
