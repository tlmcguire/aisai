package audit

import (
	"regexp"
	"sort"
	"strings"
)

// This file reads the lockfiles of yarn (classic and Berry), pnpm and uv.
//
//   - yarn.lock v1: https://classic.yarnpkg.com/lang/en/docs/yarn-lock/
//   - yarn.lock Berry: https://yarnpkg.com/advanced/lexicon#lockfile
//   - pnpm-lock.yaml: https://pnpm.io/git#lockfiles (versions 6 and 9)
//   - uv.lock: https://docs.astral.sh/uv/concepts/projects/layout/#the-lockfile

/* ----------------------------------------------------------- mini YAML */

// yamlVal is a value of the block-mapping subset of YAML that yarn Berry and
// pnpm lockfiles use: a scalar, or a nested mapping. Lists and flow
// collections ({...}, [...]) are kept as scalar text, which is enough: none
// of the fields read here are lists.
type yamlVal struct {
	scalar string
	m      *yamlMap
}

type yamlMap struct {
	keys []string
	vals map[string]*yamlVal
}

func newYamlMap() *yamlMap { return &yamlMap{vals: map[string]*yamlVal{}} }

func (m *yamlMap) get(k string) *yamlVal {
	if m == nil {
		return nil
	}
	return m.vals[k]
}

// str is the scalar at key k, or "".
func (m *yamlMap) str(k string) string {
	if v := m.get(k); v != nil {
		return v.scalar
	}
	return ""
}

// sub is the mapping at key k, or nil.
func (m *yamlMap) sub(k string) *yamlMap {
	if v := m.get(k); v != nil {
		return v.m
	}
	return nil
}

func yamlUnquote(s string) string {
	s = strings.TrimSpace(s)
	if len(s) >= 2 && (s[0] == '"' && s[len(s)-1] == '"' || s[0] == '\'' && s[len(s)-1] == '\'') {
		return s[1 : len(s)-1]
	}
	return s
}

// yamlSplitKey splits "key: value" / "key:" into key and rest. The key may
// be quoted and may itself contain ": "-free colons (URLs).
func yamlSplitKey(line string) (key, rest string, ok bool) {
	if line == "" {
		return "", "", false
	}
	if line[0] == '"' || line[0] == '\'' {
		q := line[0]
		end := strings.IndexByte(line[1:], q)
		if end < 0 {
			return "", "", false
		}
		key = line[1 : end+1]
		after := line[end+2:]
		if !strings.HasPrefix(after, ":") {
			return "", "", false
		}
		return key, strings.TrimSpace(after[1:]), true
	}
	if strings.HasSuffix(line, ":") {
		return line[:len(line)-1], "", true
	}
	if i := strings.Index(line, ": "); i > 0 {
		return line[:i], strings.TrimSpace(line[i+2:]), true
	}
	return "", "", false
}

// parseYAMLMap parses text as nested block mappings.
func parseYAMLMap(text string) *yamlMap {
	type frame struct {
		indent int
		m      *yamlMap
	}
	root := newYamlMap()
	stack := []frame{{-1, root}}
	for _, raw := range strings.Split(text, "\n") {
		raw = strings.TrimRight(raw, " \t\r")
		trim := strings.TrimLeft(raw, " ")
		if trim == "" || strings.HasPrefix(trim, "#") || strings.HasPrefix(trim, "- ") {
			continue
		}
		indent := len(raw) - len(trim)
		key, rest, ok := yamlSplitKey(trim)
		if !ok {
			continue
		}
		for len(stack) > 1 && indent <= stack[len(stack)-1].indent {
			stack = stack[:len(stack)-1]
		}
		parent := stack[len(stack)-1].m
		v := &yamlVal{}
		if _, dup := parent.vals[key]; !dup {
			parent.keys = append(parent.keys, key)
		}
		parent.vals[key] = v
		if rest == "" {
			v.m = newYamlMap()
			stack = append(stack, frame{indent, v.m})
		} else {
			v.scalar = yamlUnquote(rest)
		}
	}
	return root
}

/* ------------------------------------------------------------- yarn v1 */

// yarnV1Name is the package name of a yarn spec ("name@range",
// "@scope/name@range").
func yarnSpecName(spec string) string {
	if i := strings.LastIndex(spec, "@"); i > 0 {
		return spec[:i]
	}
	return spec
}

// parseYarnLock reads yarn.lock, classic or Berry, whichever the file is.
func parseYarnLock(text string, declared []localDep) []lockPkg {
	if strings.Contains(text, "__metadata:") {
		return parseYarnBerry(text)
	}
	return parseYarnClassic(text, declared)
}

// parseYarnClassic reads a yarn v1 lockfile: entries headed by the specs
// ("name@range") they satisfy, with a version and a dependencies block.
// The lockfile does not say which packages the project asked for, so the
// direct ones come from the manifests (declared).
func parseYarnClassic(text string, declared []localDep) []lockPkg {
	type entry struct {
		name, version, resolved string
		specs                   []string
		deps                    [][2]string // name, range
	}
	var entries []*entry
	var cur *entry
	inDeps := false
	for _, raw := range strings.Split(text, "\n") {
		raw = strings.TrimRight(raw, " \t\r")
		if raw == "" || strings.HasPrefix(raw, "#") {
			continue
		}
		indent := len(raw) - len(strings.TrimLeft(raw, " "))
		line := strings.TrimSpace(raw)
		switch {
		case indent == 0 && strings.HasSuffix(line, ":"):
			cur = &entry{}
			inDeps = false
			for _, s := range strings.Split(strings.TrimSuffix(line, ":"), ",") {
				s = yamlUnquote(strings.TrimSpace(s))
				if s != "" {
					cur.specs = append(cur.specs, s)
				}
			}
			if len(cur.specs) > 0 {
				cur.name = yarnSpecName(cur.specs[0])
				entries = append(entries, cur)
			}
		case cur == nil:
		case indent == 2:
			inDeps = line == "dependencies:" || line == "optionalDependencies:"
			if strings.HasPrefix(line, "version ") {
				cur.version = yamlUnquote(strings.TrimPrefix(line, "version "))
			} else if strings.HasPrefix(line, "resolved ") {
				cur.resolved = yamlUnquote(strings.TrimPrefix(line, "resolved "))
			}
		case indent == 4 && inDeps:
			sp := strings.IndexAny(line, " \t")
			if sp < 0 {
				continue
			}
			cur.deps = append(cur.deps, [2]string{yamlUnquote(line[:sp]), yamlUnquote(line[sp+1:])})
		}
	}
	bySpec := map[string]*entry{}
	for _, e := range entries {
		for _, s := range e.specs {
			bySpec[s] = e
		}
	}
	direct := map[string]bool{}
	for _, d := range declared {
		if d.Ecosystem == "npm" {
			direct[d.Name] = true
		}
	}
	seen := map[string]bool{}
	var out []lockPkg
	for _, e := range entries {
		if e.version == "" {
			continue
		}
		k := lockKey("npm", e.name, e.version)
		if seen[k] {
			continue
		}
		seen[k] = true
		lp := lockPkg{Ecosystem: "npm", Name: e.name, Version: e.version, Source: npmSourceOf(e.resolved), Direct: direct[e.name]}
		for _, d := range e.deps {
			if t := bySpec[d[0]+"@"+d[1]]; t != nil && t.version != "" {
				lp.Deps = append(lp.Deps, lockKey("npm", t.name, t.version))
			}
		}
		out = append(out, lp)
	}
	return out
}

// npmSourceOf classifies a resolved URL: registry tarballs are "registry".
func npmSourceOf(resolved string) string {
	switch {
	case resolved == "":
		return "registry"
	case strings.HasPrefix(resolved, "git+"), strings.HasPrefix(resolved, "git:"),
		strings.Contains(resolved, "codeload.github.com"), strings.Contains(resolved, "github.com/") && !strings.Contains(resolved, "/-/"):
		return "git"
	case strings.HasPrefix(resolved, "file:"), strings.HasPrefix(resolved, "link:"):
		return "path"
	default:
		return "registry"
	}
}

/* ----------------------------------------------------------- yarn Berry */

// berryResolution splits "name@protocol:reference" into name and the part
// after the "@".
func berrySplit(locator string) (name, ref string) {
	i := strings.LastIndex(locator, "@")
	// A scoped name starts with "@"; the separator is the first "@" after it.
	if strings.HasPrefix(locator, "@") {
		i = strings.Index(locator[1:], "@") + 1
	} else {
		i = strings.Index(locator, "@")
	}
	if i <= 0 {
		return locator, ""
	}
	return locator[:i], locator[i+1:]
}

func parseYarnBerry(text string) []lockPkg {
	root := parseYAMLMap(text)
	type entry struct {
		name, version, source string
		workspace             bool
		deps                  [][2]string
	}
	bySpec := map[string]*entry{}
	var entries []*entry
	for _, header := range root.keys {
		body := root.sub(header)
		if body == nil || header == "__metadata" {
			continue
		}
		name, ref := berrySplit(yamlUnquote(body.str("resolution")))
		if name == "" {
			continue
		}
		e := &entry{name: name, version: body.str("version")}
		switch {
		case strings.HasPrefix(ref, "workspace:"):
			e.workspace = true
		case strings.HasPrefix(ref, "npm:"):
			e.source = "registry"
		case strings.HasPrefix(ref, "file:"), strings.HasPrefix(ref, "link:"), strings.HasPrefix(ref, "portal:"):
			e.source = "path"
		case strings.HasPrefix(ref, "patch:"):
			e.source = "registry"
		default: // git, github, http tarballs
			e.source = "git"
		}
		for _, dn := range body.sub("dependencies").keysOrNil() {
			e.deps = append(e.deps, [2]string{dn, body.sub("dependencies").str(dn)})
		}
		for _, dn := range body.sub("optionalDependencies").keysOrNil() {
			e.deps = append(e.deps, [2]string{dn, body.sub("optionalDependencies").str(dn)})
		}
		entries = append(entries, e)
		for _, spec := range strings.Split(header, ",") {
			bySpec[strings.TrimSpace(spec)] = e
		}
	}
	// A dependency "name: range" refers to the spec "name@range", where a
	// bare range means "npm:range".
	lookup := func(dn, rng string) *entry {
		if t := bySpec[dn+"@"+rng]; t != nil {
			return t
		}
		return bySpec[dn+"@npm:"+rng]
	}
	direct := map[*entry]bool{}
	for _, e := range entries {
		if e.workspace {
			for _, d := range e.deps {
				if t := lookup(d[0], d[1]); t != nil && !t.workspace {
					direct[t] = true
				}
			}
		}
	}
	seen := map[string]bool{}
	var out []lockPkg
	for _, e := range entries {
		if e.workspace || e.version == "" {
			continue
		}
		k := lockKey("npm", e.name, e.version)
		if seen[k] {
			continue
		}
		seen[k] = true
		lp := lockPkg{Ecosystem: "npm", Name: e.name, Version: e.version, Source: e.source, Direct: direct[e]}
		for _, d := range e.deps {
			if t := lookup(d[0], d[1]); t != nil && !t.workspace && t.version != "" {
				lp.Deps = append(lp.Deps, lockKey("npm", t.name, t.version))
			}
		}
		out = append(out, lp)
	}
	return out
}

func (m *yamlMap) keysOrNil() []string {
	if m == nil {
		return nil
	}
	return m.keys
}

/* ----------------------------------------------------------------- pnpm */

var pnpmPeerSuffix = regexp.MustCompile(`\(.*$`)

// pnpmSplit splits a lockfile package key ("/name@1.0.0(peer@2)" in version
// 6, "name@1.0.0(peer@2)" in version 9) into name and version without the
// peer suffix.
func pnpmSplit(key string) (name, version string) {
	key = strings.TrimPrefix(key, "/")
	key = pnpmPeerSuffix.ReplaceAllString(key, "")
	return berrySplit(key)
}

// pnpmDepTarget resolves the value of a dependency entry of a package: a
// plain version ("2.1.3(peer@1)"), or an alias "other@1.0.0" / "/other@1.0.0".
func pnpmDepTarget(depName, value string) (name, version string) {
	value = pnpmPeerSuffix.ReplaceAllString(strings.TrimPrefix(value, "/"), "")
	if n, v := berrySplit(value); n != "" && v != "" && !strings.HasPrefix(value, "link:") {
		return n, v
	}
	return depName, value
}

// pnpmSource classifies the version part of a lockfile entry.
func pnpmSource(version string) string {
	switch {
	case strings.HasPrefix(version, "link:"), strings.HasPrefix(version, "file:"):
		return "path"
	case strings.Contains(version, "/") || strings.Contains(version, ":"):
		return "git"
	default:
		return "registry"
	}
}

// parsePnpmLock reads pnpm-lock.yaml version 6 (dependencies inside each
// "packages" entry) and version 9 (dependencies in "snapshots"). Peer
// suffixes make several keys for one package; they are one node here, with
// their dependencies merged. Importers (the root project and workspace
// members) give the direct dependencies.
func parsePnpmLock(text string) []lockPkg {
	root := parseYAMLMap(text)
	type node struct {
		name, version string
		deps          map[string]bool
	}
	nodes := map[string]*node{}
	var order []string
	get := func(name, version string) *node {
		k := lockKey("npm", name, version)
		if n := nodes[k]; n != nil {
			return n
		}
		n := &node{name: name, version: version, deps: map[string]bool{}}
		nodes[k] = n
		order = append(order, k)
		return n
	}
	addPackages := func(section *yamlMap) {
		for _, key := range section.keysOrNil() {
			name, version := pnpmSplit(key)
			if name == "" || version == "" {
				continue
			}
			n := get(name, version)
			body := section.sub(key)
			for _, group := range []string{"dependencies", "optionalDependencies"} {
				g := body.sub(group)
				for _, dn := range g.keysOrNil() {
					tn, tv := pnpmDepTarget(dn, g.str(dn))
					if strings.HasPrefix(tv, "link:") {
						continue
					}
					n.deps[lockKey("npm", tn, tv)] = true
					get(tn, tv)
				}
			}
		}
	}
	addPackages(root.sub("packages"))
	addPackages(root.sub("snapshots")) // version 9

	direct := map[string]bool{}
	collect := func(m *yamlMap) {
		for _, group := range []string{"dependencies", "devDependencies", "optionalDependencies"} {
			g := m.sub(group)
			for _, dn := range g.keysOrNil() {
				v := g.sub(dn)
				if v == nil {
					continue
				}
				ver := v.str("version")
				if ver == "" || strings.HasPrefix(ver, "link:") {
					continue
				}
				tn, tv := pnpmDepTarget(dn, ver)
				direct[lockKey("npm", tn, tv)] = true
				get(tn, tv)
			}
		}
	}
	collect(root) // version 6, a single project
	if imp := root.sub("importers"); imp != nil {
		for _, k := range imp.keys {
			collect(imp.sub(k))
		}
	}

	var out []lockPkg
	for _, k := range order {
		n := nodes[k]
		lp := lockPkg{Ecosystem: "npm", Name: n.name, Version: n.version, Source: pnpmSource(n.version), Direct: direct[k]}
		for d := range n.deps {
			lp.Deps = append(lp.Deps, d)
		}
		sort.Strings(lp.Deps)
		out = append(out, lp)
	}
	return out
}

/* ------------------------------------------------------------------- uv */

var (
	uvInline    = regexp.MustCompile(`(\w[\w-]*)\s*=\s*(?:"([^"]*)"|\{[^}]*\})`)
	uvDepName   = regexp.MustCompile(`name\s*=\s*"([^"]+)"`)
	uvDepVer    = regexp.MustCompile(`version\s*=\s*"([^"]+)"`)
	uvSourceKey = regexp.MustCompile(`source\s*=\s*\{\s*(\w+)\s*=`)
)

// parseUvLock reads uv.lock. Each [[package]] lists its dependencies as
// inline tables ({ name = "x", version = "1", marker = "..." }); the project
// itself has a source of "virtual" or "editable", and its dependencies and
// dev-dependency groups are the direct ones. Marker conditions are not
// evaluated: an edge that applies only on some platforms is kept, since the
// package may be installed there.
func parseUvLock(text string) []lockPkg {
	type dep struct{ name, version string }
	type raw struct {
		name, version, source string
		project               bool
		deps                  []dep
		direct                []dep
	}
	var pkgs []*raw
	var cur *raw
	section := "package"
	collecting := "" // "deps" or "direct" while inside a multi-line list
	addDeps := func(s string, into string) {
		for _, m := range regexp.MustCompile(`\{[^}]*\}`).FindAllString(s, -1) {
			nm := uvDepName.FindStringSubmatch(m)
			if nm == nil {
				continue
			}
			d := dep{name: nm[1]}
			if vm := uvDepVer.FindStringSubmatch(m); vm != nil {
				d.version = vm[1]
			}
			if into == "deps" {
				cur.deps = append(cur.deps, d)
			} else {
				cur.direct = append(cur.direct, d)
			}
		}
	}
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		switch {
		case line == "[[package]]":
			cur = &raw{}
			pkgs = append(pkgs, cur)
			section = "package"
			collecting = ""
			continue
		case cur == nil:
			continue
		case strings.HasPrefix(line, "[["): // [[package.wheels]] and the like
			section = "other"
			collecting = ""
			continue
		case strings.HasPrefix(line, "["):
			section = line
			collecting = ""
			continue
		}
		if collecting != "" {
			addDeps(line, collecting)
			if strings.HasPrefix(line, "]") || strings.HasSuffix(line, "]") && !strings.Contains(line, "{") {
				collecting = ""
			}
			continue
		}
		switch section {
		case "package":
			switch {
			case strings.HasPrefix(line, "name ="):
				if m := tomlKV.FindStringSubmatch(line); m != nil {
					cur.name = m[2]
				}
			case strings.HasPrefix(line, "version ="):
				if m := tomlKV.FindStringSubmatch(line); m != nil {
					cur.version = m[2]
				}
			case strings.HasPrefix(line, "source ="):
				if m := uvSourceKey.FindStringSubmatch(line); m != nil {
					cur.source = m[1]
					cur.project = m[1] == "virtual" || m[1] == "editable"
				}
			case strings.HasPrefix(line, "dependencies = ["):
				rest := strings.TrimPrefix(line, "dependencies = [")
				addDeps(rest, "deps")
				if !strings.Contains(rest, "]") {
					collecting = "deps"
				}
			}
		case "[package.dev-dependencies]", "[package.optional-dependencies]":
			if i := strings.Index(line, "= ["); i > 0 {
				rest := line[i+3:]
				addDeps(rest, "direct")
				if !strings.Contains(rest, "]") {
					collecting = "direct"
				}
			}
		}
	}

	byName := map[string][]*raw{}
	for _, p := range pkgs {
		if p.name != "" && !p.project {
			byName[pyName(p.name)] = append(byName[pyName(p.name)], p)
		}
	}
	resolve := func(d dep) *raw {
		cands := byName[pyName(d.name)]
		for _, c := range cands {
			if d.version == "" || c.version == d.version {
				return c
			}
		}
		return nil
	}
	kind := func(src string) string {
		switch src {
		case "registry":
			return "registry"
		case "git":
			return "git"
		case "url":
			return "url"
		default:
			return "path"
		}
	}
	direct := map[*raw]bool{}
	for _, p := range pkgs {
		if p.project {
			for _, d := range append(append([]dep{}, p.deps...), p.direct...) {
				if t := resolve(d); t != nil {
					direct[t] = true
				}
			}
		}
	}
	var out []lockPkg
	for _, p := range pkgs {
		if p.project || p.name == "" || p.version == "" {
			continue
		}
		lp := lockPkg{Ecosystem: "pypi", Name: p.name, Version: p.version, Source: kind(p.source), Direct: direct[p]}
		for _, d := range p.deps {
			if t := resolve(d); t != nil {
				lp.Deps = append(lp.Deps, lockKey("pypi", t.name, t.version))
			}
		}
		out = append(out, lp)
	}
	return out
}
