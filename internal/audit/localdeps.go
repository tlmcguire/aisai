package audit

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/tlmcguire/aisai/internal/model"
)

// localDep is one dependency a project declares in a manifest.
type localDep struct {
	Ecosystem string
	Name      string
	Version   string
}

var (
	pyReqPattern  = regexp.MustCompile(`^([A-Za-z0-9][A-Za-z0-9._-]*)\s*(?:\[[^\]]*\])?\s*([<>=!~][^;#]*)?`)
	tomlStrPair   = regexp.MustCompile(`^"?([A-Za-z0-9_.-]+)"?\s*=\s*(?:"([^"]*)"|\{[^}]*version\s*=\s*"([^"]*)")`)
	goRequireLine = regexp.MustCompile(`^(?:require\s+)?([A-Za-z0-9._~/-]+\.[A-Za-z0-9._~/-]+)\s+(v[^\s]+)`)
)

// readLocalDeps reads the manifests in a single project directory.
func readLocalDeps(dir string, readMaven func(string, string) []localDep) ([]localDep, []string) {
	var deps []localDep
	var found []string
	read := func(name string, parse func(string) []localDep) {
		if data, ok := readProjectFile(filepath.Join(dir, name), maxManifestBytes); ok {
			found = append(found, name)
			deps = append(deps, parse(data)...)
		}
	}

	matches, _ := filepath.Glob(filepath.Join(dir, "requirements*.txt"))
	sort.Strings(matches)
	for _, path := range matches {
		read(filepath.Base(path), parseRequirements)
	}
	read("pyproject.toml", parsePyproject)
	read("package.json", parsePackageJSON)
	read("composer.json", parseComposerManifest)
	read("pom.xml", func(text string) []localDep { return readMaven(dir, text) })
	read("go.mod", parseGoMod)
	read("Cargo.toml", parseCargo)
	return deps, found
}

// readProjectFile accepts bounded regular files only. Dependency inputs must
// not follow a symlink outside the selected project.
func readProjectFile(path string, limit int64) (string, bool) {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > limit {
		return "", false
	}
	f, err := os.Open(path)
	if err != nil {
		return "", false
	}
	defer f.Close()
	if opened, err := f.Stat(); err != nil || !os.SameFile(info, opened) {
		return "", false
	}
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	return string(data), err == nil && int64(len(data)) <= limit
}

// unlockedDeclarations retains manifest dependencies without a corresponding
// locked package in the same component, even when another ecosystem is locked.
func unlockedDeclarations(declared []localDep, locked []lockPkg) []localDep {
	covered := make(map[model.PURL]bool, len(locked))
	for _, pkg := range locked {
		covered[model.PackageURLFor(pkg.Ecosystem, pkg.Name, "")] = true
	}
	var out []localDep
	for _, dep := range declared {
		if !covered[model.PackageURLFor(dep.Ecosystem, dep.Name, "")] {
			out = append(out, dep)
		}
	}
	return out
}

func parseRequirements(text string) []localDep {
	var out []localDep
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, "-") {
			continue
		}
		if m := pyReqPattern.FindStringSubmatch(line); m != nil {
			out = append(out, localDep{"pypi", m[1], strings.TrimSpace(m[2])})
		}
	}
	return out
}

// parsePyproject reads the quoted entries of `dependencies = [ ... ]` in the
// [project] table.
func parsePyproject(text string) []localDep {
	var out []localDep
	inProject, inList := false, false
	for _, raw := range strings.Split(text, "\n") {
		line := strings.TrimSpace(raw)
		switch {
		case strings.HasPrefix(line, "["):
			inProject = line == "[project]"
			inList = false
			continue
		case !inProject:
			continue
		}
		if strings.HasPrefix(line, "dependencies") && strings.Contains(line, "[") {
			inList = true
			line = line[strings.Index(line, "[")+1:]
		}
		if !inList {
			continue
		}
		for _, part := range regexp.MustCompile(`"([^"]+)"|'([^']+)'`).FindAllStringSubmatch(line, -1) {
			spec := part[1] + part[2]
			if m := pyReqPattern.FindStringSubmatch(spec); m != nil {
				out = append(out, localDep{"pypi", m[1], strings.TrimSpace(m[2])})
			}
		}
		if strings.Contains(line, "]") {
			inList = false
		}
	}
	return out
}

func parsePackageJSON(text string) []localDep {
	var pkg struct {
		Dependencies         map[string]string `json:"dependencies"`
		DevDependencies      map[string]string `json:"devDependencies"`
		OptionalDependencies map[string]string `json:"optionalDependencies"`
	}
	if json.Unmarshal([]byte(text), &pkg) != nil {
		return nil
	}
	var out []localDep
	for _, group := range []map[string]string{pkg.Dependencies, pkg.OptionalDependencies, pkg.DevDependencies} {
		names := make([]string, 0, len(group))
		for n := range group {
			names = append(names, n)
		}
		sort.Strings(names)
		for _, n := range names {
			out = append(out, localDep{"npm", n, group[n]})
		}
	}
	return out
}

func parseGoMod(text string) []localDep {
	var out []localDep
	inBlock := false
	for _, raw := range strings.Split(text, "\n") {
		line := strings.TrimSpace(strings.SplitN(raw, "//", 2)[0])
		switch {
		case strings.HasPrefix(line, "require ("):
			inBlock = true
			continue
		case line == ")":
			inBlock = false
			continue
		}
		if !inBlock && !strings.HasPrefix(line, "require ") {
			continue
		}
		if m := goRequireLine.FindStringSubmatch(line); m != nil {
			out = append(out, localDep{"golang", m[1], m[2]})
		}
	}
	return out
}

// parseCargo reads the [dependencies] and [build-dependencies] tables.
func parseCargo(text string) []localDep {
	var out []localDep
	in := false
	for _, raw := range strings.Split(text, "\n") {
		line := strings.TrimSpace(raw)
		if strings.HasPrefix(line, "[") {
			in = line == "[dependencies]" || line == "[build-dependencies]"
			continue
		}
		if !in {
			continue
		}
		if m := tomlStrPair.FindStringSubmatch(line); m != nil {
			out = append(out, localDep{"cargo", m[1], m[2] + m[3]})
		}
	}
	return out
}

// localGraph turns the declared dependencies of a folder into packages and
// edges below its root package. manifest names the file the declarations
// came from, which is where the edges are recorded. Every version that is a
// range rather than an exact pin is reported as a skipped node, so the audit
// says so instead of silently showing an unresolved requirement.
func localGraph(root model.Package, deps []localDep, manifest string) ([]model.Package, []model.GraphEdge, []model.SkippedNode) {
	if manifest == "" {
		manifest = "manifest"
	}
	pkgs := []model.Package{root}
	var edges []model.GraphEdge
	var skipped []model.SkippedNode
	seen := map[model.PURL]bool{root.PURL: true}
	for _, d := range deps {
		version := d.Version
		if version == "" {
			version = "*"
		}
		if isVersionRange(version) {
			skipped = append(skipped, model.SkippedNode{
				Ecosystem: d.Ecosystem,
				Name:      d.Name,
				Version:   version,
				Reason:    "unresolved-range",
				Note:      "declared in " + manifest + "; the range was not resolved",
			})
		}
		p := model.PackageURLFor(d.Ecosystem, d.Name, version)
		if seen[p] {
			continue
		}
		seen[p] = true
		pkgs = append(pkgs, model.Package{PURL: p, Name: d.Name, Version: version, Ecosystem: d.Ecosystem, Direct: true, Resolution: "manifest"})
		edges = append(edges, model.GraphEdge{Source: root.PURL, Target: p, Kind: "manifest", From: manifest})
	}
	return pkgs, edges, skipped
}

// isVersionRange reports whether a declared version is a range — anything
// that is not one exact version. A dependency pinned to "1.2.3" says exactly
// what will be installed; "^1.2", ">=1.2" or a bare "*" does not, and none
// of those can be looked up in an advisory database by name and version.
func isVersionRange(version string) bool {
	v := strings.TrimSpace(version)
	if v == "" || v == "*" {
		return true
	}
	return strings.ContainsAny(v, "<>~=!^*[](),")
}
