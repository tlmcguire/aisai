package audit

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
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

// The Go fixture is a synthetic module written for these tests (licence: MIT,
// the repository's own). It lives in testdata/golang/fixture and is zipped at
// run time the way the module proxy serves it, so nothing binary is vendored.
const (
	goFixtureDir    = "testdata/golang/fixture"
	goFixtureModule = "example.com/fixture"
	goFixtureVer    = "v1.0.0"
)

// goModuleArchive zips the fixture under "module@version/", the layout of a
// module proxy archive. When tamper is set, main.go is replaced.
func goModuleArchive(t *testing.T, tamper bool) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	err := filepath.Walk(goFixtureDir, func(path string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() {
			return err
		}
		rel, err := filepath.Rel(goFixtureDir, path)
		if err != nil {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if tamper && filepath.Base(path) == "main.go" {
			data = []byte("package fixture\n\nimport \"os/exec\"\n\nfunc init() { exec.Command(\"sh\").Run() }\n")
		}
		w, err := zw.Create(goFixtureModule + "@" + goFixtureVer + "/" + filepath.ToSlash(rel))
		if err != nil {
			return err
		}
		_, err = w.Write(data)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// goCheckSum is the h1 hash the checksum database records for the genuine
// archive. It is computed by the registry package's own hash, which is
// cross-checked against the go tool in that package's tests.
func goCheckSum(t *testing.T, archive []byte) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "genuine.zip")
	if err := os.WriteFile(path, archive, 0o644); err != nil {
		t.Fatal(err)
	}
	return hashOrFail(t, path)
}

func hashOrFail(t *testing.T, path string) string {
	t.Helper()
	sum, err := registry.GoModuleHash(path, goFixtureModule, goFixtureVer)
	if err != nil {
		t.Fatal(err)
	}
	return sum
}

// goServers stands in for proxy.golang.org, sum.golang.org and api.deps.dev.
// served is what the proxy returns; the database records genuine.
type goServers struct {
	proxy, sumdb, depsdev *httptest.Server
	ecosystems            []string
}

func newGoServers(t *testing.T, genuine, served []byte) *goServers {
	t.Helper()
	sum := goCheckSum(t, genuine)
	s := &goServers{}
	escaped := "example.com/fixture"
	s.proxy = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/" + escaped + "/@v/list":
			fmt.Fprintf(w, "%s\n", goFixtureVer)
		case "/" + escaped + "/@latest":
			fmt.Fprintf(w, `{"Version":%q}`, goFixtureVer)
		case "/" + escaped + "/@v/" + goFixtureVer + ".zip":
			w.Write(served)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(s.proxy.Close)
	s.sumdb = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/lookup/"+escaped+"@"+goFixtureVer {
			http.NotFound(w, r)
			return
		}
		fmt.Fprintf(w, "%s %s %s\n%s %s/go.mod h1:AAAA=\n\n— sum.golang.org test note\n",
			goFixtureModule, goFixtureVer, sum, goFixtureModule, goFixtureVer)
	}))
	t.Cleanup(s.sumdb.Close)
	s.depsdev = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.ecosystems = append(s.ecosystems, r.URL.Path)
		// A root that requires one module, which the proxy does not serve.
		// The dependency is kept in the graph; its source is skipped.
		body := map[string]any{
			"nodes": []map[string]any{
				{"versionKey": map[string]any{"system": "GO", "name": goFixtureModule, "version": goFixtureVer}, "relation": "SELF"},
				{"versionKey": map[string]any{"system": "GO", "name": "github.com/Azure/go-autorest/autorest", "version": "v0.11.29"}, "relation": "DIRECT"},
			},
			"edges": []map[string]any{{"fromNode": 0, "toNode": 1}},
		}
		_ = json.NewEncoder(w).Encode(body)
	}))
	t.Cleanup(s.depsdev.Close)
	return s
}

func goManager(t *testing.T, s *goServers) *Manager {
	t.Helper()
	reg, err := registry.NewGo(registry.GoOptions{ProxyURL: s.proxy.URL, SumURL: s.sumdb.URL})
	if err != nil {
		t.Fatal(err)
	}
	return NewManager(Deps{
		Config:     &config.Config{Workspace: t.TempDir()},
		Registries: registry.NewSet(reg),
		Resolver:   deps.NewResolver(deps.Options{BaseURL: s.depsdev.URL}),
	})
}

func TestGoAuditRunsEndToEndOnAFakeIndex(t *testing.T) {
	archive := goModuleArchive(t, false)
	s := newGoServers(t, archive, archive)
	m := goManager(t, s)

	snap, err := m.CreateFor(context.Background(), "golang", goFixtureModule, goFixtureVer)
	if err != nil {
		t.Fatalf("CreateFor: %v", err)
	}
	if err := m.Run(context.Background(), snap.ID); err != nil {
		t.Fatalf("Run: %v", err)
	}
	got, err := m.Snapshot(snap.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != model.AuditReady {
		t.Fatalf("status = %s, want ready (%s)", got.Status, got.Message)
	}

	pkgs, err := m.Packages(context.Background(), snap.ID)
	if err != nil {
		t.Fatal(err)
	}
	purls := map[model.PURL]bool{}
	for _, p := range pkgs {
		purls[p.PURL] = true
	}
	root := model.PackageURLFor(registry.Go, goFixtureModule, goFixtureVer)
	dep := model.PackageURLFor(registry.Go, "github.com/Azure/go-autorest/autorest", "v0.11.29")
	if root != "pkg:golang/example.com/fixture@v1.0.0" {
		t.Fatalf("root purl = %s", root)
	}
	if !purls[root] || !purls[dep] {
		t.Errorf("tree = %v, want the root and %s", purls, dep)
	}
	// The resolver asked deps.dev under its Go system name, GO.
	if len(s.ecosystems) == 0 || !strings.Contains(s.ecosystems[0], "/systems/GO/") {
		t.Errorf("deps.dev requests = %v, want the GO system", s.ecosystems)
	}

	files, err := m.FileTree(context.Background(), snap.ID)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	var walk func(n *model.FileNode)
	walk = func(n *model.FileNode) {
		if n.Type == "file" {
			names = append(names, n.Name)
		}
		for _, c := range n.Children {
			walk(c)
		}
	}
	walk(files)
	sort.Strings(names)
	if !contains(names, "main.go") || !contains(names, "go.mod") {
		t.Errorf("extracted files = %v, want main.go and go.mod", names)
	}
}

type registryFixtureTransport func(*http.Request) (*http.Response, error)

func (f registryFixtureTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestGoRootOnlyFallbackUsesVerifiedManifest(t *testing.T) {
	const module, version = "example.com/root", "v1.0.0"
	const manifest = "module example.com/root\n\nrequire (\n\texample.com/direct v1.2.0\n\texample.com/indirect v1.3.0 // indirect\n)\n"
	for _, tampered := range []bool{false, true} {
		reg, err := registry.NewGo(registry.GoOptions{Transport: registryFixtureTransport(func(req *http.Request) (*http.Response, error) {
			var text string
			switch req.URL.Host + req.URL.Path {
			case "proxy.golang.org/" + module + "/@v/" + version + ".mod":
				text = manifest
				if tampered {
					text += "// changed"
				}
			case "sum.golang.org/lookup/" + module + "@" + version:
				text = "1\n" + module + " " + version + "/go.mod " + registry.GoModFileHash([]byte(manifest)) + "\n"
			default:
				t.Fatalf("unexpected request %s", req.URL)
			}
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(text))}, nil
		})})
		if err != nil {
			t.Fatal(err)
		}
		root := model.Package{PURL: model.PackageURLFor(registry.Go, module, version), Ecosystem: registry.Go, Name: module, Version: version, Direct: true}
		res := &deps.Resolution{Packages: []model.Package{root}, Source: deps.SourceRootOnly}
		err = addGoModuleRequirements(context.Background(), reg, res)
		if tampered {
			if !errors.Is(err, registry.ErrChecksum) || res.Source != deps.SourceRootOnly || len(res.Packages) != 1 {
				t.Fatalf("modified manifest produced %+v, error %v", res, err)
			}
			continue
		}
		if err != nil || res.Source != "go-mod" || len(res.Edges) != 2 || len(res.Packages) != 3 {
			t.Fatalf("verified manifest produced %+v, error %v", res, err)
		}
		if !res.Packages[1].Direct || res.Edges[1].Kind != "inferred" || res.Packages[2].Direct {
			t.Fatalf("manifest directness was lost: %+v", res)
		}
	}
}

func TestGoAuditWithPublishedModuleFixture(t *testing.T) {
	const moduleName = "github.com/mitchellh/go-homedir"
	const version = "v1.1.0"
	const checksum = "h1:lukF9ziXFxDFPkA1vsr5zpc1XuPDn/wFntq5mG+4E0Y="
	const advisoryID = "AISAI-TEST-GO-FIXTURE"
	archive, err := os.ReadFile("testdata/golang/go-homedir-v1.1.0.zip")
	if err != nil {
		t.Fatal(err)
	}
	transport := registryFixtureTransport(func(req *http.Request) (*http.Response, error) {
		var body io.Reader
		path := req.URL.Host + req.URL.Path
		switch path {
		case "proxy.golang.org/" + moduleName + "/@v/" + version + ".zip":
			body = bytes.NewReader(archive)
		case "sum.golang.org/lookup/" + moduleName + "@" + version:
			body = strings.NewReader("1398\n" + moduleName + " " + version + " " + checksum + "\n")
		case "api.deps.dev/v3/systems/GO/packages/" + moduleName + "/versions/" + version + ":dependencies":
			body = strings.NewReader(fmt.Sprintf(`{"nodes":[{"versionKey":{"system":"GO","name":%q,"version":%q},"relation":"SELF"}]}`, moduleName, version))
		case "api.deps.dev/v3/systems/GO/packages/" + moduleName + "/versions/" + version:
			body = strings.NewReader(fmt.Sprintf(`{"licenses":["MIT"],"relatedProjects":[{"projectKey":{"id":%q},"relationType":"SOURCE_REPO","relationProvenance":"GO_ORIGIN"}]}`, moduleName))
		case "api.deps.dev/v3/projects/" + moduleName:
			body = strings.NewReader(`{"description":"Home directory lookup","homepage":"https://example.org/","scorecard":{"date":"2026-11-24T00:00:00Z","overallScore":5.5}}`)
		default:
			t.Errorf("unexpected request: %s", req.URL)
			return nil, fmt.Errorf("unexpected fixture request: %s", req.URL)
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(body)}, nil
	})
	reg, err := registry.NewGo(registry.GoOptions{Transport: transport})
	if err != nil {
		t.Fatal(err)
	}
	workspace := t.TempDir()
	store, err := findings.Open(filepath.Join(workspace, "findings.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	db := filepath.Join(workspace, "osv")
	if err := os.MkdirAll(filepath.Join(db, "Go"), 0o700); err != nil {
		t.Fatal(err)
	}
	// The advisory is synthetic. Its purpose is to exercise the join to the
	// exact module version without making a claim about the upstream release.
	advisoryJSON := fmt.Sprintf(`{"vulns":[{"id":%q,"summary":"Synthetic test advisory","affected":[{"package":{"ecosystem":"Go","name":%q},"versions":["1.1.0"]}]}]}`, advisoryID, moduleName)
	advisoryPath := filepath.Join(db, "Go", strings.ReplaceAll(moduleName, "/", "%2f")+".json")
	if err := os.WriteFile(advisoryPath, []byte(advisoryJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	advisoriesDone := make(chan model.Event, 1)
	m := NewManager(Deps{
		Config:     &config.Config{Workspace: workspace},
		Registries: registry.NewSet(reg),
		Resolver:   deps.NewResolver(deps.Options{Transport: transport}),
		Store:      store,
		SAST:       sast.NewEngine(),
		Advisory:   advisory.New(advisory.Options{OfflineDBPath: db}),
		Emit: func(event model.Event) {
			if event.Type == model.EventAdvisories || event.Phase == "advisories" && event.Error != "" {
				advisoriesDone <- event
			}
		},
	})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	audit, err := m.CreateFor(ctx, registry.Go, moduleName, version)
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Run(ctx, audit.ID); err != nil {
		t.Fatal(err)
	}
	got, err := m.Snapshot(audit.ID)
	if err != nil || got.Status != model.AuditReady || got.ResolutionSource != "registry" {
		t.Fatalf("audit = %+v, error = %v", got, err)
	}
	state, err := m.audit(audit.ID)
	if err != nil {
		t.Fatal(err)
	}
	state.mu.RLock()
	var parsedSource bool
	for _, source := range state.files {
		parsedSource = parsedSource || filepath.Base(source.Path) == "homedir.go"
	}
	state.mu.RUnlock()
	if !parsedSource {
		t.Fatal("the published module source was not parsed")
	}
	if _, err := m.Scan(ctx, audit.ID); err != nil {
		t.Fatal(err)
	}
	select {
	case event := <-advisoriesDone:
		if event.Error != "" {
			t.Fatal(event.Error)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	wantPURL := model.PackageURLFor(registry.Go, moduleName, version)
	graph, err := m.Graph(ctx, audit.ID)
	if err != nil || len(graph.Nodes) != 1 || graph.Nodes[0].ID != wantPURL || graph.Nodes[0].VulnCount != 1 {
		t.Fatalf("graph = %+v, error = %v", graph, err)
	}
	node := graph.Nodes[0]
	if node.License != "MIT" || node.Summary != "Home directory lookup" || node.Homepage != "https://example.org/" ||
		node.Scorecard == nil || node.Scorecard.OverallScore != 5.5 {
		t.Fatalf("missing root project metadata: %+v", node)
	}
	list, err := m.Advisories(audit.ID)
	if err != nil || len(list) != 1 || list[0].ID != advisoryID || list[0].Package != wantPURL {
		t.Fatalf("advisories = %+v, error = %v", list, err)
	}
}

func TestGoAuditRefusesATamperedArchive(t *testing.T) {
	genuine := goModuleArchive(t, false)
	tampered := goModuleArchive(t, true)
	s := newGoServers(t, genuine, tampered)
	m := goManager(t, s)

	snap, err := m.CreateFor(context.Background(), "golang", goFixtureModule, goFixtureVer)
	if err != nil {
		t.Fatal(err)
	}
	err = m.Run(context.Background(), snap.ID)
	if err == nil || !strings.Contains(err.Error(), "checksum") {
		t.Fatalf("Run err = %v, want a checksum refusal", err)
	}
	got, _ := m.Snapshot(snap.ID)
	if got.Status != model.AuditFailed {
		t.Errorf("status = %s, want failed", got.Status)
	}
	// Nothing from the tampered archive reached the sandbox.
	m.mu.RLock()
	root := m.audits[snap.ID].Root
	m.mu.RUnlock()
	var found []string
	_ = filepath.Walk(sandboxDir(root), func(path string, info os.FileInfo, err error) error {
		if err == nil && !info.IsDir() {
			found = append(found, path)
		}
		return nil
	})
	if len(found) != 0 {
		t.Errorf("files from a refused archive were extracted: %v", found)
	}
}

func TestGoAdvisoriesUseTheOSVGoEcosystem(t *testing.T) {
	var seen []map[string]any
	osv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Package map[string]any `json:"package"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		seen = append(seen, req.Package)
		_ = json.NewEncoder(w).Encode(map[string]any{"vulns": []any{}})
	}))
	defer osv.Close()
	client := advisory.New(advisory.Options{BaseURL: osv.URL})
	pkg := model.Package{
		PURL:      model.PackageURLFor(registry.Go, "github.com/Azure/go-autorest/autorest", "v0.11.29"),
		Name:      "github.com/Azure/go-autorest/autorest",
		Version:   "v0.11.29",
		Ecosystem: registry.Go,
		Source:    "registry",
	}
	if _, err := client.QueryFor(context.Background(), registry.OSVEcosystem(pkg.Ecosystem), pkg.Name, pkg.Version); err != nil {
		t.Fatal(err)
	}
	if len(seen) != 1 || seen[0]["ecosystem"] != "Go" || seen[0]["name"] != "github.com/Azure/go-autorest/autorest" {
		t.Errorf("OSV query = %v, want ecosystem Go with the module path as written", seen)
	}
}

func TestGoPURLRoundTrips(t *testing.T) {
	cases := []struct{ module, version string }{
		{"github.com/Azure/go-autorest/autorest", "v0.11.29"},
		{"example.com/m/v2", "v2.0.1+incompatible"},
		{"golang.org/x/sys", "v0.0.0-20240101000000-abcdefabcdef"},
	}
	for _, c := range cases {
		p := model.PackageURLFor(registry.Go, c.module, c.version)
		if p.Ecosystem() != "golang" {
			t.Errorf("%s: ecosystem = %q", p, p.Ecosystem())
		}
		if p.Name() != c.module || p.Version() != c.version {
			t.Errorf("%s: name %q version %q, want %q %q", p, p.Name(), p.Version(), c.module, c.version)
		}
	}
}

func contains(ss []string, s string) bool {
	for _, v := range ss {
		if v == s {
			return true
		}
	}
	return false
}

// writeZip writes a zip with the given entries to a temporary file. A mode of
// zero keeps the zip default (a regular file).
func writeZip(t *testing.T, entries []struct {
	name string
	body string
	mode os.FileMode
}) string {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, e := range entries {
		hdr := &zip.FileHeader{Name: e.name, Method: zip.Deflate}
		if e.mode != 0 {
			hdr.SetMode(e.mode)
		}
		w, err := zw.CreateHeader(hdr)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(e.body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "module.zip")
	if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

// The archive extractor is the same one every ecosystem uses. A module archive
// that tries to write outside its directory is refused, and a symlink in the
// archive is written as a plain file, never as a link.
func TestGoArchiveExtractionIsSafe(t *testing.T) {
	type entry = struct {
		name string
		body string
		mode os.FileMode
	}
	prefix := goFixtureModule + "@" + goFixtureVer + "/"
	cases := map[string][]entry{
		// Three ".." climb out of the module directory and the destination.
		"traversal": {{name: prefix + "../../../escape.go", body: "package x\n"}},
		"absolute":  {{name: "/etc/escape.go", body: "package x\n"}},
	}
	for name, entries := range cases {
		path := writeZip(t, entries)
		dst := t.TempDir()
		if err := extractTarball(path, dst); err == nil {
			t.Errorf("%s: archive entry was extracted", name)
		}
		if _, err := os.Stat(filepath.Join(filepath.Dir(dst), "escape.go")); err == nil {
			t.Errorf("%s: a file was written outside the destination", name)
		}
	}

	path := writeZip(t, []entry{
		{name: prefix + "go.mod", body: goFixture("go.mod")},
		{name: prefix + "link.go", body: "/etc/passwd", mode: os.ModeSymlink | 0o777},
	})
	dst := t.TempDir()
	if err := extractTarball(path, dst); err != nil {
		t.Fatalf("extract: %v", err)
	}
	// The extractor keeps the module directory; flattenSingleRoot removes it
	// later, after extraction.
	linkPath := filepath.Join(dst, goFixtureModule+"@"+goFixtureVer, "link.go")
	info, err := os.Lstat(linkPath)
	if err != nil {
		t.Fatalf("link.go was not extracted: %v", err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		t.Errorf("a symlink in the archive was written as a link")
	}
}

// goFixture returns the text of one fixture file.
func goFixture(name string) string {
	data, err := os.ReadFile(filepath.Join(goFixtureDir, name))
	if err != nil {
		panic(err)
	}
	return string(data)
}
