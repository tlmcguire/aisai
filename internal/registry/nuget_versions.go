package registry

import (
	"context"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

var nugetRelease = regexp.MustCompile(`^([0-9]+(?:\.[0-9]+){0,3})(?:-([0-9A-Za-z-]+(?:\.[0-9A-Za-z-]+)*))?(?:\+[0-9A-Za-z-]+(?:\.[0-9A-Za-z-]+)*)?$`)

// CanonicalNuGetVersion normalizes one version for identity and flat storage.
func CanonicalNuGetVersion(raw string) (string, error) {
	m := nugetRelease.FindStringSubmatch(strings.TrimSpace(raw))
	if len(m) == 0 || len(m[0]) > 128 {
		return "", fmt.Errorf("nuget: invalid version %q", raw)
	}
	parts := strings.Split(m[1], ".")
	for i, part := range parts {
		n, err := strconv.ParseUint(part, 10, 31)
		if err != nil {
			return "", fmt.Errorf("nuget: invalid version %q", raw)
		}
		parts[i] = strconv.FormatUint(n, 10)
	}
	for len(parts) < 3 {
		parts = append(parts, "0")
	}
	if len(parts) == 4 && parts[3] == "0" {
		parts = parts[:3]
	}
	version := strings.Join(parts, ".")
	if m[2] != "" {
		version += "-" + strings.ToLower(m[2])
	}
	return version, nil
}

func compareNuGet(a, b string) int {
	av, _ := parseVersion(a)
	bv, _ := parseVersion(b)
	if av.pre == "" || bv.pre == "" {
		return compare(av, bv)
	}
	apre, bpre := av.pre, bv.pre
	av.pre, bv.pre = "", ""
	if order := compare(av, bv); order != 0 {
		return order
	}
	ap, bp := strings.Split(apre, "."), strings.Split(bpre, ".")
	for i := 0; i < min(len(ap), len(bp)); i++ {
		an, aerr := strconv.ParseUint(ap[i], 10, 64)
		bn, berr := strconv.ParseUint(bp[i], 10, 64)
		switch {
		case aerr == nil && berr == nil:
			if an < bn {
				return -1
			}
			if an > bn {
				return 1
			}
		case aerr == nil:
			return -1
		case berr == nil:
			return 1
		default:
			if order := strings.Compare(ap[i], bp[i]); order != 0 {
				return order
			}
		}
	}
	return len(ap) - len(bp)
}

type nugetRange struct {
	min, max               string
	includeMin, includeMax bool
}

func parseNuGetRange(s string) (nugetRange, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return nugetRange{}, nil
	}
	if s[0] != '[' && s[0] != '(' {
		min, err := CanonicalNuGetVersion(s)
		return nugetRange{min: min, includeMin: true}, err
	}
	last := s[len(s)-1]
	if len(s) < 2 || last != ']' && last != ')' {
		return nugetRange{}, fmt.Errorf("nuget: unsupported dependency range %q", s)
	}
	lo, hi, hasComma := strings.Cut(s[1:len(s)-1], ",")
	if !hasComma {
		if s[0] != '[' || last != ']' {
			return nugetRange{}, fmt.Errorf("nuget: unsupported dependency range %q", s)
		}
		v, err := CanonicalNuGetVersion(lo)
		return nugetRange{min: v, max: v, includeMin: true, includeMax: true}, err
	}
	result := nugetRange{includeMin: s[0] == '[', includeMax: last == ']'}
	if strings.TrimSpace(lo) != "" {
		var err error
		result.min, err = CanonicalNuGetVersion(lo)
		if err != nil {
			return nugetRange{}, err
		}
	}
	if strings.TrimSpace(hi) != "" {
		var err error
		result.max, err = CanonicalNuGetVersion(hi)
		if err != nil {
			return nugetRange{}, err
		}
	}
	return result, nil
}

func (r nugetRange) allows(version string) bool {
	if strings.Contains(version, "-") && !strings.Contains(r.min, "-") && !strings.Contains(r.max, "-") {
		return false
	}
	if r.min != "" {
		if order := compareNuGet(version, r.min); order < 0 || order == 0 && !r.includeMin {
			return false
		}
	}
	if r.max != "" {
		if order := compareNuGet(version, r.max); order > 0 || order == 0 && !r.includeMax {
			return false
		}
	}
	return true
}

// LowestVersion selects the lowest listed release within a non-floating NuGet range.
func (r *NuGetRegistry) LowestVersion(ctx context.Context, name, spec string) (string, error) {
	rangeSpec, err := parseNuGetRange(spec)
	if err != nil {
		return "", err
	}
	if rangeSpec.min != "" && rangeSpec.min == rangeSpec.max && rangeSpec.includeMin && rangeSpec.includeMax {
		return rangeSpec.min, nil
	}
	info, err := r.Lookup(ctx, name)
	if err != nil {
		return "", err
	}
	for i := len(info.Versions) - 1; i >= 0; i-- {
		if rangeSpec.allows(info.Versions[i]) {
			return info.Versions[i], nil
		}
	}
	return "", fmt.Errorf("nuget: no listed %s release matches %q: %w", name, spec, ErrNotFound)
}

// Requirements reads dependencies common to all target-framework groups. A
// framework-specific restore needs a consuming project's lockfile.
func (r *NuGetRegistry) Requirements(ctx context.Context, name, version string) ([]Req, error) {
	name, err := normalizeNuGetName(name)
	if err != nil {
		return nil, err
	}
	version, err = CanonicalNuGetVersion(version)
	if err != nil {
		return nil, err
	}
	entries, err := r.registrations(ctx, name, version)
	if err != nil {
		return nil, err
	}
	var common map[string]string
	for _, group := range entries[0].DependencyGroups {
		reqs := make(map[string]string, len(group.Dependencies))
		for _, dep := range group.Dependencies {
			id, err := normalizeNuGetName(dep.ID)
			if err != nil {
				return nil, err
			}
			spec := strings.TrimSpace(dep.Range)
			if existing, ok := reqs[id]; ok && existing != spec {
				return nil, fmt.Errorf("nuget: %s defines conflicting requirements for %s", name, id)
			}
			reqs[id] = spec
		}
		if common == nil {
			common = reqs
		} else if !maps.Equal(common, reqs) {
			return nil, fmt.Errorf("nuget: %s@%s has different target-framework dependencies; audit a project with packages.lock.json for the restored graph", name, version)
		}
	}
	var result []Req
	for _, id := range slices.Sorted(maps.Keys(common)) {
		result = append(result, Req{Name: id, Spec: common[id]})
	}
	return result, nil
}
