package registry

import (
	"fmt"
	"math/big"
	"regexp"
	"strings"
)

var (
	gemVersionPattern = regexp.MustCompile(`^[0-9]+(?:\.[0-9A-Za-z]+)*(?:-[0-9A-Za-z-]+(?:\.[0-9A-Za-z-]+)*)?$`)
	gemRequirement    = regexp.MustCompile(`^(~>|>=|<=|!=|=|>|<)?\s*(\S+)$`)
	gemSegments       = regexp.MustCompile(`[0-9]+|[A-Za-z]+`)
)

func gemPrerelease(v string) bool {
	return strings.Contains(v, "-") || strings.ContainsAny(v, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ")
}

func gemVersionSegments(v string) []string {
	segments := gemSegments.FindAllString(strings.ReplaceAll(v, "-", ".pre."), -1)
	for i, segment := range segments {
		if gemNumeric(segment) {
			segments[i] = strings.TrimLeft(segment, "0")
			if segments[i] == "" {
				segments[i] = "0"
			}
		}
	}
	return segments
}

func gemNumeric(segment string) bool { return segment[0] >= '0' && segment[0] <= '9' }

func gemReleaseEnd(segments []string) int {
	for i, segment := range segments {
		if !gemNumeric(segment) {
			return i
		}
	}
	return len(segments)
}

func trimVersionZeros(segments []string) []string {
	for len(segments) > 0 && segments[len(segments)-1] == "0" {
		segments = segments[:len(segments)-1]
	}
	return segments
}

func canonicalGemVersion(v string) []string {
	segments := gemVersionSegments(v)
	split := gemReleaseEnd(segments)
	return append(trimVersionZeros(segments[:split:split]), trimVersionZeros(segments[split:])...)
}

func compareGemVersions(a, b string) int {
	left, right := canonicalGemVersion(a), canonicalGemVersion(b)
	for i := range max(len(left), len(right)) {
		x, y := "0", "0"
		if i < len(left) {
			x = left[i]
		}
		if i < len(right) {
			y = right[i]
		}
		switch {
		case x == y:
			continue
		case gemNumeric(x) != gemNumeric(y):
			if gemNumeric(x) {
				return 1
			}
			return -1
		case gemNumeric(x) && len(x) != len(y):
			return len(x) - len(y)
		default:
			return strings.Compare(x, y)
		}
	}
	return 0
}

// SelectGemVersion selects the greatest version satisfying a RubyGems
// requirement. Stable requirements omit preview candidates, as RubyGems does.
func SelectGemVersion(versions []string, spec string) (string, error) {
	type requirement struct{ operator, version, upper string }
	var requirements []requirement
	wantsPreview := false
	if strings.TrimSpace(spec) != "" {
		for _, clause := range strings.Split(spec, ",") {
			parts := gemRequirement.FindStringSubmatch(strings.TrimSpace(clause))
			if len(parts) != 3 || !gemVersionPattern.MatchString(parts[2]) {
				return "", fmt.Errorf("invalid RubyGems requirement %q", spec)
			}
			req := requirement{operator: parts[1], version: parts[2]}
			if req.operator == "~>" {
				segments := gemVersionSegments(req.version)
				segments = segments[:max(1, gemReleaseEnd(segments)-1)]
				index := len(segments) - 1
				n, _ := new(big.Int).SetString(segments[index], 10)
				segments[index] = n.Add(n, big.NewInt(1)).String()
				req.upper = strings.Join(segments, ".")
			}
			wantsPreview = wantsPreview || gemPrerelease(req.version)
			requirements = append(requirements, req)
		}
	}
	best := ""
candidates:
	for _, candidate := range versions {
		if !gemVersionPattern.MatchString(candidate) || (!wantsPreview && gemPrerelease(candidate)) {
			continue
		}
		for _, req := range requirements {
			comparison := compareGemVersions(candidate, req.version)
			var matches bool
			switch req.operator {
			case "", "=":
				matches = comparison == 0
			case "!=":
				matches = comparison != 0
			case ">":
				matches = comparison > 0
			case ">=":
				matches = comparison >= 0
			case "<":
				matches = comparison < 0
			case "<=":
				matches = comparison <= 0
			case "~>":
				segments := gemVersionSegments(candidate)
				release := strings.Join(segments[:gemReleaseEnd(segments)], ".")
				matches = comparison >= 0 && compareGemVersions(release, req.upper) < 0
			}
			if !matches {
				continue candidates
			}
		}
		if best == "" || compareGemVersions(candidate, best) > 0 {
			best = candidate
		}
	}
	return best, nil
}
