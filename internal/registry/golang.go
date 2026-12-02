package registry

import (
	"archive/zip"
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"regexp"
	"sort"
	"strings"
	"time"
)

// DefaultGoProxyURL is the public Go module proxy.
const DefaultGoProxyURL = "https://proxy.golang.org"

// DefaultGoSumURL is the public Go checksum database. Every module archive is
// checked against the hash it records before it is extracted.
const DefaultGoSumURL = "https://sum.golang.org"

// maxGoModuleBytes bounds the uncompressed size of one module when it is
// hashed. The compressed archive is bounded by maxArchiveBytes already.
const maxGoModuleBytes = 1 << 30

// maxGoModuleFiles bounds the number of files in one module archive.
const maxGoModuleFiles = 50000

// GoOptions configures the Go module client.
type GoOptions struct {
	// ProxyURL is the module proxy root. It defaults to proxy.golang.org.
	ProxyURL string
	// SumURL is the checksum database root. It defaults to sum.golang.org.
	SumURL    string
	Timeout   time.Duration
	UserAgent string
	// Transport optionally supplies the transport for both HTTPS clients.
	Transport http.RoundTripper
}

type goRegistry struct {
	proxy string
	sum   string
	http  *httpClient
}

// NewGo returns a client for the Go module proxy and checksum database.
//
// Both roots must be HTTPS (or loopback, for tests). The module archive is
// verified against the sum database before it is handed to the caller, so a
// tampered archive never reaches the extractor.
func NewGo(opts GoOptions) (Registry, error) {
	proxy := strings.TrimRight(strings.TrimSpace(opts.ProxyURL), "/")
	if proxy == "" {
		proxy = DefaultGoProxyURL
	}
	sum := strings.TrimRight(strings.TrimSpace(opts.SumURL), "/")
	if sum == "" {
		sum = DefaultGoSumURL
	}
	for _, u := range []string{proxy, sum} {
		if err := RequireHTTPS(u); err != nil {
			return nil, err
		}
	}
	client := newHTTP(opts.Timeout, opts.UserAgent)
	client.http.Transport = opts.Transport
	return &goRegistry{proxy: proxy, sum: sum, http: client}, nil
}

func (g *goRegistry) ID() string    { return Go }
func (g *goRegistry) Label() string { return "Go modules" }

// goModulePattern accepts the module paths the go command accepts: a host
// with a dot, then path elements of ASCII letters, digits and a few
// punctuation marks. It rejects "..", spaces and anything that could escape a
// URL path or a file name.
var goModulePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._~+-]*(/[A-Za-z0-9._~+-]+)*$`)

// goVersionPattern accepts a canonical module version: "v" and a semantic
// version, including pre-releases, build metadata and pseudo-versions.
var goVersionPattern = regexp.MustCompile(`^v[0-9]+\.[0-9]+\.[0-9]+[0-9A-Za-z.+~_-]*$`)

// validateGoModule checks a module path and version before they are used in a
// URL or a file name.
func validateGoModule(module, version string) error {
	if !goModulePattern.MatchString(module) || strings.Contains(module, "..") || !strings.Contains(module, ".") {
		return fmt.Errorf("go: invalid module path %q", module)
	}
	if version != "" && (!goVersionPattern.MatchString(version) || strings.Contains(version, "..")) {
		return fmt.Errorf("go: invalid module version %q", version)
	}
	return nil
}

// escapeGoPath applies the module proxy's case encoding: every upper-case
// letter becomes "!" followed by the lower-case letter, because the proxy
// stores modules on case-insensitive file systems.
func escapeGoPath(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if r >= 'A' && r <= 'Z' {
			b.WriteByte('!')
			b.WriteRune(r + ('a' - 'A'))
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

// goList returns the versions the proxy lists for a module.
func (g *goRegistry) goList(ctx context.Context, module string) ([]string, error) {
	var out []string
	endpoint := g.proxy + "/" + escapeGoPath(module) + "/@v/list"
	err := g.http.get(ctx, endpoint, func(resp *http.Response) error {
		sc := bufio.NewScanner(io.LimitReader(resp.Body, 8<<20))
		for sc.Scan() {
			if v := strings.TrimSpace(sc.Text()); v != "" {
				out = append(out, v)
			}
		}
		return sc.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("go: list versions of %s: %w", module, err)
	}
	return out, nil
}

// goLatest asks the proxy for the version the go command would pick.
func (g *goRegistry) goLatest(ctx context.Context, module string) (string, error) {
	var doc struct {
		Version string `json:"Version"`
	}
	endpoint := g.proxy + "/" + escapeGoPath(module) + "/@latest"
	err := g.http.get(ctx, endpoint, func(resp *http.Response) error {
		return jsonDecode(resp, &doc)
	})
	if err != nil {
		return "", fmt.Errorf("go: latest version of %s: %w", module, err)
	}
	if doc.Version == "" {
		return "", fmt.Errorf("go: the proxy has no version of %s", module)
	}
	return doc.Version, nil
}

func (g *goRegistry) Lookup(ctx context.Context, name string) (*Info, error) {
	name = strings.TrimSpace(name)
	if err := validateGoModule(name, ""); err != nil {
		return nil, err
	}
	versions, err := g.goList(ctx, name)
	if err != nil {
		return nil, err
	}
	latest, err := g.goLatest(ctx, name)
	if err != nil {
		return nil, err
	}
	return &Info{Name: name, Latest: latest, Versions: versions}, nil
}

// Download fetches the module archive (the zip the go command caches) of one
// version, checks it against the checksum database and returns its path. An
// empty version means the latest one. The archive is not extracted here.
func (g *goRegistry) Download(ctx context.Context, name, version, destDir string) (string, string, error) {
	name = strings.TrimSpace(name)
	if version == "" {
		latest, err := g.goLatest(ctx, name)
		if err != nil {
			return "", "", err
		}
		version = latest
	}
	if err := validateGoModule(name, version); err != nil {
		return "", "", err
	}
	if err := ensureDir(destDir); err != nil {
		return "", "", err
	}
	want, err := g.sumOf(ctx, name, version)
	if err != nil {
		return "", "", err
	}

	target := join(destDir, strings.ReplaceAll(name, "/", "-")+"@"+version+".zip")
	remote := g.proxy + "/" + escapeGoPath(name) + "/@v/" + escapeGoPath(version) + ".zip"
	if err := g.http.download(ctx, remote, target, nil); err != nil {
		return "", "", fmt.Errorf("go: download %s@%s: %w", name, version, err)
	}
	got, err := GoModuleHash(target, name, version)
	if err != nil {
		_ = os.Remove(target)
		return "", "", fmt.Errorf("go: read %s@%s: %w", name, version, err)
	}
	if got != want {
		_ = os.Remove(target)
		return "", "", fmt.Errorf("go: %s@%s failed its checksum check (archive %s, checksum database %s); it was not extracted: %w", name, version, got, want, ErrChecksum)
	}
	return target, version, nil
}

// sumOf returns the h1 hash of a module archive recorded by the checksum
// database.
//
// The signed tree note at the end of the answer is not verified here. The
// hash is taken over HTTPS from the database's own lookup endpoint, so a
// tampered archive is still refused; checking the note's signature against
// the published key is a follow-up.
func (g *goRegistry) sumOf(ctx context.Context, module, version string) (string, error) {
	return g.sumLine(ctx, module, version, false)
}

// sumLine returns the h1 hash the checksum database records for either the
// archive of a module version or its go.mod file.
func (g *goRegistry) sumLine(ctx context.Context, module, version string, goMod bool) (string, error) {
	want := version
	if goMod {
		want += "/go.mod"
	}
	endpoint := g.sum + "/lookup/" + escapeGoPath(module) + "@" + escapeGoPath(version)
	var body []byte
	err := g.http.get(ctx, endpoint, func(resp *http.Response) error {
		var err error
		body, err = io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		return err
	})
	if err != nil {
		return "", fmt.Errorf("go: checksum of %s@%s: %w", module, version, err)
	}
	for _, line := range strings.Split(string(body), "\n") {
		fields := strings.Fields(line)
		if len(fields) != 3 || fields[0] != module || fields[1] != want {
			continue
		}
		if strings.HasPrefix(fields[2], "h1:") {
			return fields[2], nil
		}
	}
	return "", fmt.Errorf("go: the checksum database has no h1 hash for %s@%s", module, version)
}

// GoModuleHash computes the h1 hash of a module archive, the value the go
// command writes to go.sum for a module zip. It is dirhash.HashZip with
// dirhash.Hash1: the SHA-256 of "<sha256 of entry>  <entry name>\n" lines,
// sorted by entry name. The names are the full zip entry names, including the
// "module@version/" prefix, exactly as the go command hashes them.
func GoModuleHash(path, module, version string) (string, error) {
	zr, err := zip.OpenReader(path)
	if err != nil {
		return "", fmt.Errorf("open module archive: %w", err)
	}
	defer zr.Close()
	if len(zr.File) > maxGoModuleFiles {
		return "", fmt.Errorf("module archive has too many files (%d)", len(zr.File))
	}
	prefix := module + "@" + version + "/"
	type entry struct {
		name string
		sum  []byte
	}
	entries := make([]entry, 0, len(zr.File))
	var total int64
	for _, f := range zr.File {
		if !strings.HasPrefix(f.Name, prefix) {
			return "", fmt.Errorf("module archive entry %q is outside %s", f.Name, prefix)
		}
		if strings.Contains(f.Name, "\\") || strings.Contains(f.Name, "\n") || hasDotDot(f.Name) {
			return "", fmt.Errorf("module archive entry %q is not a safe path", f.Name)
		}
		rc, err := f.Open()
		if err != nil {
			return "", err
		}
		h := sha256.New()
		n, err := io.Copy(h, io.LimitReader(rc, maxGoModuleBytes-total+1))
		rc.Close()
		if err != nil {
			return "", err
		}
		total += n
		if total > maxGoModuleBytes {
			return "", fmt.Errorf("module archive is larger than %d MB uncompressed", maxGoModuleBytes>>20)
		}
		entries = append(entries, entry{name: f.Name, sum: h.Sum(nil)})
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].name < entries[j].name })
	summary := sha256.New()
	for _, e := range entries {
		fmt.Fprintf(summary, "%s  %s\n", hex.EncodeToString(e.sum), e.name)
	}
	return "h1:" + base64.StdEncoding.EncodeToString(summary.Sum(nil)), nil
}

func jsonDecode(resp *http.Response, v any) error {
	return json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(v)
}

// hasDotDot reports whether a slash-separated path has a ".." element.
func hasDotDot(name string) bool {
	for _, part := range strings.Split(name, "/") {
		if part == ".." {
			return true
		}
	}
	return false
}
