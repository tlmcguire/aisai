package deps

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/tlmcguire/aisai/internal/model"
)

func TestEnrichProjectUsesScopedVersionAndAttestedSource(t *testing.T) {
	r := NewResolver(Options{Transport: cacheTransport(func(req *http.Request) (*http.Response, error) {
		var body string
		switch req.URL.EscapedPath() {
		case "/v3/systems/NPM/packages/@scope%2Flib/versions/1.2.3":
			body = `{"licenses":["MIT"],"relatedProjects":[
				{"projectKey":{"id":"github.com/guessed/lib"},"relationType":"SOURCE_REPO","relationProvenance":"UNVERIFIED_METADATA"},
				{"projectKey":{"id":"github.com/project/lib"},"relationType":"SOURCE_REPO","relationProvenance":"SLSA_ATTESTATION"}]}`
		case "/v3/projects/github.com%2Fproject%2Flib":
			body = `{"license":"Apache-2.0","description":"Library","homepage":"https://example.org/",
				"scorecard":{"date":"2026-11-24T00:00:00Z","overallScore":0}}`
		default:
			t.Fatalf("unexpected lookup %s", req.URL)
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}, nil
	})})
	pkg := r.EnrichProject(context.Background(), model.Package{Name: "@scope/lib", Version: "1.2.3", Ecosystem: "npm"})
	if pkg.License != "MIT" || pkg.Summary != "Library" || pkg.Homepage != "https://example.org/" ||
		pkg.Scorecard == nil || pkg.Scorecard.Date != "2026-11-24T00:00:00Z" || pkg.Scorecard.OverallScore != 0 {
		t.Fatalf("metadata = %+v, scorecard = %+v", pkg, pkg.Scorecard)
	}
}

func TestEnrichProjectSkipsAmbiguousSources(t *testing.T) {
	calls := 0
	r := NewResolver(Options{Transport: cacheTransport(func(req *http.Request) (*http.Response, error) {
		calls++
		body := `{"licenses":["MIT"],"relatedProjects":[
			{"projectKey":{"id":"github.com/first/lib"},"relationType":"SOURCE_REPO"},
			{"projectKey":{"id":"github.com/second/lib"},"relationType":"SOURCE_REPO"}]}`
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}, nil
	})})
	pkg := r.EnrichProject(context.Background(), model.Package{Name: "lib", Version: "1.2.3", Ecosystem: "pypi"})
	if calls != 1 || pkg.License != "MIT" || pkg.Scorecard != nil {
		t.Fatalf("after %d calls metadata = %+v", calls, pkg)
	}
}
