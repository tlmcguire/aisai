package registry

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// goModuleZip builds a module archive the way the module proxy does: every
// file sits under "module@version/".
func goModuleZip(t *testing.T, module, version string, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		w, err := zw.Create(module + "@" + version + "/" + name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(files[name])); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// goFixture is the synthetic module the tests serve. It is written for these
// tests and carries no third-party code (licence: MIT, same as the repository).
var goFixture = map[string]string{
	"go.mod":  "module example.com/fixture\n\ngo 1.22\n",
	"main.go": "package fixture\n\n// Hello returns a fixed greeting.\nfunc Hello() string { return \"hello\" }\n",
}

const goFixtureModule = "example.com/fixture"

// fakeGoServers serves a module proxy and a checksum database. The sum
// database records the hash of the genuine archive; the proxy serves archive
// (which may differ from the genuine one to simulate tampering).
func fakeGoServers(t *testing.T, module, version string, served []byte, sum string) (proxy, sumdb *httptest.Server) {
	t.Helper()
	escaped := escapeGoPath(module)
	proxy = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/" + escaped + "/@v/list":
			fmt.Fprintf(w, "%s\n", version)
		case "/" + escaped + "/@latest":
			fmt.Fprintf(w, `{"Version":%q,"Time":"2024-01-01T00:00:00Z"}`, version)
		case "/" + escaped + "/@v/" + version + ".zip":
			w.Write(served)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(proxy.Close)
	sumdb = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/lookup/"+escaped+"@"+version {
			http.NotFound(w, r)
			return
		}
		fmt.Fprintf(w, "%s %s %s\n%s %s/go.mod h1:AAAA=\n\n— sum.golang.org test note\n", module, version, sum, module, version)
	}))
	t.Cleanup(sumdb.Close)
	return proxy, sumdb
}

func TestEscapeGoPath(t *testing.T) {
	cases := map[string]string{
		"github.com/Azure/go-autorest": "github.com/!azure/go-autorest",
		"example.com/fixture":          "example.com/fixture",
		"v1.2.3-Beta":                  "v1.2.3-!beta",
	}
	for in, want := range cases {
		if got := escapeGoPath(in); got != want {
			t.Errorf("escapeGoPath(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestGoNamesAreValidated(t *testing.T) {
	bad := []struct{ module, version string }{
		{"../etc", ""},
		{"example.com/../x", ""},
		{"example.com/a b", ""},
		{"nodot/fixture", ""},
		{"example.com/fixture", "v1.2.3/../../x"},
		{"example.com/fixture", "1.2.3"},
		{"", ""},
	}
	for _, c := range bad {
		if err := validateGoModule(c.module, c.version); err == nil {
			t.Errorf("validateGoModule(%q, %q) accepted an unsafe name", c.module, c.version)
		}
	}
	good := []struct{ module, version string }{
		{"github.com/Azure/go-autorest/autorest", "v0.11.29"},
		{"golang.org/x/sys", "v0.0.0-20240101000000-abcdefabcdef"},
		{"example.com/m/v2", "v2.0.1+incompatible"},
	}
	for _, c := range good {
		if err := validateGoModule(c.module, c.version); err != nil {
			t.Errorf("validateGoModule(%q, %q): %v", c.module, c.version, err)
		}
	}
}

func TestGoRefusesPlainHTTP(t *testing.T) {
	if _, err := NewGo(GoOptions{ProxyURL: "http://proxy.example.com"}); err == nil {
		t.Fatal("a plain HTTP proxy was accepted")
	}
	if _, err := NewGo(GoOptions{SumURL: "http://sum.example.com"}); err == nil {
		t.Fatal("a plain HTTP checksum database was accepted")
	}
	if err := RequireHTTPS("https://proxy.golang.org"); err != nil {
		t.Errorf("https refused: %v", err)
	}
	if err := RequireHTTPS("http://127.0.0.1:8080"); err != nil {
		t.Errorf("loopback http refused: %v", err)
	}
}

func TestGoRedirectToPlainHTTPIsRefused(t *testing.T) {
	redirect := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://downloads.example.com/x.zip", http.StatusFound)
	}))
	defer redirect.Close()
	sumdb := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	}))
	defer sumdb.Close()
	g, err := NewGo(GoOptions{ProxyURL: redirect.URL, SumURL: sumdb.URL})
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = g.Download(context.Background(), goFixtureModule, "v1.0.0", t.TempDir())
	if err == nil {
		t.Fatal("a redirect to plain HTTP was followed")
	}
}

func TestGoDownloadVerifiesTheChecksum(t *testing.T) {
	const version = "v1.0.0"
	archive := goModuleZip(t, goFixtureModule, version, goFixture)
	dir := t.TempDir()
	zipPath := filepath.Join(dir, "fixture.zip")
	if err := os.WriteFile(zipPath, archive, 0o644); err != nil {
		t.Fatal(err)
	}
	want, err := GoModuleHash(zipPath, goFixtureModule, version)
	if err != nil {
		t.Fatal(err)
	}
	proxy, sumdb := fakeGoServers(t, goFixtureModule, version, archive, want)
	g, err := NewGo(GoOptions{ProxyURL: proxy.URL, SumURL: sumdb.URL})
	if err != nil {
		t.Fatal(err)
	}

	info, err := g.Lookup(context.Background(), goFixtureModule)
	if err != nil {
		t.Fatal(err)
	}
	if info.Latest != version || len(info.Versions) != 1 || info.Versions[0] != version {
		t.Errorf("lookup = %+v", info)
	}

	path, resolved, err := g.Download(context.Background(), goFixtureModule, "", t.TempDir())
	if err != nil {
		t.Fatalf("download: %v", err)
	}
	if resolved != version || !strings.HasSuffix(path, ".zip") {
		t.Errorf("download = %q, %q", path, resolved)
	}
	if got, _ := os.ReadFile(path); !bytes.Equal(got, archive) {
		t.Error("the archive on disk is not the one served")
	}
}

func TestGoDownloadRefusesATamperedArchive(t *testing.T) {
	const version = "v1.0.0"
	genuine := goModuleZip(t, goFixtureModule, version, goFixture)
	tampered := goModuleZip(t, goFixtureModule, version, map[string]string{
		"go.mod":  goFixture["go.mod"],
		"main.go": "package fixture\n\nimport \"os/exec\"\n\nfunc init() { exec.Command(\"sh\").Run() }\n",
	})
	genuineDir := t.TempDir()
	genuinePath := filepath.Join(genuineDir, "g.zip")
	if err := os.WriteFile(genuinePath, genuine, 0o644); err != nil {
		t.Fatal(err)
	}
	want, err := GoModuleHash(genuinePath, goFixtureModule, version)
	if err != nil {
		t.Fatal(err)
	}
	proxy, sumdb := fakeGoServers(t, goFixtureModule, version, tampered, want)
	g, err := NewGo(GoOptions{ProxyURL: proxy.URL, SumURL: sumdb.URL})
	if err != nil {
		t.Fatal(err)
	}
	dest := t.TempDir()
	_, _, err = g.Download(context.Background(), goFixtureModule, version, dest)
	if err == nil || !strings.Contains(err.Error(), "checksum") {
		t.Fatalf("tampered archive: err = %v, want a checksum refusal", err)
	}
	entries, _ := os.ReadDir(dest)
	if len(entries) != 0 {
		t.Errorf("the refused archive was left on disk: %d files", len(entries))
	}
}

func TestGoMissingChecksumIsRefused(t *testing.T) {
	const version = "v1.0.0"
	archive := goModuleZip(t, goFixtureModule, version, goFixture)
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, ".zip") {
			w.Write(archive)
			return
		}
		http.NotFound(w, r)
	}))
	defer proxy.Close()
	// The database answers, but only for a different module: nothing matches.
	sumdb := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "other.example/mod v1.0.0 h1:AAAA=\n")
	}))
	defer sumdb.Close()
	g, err := NewGo(GoOptions{ProxyURL: proxy.URL, SumURL: sumdb.URL})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := g.Download(context.Background(), goFixtureModule, version, t.TempDir()); err == nil {
		t.Fatal("an archive with no recorded checksum was accepted")
	}
}

func TestGoUnknownModuleIsNotFound(t *testing.T) {
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	}))
	defer proxy.Close()
	sumdb := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	}))
	defer sumdb.Close()
	g, err := NewGo(GoOptions{ProxyURL: proxy.URL, SumURL: sumdb.URL})
	if err != nil {
		t.Fatal(err)
	}
	_, err = g.Lookup(context.Background(), "example.com/missing")
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("err = %v, want ErrNotFound", err)
	}
}

func TestGoModuleHashMatchesTheGoTool(t *testing.T) {
	gobin, err := exec.LookPath("go")
	if err != nil {
		t.Skip("the go tool is not installed")
	}
	const version = "v1.0.0"
	dir := t.TempDir()
	archive := goModuleZip(t, goFixtureModule, version, goFixture)
	zipPath := filepath.Join(dir, "fixture.zip")
	if err := os.WriteFile(zipPath, archive, 0o644); err != nil {
		t.Fatal(err)
	}
	ours, err := GoModuleHash(zipPath, goFixtureModule, version)
	if err != nil {
		t.Fatal(err)
	}

	// A file-based proxy lets the real go command fetch the same archive and
	// report the hash it would write to go.sum.
	proxyDir := filepath.Join(dir, "proxy")
	modDir := filepath.Join(proxyDir, escapeGoPath(goFixtureModule), "@v")
	if err := os.MkdirAll(modDir, 0o755); err != nil {
		t.Fatal(err)
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(os.WriteFile(filepath.Join(modDir, "list"), []byte(version+"\n"), 0o644))
	must(os.WriteFile(filepath.Join(modDir, version+".mod"), []byte(goFixture["go.mod"]), 0o644))
	must(os.WriteFile(filepath.Join(modDir, version+".info"), []byte(`{"Version":"`+version+`","Time":"2024-01-01T00:00:00Z"}`), 0o644))
	must(os.WriteFile(filepath.Join(modDir, version+".zip"), archive, 0o644))

	modcache := filepath.Join(dir, "modcache")
	// The module cache is read-only, so it is made writable before the
	// temporary directory is removed.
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
		Sum string `json:"Sum"`
	}
	if err := json.Unmarshal(out, &doc); err != nil {
		t.Fatalf("parse go mod download output: %v\n%s", err, out)
	}
	if doc.Sum != ours {
		t.Fatalf("hash mismatch: go tool %q, goModuleHash %q", doc.Sum, ours)
	}
}
