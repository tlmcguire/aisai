package registry

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// fakeMod is one module in the fake index: its published versions, each
// version's go.mod text and its publication time.
type fakeMod struct {
	versions map[string]string    // version -> go.mod text
	times    map[string]time.Time // version -> publication time
}

// newFakeIndex serves a module proxy and a checksum database for the given
// modules. tampered replaces the served go.mod of "module@version" keys; the
// database still records the genuine go.mod.
func newFakeIndex(t *testing.T, mods map[string]fakeMod, tampered map[string]string) *goRegistry {
	t.Helper()
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := strings.TrimPrefix(r.URL.Path, "/")
		if i := strings.Index(p, "/@v/"); i >= 0 {
			module, rest := p[:i], p[i+len("/@v/"):]
			m, ok := mods[module]
			if !ok {
				http.NotFound(w, r)
				return
			}
			switch {
			case rest == "list":
				for v := range m.versions {
					fmt.Fprintln(w, v)
				}
			case strings.HasSuffix(rest, ".info"):
				v := strings.TrimSuffix(rest, ".info")
				tm, ok := m.times[v]
				if !ok {
					http.NotFound(w, r)
					return
				}
				fmt.Fprintf(w, `{"Version":%q,"Time":%q}`, v, tm.Format(time.RFC3339))
			case strings.HasSuffix(rest, ".mod"):
				v := strings.TrimSuffix(rest, ".mod")
				text, ok := m.versions[v]
				if !ok {
					http.NotFound(w, r)
					return
				}
				if alt, bad := tampered[module+"@"+v]; bad {
					text = alt
				}
				fmt.Fprint(w, text)
			default:
				http.NotFound(w, r)
			}
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(proxy.Close)

	sumdb := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := strings.TrimPrefix(r.URL.Path, "/lookup/")
		module, version, ok := strings.Cut(p, "@")
		if !ok {
			http.NotFound(w, r)
			return
		}
		m, ok := mods[module]
		if !ok {
			http.NotFound(w, r)
			return
		}
		text, ok := m.versions[version]
		if !ok {
			http.NotFound(w, r)
			return
		}
		fmt.Fprintf(w, "%s %s h1:ZIP=\n%s %s/go.mod %s\n\n— sum.golang.org test note\n",
			module, version, module, version, GoModFileHash([]byte(text)))
	}))
	t.Cleanup(sumdb.Close)

	g, err := NewGo(GoOptions{ProxyURL: proxy.URL, SumURL: sumdb.URL})
	if err != nil {
		t.Fatal(err)
	}
	return g.(*goRegistry)
}

var (
	t2020 = time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	t2023 = time.Date(2023, 6, 1, 0, 0, 0, 0, time.UTC)
	t2024 = time.Date(2024, 6, 1, 0, 0, 0, 0, time.UTC)
)

// diamondIndex is a module graph with a diamond: the root needs a and b; a and
// b both need c, at different minimums. Minimal version selection must choose
// the highest minimum, c v1.3.0, which is published after the 2023 cutoff.
func diamondIndex(t *testing.T) *goRegistry {
	t.Helper()
	return newFakeIndex(t, map[string]fakeMod{
		"example.com/root": {
			versions: map[string]string{
				"v1.0.0": "module example.com/root\n\ngo 1.22\n\nrequire (\n\texample.com/a v1.2.0\n\texample.com/b v1.0.0 // indirect\n)\n",
			},
			times: map[string]time.Time{"v1.0.0": t2020},
		},
		"example.com/a": {
			versions: map[string]string{
				"v1.2.0": "module example.com/a\n\nrequire example.com/c v1.1.0\n",
			},
			times: map[string]time.Time{"v1.2.0": t2020},
		},
		"example.com/b": {
			versions: map[string]string{
				"v1.0.0": "module example.com/b\n\nrequire example.com/c v1.3.0\n\nreplace example.com/c => ../c\n\nexclude example.com/c v1.2.0\n",
			},
			times: map[string]time.Time{"v1.0.0": t2020},
		},
		"example.com/c": {
			versions: map[string]string{
				"v1.1.0": "module example.com/c\n",
				"v1.3.0": "module example.com/c\n",
			},
			times: map[string]time.Time{"v1.1.0": t2020, "v1.3.0": t2024},
		},
	}, nil)
}

func TestGoHistoricalTreeUsesMinimalVersionSelection(t *testing.T) {
	g := diamondIndex(t)
	ctx := context.Background()
	roots, _, err := g.Requirements(ctx, "example.com/root", "v1.0.0")
	if err != nil {
		t.Fatal(err)
	}
	tree, err := ResolveAt(ctx, g, Go, roots, t2023, 0)
	if err != nil {
		t.Fatal(err)
	}
	if tree.Strategy != StrategyGo || tree.Ecosystem != Go {
		t.Errorf("strategy %q ecosystem %q", tree.Strategy, tree.Ecosystem)
	}
	got := map[string]string{}
	for _, n := range tree.Nodes {
		got[n.Name] = n.Version
	}
	want := map[string]string{"example.com/a": "v1.2.0", "example.com/b": "v1.0.0", "example.com/c": "v1.3.0"}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("selected = %v, want %v", got, want)
	}
	for _, n := range tree.Nodes {
		if n.Name == "example.com/c" {
			if n.Parent != "example.com/b@v1.0.0" {
				t.Errorf("c parent = %q, want the module that required the highest minimum", n.Parent)
			}
			if n.Candidates != 2 {
				t.Errorf("c requirers = %d, want 2", n.Candidates)
			}
		}
	}
}

func TestGoHistoricalTreeNamesWhatCannotHaveBeenFetched(t *testing.T) {
	g := diamondIndex(t)
	ctx := context.Background()
	roots, _, _ := g.Requirements(ctx, "example.com/root", "v1.0.0")

	// c v1.3.0 was published in 2024, after this cutoff.
	tree, err := ResolveAt(ctx, g, Go, roots, t2023, 0)
	if err != nil {
		t.Fatal(err)
	}
	notes := strings.Join(tree.Notes, "\n")
	if !strings.Contains(notes, "example.com/c@v1.3.0 was published 2024-06-01, after the cutoff") {
		t.Errorf("notes do not name the late version:\n%s", notes)
	}
	if !strings.Contains(notes, "replace directive ignored") || !strings.Contains(notes, "exclude directive ignored") {
		t.Errorf("notes do not say replace and exclude were ignored:\n%s", notes)
	}

	// After the 2024 cutoff the same graph has no late version to report.
	later, err := ResolveAt(ctx, g, Go, roots, t2024.AddDate(1, 0, 0), 0)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(strings.Join(later.Notes, "\n"), "after the cutoff") {
		t.Errorf("a version published before the cutoff was reported as late: %v", later.Notes)
	}
}

func TestGoHistoricalTreeRefusesATamperedGoMod(t *testing.T) {
	mods := map[string]fakeMod{
		"example.com/root": {
			versions: map[string]string{"v1.0.0": "module example.com/root\n\nrequire example.com/c v1.0.0\n"},
			times:    map[string]time.Time{"v1.0.0": t2020},
		},
		"example.com/c": {
			versions: map[string]string{"v1.0.0": "module example.com/c\n"},
			times:    map[string]time.Time{"v1.0.0": t2020},
		},
	}
	// The proxy serves a go.mod that adds a requirement the database never saw.
	tampered := map[string]string{
		"example.com/root@v1.0.0": "module example.com/root\n\nrequire example.com/c v1.0.0\nrequire example.com/evil v9.9.9\n",
	}
	g := newFakeIndex(t, mods, tampered)
	ctx := context.Background()
	_, _, err := g.Requirements(ctx, "example.com/root", "v1.0.0")
	if !errors.Is(err, ErrChecksum) {
		t.Fatalf("err = %v, want a checksum refusal", err)
	}
	if _, err := ResolveAt(ctx, g, Go, []Req{{Name: "example.com/c", Spec: "v1.0.0"}}, t2023, 0); err != nil {
		t.Errorf("an untampered module still resolves: %v", err)
	}
}

func TestGoTimelineDatesEveryVersion(t *testing.T) {
	g := diamondIndex(t)
	rel, err := g.Timeline(context.Background(), "example.com/c")
	if err != nil {
		t.Fatal(err)
	}
	if len(rel) != 2 {
		t.Fatalf("timeline has %d releases, want 2", len(rel))
	}
	for _, r := range rel {
		if r.Published.IsZero() {
			t.Errorf("%s has no publication time", r.Version)
		}
	}
}

func TestGoModFileHashIsTheGoModHash(t *testing.T) {
	// The value of a single go.mod is the same formula as go.sum's
	// "<module> <version>/go.mod" entry; the go-tool test below checks it.
	got := GoModFileHash([]byte("module example.com/x\n"))
	if !strings.HasPrefix(got, "h1:") || len(got) != len("h1:")+44 {
		t.Errorf("GoModFileHash = %q", got)
	}
}

// The go.mod hash must equal the value the go command records. The go tool
// reports it as GoModSum when it downloads a module from a file proxy.
func TestGoModFileHashMatchesTheGoTool(t *testing.T) {
	gobin, err := exec.LookPath("go")
	if err != nil {
		t.Skip("the go tool is not installed")
	}
	const version = "v1.0.0"
	archive := goModuleZip(t, goFixtureModule, version, goFixture)
	dir := t.TempDir()
	proxyDir := filepath.Join(dir, "proxy")
	modDir := filepath.Join(proxyDir, escapeGoPath(goFixtureModule), "@v")
	if err := os.MkdirAll(modDir, 0o755); err != nil {
		t.Fatal(err)
	}
	write := func(name string, data []byte) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(modDir, name), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("list", []byte(version+"\n"))
	write(version+".mod", []byte(goFixture["go.mod"]))
	write(version+".info", []byte(`{"Version":"`+version+`","Time":"2024-01-01T00:00:00Z"}`))
	write(version+".zip", archive)

	modcache := filepath.Join(dir, "modcache")
	t.Cleanup(func() { _ = exec.Command("chmod", "-R", "u+w", modcache).Run() })
	cmd := exec.Command(gobin, "mod", "download", "-json", goFixtureModule+"@"+version)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GOPROXY=file://"+proxyDir,
		"GOSUMDB=off",
		"GOFLAGS=-mod=mod",
		"GOMODCACHE="+modcache,
		"GOCACHE="+filepath.Join(dir, "cache"),
		"GOTOOLCHAIN=local",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Skipf("go mod download failed in this environment: %v\n%s", err, out)
	}
	var doc struct {
		GoModSum string `json:"GoModSum"`
	}
	if err := json.Unmarshal(out, &doc); err != nil {
		t.Fatalf("parse go mod download output: %v\n%s", err, out)
	}
	if doc.GoModSum == "" {
		t.Fatalf("the go tool reported no GoModSum:\n%s", out)
	}
	if got := GoModFileHash([]byte(goFixture["go.mod"])); got != doc.GoModSum {
		t.Fatalf("go.mod hash mismatch: go tool %q, GoModFileHash %q", doc.GoModSum, got)
	}
}

func TestParseGoModRequiresReadsBothForms(t *testing.T) {
	text := `module example.com/x // a comment
go 1.22
toolchain go1.22.1
require example.com/single v1.0.0 // indirect
require (
	example.com/block v1.2.3
	bad line here
)
retract v1.0.0
replace example.com/block => ../block
`
	reqs, notes := parseGoModRequires(text)
	if len(reqs) != 2 || reqs[0] != (Req{Name: "example.com/single", Spec: "v1.0.0"}) || reqs[1] != (Req{Name: "example.com/block", Spec: "v1.2.3"}) {
		t.Errorf("requirements = %v", reqs)
	}
	joined := strings.Join(notes, "\n")
	if !strings.Contains(joined, "unparsed require: bad line here") {
		t.Errorf("a malformed require was not noted: %v", notes)
	}
	if !strings.Contains(joined, "replace directive ignored") {
		t.Errorf("a replace was not noted: %v", notes)
	}
}
