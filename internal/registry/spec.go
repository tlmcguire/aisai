package registry

import (
	"strconv"
	"strings"
)

// version is a parsed release number: numeric parts plus an optional
// pre-release tag. Build metadata ("+...") is ignored, as every index does.
type version struct {
	nums []int
	pre  string
}

// parseVersion reads "1.2.3", "v1.2", "2.0.0-rc.1" or "1.0rc1". It reports
// false for anything without a leading number.
func parseVersion(s string) (version, bool) {
	s = strings.TrimPrefix(strings.TrimSpace(s), "v")
	if i := strings.Index(s, "+"); i >= 0 {
		s = s[:i]
	}
	var v version
	i := 0
	for {
		j := i
		for j < len(s) && s[j] >= '0' && s[j] <= '9' {
			j++
		}
		if j == i {
			break
		}
		n, err := strconv.Atoi(s[i:j])
		if err != nil {
			return version{}, false
		}
		v.nums = append(v.nums, n)
		i = j
		if i+1 < len(s) && s[i] == '.' && s[i+1] >= '0' && s[i+1] <= '9' {
			i++
			continue
		}
		break
	}
	if len(v.nums) == 0 {
		return version{}, false
	}
	v.pre = strings.TrimLeft(strings.TrimPrefix(s[i:], "-"), ".")
	return v, true
}

// compare orders two versions. Missing numeric parts count as zero, and a
// pre-release sorts before the release it precedes.
func compare(a, b version) int {
	n := len(a.nums)
	if len(b.nums) > n {
		n = len(b.nums)
	}
	for i := 0; i < n; i++ {
		x, y := 0, 0
		if i < len(a.nums) {
			x = a.nums[i]
		}
		if i < len(b.nums) {
			y = b.nums[i]
		}
		if x != y {
			if x < y {
				return -1
			}
			return 1
		}
	}
	switch {
	case a.pre == b.pre:
		return 0
	case a.pre == "":
		return 1
	case b.pre == "":
		return -1
	case a.pre < b.pre:
		return -1
	default:
		return 1
	}
}

func (v version) isPre() bool { return v.pre != "" }

// caretUpper returns the exclusive upper bound of a caret or tilde range, the
// way npm and Cargo read it. For a caret, the first non-zero part is the one
// that may not change: "^0.2.3" stops before 0.3.0 and "^0.0.3" before 0.0.4.
// For a tilde, the minor part may not change unless only a major was given.
func caretUpper(v version, tilde bool) version {
	if tilde {
		if len(v.nums) == 1 {
			return version{nums: []int{v.nums[0] + 1}}
		}
		return version{nums: []int{v.nums[0], v.nums[1] + 1}}
	}
	nums := append([]int(nil), v.nums...)
	for len(nums) < 3 {
		nums = append(nums, 0)
	}
	idx := 0
	for idx < len(v.nums)-1 && nums[idx] == 0 {
		idx++
	}
	out := append([]int(nil), nums[:idx+1]...)
	out[idx]++
	return version{nums: out}
}

// npmRange reports whether a version satisfies an npm or Cargo range. npm joins
// comparators with spaces and Cargo with commas; both join alternatives with
// "||". A bare version means an exact version in npm ("1.2.3", or "1.2.x" when
// partial) and a caret range in Cargo ("1.2.3" is "^1.2.3").
func npmRange(v version, spec string, npmStyle bool) bool {
	spec = strings.TrimSpace(spec)
	if spec == "" || spec == "*" || spec == "x" || spec == "latest" {
		return true
	}
	for _, alt := range strings.Split(spec, "||") {
		if andRange(v, strings.ReplaceAll(strings.TrimSpace(alt), ",", " "), npmStyle) {
			return true
		}
	}
	return false
}

func andRange(v version, spec string, npmStyle bool) bool {
	fields := strings.Fields(spec)
	// "a - b" is an inclusive hyphen range.
	for i := 0; i+2 < len(fields); i++ {
		if fields[i+1] != "-" {
			continue
		}
		lo, ok1 := parseVersion(fields[i])
		hi, ok2 := parseVersion(fields[i+2])
		if !ok1 || !ok2 || compare(v, lo) < 0 || compare(v, hi) > 0 {
			return false
		}
		rest := append(append([]string(nil), fields[:i]...), fields[i+3:]...)
		return andRange(v, strings.Join(rest, " "), npmStyle)
	}
	for _, f := range fields {
		if !comparator(v, f, npmStyle) {
			return false
		}
	}
	return true
}

// comparator checks one npm/Cargo comparator such as ">=1.2", "^1", "~1.2.3"
// or "1.x".
func comparator(v version, c string, npmStyle bool) bool {
	op := ""
	for _, p := range []string{">=", "<=", "==", "!=", ">", "<", "=", "^", "~"} {
		if strings.HasPrefix(c, p) {
			op = p
			break
		}
	}
	rest := strings.TrimSpace(strings.TrimPrefix(c, op))
	if op == "==" || (op == "" && npmStyle) {
		op = "="
	}
	// Wildcards such as "1.x" or "1.2.*" match any release with that prefix. A
	// partial npm version ("1.2") is a wildcard too.
	partialNpm := npmStyle && op == "=" && strings.Count(rest, ".") < 2
	if (op == "" || op == "=") && (strings.ContainsAny(rest, "x*") || partialNpm) {
		base := strings.NewReplacer(".x", "", ".*", "", "x", "", "*", "").Replace(rest)
		b, ok := parseVersion(strings.TrimRight(base, "."))
		if !ok {
			return true
		}
		for i := range b.nums {
			if i >= len(v.nums) || v.nums[i] != b.nums[i] {
				return false
			}
		}
		return true
	}
	b, ok := parseVersion(rest)
	if !ok {
		return false
	}
	switch op {
	case "", "^":
		return compare(v, b) >= 0 && compare(v, caretUpper(b, false)) < 0
	case "~":
		return compare(v, b) >= 0 && compare(v, caretUpper(b, true)) < 0
	case "=":
		return compare(v, b) == 0
	case "!=":
		return compare(v, b) != 0
	case ">=":
		return compare(v, b) >= 0
	case "<=":
		return compare(v, b) <= 0
	case ">":
		return compare(v, b) > 0
	case "<":
		return compare(v, b) < 0
	}
	return false
}

// pep440Range reports whether a version satisfies a PEP 440 specifier set such
// as ">=2.0,<3" or "==1.*". Environment markers are not part of this check.
func pep440Range(v version, spec string) bool {
	for _, c := range strings.Split(spec, ",") {
		c = strings.TrimSpace(c)
		if c == "" {
			continue
		}
		op := ""
		for _, p := range []string{"===", "~=", "==", "!=", ">=", "<=", ">", "<"} {
			if strings.HasPrefix(c, p) {
				op = p
				break
			}
		}
		rest := strings.TrimSpace(strings.TrimPrefix(c, op))
		if strings.HasSuffix(rest, ".*") {
			base, ok := parseVersion(strings.TrimSuffix(rest, ".*"))
			if !ok {
				return false
			}
			prefixMatch := true
			for i := range base.nums {
				if i >= len(v.nums) || v.nums[i] != base.nums[i] {
					prefixMatch = false
				}
			}
			if prefixMatch == (op == "!=") {
				return false
			}
			continue
		}
		b, ok := parseVersion(rest)
		if !ok {
			return false
		}
		switch op {
		case "~=":
			// Compatible release: at least b, and equal to b's prefix without its last part.
			if len(b.nums) < 2 || compare(v, b) < 0 {
				return false
			}
			for i := 0; i < len(b.nums)-1; i++ {
				if i >= len(v.nums) || v.nums[i] != b.nums[i] {
					return false
				}
			}
		case "", "==", "===":
			if compare(v, b) != 0 {
				return false
			}
		case "!=":
			if compare(v, b) == 0 {
				return false
			}
		case ">=":
			if compare(v, b) < 0 {
				return false
			}
		case "<=":
			if compare(v, b) > 0 {
				return false
			}
		case ">":
			if compare(v, b) <= 0 {
				return false
			}
		case "<":
			if compare(v, b) >= 0 {
				return false
			}
		}
	}
	return true
}
