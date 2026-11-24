// Cargo requirement matching for the crates.io registry fallback.
//
// Implements the subset of the Cargo requirement spec that the crates.io
// fallback needs: caret (default), tilde, exact, comparison operators,
// plain prefix rules, and pre-release handling.

package deps

import (
	"fmt"
	"strconv"
	"strings"
)

// cargoVersion is a parsed cargo version. Cargo uses the same semantic
// versioning as npm but with its own requirement syntax.
type cargoVersion struct {
	Major int
	Minor int
	Patch int
	Pre   string
	Raw   string
}

// parseCargoVersion parses a cargo version string.
func parseCargoVersion(s string) (cargoVersion, error) {
	v := cargoVersion{Raw: s}
	body := s
	if i := strings.Index(body, "-"); i >= 0 {
		v.Pre = body[i+1:]
		body = body[:i]
	}
	parts := strings.SplitN(body, ".", 3)
	if len(parts) == 0 {
		return v, fmt.Errorf("cargo: %q is not a valid version", s)
	}
	maj, err := strconv.Atoi(parts[0])
	if err != nil {
		return v, fmt.Errorf("cargo: invalid major in %q: %w", s, err)
	}
	v.Major = maj
	if len(parts) > 1 {
		min, err := strconv.Atoi(parts[1])
		if err != nil {
			return v, fmt.Errorf("cargo: invalid minor in %q: %w", s, err)
		}
		v.Minor = min
	}
	if len(parts) > 2 {
		pat, err := strconv.Atoi(parts[2])
		if err != nil {
			return v, fmt.Errorf("cargo: invalid patch in %q: %w", s, err)
		}
		v.Patch = pat
	}
	return v, nil
}

// compareCargoVersion compares two cargo versions.
// Returns -1 if a < b, 0 if a == b, 1 if a > b.
func compareCargoVersion(a, b cargoVersion) int {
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
	// Pre-release: no pre-release > pre-release.
	if a.Pre == "" && b.Pre == "" {
		return 0
	}
	if a.Pre == "" {
		return 1
	}
	if b.Pre == "" {
		return -1
	}
	// Compare pre-release identifiers (simplified: lexicographic).
	if a.Pre < b.Pre {
		return -1
	}
	if a.Pre > b.Pre {
		return 1
	}
	return 0
}

// cargoComparator is a single cargo requirement comparator.
type cargoComparator struct {
	op      string // "^", "~", "=", ">=", ">", "<=", "<", "prefix"
	version cargoVersion
	// rawToken is the original requirement string as written (before operator
	// stripping), used to determine how many components were specified.
	rawToken string
}

// cargoRange is a parsed cargo requirement.
type cargoRange struct {
	comparators []cargoComparator
}

// parseCargoRequirement parses a cargo requirement string.
func parseCargoRequirement(s string) (cargoRange, error) {
	original := strings.TrimSpace(s)
	if original == "" {
		return cargoRange{}, fmt.Errorf("cargo: empty requirement")
	}

	// Cargo doesn't support || alternation, so this is a single comparator.
	var c cargoComparator
	c.rawToken = original

	switch {
	case strings.HasPrefix(original, "^"):
		c.op = "^"
	case strings.HasPrefix(original, "~"):
		c.op = "~"
	case strings.HasPrefix(original, "="):
		c.op = "="
	case strings.HasPrefix(original, ">="):
		c.op = ">="
	case strings.HasPrefix(original, "<="):
		c.op = "<="
	case strings.HasPrefix(original, ">"):
		c.op = ">"
	case strings.HasPrefix(original, "<"):
		c.op = "<"
	default:
		// No operator: could be exact, caret (default), or prefix.
		// "1.2.3" means "^1.2.3" (caret is the default)
		// "1.2" means ">=1.2.0 <1.3.0" (prefix)
		// "1" means ">=1.0.0 <2.0.0" (prefix)
		c.op = "prefix"
	}

	// Strip the operator to get the version part.
	versionStr := original
	switch {
	case strings.HasPrefix(versionStr, "^"):
		versionStr = versionStr[1:]
	case strings.HasPrefix(versionStr, "~"):
		versionStr = versionStr[1:]
	case strings.HasPrefix(versionStr, "="):
		versionStr = versionStr[1:]
	case strings.HasPrefix(versionStr, ">="):
		versionStr = versionStr[2:]
	case strings.HasPrefix(versionStr, "<="):
		versionStr = versionStr[2:]
	case strings.HasPrefix(versionStr, ">"):
		versionStr = versionStr[1:]
	case strings.HasPrefix(versionStr, "<"):
		versionStr = versionStr[1:]
	}
	versionStr = strings.TrimSpace(versionStr)

	v, err := parseCargoVersion(versionStr)
	if err != nil {
		return cargoRange{}, err
	}
	c.version = v
	return cargoRange{comparators: []cargoComparator{c}}, nil
}

// matchCargo reports whether version satisfies the cargo requirement.
func matchCargo(req cargoRange, version cargoVersion) bool {
	// Pre-release rule: a pre-release version only matches if the
	// requirement explicitly includes a pre-release.
	for _, c := range req.comparators {
		if version.Pre != "" && c.version.Pre == "" {
			// The version is a pre-release but the requirement doesn't
			// explicitly mention one, so it doesn't match.
			return false
		}
	}
	for _, c := range req.comparators {
		if !matchCargoComparator(c, version) {
			return false
		}
	}
	return true
}

// matchCargoComparator reports whether version satisfies a single cargo comparator.
func matchCargoComparator(c cargoComparator, v cargoVersion) bool {
	switch c.op {
	case "^":
		// Caret: compatible with the version.
		// ^1.2.3 := >=1.2.3 <2.0.0
		// ^0.2.3 := >=0.2.3 <0.3.0
		// ^0.0.3 := >=0.0.3 <0.0.4
		if compareCargoVersion(v, c.version) < 0 {
			return false
		}
		upper := cargoVersion{}
		switch {
		case c.version.Major > 0:
			upper.Major = c.version.Major + 1
		case c.version.Minor > 0:
			upper.Minor = c.version.Minor + 1
		default:
			upper.Patch = c.version.Patch + 1
		}
		return compareCargoVersion(v, upper) < 0
	case "~":
		// Tilde: approximately the same version.
		// ~1.2.3 := >=1.2.3 <1.3.0
		// ~1.2 := >=1.2.0 <1.3.0
		// ~1 := >=1.0.0 <2.0.0
		if compareCargoVersion(v, c.version) < 0 {
			return false
		}
		// Determine how many components were specified.
		// The rawToken includes the operator, so we need to count from the version part.
		versionPart := c.rawToken
		switch {
		case strings.HasPrefix(versionPart, "~"):
			versionPart = versionPart[1:]
		}
		versionPart = strings.TrimSpace(versionPart)
		vParts := strings.Split(versionPart, ".")
		// Filter out empty parts.
		numParts := 0
		for _, p := range vParts {
			if p != "" && isNumeric(p) {
				numParts++
			}
		}
		upper := cargoVersion{}
		if numParts >= 2 {
			// At least major.minor specified: bump minor.
			upper.Major = c.version.Major
			upper.Minor = c.version.Minor + 1
		} else {
			// Only major specified: bump major.
			upper.Major = c.version.Major + 1
		}
		return compareCargoVersion(v, upper) < 0
	case "=":
		return compareCargoVersion(v, c.version) == 0
	case ">=":
		return compareCargoVersion(v, c.version) >= 0
	case ">":
		return compareCargoVersion(v, c.version) > 0
	case "<=":
		return compareCargoVersion(v, c.version) <= 0
	case "<":
		return compareCargoVersion(v, c.version) < 0
	case "prefix":
		// Prefix matching based on how many components were specified.
		// "1.2.3" -> caret (default)
		// "1.2" -> >=1.2.0 <1.3.0
		// "1" -> >=1.0.0 <2.0.0
		parts := strings.Split(c.rawToken, ".")
		numParts := 0
		for _, p := range parts {
			if p != "" && isNumeric(p) {
				numParts++
			}
		}
		if compareCargoVersion(v, c.version) < 0 {
			return false
		}
		upper := cargoVersion{}
		if numParts >= 3 {
			// Three components: treat as caret (default).
			switch {
			case c.version.Major > 0:
				upper.Major = c.version.Major + 1
			case c.version.Minor > 0:
				upper.Minor = c.version.Minor + 1
			default:
				upper.Patch = c.version.Patch + 1
			}
		} else if numParts == 2 {
			// Two components: bump minor.
			upper.Major = c.version.Major
			upper.Minor = c.version.Minor + 1
		} else {
			// One component: bump major.
			upper.Major = c.version.Major + 1
		}
		return compareCargoVersion(v, upper) < 0
	default:
		return false
	}
}

// HighestCargoVersion returns the highest version from versions that satisfies
// the cargo requirement req. Returns "" if no version matches.
func HighestCargoVersion(versions []string, req string) string {
	parsedReq, err := parseCargoRequirement(req)
	if err != nil {
		return ""
	}
	var best *cargoVersion
	for _, vStr := range versions {
		v, err := parseCargoVersion(vStr)
		if err != nil {
			continue
		}
		if !matchCargo(parsedReq, v) {
			continue
		}
		if best == nil || compareCargoVersion(v, *best) > 0 {
			cp := v
			best = &cp
		}
	}
	if best == nil {
		return ""
	}
	return best.Raw
}
