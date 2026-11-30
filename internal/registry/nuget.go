package registry

import (
	"bytes"
	"context"
	"crypto/sha512"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

// DefaultNuGetURL is nuget.org's public v3 service index.
const DefaultNuGetURL = "https://api.nuget.org/v3/index.json"

// NuGetOptions configures the public NuGet client.
type NuGetOptions struct {
	IndexURL  string
	Timeout   time.Duration
	UserAgent string
	Transport http.RoundTripper
}

// NuGetRegistry reads package metadata and verified archives from nuget.org.
type NuGetRegistry struct {
	index *url.URL
	http  *httpClient
	mu    sync.Mutex
	base  nugetResources
}

type nugetResources struct{ content, registration string }

// NewNuGet returns a client for the NuGet v3 package service.
func NewNuGet(opts NuGetOptions) (*NuGetRegistry, error) {
	if opts.IndexURL == "" {
		opts.IndexURL = DefaultNuGetURL
	}
	index, err := url.Parse(opts.IndexURL)
	if err != nil || index.Hostname() == "" || index.User != nil || index.Fragment != "" {
		return nil, fmt.Errorf("nuget: invalid service index URL")
	}
	if err := RequireHTTPS(index.String()); err != nil {
		return nil, err
	}
	client := newHTTP(opts.Timeout, opts.UserAgent)
	client.http.Transport = opts.Transport
	r := &NuGetRegistry{index: index, http: client}
	client.http.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if err := checkRedirect(req, via); err != nil {
			return err
		}
		return r.checkEndpoint(req.URL.String())
	}
	return r, nil
}

// ID returns the NuGet ecosystem identifier.
func (r *NuGetRegistry) ID() string { return NuGet }

// Label returns the display name of this registry.
func (r *NuGetRegistry) Label() string { return "NuGet" }

var nugetName = regexp.MustCompile(`^[A-Za-z0-9_]+(?:[.-][A-Za-z0-9_]+)*$`)

func normalizeNuGetName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if len(name) > 100 || !nugetName.MatchString(name) {
		return "", fmt.Errorf("nuget: invalid package ID %q", name)
	}
	return strings.ToLower(name), nil
}

func (r *NuGetRegistry) checkEndpoint(raw string) error {
	endpoint, err := url.Parse(raw)
	if err != nil || endpoint.User != nil || !strings.EqualFold(endpoint.Host, r.index.Host) || endpoint.Scheme != r.index.Scheme {
		return fmt.Errorf("nuget: registry links must stay on the service index origin")
	}
	return nil
}

func (r *NuGetRegistry) readJSON(ctx context.Context, endpoint string, value any) error {
	if err := r.checkEndpoint(endpoint); err != nil {
		return err
	}
	return r.http.get(ctx, endpoint, func(resp *http.Response) error {
		dec := json.NewDecoder(io.LimitReader(resp.Body, 8<<20))
		return dec.Decode(value)
	})
}

func (r *NuGetRegistry) resources(ctx context.Context) (nugetResources, error) {
	r.mu.Lock()
	base := r.base
	r.mu.Unlock()
	if base.content != "" {
		return base, nil
	}
	var service struct {
		Resources []struct {
			URL  string `json:"@id"`
			Type string `json:"@type"`
		} `json:"resources"`
	}
	if err := r.readJSON(ctx, r.index.String(), &service); err != nil {
		return base, err
	}
	for _, resource := range service.Resources {
		if r.checkEndpoint(resource.URL) != nil {
			continue
		}
		endpoint, _ := url.Parse(resource.URL)
		if endpoint.RawQuery != "" || endpoint.Fragment != "" {
			continue
		}
		switch resource.Type {
		case "PackageBaseAddress/3.0.0":
			base.content = strings.TrimRight(resource.URL, "/")
		case "RegistrationsBaseUrl/3.6.0":
			base.registration = strings.TrimRight(resource.URL, "/")
		}
	}
	if base.content == "" || base.registration == "" {
		return nugetResources{}, fmt.Errorf("nuget: required v3 resources were missing from the service index")
	}
	r.mu.Lock()
	r.base = base
	r.mu.Unlock()
	return base, nil
}

type nugetCatalogEntry struct {
	URL              string `json:"@id"`
	ID               string `json:"id"`
	Version          string `json:"version"`
	Listed           *bool  `json:"listed"`
	Summary          string `json:"summary"`
	Description      string `json:"description"`
	DependencyGroups []struct {
		Dependencies []struct {
			ID    string `json:"id"`
			Range string `json:"range"`
		} `json:"dependencies"`
	} `json:"dependencyGroups"`
}

type nugetRegistrationPage struct {
	URL   string `json:"@id"`
	Lower string `json:"lower"`
	Upper string `json:"upper"`
	Items []struct {
		Catalog nugetCatalogEntry `json:"catalogEntry"`
	} `json:"items"`
}

func (r *NuGetRegistry) registrations(ctx context.Context, name, version string) ([]nugetCatalogEntry, error) {
	base, err := r.resources(ctx)
	if err != nil {
		return nil, err
	}
	var index struct {
		Items []nugetRegistrationPage `json:"items"`
	}
	if err := r.readJSON(ctx, base.registration+"/"+name+"/index.json", &index); err != nil {
		return nil, err
	}
	if len(index.Items) > 128 {
		return nil, fmt.Errorf("nuget: registration page count exceeds limit")
	}
	var entries []nugetCatalogEntry
	for _, page := range index.Items {
		if version != "" && page.Lower != "" && page.Upper != "" {
			lower, lerr := CanonicalNuGetVersion(page.Lower)
			upper, uerr := CanonicalNuGetVersion(page.Upper)
			if lerr == nil && uerr == nil && (compareNuGet(version, lower) < 0 || compareNuGet(version, upper) > 0) {
				continue
			}
		}
		if page.Items == nil {
			if err := r.readJSON(ctx, page.URL, &page); err != nil {
				return nil, err
			}
		}
		for _, item := range page.Items {
			entry := item.Catalog
			if !strings.EqualFold(entry.ID, name) {
				continue
			}
			entry.Version, err = CanonicalNuGetVersion(entry.Version)
			if err == nil && (version == "" || version == entry.Version) {
				entries = append(entries, entry)
			}
		}
	}
	if len(entries) == 0 {
		return nil, fmt.Errorf("nuget: %s %s: %w", name, version, ErrNotFound)
	}
	return entries, nil
}

// Lookup returns published, listed package versions, preferring a stable latest version.
func (r *NuGetRegistry) Lookup(ctx context.Context, name string) (*Info, error) {
	name, err := normalizeNuGetName(name)
	if err != nil {
		return nil, err
	}
	entries, err := r.registrations(ctx, name, "")
	if err != nil {
		return nil, err
	}
	sort.SliceStable(entries, func(i, j int) bool {
		return compareNuGet(entries[i].Version, entries[j].Version) > 0
	})
	info := &Info{Name: name}
	seen := map[string]bool{}
	for _, entry := range entries {
		if entry.Listed != nil && !*entry.Listed || seen[entry.Version] {
			continue
		}
		seen[entry.Version] = true
		info.Versions = append(info.Versions, entry.Version)
		if info.Latest == "" || strings.Contains(info.Latest, "-") && !strings.Contains(entry.Version, "-") {
			info.Latest = entry.Version
			info.Summary = entry.Summary
			if info.Summary == "" {
				info.Summary = entry.Description
			}
		}
	}
	if info.Latest == "" {
		return nil, fmt.Errorf("nuget: %s has no listed release: %w", name, ErrNotFound)
	}
	return info, nil
}

// Download fetches the NUPKG after checking its identity and SHA-512 against
// nuget.org's catalog. The downloaded package is never executed.
func (r *NuGetRegistry) Download(ctx context.Context, name, version, destDir string) (string, string, error) {
	name, err := normalizeNuGetName(name)
	if err != nil {
		return "", "", err
	}
	if version == "" {
		info, err := r.Lookup(ctx, name)
		if err != nil {
			return "", "", err
		}
		version = info.Latest
	}
	version, err = CanonicalNuGetVersion(version)
	if err != nil {
		return "", "", err
	}
	entries, err := r.registrations(ctx, name, version)
	if err != nil {
		return "", "", err
	}
	var catalog struct {
		ID        string `json:"id"`
		Version   string `json:"version"`
		Hash      string `json:"packageHash"`
		Algorithm string `json:"packageHashAlgorithm"`
	}
	if err := r.readJSON(ctx, entries[0].URL, &catalog); err != nil {
		return "", "", fmt.Errorf("nuget: read catalog for %s@%s: %w", name, version, err)
	}
	catalogVersion, _ := CanonicalNuGetVersion(catalog.Version)
	expected, hashErr := base64.StdEncoding.Strict().DecodeString(catalog.Hash)
	if !strings.EqualFold(catalog.ID, name) || catalogVersion != version || !strings.EqualFold(catalog.Algorithm, "SHA512") || hashErr != nil || len(expected) != sha512.Size {
		return "", "", fmt.Errorf("nuget: invalid catalog identity or SHA-512 for %s@%s: %w", name, version, ErrChecksum)
	}
	if err := ensureDir(destDir); err != nil {
		return "", "", err
	}
	base, err := r.resources(ctx)
	if err != nil {
		return "", "", err
	}
	filename := name + "." + version + ".nupkg"
	target := join(destDir, filename)
	digest := sha512.New()
	if err := r.http.download(ctx, base.content+"/"+name+"/"+version+"/"+filename, target, func(out io.Writer) io.Writer {
		return io.MultiWriter(out, digest)
	}); err != nil {
		return "", "", err
	}
	if !bytes.Equal(digest.Sum(nil), expected) {
		_ = os.Remove(target)
		return "", "", fmt.Errorf("nuget: %s@%s failed its SHA-512 check: %w", name, version, ErrChecksum)
	}
	return target, version, nil
}
