package registry

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/tlmcguire/aisai/internal/pypi"
)

func date(s string) time.Time {
	t, err := time.Parse("2006-01-02", s)
	if err != nil {
		panic(err)
	}
	return t
}

type releaseTimeline struct{ releases []Release }

func (r releaseTimeline) Timeline(context.Context, string) ([]Release, error) {
	return r.releases, nil
}

func (r releaseTimeline) Requirements(_ context.Context, name, version string) ([]Req, []string, error) {
	for _, release := range r.releases {
		if release.Version == version && release.Removed {
			return nil, nil, fmt.Errorf("%s@%s: %w", name, version, ErrNotFound)
		}
	}
	return nil, nil, nil
}

func TestHistoryPrefersUnyankedCargoAndKeepsDeletedNPMPackage(t *testing.T) {
	published := date("2020-01-01")
	cutoff := date("2021-01-01")
	cargo := releaseTimeline{[]Release{
		{Version: "1.1.0", Published: published, Yanked: true},
		{Version: "1.0.0", Published: published},
		{Version: "1.2.0", Published: date("2022-01-01")},
	}}
	got, err := ResolveAt(context.Background(), cargo, Crate, []Req{{Name: "demo", Spec: "1"}}, cutoff, 0)
	if err != nil || len(got.Nodes) != 1 || got.Nodes[0].Version != "1.0.0" {
		t.Fatalf("Cargo tree = %+v, err=%v", got, err)
	}
	npm := releaseTimeline{[]Release{{Version: "1.1.0", Published: published, Removed: true}}}
	got, err = ResolveAt(context.Background(), npm, NPM, []Req{{Name: "demo", Spec: "^1"}}, cutoff, 0)
	if err != nil || len(got.Nodes) != 1 || !got.Nodes[0].Removed ||
		!strings.Contains(strings.Join(got.Notes, "\n"), "dependencies could not be recovered") {
		t.Fatalf("npm tree = %+v, err=%v", got, err)
	}
}

func TestRangeMatchingPerEcosystem(t *testing.T) {
	cases := []struct {
		name  string
		v     string
		spec  string
		eco   string
		match bool
	}{
		{"npm caret keeps major", "1.5.0", "^1.0.0", NPM, true},
		{"npm caret stops at next major", "2.0.0", "^1.0.0", NPM, false},
		{"npm caret zero minor", "0.2.9", "^0.2.3", NPM, true},
		{"npm caret zero minor stops", "0.3.0", "^0.2.3", NPM, false},
		{"npm tilde keeps minor", "1.2.9", "~1.2.3", NPM, true},
		{"npm tilde stops at next minor", "1.3.0", "~1.2.3", NPM, false},
		{"npm bare version is exact", "1.2.4", "1.2.3", NPM, false},
		{"npm partial is a prefix", "1.2.9", "1.2", NPM, true},
		{"npm hyphen range", "1.5.0", "1.0.0 - 2.0.0", NPM, true},
		{"npm alternatives", "3.1.0", "^2.0.0 || ^3.0.0", NPM, true},
		{"cargo bare version is caret", "1.9.0", "1.2.3", Crate, true},
		{"cargo bare version stops at next major", "2.0.0", "1.2.3", Crate, false},
		{"cargo partial is caret", "1.9.0", "1.2", Crate, true},
		{"cargo comma is and", "1.5.0", ">=1.2, <1.6", Crate, true},
		{"cargo comma is and, upper bound", "1.6.0", ">=1.2, <1.6", Crate, false},
		{"pep440 range", "2.5", ">=2.0,<3", PyPI, true},
		{"pep440 compatible release", "1.4.5", "~=1.4.2", PyPI, true},
		{"pep440 compatible release stops", "1.5.0", "~=1.4.2", PyPI, false},
		{"pep440 wildcard", "1.9", "==1.*", PyPI, true},
		{"pep440 not equal", "1.2", "!=1.2", PyPI, false},
	}
	for _, c := range cases {
		v, ok := parseVersion(c.v)
		if !ok {
			t.Fatalf("%s: bad version %q", c.name, c.v)
		}
		if got := matcherFor(c.eco)(c.v, c.spec); got != c.match {
			t.Errorf("%s: %s vs %q = %v, want %v (%+v)", c.name, c.v, c.spec, got, c.match, v)
		}
	}
}

// The npm fixture: a range that gained a matching version after the cutoff
// resolves to the older one at the cutoff and to the newer one later.
func TestNPMRangeAtCutoffIgnoresLaterReleases(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/left-pad":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"name":      "left-pad",
				"dist-tags": map[string]string{"latest": "1.1.0"},
				"versions": map[string]any{
					"1.0.0": map[string]any{"version": "1.0.0"},
					"1.1.0": map[string]any{"version": "1.1.0"},
				},
				"time": map[string]string{
					"created":  "2019-01-01T00:00:00Z",
					"1.0.0":    "2020-01-01T00:00:00Z",
					"1.1.0":    "2021-06-01T00:00:00Z",
					"modified": "2021-06-01T00:00:00Z",
				},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	npm := NewNPM(NPMOptions{BaseURL: srv.URL})
	h := npm.(Historian)
	roots := []Req{{Name: "left-pad", Spec: "^1.0.0"}}

	before, err := ResolveAt(context.Background(), h, NPM, roots, date("2021-01-01"), 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(before.Nodes) != 1 || before.Nodes[0].Version != "1.0.0" {
		t.Fatalf("at 2021-01-01 got %+v, want 1.0.0", before.Nodes)
	}
	if before.Strategy != StrategyNPM {
		t.Errorf("strategy = %s", before.Strategy)
	}

	after, err := ResolveAt(context.Background(), h, NPM, roots, date("2022-01-01"), 0)
	if err != nil {
		t.Fatal(err)
	}
	if after.Nodes[0].Version != "1.1.0" {
		t.Fatalf("at 2022-01-01 got %+v, want 1.1.0", after.Nodes)
	}
	if after.Nodes[0].Candidates != 2 {
		t.Errorf("candidates = %d, want 2", after.Nodes[0].Candidates)
	}
}

// The crates fixture: a version yanked since the cutoff is still resolved
// before it, and is reported as yanked.
func TestCratesYankedBeforeCutoffIsResolvedAndMarked(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/crates/serdeish/versions":
			_ = json.NewEncoder(w).Encode(map[string]any{"versions": []map[string]any{
				{"num": "1.0.0", "created_at": "2020-03-01T00:00:00Z", "yanked": true},
				{"num": "1.0.1", "created_at": "2022-03-01T00:00:00Z", "yanked": false},
			}})
		case "/api/v1/crates/itoa/versions":
			_ = json.NewEncoder(w).Encode(map[string]any{"versions": []map[string]any{
				{"num": "1.0.0", "created_at": "2019-09-01T00:00:00Z", "yanked": false},
			}})
		case "/api/v1/crates/itoa/1.0.0/dependencies":
			_, _ = w.Write([]byte(`{"dependencies":[]}`))
		case "/api/v1/crates/serdeish/1.0.0/dependencies":
			_, _ = w.Write([]byte(`{"dependencies":[{"crate_id":"itoa","req":"1","kind":"normal","optional":false},{"crate_id":"criterion","req":"0.3","kind":"dev","optional":false}]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	cr := NewCrates(CratesOptions{BaseURL: srv.URL})
	h := cr.(Historian)
	tree, err := ResolveAt(context.Background(), h, Crate, []Req{{Name: "serdeish", Spec: "1.0"}}, date("2021-01-01"), 0)
	if err != nil {
		t.Fatal(err)
	}
	var crate *HistoricalNode
	for i := range tree.Nodes {
		if tree.Nodes[i].Name == "serdeish" {
			crate = &tree.Nodes[i]
		}
	}
	if crate == nil || crate.Version != "1.0.0" || !crate.Yanked {
		t.Fatalf("nodes = %+v, want yanked serdeish 1.0.0", tree.Nodes)
	}
	if !strings.Contains(crate.Reason, "yanked") {
		t.Errorf("reason does not say yanked: %q", crate.Reason)
	}
	// The dev dependency is named, not resolved.
	if len(tree.Notes) == 0 || !strings.Contains(strings.Join(tree.Notes, "\n"), "dev dependency criterion") {
		t.Errorf("notes = %v, want the dev dependency named", tree.Notes)
	}
}

// The PyPI fixture from the W13 plan: flask 2.0.0 needs click>=7.1.2, and at
// the cutoff of its release date only click 7.x had been published. The
// release dates here are fixture values, not the real index.
func TestPyPIFlaskClickAtReleaseDate(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/pypi/click/json":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"info": map[string]any{"name": "click", "version": "8.0.0"},
				"releases": map[string]any{
					"7.1.2": []map[string]any{{"upload_time_iso_8601": "2020-05-01T00:00:00Z", "yanked": false}},
					"8.0.0": []map[string]any{{"upload_time_iso_8601": "2021-06-01T00:00:00Z", "yanked": false}},
				},
			})
		case "/pypi/flask/2.0.0/json":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"info": map[string]any{"name": "flask", "version": "2.0.0", "requires_dist": []string{
					"Werkzeug>=2.0",
					"click>=7.1.2",
					"itsdangerous>=2.0 ; python_version >= \"3.6\"",
					"pytest ; extra == 'test'",
				}},
			})
		case "/pypi/flask/json":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"info": map[string]any{"name": "flask", "version": "2.0.0"},
				"releases": map[string]any{
					"2.0.0": []map[string]any{{"upload_time_iso_8601": "2021-05-11T00:00:00Z"}},
				},
			})
		case "/pypi/Werkzeug/json":
			_ = json.NewEncoder(w).Encode(map[string]any{"info": map[string]any{}, "releases": map[string]any{
				"2.0.1": []map[string]any{{"upload_time_iso_8601": "2021-05-01T00:00:00Z"}},
			}})
		case "/pypi/itsdangerous/json":
			_ = json.NewEncoder(w).Encode(map[string]any{"info": map[string]any{}, "releases": map[string]any{
				"2.0.0": []map[string]any{{"upload_time_iso_8601": "2021-04-01T00:00:00Z"}},
			}})
		case "/pypi/click/7.1.2/json", "/pypi/Werkzeug/2.0.1/json", "/pypi/itsdangerous/2.0.0/json":
			_ = json.NewEncoder(w).Encode(map[string]any{"info": map[string]any{"requires_dist": nil}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	client := pypi.NewClient(pypi.ClientOptions{BaseURL: srv.URL})
	h := NewPyPI(client).(Historian)
	cutoff := date("2021-05-11")

	tree, err := ResolveAt(context.Background(), h, PyPI, []Req{{Name: "flask", Spec: "==2.0.0"}}, cutoff, 0)
	if err != nil {
		t.Fatal(err)
	}
	var click *HistoricalNode
	for i := range tree.Nodes {
		if tree.Nodes[i].Name == "click" {
			click = &tree.Nodes[i]
		}
	}
	if click == nil || click.Version != "7.1.2" {
		t.Fatalf("click = %+v, want 7.1.2 at %s", click, cutoff.Format("2006-01-02"))
	}
	notes := strings.Join(tree.Notes, "\n")
	if !strings.Contains(notes, "environment marker ignored for itsdangerous") {
		t.Errorf("marker not recorded in notes: %s", notes)
	}
	if strings.Contains(notes, "pytest") {
		t.Errorf("extra-only requirement should not be resolved: %s", notes)
	}
}

// A registry that dates nothing cannot build a historical tree, and says so
// with ErrNoTimestamps so the caller can fall back to the current tree.
func TestNoTimestampsFallsBackWithError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"name":      "undated",
			"dist-tags": map[string]string{"latest": "1.0.0"},
			"versions":  map[string]any{"1.0.0": map[string]any{"version": "1.0.0"}},
		})
	}))
	defer srv.Close()

	h := NewNPM(NPMOptions{BaseURL: srv.URL}).(Historian)
	_, err := ResolveAt(context.Background(), h, NPM, []Req{{Name: "undated", Spec: "*"}}, date("2021-01-01"), 0)
	if err == nil || !strings.Contains(err.Error(), ErrNoTimestamps.Error()) {
		t.Fatalf("err = %v, want ErrNoTimestamps", err)
	}
}
