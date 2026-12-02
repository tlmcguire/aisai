package registry

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/tlmcguire/aisai/internal/pypi"
)

// Release is one published version as an index records it.
type Release struct {
	Version   string
	Published time.Time // zero when the index gives no timestamp for it
	Yanked    bool      // marked yanked (crates.io, PyPI) at the time of the lookup
	// Removed is set when the index still dates a version it no longer
	// serves. Such a version can be resolved for a historical tree but cannot
	// be downloaded.
	Removed bool
}

// Historian is implemented by the registries that can say when each version
// was published. A registry that cannot is not an error for the audit: it
// falls back to the current tree and says so.
type Historian interface {
	Timeline(ctx context.Context, name string) ([]Release, error)
	Requirements(ctx context.Context, name, version string) ([]Req, []string, error)
}

// Req is one dependency requirement: a package name and a version range in
// the ecosystem's own syntax.
type Req struct {
	Name string
	Spec string
}

// ErrNoTimestamps means a registry gave no usable publication dates, so a
// historical tree cannot be built from it.
var ErrNoTimestamps = errors.New("registry gave no release timestamps")

// npmTimeline reads the "time" object of a packument. Entries that are not
// versions ("created", "modified") are skipped. A version that is dated but no
// longer listed in the packument was unpublished and is marked Removed.
func (n *npmRegistry) Timeline(ctx context.Context, name string) ([]Release, error) {
	doc, err := n.packument(ctx, name)
	if err != nil {
		return nil, err
	}
	var out []Release
	for v, raw := range doc.Time {
		if v == "created" || v == "modified" {
			continue
		}
		t, err := time.Parse(time.RFC3339Nano, raw)
		if err != nil {
			continue
		}
		_, listed := doc.Versions[v]
		out = append(out, Release{Version: v, Published: t, Removed: !listed})
	}
	return out, nil
}

// Requirements returns the runtime dependencies of one npm version. Optional
// and peer dependencies are not installed by default for a plain install, so
// they are left out and named in the notes.
func (n *npmRegistry) Requirements(ctx context.Context, name, version string) ([]Req, []string, error) {
	doc, err := n.packument(ctx, name)
	if err != nil {
		return nil, nil, err
	}
	v, ok := doc.Versions[version]
	if !ok {
		return nil, nil, fmt.Errorf("npm: %s@%s: %w", name, version, ErrNotFound)
	}
	var out []Req
	for dep, spec := range v.Dependencies {
		out = append(out, Req{Name: dep, Spec: spec})
	}
	var notes []string
	for dep := range v.PeerDependencies {
		notes = append(notes, "peer dependency "+dep+" not installed")
	}
	for dep := range v.OptionalDependencies {
		notes = append(notes, "optional dependency "+dep+" not installed")
	}
	return out, notes, nil
}

// Timeline lists the crates.io versions with their creation time and yank
// flag. A yanked version stays in the list: it was installable before the
// cutoff, and the yank date is not part of the API, so the historical tree
// uses it and marks it.
func (c *cratesRegistry) Timeline(ctx context.Context, name string) ([]Release, error) {
	var doc struct {
		Versions []struct {
			Num       string `json:"num"`
			CreatedAt string `json:"created_at"`
			Yanked    bool   `json:"yanked"`
		} `json:"versions"`
	}
	endpoint := c.base + "/api/v1/crates/" + url.PathEscape(strings.TrimSpace(name)) + "/versions"
	err := c.http.get(ctx, endpoint, func(resp *http.Response) error {
		return json.NewDecoder(io.LimitReader(resp.Body, 64<<20)).Decode(&doc)
	})
	if err != nil {
		return nil, fmt.Errorf("crates.io: %w", err)
	}
	out := make([]Release, 0, len(doc.Versions))
	for _, v := range doc.Versions {
		rel := Release{Version: v.Num, Yanked: v.Yanked}
		if t, err := time.Parse(time.RFC3339Nano, v.CreatedAt); err == nil {
			rel.Published = t
		}
		out = append(out, rel)
	}
	return out, nil
}

// Requirements returns the normal dependencies of one crate version. Optional
// dependencies are enabled only by features and dev or build dependencies are
// not part of the tree, so they are named in the notes instead.
func (c *cratesRegistry) Requirements(ctx context.Context, name, version string) ([]Req, []string, error) {
	var doc struct {
		Dependencies []struct {
			Crate    string `json:"crate_id"`
			Req      string `json:"req"`
			Kind     string `json:"kind"`
			Optional bool   `json:"optional"`
		} `json:"dependencies"`
	}
	endpoint := c.base + "/api/v1/crates/" + url.PathEscape(strings.TrimSpace(name)) + "/" + url.PathEscape(version) + "/dependencies"
	err := c.http.get(ctx, endpoint, func(resp *http.Response) error {
		return json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(&doc)
	})
	if err != nil {
		return nil, nil, fmt.Errorf("crates.io: %w", err)
	}
	var out []Req
	var notes []string
	for _, d := range doc.Dependencies {
		switch {
		case d.Kind != "" && d.Kind != "normal":
			notes = append(notes, d.Kind+" dependency "+d.Crate+" not included")
		case d.Optional:
			notes = append(notes, "optional dependency "+d.Crate+" not included (no features enabled)")
		default:
			out = append(out, Req{Name: d.Crate, Spec: d.Req})
		}
	}
	return out, notes, nil
}

// Timeline reads the upload time of each PyPI release.
func (p *pypiRegistry) Timeline(ctx context.Context, name string) ([]Release, error) {
	times, err := p.c.ReleaseTimes(ctx, name)
	if err != nil {
		return nil, pypiHistoryError(err)
	}
	out := make([]Release, 0, len(times))
	for v, rt := range times {
		out = append(out, Release{Version: v, Published: rt.Published, Yanked: rt.Yanked})
	}
	return out, nil
}

var (
	// requiresLine matches "name[extras] (spec)" or "name spec" with an
	// optional environment marker after ";".
	requiresLine = regexp.MustCompile(`^\s*([A-Za-z0-9][A-Za-z0-9._-]*)\s*(?:\[[^\]]*\])?\s*(?:\(([^)]*)\)|([<>=!~][^;]*))?\s*(;.*)?$`)
)

// Requirements parses the requires_dist of one PyPI release. Requirements
// that only apply to an extra are skipped; other environment markers are
// ignored, which the notes say.
func (p *pypiRegistry) Requirements(ctx context.Context, name, version string) ([]Req, []string, error) {
	lines, err := p.c.RequiresDist(ctx, name, version)
	if err != nil {
		return nil, nil, pypiHistoryError(err)
	}
	var out []Req
	var notes []string
	for _, line := range lines {
		m := requiresLine.FindStringSubmatch(line)
		if m == nil {
			notes = append(notes, "unparsed requirement: "+line)
			continue
		}
		marker := m[4]
		if strings.Contains(marker, "extra") {
			continue
		}
		spec := strings.TrimSpace(m[2])
		if spec == "" {
			spec = strings.TrimSpace(m[3])
		}
		if marker != "" {
			notes = append(notes, "environment marker ignored for "+m[1]+": "+strings.TrimSpace(strings.TrimPrefix(marker, ";")))
		}
		out = append(out, Req{Name: m[1], Spec: spec})
	}
	return out, notes, nil
}

func pypiHistoryError(err error) error {
	if errors.Is(err, pypi.ErrNotFound) {
		return fmt.Errorf("%w: %w", ErrNotFound, err)
	}
	return err
}
