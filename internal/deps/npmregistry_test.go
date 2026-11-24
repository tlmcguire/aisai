package deps

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/tlmcguire/aisai/internal/model"
	"github.com/tlmcguire/aisai/internal/registry"
)

// TestNPMRegistryFallback verifies the npm registry fallback path.
func TestNPMRegistryFallback(t *testing.T) {
	// Mock deps.dev returning 404.
	depsSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	}))
	defer depsSrv.Close()

	// Mock npm registry.
	npmSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/left-pad":
			_, _ = w.Write([]byte(`{
  "dist-tags": {"latest": "1.3.0"},
  "versions": {
    "1.0.0": {"name": "left-pad", "version": "1.0.0", "dependencies": {}},
    "1.2.0": {"name": "left-pad", "version": "1.2.0", "dependencies": {"is-odd": "^1.0.0"}},
    "1.3.0": {"name": "left-pad", "version": "1.3.0", "dependencies": {"is-odd": "^1.0.0"}, "optionalDependencies": {"debug": "~2.6.0"}}
  }
}`))
		case "/is-odd":
			_, _ = w.Write([]byte(`{
  "dist-tags": {"latest": "1.0.1"},
  "versions": {
    "1.0.0": {"name": "is-odd", "version": "1.0.0", "dependencies": {}},
    "1.0.1": {"name": "is-odd", "version": "1.0.1", "dependencies": {}}
  }
}`))
		case "/debug":
			_, _ = w.Write([]byte(`{
  "dist-tags": {"latest": "2.6.9"},
  "versions": {
    "2.6.0": {"name": "debug", "version": "2.6.0", "dependencies": {}},
    "2.6.9": {"name": "debug", "version": "2.6.9", "dependencies": {}}
  }
}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer npmSrv.Close()

	r := NewResolver(Options{
		BaseURL:     depsSrv.URL,
		NPMRegistry: npmSrv.URL,
		Timeout:     5000000000, // 5s
		UserAgent:   "aisai-test/1.0",
	})

	res, err := r.ResolveFor(context.Background(), registry.NPM, "left-pad", "1.3.0")
	if err != nil {
		t.Fatalf("ResolveFor: %v", err)
	}
	if res.Source != SourceNPMRegistry {
		t.Fatalf("source = %q, want %q", res.Source, SourceNPMRegistry)
	}

	// Verify the root package.
	root := findPackage(res.Packages, "left-pad", "1.3.0")
	if root == nil {
		t.Fatalf("the root package is missing: %+v", res.Packages)
	}
	if !root.Direct {
		t.Fatalf("the root package is not marked as a direct dependency")
	}

	// Verify transitive dependencies.
	for _, dep := range []struct{ name, version string }{
		{"is-odd", "1.0.1"},
		{"debug", "2.6.9"},
	} {
		pkg := findPackage(res.Packages, dep.name, dep.version)
		if pkg == nil {
			t.Fatalf("dependency %s@%s is missing: %+v", dep.name, dep.version, res.Packages)
		}
	}

	// Verify edges have the correct Kind and From.
	for _, e := range res.Edges {
		if e.Kind != "registry" {
			t.Fatalf("edge Kind = %q, want registry: %+v", e.Kind, e)
		}
		if e.From != "registry.npmjs.org" {
			t.Fatalf("edge From = %q, want registry.npmjs.org: %+v", e.From, e)
		}
	}

	// Verify specific edges exist.
	if !hasEdge(res.Edges, model.PURL(model.PackageURLFor(registry.NPM, "left-pad", "1.3.0")),
		model.PURL(model.PackageURLFor(registry.NPM, "is-odd", "1.0.1"))) {
		t.Fatalf("the left-pad -> is-odd edge is missing: %+v", res.Edges)
	}
	if !hasEdge(res.Edges, model.PURL(model.PackageURLFor(registry.NPM, "left-pad", "1.3.0")),
		model.PURL(model.PackageURLFor(registry.NPM, "debug", "2.6.9"))) {
		t.Fatalf("the left-pad -> debug edge is missing: %+v", res.Edges)
	}
}
