package registry

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"time"
)

// StrategyGo names the rule a Go historical tree used: minimal version
// selection over the go.mod files of the reached modules.
const StrategyGo = "go-mvs-from-go-mod"

// maxGoTimelineVersions bounds the versions Timeline reads one by one.
const maxGoTimelineVersions = 1000

// VersionDater is implemented by a registry that can date one version. The Go
// resolver needs the date of each selected version, not the whole timeline.
type VersionDater interface {
	VersionTime(ctx context.Context, name, version string) (time.Time, error)
}

// VersionTime reads the publication time of one module version from the
// proxy's .info file.
func (g *goRegistry) VersionTime(ctx context.Context, name, version string) (time.Time, error) {
	if err := validateGoModule(name, version); err != nil {
		return time.Time{}, err
	}
	var doc struct {
		Version string    `json:"Version"`
		Time    time.Time `json:"Time"`
	}
	endpoint := g.proxy + "/" + escapeGoPath(name) + "/@v/" + escapeGoPath(version) + ".info"
	err := g.http.get(ctx, endpoint, func(resp *http.Response) error {
		return jsonDecode(resp, &doc)
	})
	if err != nil {
		return time.Time{}, fmt.Errorf("go: time of %s@%s: %w", name, version, err)
	}
	if doc.Time.IsZero() {
		return time.Time{}, fmt.Errorf("go: the proxy gives no time for %s@%s: %w", name, version, ErrNoTimestamps)
	}
	return doc.Time, nil
}

// Timeline lists every version of a module with its publication time. It reads
// one .info file per version, so it is capped at maxGoTimelineVersions.
func (g *goRegistry) Timeline(ctx context.Context, name string) ([]Release, error) {
	name = strings.TrimSpace(name)
	versions, err := g.goList(ctx, name)
	if err != nil {
		return nil, err
	}
	if len(versions) > maxGoTimelineVersions {
		return nil, fmt.Errorf("go: %s has %d versions; the timeline is limited to %d", name, len(versions), maxGoTimelineVersions)
	}
	out := make([]Release, 0, len(versions))
	for _, v := range versions {
		t, err := g.VersionTime(ctx, name, v)
		if err != nil {
			return nil, err
		}
		out = append(out, Release{Version: v, Published: t})
	}
	return out, nil
}

// Requirements returns the requirements of one module version, read from its
// go.mod. The go.mod file is checked against the sum database first, because
// it decides which versions a build pulls in.
//
// Replace and exclude directives in a dependency's go.mod are ignored, as the
// go command ignores them: only the main module's replace and exclude apply.
// The notes say which were ignored.
func (g *goRegistry) Requirements(ctx context.Context, name, version string) ([]Req, []string, error) {
	data, err := g.ModuleManifest(ctx, name, version)
	if err != nil {
		return nil, nil, err
	}
	reqs, notes := parseGoModRequires(string(data))
	for i, n := range notes {
		notes[i] = fmt.Sprintf("go.mod of %s@%s: %s", name, version, n)
	}
	return reqs, notes, nil
}

// ModuleManifest downloads the go.mod of one module version and checks it against
// the checksum database.
func (g *goRegistry) ModuleManifest(ctx context.Context, name, version string) ([]byte, error) {
	if err := validateGoModule(name, version); err != nil {
		return nil, err
	}
	want, err := g.sumLine(ctx, name, version, true)
	if err != nil {
		return nil, err
	}
	var body []byte
	endpoint := g.proxy + "/" + escapeGoPath(name) + "/@v/" + escapeGoPath(version) + ".mod"
	err = g.http.get(ctx, endpoint, func(resp *http.Response) error {
		var err error
		body, err = io.ReadAll(io.LimitReader(resp.Body, 4<<20))
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("go: go.mod of %s@%s: %w", name, version, err)
	}
	if got := GoModFileHash(body); got != want {
		return nil, fmt.Errorf("go: go.mod of %s@%s failed its checksum check (got %s, checksum database %s): %w", name, version, got, want, ErrChecksum)
	}
	return body, nil
}

// GoModFileHash is the h1 hash of a go.mod file, the value go.sum records for
// "<module> <version>/go.mod": dirhash.Hash1 over a single file named go.mod.
func GoModFileHash(content []byte) string {
	fileSum := sha256.Sum256(content)
	summary := sha256.Sum256([]byte(hex.EncodeToString(fileSum[:]) + "  go.mod\n"))
	return "h1:" + base64.StdEncoding.EncodeToString(summary[:])
}

// parseGoModRequires reads the require directives of a go.mod file, in both
// the single-line and the block form. Replace, exclude and retract directives
// are not part of the requirement list; a replace or exclude is noted.
func parseGoModRequires(text string) ([]Req, []string) {
	var reqs []Req
	var notes []string
	block := ""
	sc := bufio.NewScanner(strings.NewReader(text))
	for sc.Scan() {
		line := sc.Text()
		if i := strings.Index(line, "//"); i >= 0 {
			line = line[:i]
		}
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if block != "" {
			if line == ")" {
				block = ""
				continue
			}
			applyGoDirective(block, line, &reqs, &notes)
			continue
		}
		verb, rest, _ := strings.Cut(line, " ")
		rest = strings.TrimSpace(rest)
		if rest == "(" {
			block = verb
			continue
		}
		applyGoDirective(verb, rest, &reqs, &notes)
	}
	return reqs, notes
}

// applyGoDirective handles one line of a go.mod file, given its verb (or the
// enclosing block) and the rest of the line.
func applyGoDirective(verb, rest string, reqs *[]Req, notes *[]string) {
	switch verb {
	case "require":
		fields := strings.Fields(rest)
		if len(fields) != 2 || !goModulePattern.MatchString(fields[0]) || !goVersionPattern.MatchString(fields[1]) {
			*notes = append(*notes, "unparsed require: "+rest)
			return
		}
		*reqs = append(*reqs, Req{Name: fields[0], Spec: fields[1]})
	case "replace", "exclude":
		*notes = append(*notes, verb+" directive ignored: "+rest)
	}
}

// resolveGoAt resolves a Go module graph by minimal version selection, the
// rule the go command uses. The graph is the set of module versions reached
// from the roots through go.mod requirements; each module is selected at the
// highest version any reached requirement names.
//
// A Go build never picks versions by date, so the cutoff does not change the
// graph. It changes the notes: a selected version published after the cutoff
// could not have been fetched by a build at that date, and is named as such.
func resolveGoAt(ctx context.Context, h Historian, roots []Req, cutoff time.Time, maxNodes int) (*HistoricalTree, error) {
	dater, ok := h.(VersionDater)
	if !ok {
		return nil, fmt.Errorf("go: %w", ErrNoTimestamps)
	}
	tree := &HistoricalTree{Ecosystem: Go, Cutoff: cutoff, Strategy: StrategyGo}

	type pair struct{ name, version string }
	type reach struct {
		parent string // name@version of the first requirer that named this version
	}
	reached := map[pair]reach{}
	requirers := map[string]int{} // module -> number of requirements naming it
	var order []pair

	queue := make([]pair, 0, len(roots))
	for _, r := range roots {
		p := pair{r.Name, r.Spec}
		requirers[r.Name]++
		if _, seen := reached[p]; !seen {
			reached[p] = reach{}
			order = append(order, p)
			queue = append(queue, p)
		}
	}
	for len(queue) > 0 {
		if len(reached) >= maxNodes {
			tree.Notes = append(tree.Notes, fmt.Sprintf("stopped after %d module versions (limit)", maxNodes))
			break
		}
		cur := queue[0]
		queue = queue[1:]
		reqs, notes, err := h.Requirements(ctx, cur.name, cur.version)
		if err != nil {
			return nil, fmt.Errorf("%s@%s requirements: %w", cur.name, cur.version, err)
		}
		for _, n := range notes {
			tree.Notes = append(tree.Notes, n)
		}
		for _, r := range reqs {
			requirers[r.Name]++
			p := pair{r.Name, r.Spec}
			if _, seen := reached[p]; seen {
				continue
			}
			reached[p] = reach{parent: cur.name + "@" + cur.version}
			order = append(order, p)
			queue = append(queue, p)
		}
	}

	// Select the highest reached version of each module.
	selected := map[string]pair{}
	for _, p := range order {
		cur, ok := selected[p.name]
		if !ok {
			selected[p.name] = p
			continue
		}
		pv, okp := parseVersion(p.version)
		cv, okc := parseVersion(cur.version)
		if okp && okc && compare(pv, cv) > 0 {
			selected[p.name] = p
		}
	}

	names := make([]string, 0, len(selected))
	for n := range selected {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		p := selected[n]
		published, err := dater.VersionTime(ctx, p.name, p.version)
		if err != nil {
			tree.Notes = append(tree.Notes, fmt.Sprintf("%s@%s: publication time unknown: %v", p.name, p.version, err))
		} else if published.After(cutoff) {
			tree.Notes = append(tree.Notes, fmt.Sprintf("%s@%s was published %s, after the cutoff; a build at that date could not have fetched it",
				p.name, p.version, published.Format("2006-01-02")))
		}
		tree.Nodes = append(tree.Nodes, HistoricalNode{
			Name:        p.name,
			Version:     p.version,
			Ecosystem:   Go,
			Requirement: p.version,
			Parent:      reached[p].parent,
			Candidates:  requirers[p.name],
			Reason: fmt.Sprintf("minimal version selection: the highest of the %d requirement(s) naming %s",
				requirers[p.name], p.name),
		})
	}
	return tree, nil
}
