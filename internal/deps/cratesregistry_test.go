package deps

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/tlmcguire/aisai/internal/model"
	"github.com/tlmcguire/aisai/internal/registry"
)

// TestCratesRegistryFallback verifies the crates.io registry fallback path,
// including a yanked version case.
func TestCratesRegistryFallback(t *testing.T) {
	// Mock deps.dev returning 404.
	depsSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	}))
	defer depsSrv.Close()

	// Mock crates.io sparse index.
	cratesSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/se/rd/serde":
			// serde: 1.0.0 (yanked), 1.0.1 (ok), depends on serde_derive
			_, _ = w.Write([]byte(`{"name":"serde","vers":"1.0.0","yanked":true,"deps":[{"name":"serde_derive","req":"1.0.0","kind":"normal","optional":false}]}
{"name":"serde","vers":"1.0.1","yanked":false,"deps":[{"name":"serde_derive","req":"1.0.1","kind":"normal","optional":false}]}
`))
		case "/se/rd/serde_derive":
			// serde_derive: 1.0.0, 1.0.1
			_, _ = w.Write([]byte(`{"name":"serde_derive","vers":"1.0.0","yanked":false,"deps":[]}
{"name":"serde_derive","vers":"1.0.1","yanked":false,"deps":[]}
`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer cratesSrv.Close()

	r := NewResolver(Options{
		BaseURL:     depsSrv.URL,
		CratesIndex: cratesSrv.URL,
		Timeout:     5000000000, // 5s
		UserAgent:   "aisai-test/1.0",
	})

	res, err := r.ResolveFor(context.Background(), registry.Crate, "serde", "1.0.1")
	if err != nil {
		t.Fatalf("ResolveFor: %v", err)
	}
	if res.Source != SourceCratesRegistry {
		t.Fatalf("source = %q, want %q", res.Source, SourceCratesRegistry)
	}

	// Verify the root package.
	root := findPackage(res.Packages, "serde", "1.0.1")
	if root == nil {
		t.Fatalf("the root package is missing: %+v", res.Packages)
	}
	if !root.Direct {
		t.Fatalf("the root package is not marked as a direct dependency")
	}

	// Verify transitive dependency.
	dep := findPackage(res.Packages, "serde_derive", "1.0.1")
	if dep == nil {
		t.Fatalf("dependency serde_derive@1.0.1 is missing: %+v", res.Packages)
	}

	// Verify edges have the correct Kind and From.
	for _, e := range res.Edges {
		if e.Kind != "registry" {
			t.Fatalf("edge Kind = %q, want registry: %+v", e.Kind, e)
		}
		if e.From != "index.crates.io" {
			t.Fatalf("edge From = %q, want index.crates.io: %+v", e.From, e)
		}
	}

	// Verify specific edge exists.
	if !hasEdge(res.Edges, model.PURL(model.PackageURLFor(registry.Crate, "serde", "1.0.1")),
		model.PURL(model.PackageURLFor(registry.Crate, "serde_derive", "1.0.1"))) {
		t.Fatalf("the serde -> serde_derive edge is missing: %+v", res.Edges)
	}
}

// TestCratesRegistryYankedVersion verifies that a yanked version is marked.
func TestCratesRegistryYankedVersion(t *testing.T) {
	// Mock deps.dev returning 404.
	depsSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	}))
	defer depsSrv.Close()

	// Mock crates.io sparse index with a yanked version.
	cratesSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/te/st/testcrate":
			// testcrate: 1.0.0 (yanked)
			_, _ = w.Write([]byte(`{"name":"testcrate","vers":"1.0.0","yanked":true,"deps":[{"name":"dep","req":"^1.0.0","kind":"normal","optional":false}]}
`))
		case "/d/d/dep":
			// dep: 1.0.0 (yanked), 1.0.1 (ok)
			_, _ = w.Write([]byte(`{"name":"dep","vers":"1.0.0","yanked":true,"deps":[]}
{"name":"dep","vers":"1.0.1","yanked":false,"deps":[]}
`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer cratesSrv.Close()

	r := NewResolver(Options{
		BaseURL:     depsSrv.URL,
		CratesIndex: cratesSrv.URL,
		Timeout:     5000000000, // 5s
		UserAgent:   "aisai-test/1.0",
	})

	// Resolve testcrate 1.0.0 (which is yanked).
	res, err := r.ResolveFor(context.Background(), registry.Crate, "testcrate", "1.0.0")
	if err != nil {
		t.Fatalf("ResolveFor: %v", err)
	}
	if res.Source != SourceCratesRegistry {
		t.Fatalf("source = %q, want %q", res.Source, SourceCratesRegistry)
	}

	// The root package testcrate@1.0.0 should be marked as yanked.
	root := findPackage(res.Packages, "testcrate", "1.0.0")
	if root == nil {
		t.Fatalf("the root package is missing: %+v", res.Packages)
	}
	if !root.Yanked {
		t.Fatalf("the root package should be marked as yanked: %+v", root)
	}
}
