package audit

import (
	"regexp"
	"sort"
	"strings"
)

var (
	bundlerEntry   = regexp.MustCompile(`^([A-Za-z0-9_.-]+)(?: \(([^)]+)\))?!?$`)
	coordinatePart = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]*$`)
)

// parseGemfileLock reads Bundler's source blocks. Platform variants are
// normalized to the gem release, while different versions stay distinct.
func parseGemfileLock(text string) []lockPkg {
	type spec struct {
		pkg  lockPkg
		deps []string
	}
	var specs []spec
	var platforms []string
	direct := map[string]bool{}
	section, source := "", ""
	inSpecs := false
	activeSpec := -1
	for _, raw := range strings.Split(text, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		indent := len(raw) - len(strings.TrimLeft(raw, " "))
		if indent == 0 {
			section, inSpecs = line, false
			activeSpec = -1
			switch section {
			case "GEM":
				source = "registry"
			case "PATH":
				source = "path"
			case "GIT":
				source = "git"
			default:
				source = ""
			}
			continue
		}
		switch {
		case section == "PLATFORMS" && indent == 2:
			platforms = append(platforms, line)
		case section == "DEPENDENCIES" && indent == 2:
			if entry := bundlerEntry.FindStringSubmatch(line); entry != nil {
				direct[entry[1]] = true
			}
		case source != "" && indent == 2:
			inSpecs = line == "specs:"
			activeSpec = -1
		case inSpecs && indent == 4:
			activeSpec = -1
			if entry := bundlerEntry.FindStringSubmatch(line); entry != nil && coordinatePart.MatchString(entry[2]) {
				activeSpec = len(specs)
				specs = append(specs, spec{pkg: lockPkg{Ecosystem: "gem", Name: entry[1], Version: entry[2], Source: source}})
			}
		case inSpecs && indent == 6 && activeSpec >= 0:
			if entry := bundlerEntry.FindStringSubmatch(line); entry != nil {
				last := &specs[activeSpec]
				last.deps = append(last.deps, entry[1])
			}
		}
	}

	// A target can repeat as several platform-specific builds of one release.
	// Match the longest suffix first so "linux" cannot mask "x86_64-linux".
	sort.SliceStable(platforms, func(i, j int) bool { return len(platforms[i]) > len(platforms[j]) })
	keys := map[string]map[string]struct{}{}
	for i := range specs {
		pkg := &specs[i].pkg
		pkg.Direct = direct[pkg.Name]
		for _, platform := range platforms {
			suffix := "-" + platform
			if platform != "ruby" && strings.HasSuffix(pkg.Version, suffix) {
				pkg.Version = strings.TrimSuffix(pkg.Version, suffix)
				break
			}
		}
		if keys[pkg.Name] == nil {
			keys[pkg.Name] = map[string]struct{}{}
		}
		keys[pkg.Name][pkg.key()] = struct{}{}
	}
	out := make([]lockPkg, 0, len(specs))
	for _, entry := range specs {
		for _, name := range entry.deps {
			candidates := keys[name]
			if len(candidates) != 1 {
				continue // the lockfile does not identify the target version
			}
			for key := range candidates {
				entry.pkg.Deps = append(entry.pkg.Deps, key)
			}
		}
		out = append(out, entry.pkg)
	}
	return out
}

func parseGradleLock(text string) []lockPkg { return parseGradleCoordinates(text, true) }

func parseLegacyGradleLock(text string) []lockPkg { return parseGradleCoordinates(text, false) }

// Gradle locks identify components and configurations, but record neither
// dependency edges nor which components were declared directly.
func parseGradleCoordinates(text string, hasConfiguration bool) []lockPkg {
	var out []lockPkg
	for _, raw := range strings.Split(text, "\n") {
		coordinate := strings.TrimSpace(raw)
		if coordinate == "" || strings.HasPrefix(coordinate, "#") {
			continue
		}
		if hasConfiguration {
			var ok bool
			coordinate, _, ok = strings.Cut(coordinate, "=")
			if !ok {
				continue
			}
		}
		parts := strings.Split(coordinate, ":")
		if len(parts) != 3 || !coordinatePart.MatchString(parts[0]) || !coordinatePart.MatchString(parts[1]) ||
			!coordinatePart.MatchString(parts[2]) {
			continue
		}
		out = append(out, lockPkg{Ecosystem: "maven", Name: parts[0] + ":" + parts[1], Version: parts[2], Source: "registry"})
	}
	return out
}
