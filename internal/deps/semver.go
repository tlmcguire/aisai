// Semver range matching for the npm registry fallback.
//
// This implements the subset of the npm semver spec (https://github.com/npm/node-semver)
// that the npm registry fallback needs: exact versions, caret (^), tilde (~),
// comparison operators (>=, <=, >, <, =), x-ranges (1.x, 1.2.*, *),
// pre-release ordering, and dist-tag resolution (e.g. "latest").

package deps

import (
	"fmt"
	"strconv"
	"strings"
)

// semverVersion is a parsed semantic version.
type semverVersion struct {
	Major int
	Minor int
	Patch int
	Pre   string // e.g. "alpha.1"
	Build string
	Raw   string
}

// parseSemver parses a semantic version string into its components.
func parseSemver(s string) (semverVersion, error) {
	v := semverVersion{Raw: s}
	body := s
	// Strip build metadata.
	if i := strings.Index(body, "+"); i >= 0 {
		v.Build = body[i+1:]
		body = body[:i]
	}
	// Strip pre-release.
	if i := strings.Index(body, "-"); i >= 0 {
		v.Pre = body[i+1:]
		body = body[:i]
	}
	parts := strings.SplitN(body, ".", 3)
	if len(parts) < 2 {
		return v, fmt.Errorf("semver: %q is not a valid version", s)
	}
	maj, err := strconv.Atoi(parts[0])
	if err != nil {
		return v, fmt.Errorf("semver: invalid major in %q: %w", s, err)
	}
	v.Major = maj
	min := 0
	if len(parts) > 1 {
		min, err = strconv.Atoi(parts[1])
		if err != nil {
			return v, fmt.Errorf("semver: invalid minor in %q: %w", s, err)
		}
	}
	v.Minor = min
	pat := 0
	if len(parts) > 2 {
		pat, err = strconv.Atoi(parts[2])
		if err != nil {
			return v, fmt.Errorf("semver: invalid patch in %q: %w", s, err)
		}
	}
	v.Patch = pat
	return v, nil
}

// compareSemver compares two semantic versions.
// Returns -1 if a < b, 0 if a == b, 1 if a > b.
func compareSemver(a, b semverVersion) int {
	if a.Major != b.Major {
		if a.Major < b.Major {
			return -1
		}
		return 1
	}
	if a.Minor != b.Minor {
		if a.Minor < b.Minor {
			return -1
		}
		return 1
	}
	if a.Patch != b.Patch {
		if a.Patch < b.Patch {
			return -1
		}
		return 1
	}
	// Pre-release: a version with no pre-release is greater than one with.
	if a.Pre == "" && b.Pre == "" {
		return 0
	}
	if a.Pre == "" {
		return 1
	}
	if b.Pre == "" {
		return -1
	}
	// Both have pre-release identifiers: compare per semver spec.
	return comparePreRelease(a.Pre, b.Pre)
}

// comparePreRelease compares pre-release identifiers per the semver spec:
// numeric identifiers are compared numerically, alphanumeric identifiers
// lexicographically, and numeric identifiers always sort before alphanumeric.
func comparePreRelease(a, b string) int {
	aParts := strings.Split(a, ".")
	bParts := strings.Split(b, ".")
	for i := 0; i < len(aParts) && i < len(bParts); i++ {
		cmp := comparePreIdentifier(aParts[i], bParts[i])
		if cmp != 0 {
			return cmp
		}
	}
	// The longer set of identifiers is greater.
	if len(aParts) < len(bParts) {
		return -1
	}
	if len(aParts) > len(bParts) {
		return 1
	}
	return 0
}

func comparePreIdentifier(a, b string) int {
	aNum := isNumeric(a)
	bNum := isNumeric(b)
	if aNum && bNum {
		aI, _ := strconv.Atoi(a)
		bI, _ := strconv.Atoi(b)
		if aI < bI {
			return -1
		}
		if aI > bI {
			return 1
		}
		return 0
	}
	if aNum {
		// Numeric identifiers sort before alphanumeric.
		return -1
	}
	if bNum {
		return 1
	}
	if a < b {
		return -1
	}
	if a > b {
		return 1
	}
	return 0
}

func isNumeric(s string) bool {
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

// semverRange is a parsed semver range expression.
type semverRange struct {
	// alternatives are the || branches.
	alternatives []semverComparison
	// hasPreRelease is true if any comparator in the range includes a
	// pre-release version, which means pre-releases are considered.
	allowPreRelease bool
}

// semverComparison is a single comparison (one side of a ||).
type semverComparison struct {
	// comparators are the individual comparisons (space-separated within one || branch).
	comparators []comparator
}

// comparator is a single version comparison.
type comparator struct {
	op      string // "", "^", "~", ">=", ">", "<=", "<", "=", "x"
	version semverVersion
	// isXRange is true for x-ranges like 1.x, *, etc.
	isXRange bool
	// hasPreRelease indicates this comparator has an explicit pre-release.
	hasPreRelease bool
	// rawToken is the original token as written (before x-range normalization),
	// used to determine how many components were specified in an x-range.
	rawToken string
}

// MatchSemverRange reports whether version satisfies the npm semver range
// rangeStr. distTags maps tag names to versions and is used to resolve
// dist-tag references like "latest".
//
// Supported syntax:
//   - Exact: "1.2.3"
//   - Caret: "^1.2.3" (>=1.2.3 <2.0.0)
//   - Tilde: "~1.2.3" (>=1.2.3 <1.3.0)
//   - Comparison: ">=1.0.0", "<2.0.0", ">1.0.0", "<=1.0.0", "=1.2.3"
//   - X-ranges: "1.x", "1.2.*", "*", "1"
//   - Alternation: "1.0.0 || 2.0.0"
//   - Dist-tags: "latest" (resolved via distTags)
//   - Pre-releases: only matched if the range includes a pre-release
func MatchSemverRange(rangeStr, version string, distTags map[string]string) bool {
	rng, err := parseSemverRange(rangeStr)
	if err != nil {
		return false
	}
	// If the range is a dist-tag, resolve it first.
	if len(rng.alternatives) == 1 && len(rng.alternatives[0].comparators) == 1 {
		c := rng.alternatives[0].comparators[0]
		if c.op == "disttag" {
			resolved, ok := distTags[c.version.Raw]
			if !ok {
				return false
			}
			return version == resolved
		}
	}
	v, err := parseSemver(version)
	if err != nil {
		return false
	}
	// Pre-release rule: a pre-release version only matches if the range
	// explicitly includes pre-releases (has a pre-release in a comparator).
	if v.Pre != "" && !rng.allowPreRelease {
		return false
	}
	for _, alt := range rng.alternatives {
		if matchComparison(alt, v) {
			return true
		}
	}
	return false
}

// parseSemverRange parses an npm semver range string.
func parseSemverRange(s string) (semverRange, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return semverRange{}, fmt.Errorf("empty semver range")
	}
	rng := semverRange{}
	// Split on || for alternation.
	for _, altStr := range strings.Split(s, "||") {
		altStr = strings.TrimSpace(altStr)
		if altStr == "" {
			continue
		}
		comps := parseComparators(altStr)
		if len(comps) == 0 {
			return semverRange{}, fmt.Errorf("semver range: no comparators in %q", altStr)
		}
		for _, c := range comps {
			if c.hasPreRelease {
				rng.allowPreRelease = true
			}
		}
		rng.alternatives = append(rng.alternatives, semverComparison{comparators: comps})
	}
	if len(rng.alternatives) == 0 {
		return semverRange{}, fmt.Errorf("semver range: no valid comparators in %q", s)
	}
	return rng, nil
}

// parseComparators parses a single || branch into its comparators.
// Handles space-separated comparators and the "x-range" shorthand forms.
func parseComparators(s string) []comparator {
	s = strings.TrimSpace(s)
	// Check for dist-tag: a single token with no digits and no version-like chars.
	if !strings.ContainsAny(s, "0123456789^~><=*.") && !strings.Contains(s, " ") {
		// Could be a dist-tag like "latest", "next", "beta".
		// But also could be an x-range. If it has no digits at all, it's a dist-tag.
		if !strings.ContainsAny(s, "0123456789") {
			return []comparator{{op: "disttag", version: semverVersion{Raw: s}}}
		}
	}
	// Tokenize by whitespace.
	tokens := strings.Fields(s)
	var comps []comparator
	for _, tok := range tokens {
		c := parseComparator(tok)
		comps = append(comps, c)
	}
	return comps
}

// parseComparator parses a single comparator token.
func parseComparator(s string) comparator {
	s = strings.TrimSpace(s)
	c := comparator{}
	// Determine the operator.
	switch {
	case strings.HasPrefix(s, "^"):
		c.op = "^"
		s = s[1:]
	case strings.HasPrefix(s, "~"):
		c.op = "~"
		s = s[1:]
	case strings.HasPrefix(s, ">="):
		c.op = ">="
		s = s[2:]
	case strings.HasPrefix(s, "<="):
		c.op = "<="
		s = s[2:]
	case strings.HasPrefix(s, ">"):
		c.op = ">"
		s = s[1:]
	case strings.HasPrefix(s, "<"):
		c.op = "<"
		s = s[1:]
	case strings.HasPrefix(s, "="):
		c.op = "="
		s = s[1:]
	case s == "*" || s == "x" || s == "X":
		c.op = "x"
		c.isXRange = true
		c.version = semverVersion{Raw: "0.0.0"}
		return c
	default:
		c.op = "="
	}
	s = strings.TrimSpace(s)
	// Handle x-ranges: "1.x", "1.2.*", "1", "1.2"
	if isXRangeToken(s) {
		c.isXRange = true
		c.rawToken = s
		// Parse the known parts.
		v, _ := parseSemver(normalizeXRange(s))
		c.version = v
		return c
	}
	v, err := parseSemver(s)
	if err != nil {
		c.version = semverVersion{Raw: s}
		return c
	}
	c.version = v
	c.hasPreRelease = v.Pre != ""
	return c
}

// isXRangeToken reports whether a token is an x-range (1.x, 1.2.*, 1, 1.2, *).
func isXRangeToken(s string) bool {
	if s == "*" || s == "x" || s == "X" {
		return true
	}
	// Check for .x, .X, .* suffixes.
	for i, c := range s {
		if c == '.' {
			rest := s[i+1:]
			if rest == "x" || rest == "X" || rest == "*" {
				return true
			}
		}
	}
	// Check if it's just a number or "N.M" (no patch, no x).
	parts := strings.Split(s, ".")
	for _, p := range parts {
		if p == "" {
			continue
		}
		if !isNumeric(p) {
			return false
		}
	}
	return true
}

// normalizeXRange converts an x-range token to a full version string.
func normalizeXRange(s string) string {
	parts := strings.Split(s, ".")
	// Pad to 3 parts.
	for len(parts) < 3 {
		parts = append(parts, "0")
	}
	for i := range parts {
		if parts[i] == "x" || parts[i] == "X" || parts[i] == "*" || parts[i] == "" {
			parts[i] = "0"
		}
	}
	return parts[0] + "." + parts[1] + "." + parts[2]
}

// matchComparison reports whether version satisfies all comparators in the branch.
func matchComparison(c semverComparison, v semverVersion) bool {
	for _, comp := range c.comparators {
		if !matchComparator(comp, v) {
			return false
		}
	}
	return true
}

// matchComparator reports whether version satisfies a single comparator.
func matchComparator(c comparator, v semverVersion) bool {
	switch c.op {
	case "disttag":
		// Already handled in MatchSemverRange.
		return v.Raw == c.version.Raw
	case "x":
		// "*" matches everything.
		return true
	case "^":
		return matchCaret(c, v)
	case "~":
		return matchTilde(c, v)
	case ">=":
		return compareSemver(v, c.version) >= 0
	case ">":
		return compareSemver(v, c.version) > 0
	case "<=":
		return compareSemver(v, c.version) <= 0
	case "<":
		return compareSemver(v, c.version) < 0
	case "=":
		if c.isXRange {
			return matchXRange(c, v)
		}
		return compareSemver(v, c.version) == 0
	default:
		return false
	}
}

// matchCaret implements the npm caret rule:
// ^1.2.3 := >=1.2.3 <2.0.0
// ^0.2.3 := >=0.2.3 <0.3.0
// ^0.0.3 := >=0.0.3 <0.0.4
func matchCaret(c comparator, v semverVersion) bool {
	if compareSemver(v, c.version) < 0 {
		return false
	}
	// Determine the upper bound.
	upper := semverVersion{}
	switch {
	case c.version.Major > 0:
		upper.Major = c.version.Major + 1
		upper.Minor = 0
		upper.Patch = 0
	case c.version.Minor > 0:
		upper.Major = 0
		upper.Minor = c.version.Minor + 1
		upper.Patch = 0
	default:
		upper.Major = 0
		upper.Minor = 0
		upper.Patch = c.version.Patch + 1
	}
	return compareSemver(v, upper) < 0
}

// matchTilde implements the npm tilde rule:
// ~1.2.3 := >=1.2.3 <1.3.0
// ~1.2 := >=1.2.0 <1.3.0
// ~1 := >=1.0.0 <2.0.0
func matchTilde(c comparator, v semverVersion) bool {
	if compareSemver(v, c.version) < 0 {
		return false
	}
	upper := semverVersion{}
	upper.Major = c.version.Major
	if c.version.Minor > 0 || !c.isXRange {
		upper.Minor = c.version.Minor + 1
		upper.Patch = 0
	} else {
		// ~1 means >=1.0.0 <2.0.0
		upper.Major = c.version.Major + 1
		upper.Minor = 0
		upper.Patch = 0
	}
	return compareSemver(v, upper) < 0
}

// matchXRange handles x-range matching for "=".
// "1.x" or "1" means >=1.0.0 <2.0.0
// "1.2.*" or "1.2" means >=1.2.0 <1.3.0
// "1.2.3" exact (handled by the non-x-range "=" path).
func matchXRange(c comparator, v semverVersion) bool {
	// Determine how many components were specified using the original token.
	raw := c.rawToken
	if raw == "" {
		raw = c.version.Raw
	}
	parts := strings.Split(raw, ".")
	for i, p := range parts {
		if p == "x" || p == "X" || p == "*" {
			parts[i] = ""
		}
	}
	// Count specified (non-empty) numeric components.
	specified := 0
	for _, p := range parts {
		if p != "" {
			specified++
		}
	}
	switch specified {
	case 1:
		// Major only: >=N.0.0 <(N+1).0.0
		return v.Major == c.version.Major
	case 2:
		// Major.Minor: >=N.M.0 <N.(M+1).0
		return v.Major == c.version.Major && v.Minor == c.version.Minor
	default:
		// All three specified — but this is an x-range token, so treat as exact
		// (shouldn't normally happen, but be safe).
		return compareSemver(v, c.version) == 0
	}
}

// HighestSemver returns the highest version from versions that satisfies
// rangeStr. distTags is used for dist-tag resolution. Returns "" if no
// version matches.
func HighestSemver(versions []string, rangeStr string, distTags map[string]string) string {
	rng, err := parseSemverRange(rangeStr)
	if err != nil {
		return ""
	}
	// If it's a dist-tag, resolve directly.
	if len(rng.alternatives) == 1 && len(rng.alternatives[0].comparators) == 1 {
		c := rng.alternatives[0].comparators[0]
		if c.op == "disttag" {
			if resolved, ok := distTags[c.version.Raw]; ok {
				return resolved
			}
			return ""
		}
	}
	var best *semverVersion
	for _, vStr := range versions {
		v, err := parseSemver(vStr)
		if err != nil {
			continue
		}
		// Pre-release rule.
		if v.Pre != "" && !rng.allowPreRelease {
			continue
		}
		if !matchRange(rng, v) {
			continue
		}
		if best == nil || compareSemver(v, *best) > 0 {
			cp := v
			best = &cp
		}
	}
	if best == nil {
		return ""
	}
	return best.Raw
}

// matchRange reports whether v satisfies any alternative in the range.
func matchRange(rng semverRange, v semverVersion) bool {
	for _, alt := range rng.alternatives {
		if matchComparison(alt, v) {
			return true
		}
	}
	return false
}
