package registry

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/tlmcguire/aisai/internal/gitsrc"
)

// DefaultComposerURL is Packagist's public package metadata endpoint.
const DefaultComposerURL = "https://packagist.org"

// ComposerOptions configures the Packagist package client.
type ComposerOptions struct {
	BaseURL   string
	UserAgent string
	Timeout   time.Duration
	Transport http.RoundTripper
}

// ComposerRelease is the runtime metadata of a published Packagist release.
type ComposerRelease struct {
	Version     string            `json:"version"`
	Normalized  string            `json:"version_normalized"`
	Description string            `json:"description"`
	Require     map[string]string `json:"require"`
	Dist        struct {
		Type string `json:"type"`
		URL  string `json:"url"`
		SHA1 string `json:"shasum"`
	} `json:"dist"`
	Source struct {
		Type      string `json:"type"`
		URL       string `json:"url"`
		Reference string `json:"reference"`
	} `json:"source"`
}

// ComposerCatalog is a registry that also exposes exact-release requirements
// for dependency analysis.
type ComposerCatalog interface {
	Registry
	ComposerReleases(ctx context.Context, name string) ([]ComposerRelease, error)
}

type composerRegistry struct {
	base   string
	client *httpClient
}

// NewComposer uses Packagist metadata and verified distribution files or
// commit-pinned Git source snapshots.
func NewComposer(opts ComposerOptions) (ComposerCatalog, error) {
	base := strings.TrimRight(strings.TrimSpace(opts.BaseURL), "/")
	if base == "" {
		base = DefaultComposerURL
	}
	u, err := url.Parse(base)
	if err != nil || u.Hostname() == "" || u.User != nil || u.Scheme != "https" || u.RawQuery != "" || u.Fragment != "" {
		return nil, errors.New("Packagist metadata endpoint must be an HTTPS origin without credentials")
	}
	client := newHTTP(opts.Timeout, opts.UserAgent)
	client.http.Transport = opts.Transport
	client.http.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if err := checkRedirect(req, via); err != nil {
			return err
		}
		if packagistURLHost(req.URL) == strings.ToLower(u.Hostname()) || composerDistributionURL(req.URL) {
			return nil
		}
		return errors.New("Packagist redirected to an unsupported host")
	}
	return &composerRegistry{base: base, client: client}, nil
}

func (*composerRegistry) ID() string    { return Composer }
func (*composerRegistry) Label() string { return "Packagist" }

var composerName = regexp.MustCompile(`^[a-z0-9]+(?:[_.-][a-z0-9]+)*/[a-z0-9]+(?:[_.-][a-z0-9]+)*$`)
var composerTag = regexp.MustCompile(`^[vV]?[0-9][A-Za-z0-9._+-]{0,99}$`)

// CanonicalComposerName accepts Packagist's vendor/name spelling.
func CanonicalComposerName(name string) (string, error) {
	name = strings.ToLower(strings.TrimSpace(name))
	if len(name) > 200 || !composerName.MatchString(name) {
		return "", errors.New("Packagist packages use vendor/name coordinates")
	}
	return name, nil
}

func (r *composerRegistry) Lookup(ctx context.Context, name string) (*Info, error) {
	name, err := CanonicalComposerName(name)
	if err != nil {
		return nil, err
	}
	releases, err := r.ComposerReleases(ctx, name)
	if err != nil {
		return nil, err
	}
	latest, err := SelectComposerRelease(releases, "")
	if err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	info := &Info{Name: name, Latest: latest.Version, Summary: latest.Description}
	for _, rel := range releases {
		info.Versions = append(info.Versions, rel.Version)
	}
	return info, nil
}

func (r *composerRegistry) ComposerReleases(ctx context.Context, name string) ([]ComposerRelease, error) {
	name, err := CanonicalComposerName(name)
	if err != nil {
		return nil, err
	}
	var result struct {
		Package struct {
			Name     string                     `json:"name"`
			Versions map[string]ComposerRelease `json:"versions"`
		} `json:"package"`
	}
	err = r.client.get(ctx, r.base+"/packages/"+name+".json", func(resp *http.Response) error {
		const maxMetadata = 16 << 20
		data, err := io.ReadAll(io.LimitReader(resp.Body, maxMetadata+1))
		if err != nil {
			return err
		}
		if len(data) > maxMetadata {
			return fmt.Errorf("Packagist metadata for %s exceeds %d MiB", name, maxMetadata>>20)
		}
		return json.Unmarshal(data, &result)
	})
	if err != nil {
		return nil, err
	}
	if !strings.EqualFold(result.Package.Name, name) {
		return nil, fmt.Errorf("Packagist metadata did not identify %s", name)
	}
	var releases []ComposerRelease
	for key, rel := range result.Package.Versions {
		if key != rel.Version || !composerTag.MatchString(rel.Version) || strings.HasSuffix(strings.ToLower(rel.Version), "-dev") {
			continue
		}
		releases = append(releases, rel)
	}
	sort.Slice(releases, func(i, j int) bool { return releases[i].Version < releases[j].Version })
	return releases, nil
}

// SelectComposerRelease resolves an exact tag or chooses the latest stable
// release. Ambiguous numeric aliases do not select a different source object.
func SelectComposerRelease(releases []ComposerRelease, requested string) (ComposerRelease, error) {
	if requested != "" {
		for _, rel := range releases {
			if rel.Version == requested {
				return rel, nil
			}
		}
	}
	var best ComposerRelease
	var bestVersion version
	wanted, exact := composerStableVersion(requested)
	ambiguous := false
	for _, rel := range releases {
		v, ok := composerStableVersion(rel.Version)
		if !ok || (requested != "" && (!exact || compare(v, wanted) != 0)) {
			continue
		}
		cmp := compare(v, bestVersion)
		if best.Version == "" || cmp > 0 {
			best, bestVersion, ambiguous = rel, v, false
		} else if cmp == 0 {
			ambiguous = true
		}
	}
	if best.Version == "" || ambiguous {
		return ComposerRelease{}, fmt.Errorf("no unambiguous Packagist release %q: %w", requested, ErrNotFound)
	}
	return best, nil
}

func (r *composerRegistry) Download(ctx context.Context, name, requested, destDir string) (string, string, error) {
	name, err := CanonicalComposerName(name)
	if err != nil {
		return "", "", err
	}
	releases, err := r.ComposerReleases(ctx, name)
	if err != nil {
		return "", "", err
	}
	rel, err := SelectComposerRelease(releases, requested)
	if err != nil {
		return "", "", fmt.Errorf("%s: %w", name, err)
	}
	if err := ensureDir(destDir); err != nil {
		return "", "", err
	}
	target := join(destDir, name+"-"+rel.Version+".zip")
	if rel.Dist.SHA1 != "" {
		err = r.downloadComposerDist(ctx, rel, target)
	} else {
		err = archiveComposerSource(ctx, rel, target)
	}
	if err != nil {
		return "", "", fmt.Errorf("%s %s: %w", name, rel.Version, err)
	}
	return target, rel.Version, nil
}

func (r *composerRegistry) downloadComposerDist(ctx context.Context, rel ComposerRelease, target string) error {
	u, err := url.Parse(rel.Dist.URL)
	if rel.Dist.Type != "zip" || err != nil || !composerDistributionURL(u) {
		return errors.New("Packagist distribution must be a ZIP on a supported HTTPS forge")
	}
	want, err := hex.DecodeString(rel.Dist.SHA1)
	if err != nil || len(want) != sha1.Size {
		return fmt.Errorf("invalid Packagist distribution checksum: %w", ErrChecksum)
	}
	hash := sha1.New()
	if err := r.client.download(ctx, u.String(), target, func(w io.Writer) io.Writer { return io.MultiWriter(w, hash) }); err != nil {
		return err
	}
	if !strings.EqualFold(hex.EncodeToString(hash.Sum(nil)), rel.Dist.SHA1) {
		_ = os.Remove(target)
		return fmt.Errorf("Packagist distribution failed its checksum check: %w", ErrChecksum)
	}
	return nil
}

func archiveComposerSource(ctx context.Context, rel ComposerRelease, target string) error {
	u, err := url.Parse(rel.Source.URL)
	if rel.Source.Type != "git" || err != nil || u.RawQuery != "" || u.Fragment != "" {
		return errors.New("there is no verified ZIP or supported Git source for this release")
	}
	switch packagistURLHost(u) {
	case "github.com", "gitlab.com", "bitbucket.org":
	default:
		return errors.New("there is no verified ZIP or supported Git source for this release")
	}
	if err := gitsrc.ArchiveCommit(ctx, u.String(), rel.Source.Reference, target, gitsrc.Options{MaxBytes: maxArchiveBytes}); err != nil {
		if errors.Is(err, gitsrc.ErrCommitMismatch) {
			return fmt.Errorf("Packagist source did not match its commit: %w", ErrChecksum)
		}
		return err
	}
	return nil
}

func packagistURLHost(u *url.URL) string {
	if u == nil || u.Scheme != "https" || u.User != nil || (u.Port() != "" && u.Port() != "443") {
		return ""
	}
	return strings.ToLower(u.Hostname())
}

func composerDistributionURL(u *url.URL) bool {
	switch packagistURLHost(u) {
	case "api.github.com", "codeload.github.com", "github.com", "gitlab.com", "bitbucket.org", "api.bitbucket.org":
		return true
	default:
		return false
	}
}
