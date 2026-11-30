package registry

import (
	"fmt"
	"regexp"
	"strings"
)

var composerNumeric = regexp.MustCompile(`^[vV]?[0-9]{1,9}(?:\.[0-9]{1,9}){0,3}$`)
var composerComparator = regexp.MustCompile(`(?:^|[ ,])([~^<>=!]+) +`)

func composerStableVersion(raw string) (version, bool) {
	if !composerNumeric.MatchString(raw) {
		return version{}, false
	}
	return parseVersion(strings.ToLower(raw))
}

type composerBound struct {
	op string
	v  version
}

// ChooseComposerCandidate returns the highest stable candidate for one
// dependency edge. Package alternatives and platform constraints require a
// Composer install solver and are outside this per-edge metadata walk.
func ChooseComposerCandidate(releases []ComposerRelease, requirement string) (ComposerRelease, error) {
	if len(requirement) > 256 {
		return ComposerRelease{}, fmt.Errorf("unsupported Composer version constraint")
	}
	rangeParts, ok := parseComposerRange(requirement)
	if !ok {
		return ComposerRelease{}, fmt.Errorf("unsupported Composer version constraint %q", requirement)
	}
	var best ComposerRelease
	var bestVersion version
	for _, rel := range releases {
		v, stable := composerStableVersion(rel.Version)
		if !stable || !matchesComposerRange(v, rangeParts) {
			continue
		}
		if best.Version == "" || compare(v, bestVersion) > 0 {
			best, bestVersion = rel, v
		}
	}
	if best.Version == "" {
		return ComposerRelease{}, fmt.Errorf("no stable release matches %q", requirement)
	}
	return best, nil
}

func parseComposerRange(raw string) ([][]composerBound, bool) {
	raw = strings.ReplaceAll(strings.TrimSuffix(strings.TrimSpace(raw), "@stable"), "||", "|")
	var anyOf [][]composerBound
	for _, alternative := range strings.Split(raw, "|") {
		alternative = composerComparator.ReplaceAllString(alternative, " $1")
		fields := strings.Fields(strings.ReplaceAll(alternative, ",", " "))
		if len(fields) == 0 {
			return nil, false
		}
		var allOf []composerBound
		if len(fields) == 3 && fields[1] == "-" {
			lo, loOK := composerStableVersion(fields[0])
			hi, hiOK := composerStableVersion(fields[2])
			if !loOK || !hiOK {
				return nil, false
			}
			upper := composerBound{"<=", hi}
			if len(hi.nums) < 3 {
				upper = composerBound{"<", nextComposerVersion(hi, len(hi.nums)-1)}
			}
			anyOf = append(anyOf, []composerBound{{">=", lo}, upper})
			continue
		}
		for _, field := range fields {
			bounds, ok := composerConstraint(field)
			if !ok {
				return nil, false
			}
			allOf = append(allOf, bounds...)
		}
		anyOf = append(anyOf, allOf)
	}
	return anyOf, true
}

func composerConstraint(raw string) ([]composerBound, bool) {
	if raw == "*" || raw == "x" || raw == "X" {
		return nil, true
	}
	op := "="
	for _, prefix := range []string{">=", "<=", "==", "!=", "<>", ">", "<", "=", "^", "~"} {
		if rest, ok := strings.CutPrefix(raw, prefix); ok {
			op, raw = prefix, rest
			break
		}
	}
	if prefix, suffix, dotted := strings.Cut(raw, "."); op == "=" && dotted {
		components := append([]string{prefix}, strings.Split(suffix, ".")...)
		if last := strings.ToLower(components[len(components)-1]); last == "*" || last == "x" {
			if base, ok := composerStableVersion(strings.Join(components[:len(components)-1], ".")); ok && len(base.nums) < 4 {
				return []composerBound{{">=", base}, {"<", nextComposerVersion(base, len(base.nums)-1)}}, true
			}
		}
	}
	v, ok := composerStableVersion(raw)
	if !ok {
		return nil, false
	}
	switch op {
	case "^":
		// The first nonzero part is fixed. For ^0 or ^0.0, the
		// last part actually specified is fixed.
		return []composerBound{{">=", v}, {"<", caretUpper(v, false)}}, true
	case "~":
		// Unlike npm's ~1.2, Composer's ~1.2 allows all 1.x releases.
		return []composerBound{{">=", v}, {"<", nextComposerVersion(v, max(0, len(v.nums)-2))}}, true
	default:
		return []composerBound{{op, v}}, true
	}
}

func nextComposerVersion(v version, part int) version {
	nums := append([]int(nil), v.nums[:part+1]...)
	nums[part]++
	return version{nums: nums}
}

func matchesComposerRange(v version, anyOf [][]composerBound) bool {
	for _, allOf := range anyOf {
		match := true
		for _, bound := range allOf {
			cmp := compare(v, bound.v)
			switch bound.op {
			case "=", "==":
				match = cmp == 0
			case "!=", "<>":
				match = cmp != 0
			case ">":
				match = cmp > 0
			case ">=":
				match = cmp >= 0
			case "<":
				match = cmp < 0
			case "<=":
				match = cmp <= 0
			}
			if !match {
				break
			}
		}
		if match {
			return true
		}
	}
	return false
}
