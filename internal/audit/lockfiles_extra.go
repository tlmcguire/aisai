package audit

import (
	"encoding/json"
	"sort"
	"strings"
)

func parseComposerManifest(text string) []localDep {
	var manifest struct {
		Require    map[string]string `json:"require"`
		RequireDev map[string]string `json:"require-dev"`
	}
	if json.Unmarshal([]byte(text), &manifest) != nil {
		return nil
	}
	var out []localDep
	for _, entries := range []map[string]string{manifest.Require, manifest.RequireDev} {
		names := make([]string, 0, len(entries))
		for name := range entries {
			if strings.Contains(name, "/") {
				names = append(names, name)
			}
		}
		sort.Strings(names)
		for _, name := range names {
			out = append(out, localDep{"composer", name, entries[name]})
		}
	}
	return out
}

func parseComposerLock(text string, declared []localDep) []lockPkg {
	type metadata struct {
		Name    string            `json:"name"`
		Version string            `json:"version"`
		Require map[string]string `json:"require"`
		Dist    struct {
			Type string `json:"type"`
		} `json:"dist"`
	}
	var doc struct {
		Packages []metadata `json:"packages"`
		Dev      []metadata `json:"packages-dev"`
	}
	if json.Unmarshal([]byte(text), &doc) != nil {
		return nil
	}
	direct := map[string]bool{}
	for _, dep := range declared {
		if dep.Ecosystem == "composer" {
			direct[dep.Name] = true
		}
	}
	entries := append(doc.Packages, doc.Dev...)
	keys := map[string]string{}
	for _, pkg := range entries {
		if pkg.Name != "" && pkg.Version != "" {
			keys[pkg.Name] = lockKey("composer", pkg.Name, pkg.Version)
		}
	}
	var out []lockPkg
	for _, pkg := range entries {
		if keys[pkg.Name] == "" || pkg.Version == "" {
			continue
		}
		source := "registry"
		if pkg.Dist.Type == "path" {
			source = "path"
		} else if strings.HasPrefix(pkg.Version, "dev-") || strings.HasSuffix(pkg.Version, "-dev") {
			source = "git"
		}
		result := lockPkg{Ecosystem: "composer", Name: pkg.Name, Version: pkg.Version, Source: source, Direct: direct[pkg.Name]}
		for name := range pkg.Require {
			if key := keys[name]; key != "" {
				result.Deps = append(result.Deps, key)
			}
		}
		sort.Strings(result.Deps)
		out = append(out, result)
	}
	return out
}

func parseNuGetLock(text string) []lockPkg {
	type metadata struct {
		Type         string            `json:"type"`
		Resolved     string            `json:"resolved"`
		Dependencies map[string]string `json:"dependencies"`
	}
	var doc struct {
		Frameworks map[string]map[string]metadata `json:"dependencies"`
	}
	if json.Unmarshal([]byte(text), &doc) != nil {
		return nil
	}
	frameworks := make([]string, 0, len(doc.Frameworks))
	for framework := range doc.Frameworks {
		frameworks = append(frameworks, framework)
	}
	sort.Strings(frameworks)
	var out []lockPkg
	for _, framework := range frameworks {
		entries := doc.Frameworks[framework]
		keys := map[string]string{}
		names := make([]string, 0, len(entries))
		for name, pkg := range entries {
			if pkg.Resolved != "" && pkg.Type != "Project" {
				keys[strings.ToLower(name)] = lockKey("nuget", name, pkg.Resolved)
				names = append(names, name)
			}
		}
		sort.Strings(names)
		for _, name := range names {
			pkg := entries[name]
			result := lockPkg{Ecosystem: "nuget", Name: name, Version: pkg.Resolved, Source: "registry", Direct: pkg.Type == "Direct"}
			for dep := range pkg.Dependencies {
				if key := keys[strings.ToLower(dep)]; key != "" {
					result.Deps = append(result.Deps, key)
				}
			}
			sort.Strings(result.Deps)
			out = append(out, result)
		}
	}
	return out
}
