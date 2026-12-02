package audit

import (
	"context"
	"log"
	"strings"
	"sync"
	"time"

	"github.com/tlmcguire/aisai/internal/deps"
	"github.com/tlmcguire/aisai/internal/model"
)

// maxRangeResolutions is how many unresolved manifest ranges a single audit
// will resolve. Past that the graph is not worth the network, and the rest
// stay skipped.
const maxRangeResolutions = 50

// rangeResolutionTimeout bounds the whole pass of range resolutions: the
// budget is shared so one slow index cannot eat the audit.
const rangeResolutionTimeout = 30 * time.Second

// rangeResolutionWorkers is how many range lookups run at the same time.
const rangeResolutionWorkers = 4

// rangeTarget is one manifest package whose declared version is a range.
type rangeTarget struct {
	eco      string
	name     string
	origin   string // the version as written in the manifest
	index    int    // position of the package in the audit's packages
	skip     int    // position of its entry in the skipped list
	resolved string // filled in when the lookup succeeds
}

// resolveRanges fills in the exact version of the manifest packages that
// declare a range instead of a pin, using the registries the Manager has.
// It is best-effort: a range that cannot be resolved keeps the version as
// written and stays in skipped; a resolved one leaves skipped, and its node
// gets the resolved version with Resolution "range".
//
// The pass shares one deadline and resolves in parallel, so the audit never
// fails on it and a slow index cannot stall it.
func (m *Manager) resolveRanges(ctx context.Context, skipped []model.SkippedNode, pkgs []model.Package) []model.SkippedNode {
	if m.deps.Registries == nil || len(skipped) == 0 {
		return skipped
	}
	cctx, cancel := context.WithTimeout(ctx, rangeResolutionTimeout)
	defer cancel()

	positions := make(map[model.PURL]int, len(pkgs))
	for i, pkg := range pkgs {
		positions[pkg.PURL] = i
	}
	var targets []rangeTarget
	seen := map[model.PURL]bool{}
	for i, skip := range skipped {
		if skip.Reason != "unresolved-range" {
			continue
		}
		if len(targets) >= maxRangeResolutions {
			break
		}
		id := model.PackageURLFor(skip.Ecosystem, skip.Name, skip.Version)
		if pos, ok := positions[id]; ok && !seen[id] {
			seen[id] = true
			targets = append(targets, rangeTarget{eco: skip.Ecosystem, name: skip.Name, origin: skip.Version, index: pos, skip: i})
		}
	}

	type result struct {
		t   rangeTarget
		ver string
	}
	jobs := make(chan rangeTarget, len(targets))
	for _, target := range targets {
		jobs <- target
	}
	close(jobs)
	results := make(chan result, len(targets))
	var workers sync.WaitGroup
	for range min(rangeResolutionWorkers, len(targets)) {
		workers.Go(func() {
			for target := range jobs {
				if cctx.Err() != nil {
					return
				}
				ver, err := m.lookupRangeVersion(cctx, target)
				if err != nil {
					log.Printf("audit: range %s %s@%s did not resolve: %v", target.eco, target.name, target.origin, err)
				}
				results <- result{t: target, ver: ver}
			}
		})
	}
	go func() {
		workers.Wait()
		close(results)
	}()

	resolved := map[int]bool{} // skipped position -> resolved
	for i := 0; i < len(targets); i++ {
		select {
		case r, ok := <-results:
			if !ok {
				return keptSkipped(skipped, resolved)
			}
			if r.ver != "" && r.ver != r.t.origin {
				pkgs[r.t.index].Version = r.ver
				pkgs[r.t.index].Resolution = "range"
				pkgs[r.t.index].PURL = model.PackageURLFor(pkgs[r.t.index].Ecosystem, pkgs[r.t.index].Name, r.ver)
				resolved[r.t.skip] = true
			}
		case <-cctx.Done():
			return keptSkipped(skipped, resolved)
		}
	}
	return keptSkipped(skipped, resolved)
}

func keptSkipped(skipped []model.SkippedNode, resolved map[int]bool) []model.SkippedNode {
	var kept []model.SkippedNode
	for i, s := range skipped {
		if !resolved[i] {
			kept = append(kept, s)
		}
	}
	return kept
}

// lookupRangeVersion asks a registry for the newest version of a package
// that satisfies the range it declares. The version list comes from the
// registry the audit already uses for downloads, so no new service is
// introduced; the range math is the one the deps resolver already uses for
// npm and Cargo.
//
// When no matching version is found, it returns "" and a nil error: the
// range stays unresolved and the caller keeps it in the skipped list.
func (m *Manager) lookupRangeVersion(ctx context.Context, t rangeTarget) (string, error) {
	reg, err := m.registry(t.eco)
	if err != nil {
		return "", err
	}
	info, err := reg.Lookup(ctx, t.name)
	if err != nil {
		return "", err
	}
	if info == nil || len(info.Versions) == 0 {
		return "", nil
	}
	ver := pickHighestMatching(info.Versions, t.origin)
	if ver == "" {
		return "", nil // no version satisfies the range; not an error
	}
	return ver, nil
}

// pickHighestMatching returns the newest version in versions that satisfies
// the declared range, in the range syntax of the declaring manifest. It
// returns "" when nothing matches, which the caller reads as "the range is
// not resolved".
func pickHighestMatching(versions []string, rangeSpec string) string {
	spec := strings.TrimSpace(rangeSpec)
	if spec == "" || spec == "*" {
		return highestVersion(versions)
	}
	if looksLikePyRange(spec) {
		return pickHighestPy(versions, spec)
	}
	return deps.HighestSemver(versions, spec, nil)
}

// looksLikePyRange reports whether a declared version uses PEP 440
// operators rather than npm syntax.
func looksLikePyRange(spec string) bool {
	for _, op := range []string{">=", "<=", "==", "!="} {
		if strings.Contains(spec, op) {
			return true
		}
	}
	return strings.HasPrefix(spec, ">") || strings.HasPrefix(spec, "<")
}

// highestVersion returns the newest version, by release ordering.
func highestVersion(versions []string) string {
	best := ""
	for _, v := range versions {
		if cmpRelease(v, best) > 0 {
			best = v
		}
	}
	return best
}

// cmpRelease orders two release version strings by their numeric
// components. A shorter version is padded with zeros: "2" and "2.0.0" are
// equal, "2.32.0" is greater than "2.0.0". Pre-release and local suffixes
// are compared as text; the ordering only needs to be sane enough to pick a
// newest, not exact.
func cmpRelease(a, b string) int {
	if a == b {
		return 0
	}
	if b == "" {
		return 1
	}
	if a == "" {
		return -1
	}
	aa := splitRelease(a)
	bb := splitRelease(b)
	for i := 0; i < len(aa) || i < len(bb); i++ {
		var x, y string
		if i < len(aa) {
			x = aa[i]
		}
		if i < len(bb) {
			y = bb[i]
		}
		// A missing component is zero: "2" == "2.0.0".
		if x == "" || x == "0" {
			if x == "" {
				x = "0"
			}
		}
		if y == "" || y == "0" {
			if y == "" {
				y = "0"
			}
		}
		if x == y {
			continue
		}
		if isAllDigits(x) && isAllDigits(y) {
			if len(x) != len(y) {
				if len(x) < len(y) {
					return -1
				}
				return 1
			}
			if x < y {
				return -1
			}
			return 1
		}
		if isAllDigits(x) {
			return -1
		}
		if isAllDigits(y) {
			return 1
		}
		if x < y {
			return -1
		}
		return 1
	}
	return 0
}

// splitRelease breaks a version into dot-separated components, dropping the
// pre-release and local parts.
func splitRelease(v string) []string {
	v = strings.TrimPrefix(v, "v")
	if i := strings.IndexAny(v, "-+"); i >= 0 {
		v = v[:i]
	}
	return strings.Split(v, ".")
}

func isAllDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, c := range s {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

// pickHighestPy returns the newest version in versions that satisfies the
// PEP 440 range. The operators the requirements parser can produce are
// ==, >=, <=, >, <, ~= and !=; a comma-separated list of them is one range.
func pickHighestPy(versions []string, spec string) string {
	var clauses []string
	for _, c := range strings.Split(spec, ",") {
		if strings.TrimSpace(c) != "" {
			clauses = append(clauses, strings.TrimSpace(c))
		}
	}
	best := ""
	for _, v := range versions {
		if !pySatisfies(v, clauses) {
			continue
		}
		if cmpRelease(v, best) > 0 {
			best = v
		}
	}
	return best
}

// pySatisfies reports whether a version satisfies every clause of a PEP 440
// range.
func pySatisfies(version string, clauses []string) bool {
	for _, c := range clauses {
		op := ""
		want := ""
		for _, o := range []string{">=", "<=", "==", "!=", "~=", ">", "<"} {
			if strings.HasPrefix(c, o) {
				op = o
				want = strings.TrimSpace(c[len(o):])
				break
			}
		}
		if op == "" {
			return false
		}
		cmp := cmpRelease(version, want)
		switch op {
		case "==":
			if cmp != 0 {
				return false
			}
		case "!=":
			if cmp == 0 {
				return false
			}
		case ">=":
			if cmp < 0 {
				return false
			}
		case "<=":
			if cmp > 0 {
				return false
			}
		case ">":
			if cmp <= 0 {
				return false
			}
		case "<":
			if cmp >= 0 {
				return false
			}
		case "~=":
			// ~=1.4.2 means >=1.4.2, <1.5; ~=1.4 means >=1.4, <2.
			if cmp < 0 {
				return false
			}
			parts := splitRelease(want)
			if len(parts) < 2 {
				continue
			}
			upper := append([]string{}, parts...)
			upper[len(upper)-2] = bumpPart(upper[len(upper)-2])
			upper[len(upper)-1] = "0"
			if cmpRelease(version, strings.Join(upper, ".")) >= 0 {
				return false
			}
		}
	}
	return true
}

func bumpPart(p string) string {
	if !isAllDigits(p) {
		return p
	}
	n := 0
	for _, c := range p {
		n = n*10 + int(c-'0')
	}
	return itoa(n + 1)
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}
