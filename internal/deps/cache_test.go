package deps

import (
	"context"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"
)

type cacheTransport func(*http.Request) (*http.Response, error)

func (f cacheTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestResolutionCacheSurvivesResolverRestartAndExpires(t *testing.T) {
	dir := t.TempDir()
	calls := 0
	newResolver := func() *Resolver {
		r := NewResolver(Options{CacheDir: dir, CacheTTL: time.Hour})
		r.http.Transport = cacheTransport(func(*http.Request) (*http.Response, error) {
			calls++
			body := `{"nodes":[{"versionKey":{"system":"PYPI","name":"flask","version":"2.0.0"}}]}`
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}, nil
		})
		return r
	}
	ctx := context.Background()
	resolve := func(r *Resolver) {
		t.Helper()
		if got, err := r.Resolve(ctx, "flask", "2.0.0"); err != nil || got.Packages[0].Version != "2.0.0" {
			t.Fatalf("resolution = %+v, error = %v", got, err)
		}
	}
	resolve(newResolver())
	r := newResolver()
	resolve(r)
	if calls != 1 {
		t.Fatalf("network calls = %d after restart, want 1", calls)
	}
	old := time.Now().Add(-2 * time.Hour)
	if err := os.Chtimes(r.cachePath(Ecosystem, "flask", "2.0.0"), old, old); err != nil {
		t.Fatal(err)
	}
	resolve(r)
	if calls != 2 {
		t.Fatalf("network calls = %d after expiration, want 2", calls)
	}
}
