package registry

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"time"
)

// Strategy names the rule a historical resolution used, for the graph header
// and for each node's explanation.
const (
	StrategyNPM   = "npm-range-at-date"
	StrategyCargo = "cargo-req-at-date"
	StrategyPyPI  = "pypi-exclude-newer"
)

// HistoricalNode is one package in a historical tree and why its version was
// chosen.
type HistoricalNode struct {
	Name        string
	Version     string
	Ecosystem   string
	Requirement string // the range that selected it, empty for a root
	Parent      string // name@version of the requirer, empty for a root
	Candidates  int    // releases that were published by the cutoff and matched
	Yanked      bool
	Removed     bool
	Reason      string
}

// HistoricalTree is the dependency tree as it would have resolved at Cutoff.
type HistoricalTree struct {
	Ecosystem string
	Cutoff    time.Time
	Strategy  string
	Nodes     []HistoricalNode
	// Notes name what the resolution ignored: optional and peer dependencies,
	// environment markers, and requirements that conflicted with a version
	// already chosen.
	Notes []string
}

// preReleaseSpec reports whether a requirement names a pre-release on purpose.
// Pre-releases are otherwise never chosen, as an install at a date does not
// pick one unless it is asked for.
var preReleaseSpec = regexp.MustCompile(`\d(a|b|rc|alpha|beta|dev|-)`)

// ResolveAt resolves roots and their transitive requirements as they would
// have resolved on the cutoff date. The function never mixes timelines: every
// choice uses only the releases the index dated at or before the cutoff.
//
// It returns ErrNoTimestamps when the registry dates no release, so the caller
// can fall back to the current tree and say so.
func ResolveAt(ctx context.Context, h Historian, ecosystem string, roots []Req, cutoff time.Time, maxNodes int) (*HistoricalTree, error) {
	if maxNodes <= 0 {
		maxNodes = 2000
	}
	if ecosystem == Go {
		return resolveGoAt(ctx, h, roots, cutoff, maxNodes)
	}
	tree := &HistoricalTree{Ecosystem: ecosystem, Cutoff: cutoff, Strategy: strategyFor(ecosystem)}
	match := matcherFor(ecosystem)

	timelines := map[string][]Release{}
	timeline := func(name string) ([]Release, error) {
		if rel, ok := timelines[name]; ok {
			return rel, nil
		}
		rel, err := h.Timeline(ctx, name)
		if err != nil {
			return nil, err
		}
		dated := false
		for _, r := range rel {
			if !r.Published.IsZero() {
				dated = true
				break
			}
		}
		if !dated {
			return nil, fmt.Errorf("%s: %w", name, ErrNoTimestamps)
		}
		timelines[name] = rel
		return rel, nil
	}

	// chosen maps a package to the version the tree already uses for it.
	chosen := map[string]string{}
	type item struct {
		req    Req
		parent string
	}
	queue := make([]item, 0, len(roots))
	for _, r := range roots {
		queue = append(queue, item{req: r})
	}

	for len(queue) > 0 {
		if len(tree.Nodes) >= maxNodes {
			tree.Notes = append(tree.Notes, fmt.Sprintf("stopped after %d packages (limit)", maxNodes))
			break
		}
		cur := queue[0]
		queue = queue[1:]

		if have, ok := chosen[cur.req.Name]; ok {
			if !match(have, cur.req.Spec) {
				tree.Notes = append(tree.Notes, fmt.Sprintf("%s requires %s, which conflicts with %s already chosen", cur.parent, cur.req.Spec, have))
			}
			continue
		}

		rel, err := timeline(cur.req.Name)
		if err != nil {
			return nil, err
		}
		pick, candidates := pickAt(rel, cur.req.Spec, cutoff, match, ecosystem == Crate)
		if pick == nil {
			tree.Notes = append(tree.Notes, fmt.Sprintf("no release of %s published by %s matches %q", cur.req.Name, cutoff.Format("2006-01-02"), cur.req.Spec))
			continue
		}
		chosen[cur.req.Name] = pick.Version
		node := HistoricalNode{
			Name:        cur.req.Name,
			Version:     pick.Version,
			Ecosystem:   ecosystem,
			Requirement: cur.req.Spec,
			Parent:      cur.parent,
			Candidates:  candidates,
			Yanked:      pick.Yanked,
			Removed:     pick.Removed,
			Reason:      reasonFor(pick, candidates, cutoff),
		}
		if ecosystem == Crate && !pick.Yanked {
			node.Reason += "; highest currently non-yanked candidate"
		}
		tree.Nodes = append(tree.Nodes, node)

		reqs, notes, err := h.Requirements(ctx, cur.req.Name, pick.Version)
		if err != nil {
			if pick.Removed && errors.Is(err, ErrNotFound) {
				tree.Notes = append(tree.Notes, fmt.Sprintf("%s@%s was removed and its dependencies could not be recovered", cur.req.Name, pick.Version))
				continue
			}
			return nil, fmt.Errorf("%s@%s requirements: %w", cur.req.Name, pick.Version, err)
		}
		for _, n := range notes {
			tree.Notes = append(tree.Notes, cur.req.Name+"@"+pick.Version+": "+n)
		}
		for _, r := range reqs {
			queue = append(queue, item{req: r, parent: cur.req.Name + "@" + pick.Version})
		}
	}

	sort.SliceStable(tree.Nodes, func(i, j int) bool { return tree.Nodes[i].Name < tree.Nodes[j].Name })
	return tree, nil
}

// pickAt returns the highest release published by the cutoff that matches the
// requirement, and how many releases matched. A pre-release is only a
// candidate when the requirement names one. Cargo prefers a release that is
// still selectable. If all matching releases were yanked, preserve the
// highest historical candidate and report its current status.
func pickAt(rel []Release, spec string, cutoff time.Time, match func(string, string) bool, preferUnyanked bool) (*Release, int) {
	allowPre := preReleaseSpec.MatchString(spec)
	var best *Release
	var bestV version
	candidates := 0
	for i := range rel {
		r := rel[i]
		if r.Published.IsZero() || r.Published.After(cutoff) {
			continue
		}
		v, ok := parseVersion(r.Version)
		if !ok || (v.isPre() && !allowPre) {
			continue
		}
		if !match(r.Version, spec) {
			continue
		}
		candidates++
		if best != nil && preferUnyanked && best.Yanked != r.Yanked {
			if !r.Yanked {
				best, bestV = &rel[i], v
			}
			continue
		}
		if best == nil || compare(v, bestV) > 0 {
			best = &rel[i]
			bestV = v
		}
	}
	return best, candidates
}

func reasonFor(r *Release, candidates int, cutoff time.Time) string {
	s := fmt.Sprintf("selected from %d release(s) matching the requirement and published by %s", candidates, cutoff.Format("2006-01-02"))
	if r.Yanked {
		s += "; currently yanked, yank date unavailable"
	}
	if r.Removed {
		s += "; no longer served by the index"
	}
	return s
}

func strategyFor(ecosystem string) string {
	switch ecosystem {
	case NPM:
		return StrategyNPM
	case Crate:
		return StrategyCargo
	case Go:
		return StrategyGo
	default:
		return StrategyPyPI
	}
}

func matcherFor(ecosystem string) func(string, string) bool {
	return func(v, spec string) bool {
		pv, ok := parseVersion(v)
		if !ok {
			return false
		}
		if ecosystem == PyPI {
			return pep440Range(pv, spec)
		}
		return npmRange(pv, spec, ecosystem == NPM)
	}
}
