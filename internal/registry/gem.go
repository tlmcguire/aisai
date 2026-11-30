package registry

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"regexp"
	"strings"
	"time"
)

// DefaultGemURL is the public RubyGems registry.
const DefaultGemURL = "https://rubygems.org"

// GemOptions configures the RubyGems registry client.
type GemOptions struct {
	BaseURL   string
	Timeout   time.Duration
	UserAgent string
	Transport http.RoundTripper
}

// GemRegistry fetches RubyGems release metadata and portable source gems.
type GemRegistry struct {
	base string
	http *httpClient
}

// NewGem returns a RubyGems client using HTTPS outside local test fixtures.
func NewGem(opts GemOptions) (*GemRegistry, error) {
	base := strings.TrimRight(strings.TrimSpace(opts.BaseURL), "/")
	if base == "" {
		base = DefaultGemURL
	}
	if err := RequireHTTPS(base); err != nil {
		return nil, err
	}
	client := newHTTP(opts.Timeout, opts.UserAgent)
	client.http.Transport = opts.Transport
	return &GemRegistry{base: base, http: client}, nil
}

// ID returns the PURL ecosystem used for gems.
func (r *GemRegistry) ID() string { return Gem }

// Label names the public package registry.
func (r *GemRegistry) Label() string { return "RubyGems" }

var gemName = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]*$`)

// GemRelease describes the exact portable artifact and its runtime requirements.
type GemRelease struct {
	Name     string   `json:"name"`
	Version  string   `json:"version"`
	Platform string   `json:"platform"`
	RubyABI  *string  `json:"ruby_abi"`
	Summary  string   `json:"summary"`
	Homepage string   `json:"homepage_uri"`
	Licenses []string `json:"licenses"`
	SHA256   string   `json:"sha"`
	Yanked   bool     `json:"yanked"`
	Deps     struct {
		Runtime []struct {
			Name         string `json:"name"`
			Requirements string `json:"requirements"`
		} `json:"runtime"`
	} `json:"dependencies"`
}

// Lookup lists portable file releases, preferring a stable version for the
// default. Platform binaries and ABI-specific gems have different identities.
func (r *GemRegistry) Lookup(ctx context.Context, name string) (*Info, error) {
	name = strings.TrimSpace(name)
	if !gemName.MatchString(name) {
		return nil, fmt.Errorf("rubygems: invalid gem name %q", name)
	}
	var releases []struct {
		Number     string  `json:"number"`
		Summary    string  `json:"summary"`
		Platform   string  `json:"platform"`
		RubyABI    *string `json:"ruby_abi"`
		Prerelease bool    `json:"prerelease"`
		Yanked     bool    `json:"yanked"`
	}
	if err := r.readJSON(ctx, "/api/v1/versions/"+name+".json", &releases); err != nil {
		return nil, fmt.Errorf("rubygems: versions of %s: %w", name, err)
	}
	info := &Info{Name: name}
	seen := map[string]bool{}
	var preview, previewSummary string
	for _, release := range releases {
		if release.Platform != "ruby" || release.RubyABI != nil || release.Yanked || seen[release.Number] || !gemVersionPattern.MatchString(release.Number) {
			continue
		}
		seen[release.Number] = true
		info.Versions = append(info.Versions, release.Number)
		if release.Prerelease || gemPrerelease(release.Number) {
			if preview == "" || compareGemVersions(release.Number, preview) > 0 {
				preview, previewSummary = release.Number, release.Summary
			}
		} else if info.Latest == "" || compareGemVersions(release.Number, info.Latest) > 0 {
			info.Latest, info.Summary = release.Number, release.Summary
		}
	}
	if info.Latest == "" {
		info.Latest, info.Summary = preview, previewSummary
	}
	if info.Latest == "" {
		return nil, fmt.Errorf("rubygems: %s has no portable ruby-platform releases: %w", name, ErrNotFound)
	}
	return info, nil
}

// Release returns metadata for the exact portable release requested.
func (r *GemRegistry) Release(ctx context.Context, name, version string) (*GemRelease, error) {
	if !gemName.MatchString(name) || !gemVersionPattern.MatchString(version) {
		return nil, fmt.Errorf("rubygems: invalid gem release %q@%q", name, version)
	}
	var release GemRelease
	endpoint := "/api/v2/rubygems/" + name + "/versions/" + version + ".json?platform=ruby"
	if err := r.readJSON(ctx, endpoint, &release); err != nil {
		return nil, fmt.Errorf("rubygems: metadata for %s@%s: %w", name, version, err)
	}
	if release.Name != name || release.Version != version || release.Platform != "ruby" || release.RubyABI != nil || release.Yanked {
		return nil, fmt.Errorf("rubygems: %s@%s has no matching portable release: %w", name, version, ErrNotFound)
	}
	return &release, nil
}

// Download verifies the registry's SHA-256 before returning a gem archive.
func (r *GemRegistry) Download(ctx context.Context, name, version, destDir string) (string, string, error) {
	name = strings.TrimSpace(name)
	if version == "" {
		info, err := r.Lookup(ctx, name)
		if err != nil {
			return "", "", err
		}
		version = info.Latest
	}
	release, err := r.Release(ctx, name, version)
	if err != nil {
		return "", "", err
	}
	want, err := hex.DecodeString(release.SHA256)
	if err != nil || len(want) != sha256.Size {
		return "", "", fmt.Errorf("rubygems: missing or invalid SHA-256 for %s@%s: %w", name, version, ErrChecksum)
	}
	if err := ensureDir(destDir); err != nil {
		return "", "", err
	}
	// The file URL comes from the configured registry, independent of any
	// URL or path embedded in the package's metadata.
	filename := name + "-" + version + ".gem"
	target := join(destDir, filename)
	digest := sha256.New()
	if err := r.http.download(ctx, r.base+"/gems/"+filename, target, func(out io.Writer) io.Writer {
		return io.MultiWriter(out, digest)
	}); err != nil {
		return "", "", fmt.Errorf("rubygems: download %s@%s: %w", name, version, err)
	}
	if !bytes.Equal(want, digest.Sum(nil)) {
		_ = os.Remove(target)
		return "", "", fmt.Errorf("rubygems: %s@%s failed its SHA-256 check: %w", name, version, ErrChecksum)
	}
	return target, version, nil
}

func (r *GemRegistry) readJSON(ctx context.Context, path string, target any) error {
	return r.http.get(ctx, r.base+path, func(resp *http.Response) error {
		const limit = 8 << 20
		data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
		if err != nil {
			return err
		}
		if len(data) > limit {
			return fmt.Errorf("metadata exceeds %d bytes", limit)
		}
		return json.Unmarshal(data, target)
	})
}
