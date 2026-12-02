package audit

import (
	"context"
	"encoding/xml"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

const maxManifestBytes = 2 << 20

var mavenProperty = regexp.MustCompile(`\$\{([^{}]+)\}`)

type mavenCoordinates struct {
	GroupID    string `xml:"groupId"`
	ArtifactID string `xml:"artifactId"`
	Version    string `xml:"version"`
}

type mavenDependency struct {
	mavenCoordinates
	Scope      string `xml:"scope"`
	Type       string `xml:"type"`
	Classifier string `xml:"classifier"`
}

type mavenPOM struct {
	XMLName xml.Name `xml:"project"`
	mavenCoordinates
	Parent struct {
		mavenCoordinates
		RelativePath *string `xml:"relativePath"`
	} `xml:"parent"`
	mavenDependencyModel
	Profiles []mavenProfile `xml:"profiles>profile"`
}

type mavenDependencyModel struct {
	Properties struct {
		Values []struct {
			XMLName xml.Name
			Value   string `xml:",chardata"`
		} `xml:",any"`
	} `xml:"properties"`
	Managed []mavenDependency `xml:"dependencyManagement>dependencies>dependency"`
	Direct  []mavenDependency `xml:"dependencies>dependency"`
}

type mavenProfile struct {
	ID         string `xml:"id"`
	Activation struct {
		Default    string                       `xml:"activeByDefault"`
		Conditions []struct{ XMLName xml.Name } `xml:",any"`
	} `xml:"activation"`
	mavenDependencyModel
}

func decodeMavenPOM(text string, profiles map[string]bool) *mavenPOM {
	var pom mavenPOM
	if xml.Unmarshal([]byte(text), &pom) != nil {
		return nil
	}
	pom.applyProfiles(profiles)
	return &pom
}

// applyProfiles uses explicit project profile flags and infers defaults only
// when another profile in this POM cannot override them.
func (p *mavenPOM) applyProfiles(configured map[string]bool) {
	useDefaults := true
	for _, profile := range p.Profiles {
		active, explicit := configured[strings.TrimSpace(profile.ID)]
		if active || !explicit && len(profile.Activation.Conditions) > 0 {
			useDefaults = false
			break
		}
	}
	for _, profile := range p.Profiles {
		active, explicit := configured[strings.TrimSpace(profile.ID)]
		if !active && (explicit || !useDefaults || !strings.EqualFold(strings.TrimSpace(profile.Activation.Default), "true")) {
			continue
		}
		p.Properties.Values = append(p.Properties.Values, profile.Properties.Values...)
		p.Managed = append(p.Managed, profile.Managed...)
		p.Direct = append(p.Direct, profile.Direct...)
	}
}

// mavenProjectProfiles reads only the checkout's Maven options file. Maven
// 3.9 stores one argument per line, but older files may place -P and its
// value on the same line.
func mavenProjectProfiles(root string) map[string]bool {
	dir := filepath.Join(root, ".mvn")
	if info, err := os.Lstat(dir); err != nil || !info.IsDir() {
		return nil
	}
	content, ok := readProjectFile(filepath.Join(dir, "maven.config"), 64<<10)
	if !ok {
		return nil
	}
	profiles := map[string]bool{}
	expectValue := false
	for _, raw := range strings.Split(content, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		switch {
		case expectValue:
			expectValue = false
		case line == "-P" || line == "--activate-profiles":
			expectValue = true
			continue
		case strings.HasPrefix(line, "-P"):
			line = strings.TrimPrefix(strings.TrimSpace(line[2:]), "=")
		case strings.HasPrefix(line, "--activate-profiles="):
			line = strings.TrimPrefix(line, "--activate-profiles=")
		case strings.HasPrefix(line, "--activate-profiles "):
			line = strings.TrimSpace(strings.TrimPrefix(line, "--activate-profiles"))
		default:
			continue
		}
		for _, rawID := range strings.Split(strings.Trim(strings.TrimSpace(line), "\"'"), ",") {
			id := strings.TrimSpace(rawID)
			active := !strings.HasPrefix(id, "-") && !strings.HasPrefix(id, "!")
			id = strings.TrimLeft(id, "-!?")
			if !coordinatePart.MatchString(id) {
				continue
			}
			prior, exists := profiles[id]
			profiles[id] = active && (!exists || prior)
		}
	}
	return profiles
}

type mavenPOMSource interface {
	POM(ctx context.Context, name, version string) (string, error)
}

// projectMavenDeclarations reads local models first, then uses the configured
// registry for unresolved pinned parents and imports when permitted.
func projectMavenDeclarations(ctx context.Context, root string, dirs []string, registry mavenPOMSource) func(string, string) []localDep {
	reader := &localMavenReader{
		dirs: dirs, allowed: make(map[string]bool, len(dirs)),
		cache: map[string]*mavenPOM{}, remaining: 16 << 20,
		ctx: ctx, registry: registry, remoteCache: map[mavenCoordinates]*mavenPOM{}, remainingRemote: 32,
		profiles: mavenProjectProfiles(root),
	}
	for _, dir := range dirs {
		reader.allowed[filepath.Clean(dir)] = true
	}
	return func(dir, text string) []localDep {
		pom := decodeMavenPOM(text, reader.profiles)
		if pom == nil {
			return nil
		}
		path := filepath.Join(dir, "pom.xml")
		return mavenDeclarations(reader.lineage(path, pom), reader.bom)
	}
}

type localMavenReader struct {
	dirs            []string
	allowed         map[string]bool
	cache           map[string]*mavenPOM
	bomPaths        map[mavenCoordinates]string
	remaining       int
	ctx             context.Context
	registry        mavenPOMSource
	remoteCache     map[mavenCoordinates]*mavenPOM
	remainingRemote int
	profiles        map[string]bool
}

func (r *localMavenReader) read(path string) *mavenPOM {
	if pom, ok := r.cache[path]; ok {
		return pom
	}
	var pom *mavenPOM
	if r.remaining > 0 {
		if text, ok := readProjectFile(path, int64(min(r.remaining, maxManifestBytes))); ok {
			r.remaining -= len(text)
			pom = decodeMavenPOM(text, r.profiles)
		}
	}
	r.cache[path] = pom
	return pom
}

func (r *localMavenReader) lineage(path string, pom *mavenPOM) []*mavenPOM {
	seen := map[mavenCoordinates]bool{pom.coordinates(): true}
	lineage := []*mavenPOM{pom}
	for len(lineage) < 12 {
		ref := pom.Parent
		want := ref.mavenCoordinates.trimmed()
		if want.GroupID == "" || want.ArtifactID == "" || want.Version == "" || seen[want] {
			break
		}
		rel := "../pom.xml"
		if ref.RelativePath != nil {
			rel = strings.TrimSpace(*ref.RelativePath)
		}
		path, pom = r.localParent(path, rel, want)
		if pom == nil {
			pom = r.remote(want)
		}
		if pom == nil {
			break
		}
		seen[want] = true
		lineage = append(lineage, pom)
	}
	return lineage
}

func (r *localMavenReader) localParent(path, rel string, want mavenCoordinates) (string, *mavenPOM) {
	if path == "" || rel == "" || filepath.IsAbs(rel) || filepath.VolumeName(rel) != "" {
		return "", nil
	}
	path = filepath.Join(filepath.Dir(path), filepath.FromSlash(rel))
	if r.allowed[path] {
		path = filepath.Join(path, "pom.xml")
	}
	if r.allowed[filepath.Dir(path)] {
		if pom := r.read(path); pom != nil && pom.coordinates() == want {
			return path, pom
		}
	}
	return "", nil
}

func (r *localMavenReader) remote(want mavenCoordinates) *mavenPOM {
	if pom, found := r.remoteCache[want]; found {
		return pom
	}
	if r.registry == nil || r.remainingRemote == 0 || r.ctx.Err() != nil {
		return nil
	}
	r.remainingRemote--
	r.remoteCache[want] = nil
	text, err := r.registry.POM(r.ctx, want.GroupID+":"+want.ArtifactID, want.Version)
	if err != nil {
		return nil
	}
	pom := decodeMavenPOM(text, r.profiles)
	if pom == nil || pom.coordinates() != want {
		return nil
	}
	r.remoteCache[want] = pom
	return pom
}

func (r *localMavenReader) bom(want mavenCoordinates) []*mavenPOM {
	if r.bomPaths == nil {
		r.bomPaths = map[mavenCoordinates]string{}
		for _, dir := range r.dirs {
			path := filepath.Join(dir, "pom.xml")
			if pom := r.read(path); pom != nil {
				key := pom.coordinates()
				if _, exists := r.bomPaths[key]; exists {
					// Declaring the same release in two files is ambiguous.
					r.bomPaths[key] = ""
				} else {
					r.bomPaths[key] = path
				}
			}
		}
	}
	if path, found := r.bomPaths[want]; found {
		if path == "" {
			return nil
		}
		return r.lineage(path, r.read(path))
	}
	if pom := r.remote(want); pom != nil {
		return r.lineage("", pom)
	}
	return nil
}

func (c mavenCoordinates) trimmed() mavenCoordinates {
	return mavenCoordinates{strings.TrimSpace(c.GroupID), strings.TrimSpace(c.ArtifactID), strings.TrimSpace(c.Version)}
}

func (p *mavenPOM) coordinates() mavenCoordinates {
	c := p.mavenCoordinates.trimmed()
	parent := p.Parent.mavenCoordinates.trimmed()
	if c.GroupID == "" {
		c.GroupID = parent.GroupID
	}
	if c.Version == "" {
		c.Version = parent.Version
	}
	return c
}

func expandMavenProperty(value string, props map[string]string) string {
	value = strings.TrimSpace(value)
	for range 8 {
		if len(value) > 1024 {
			return ""
		}
		match := mavenProperty.FindStringSubmatchIndex(value)
		if match == nil {
			return value
		}
		replacement := props[value[match[2]:match[3]]]
		if replacement == "" || len(replacement) > 1024 {
			return ""
		}
		value = value[:match[0]] + replacement + value[match[1]:]
	}
	return ""
}

func mavenProperties(lineage []*mavenPOM) map[string]string {
	props := map[string]string{}
	for i := len(lineage) - 1; i >= 0; i-- {
		for _, entry := range lineage[i].Properties.Values {
			props[entry.XMLName.Local] = strings.TrimSpace(entry.Value)
		}
	}
	coords := lineage[0].coordinates()
	props["project.groupId"] = coords.GroupID
	props["project.artifactId"] = coords.ArtifactID
	props["project.version"] = coords.Version
	parent := lineage[0].Parent.mavenCoordinates.trimmed()
	props["project.parent.groupId"] = parent.GroupID
	props["project.parent.artifactId"] = parent.ArtifactID
	props["project.parent.version"] = parent.Version
	return props
}

type mavenDependencyKey struct {
	coordinates mavenCoordinates
	kind        string
	classifier  string
}

func mavenKey(dep mavenDependency, expand func(string) string) mavenDependencyKey {
	group, artifact := expand(dep.GroupID), expand(dep.ArtifactID)
	if !coordinatePart.MatchString(group) || !coordinatePart.MatchString(artifact) {
		return mavenDependencyKey{}
	}
	kind := expand(dep.Type)
	if kind == "" {
		kind = "jar"
	}
	return mavenDependencyKey{
		coordinates: mavenCoordinates{GroupID: group, ArtifactID: artifact},
		kind:        kind, classifier: expand(dep.Classifier),
	}
}

type mavenSelection struct {
	version, scope  string
	explicitVersion bool
}

func mergeMavenSelection(s mavenSelection, dep mavenDependency, expand func(string) string) mavenSelection {
	if strings.TrimSpace(dep.Version) != "" {
		s.version = expand(dep.Version)
		s.explicitVersion = true
	}
	if strings.TrimSpace(dep.Scope) != "" {
		s.scope = expand(dep.Scope)
	}
	return s
}

// mavenManagement keeps explicit management ahead of imported BOMs. The
// first import that supplies a coordinate takes precedence over later imports.
func mavenManagement(lineage []*mavenPOM, bom func(mavenCoordinates) []*mavenPOM,
	visiting map[mavenCoordinates]bool, budget *int,
) map[mavenDependencyKey]mavenSelection {
	props := mavenProperties(lineage)
	expand := func(s string) string { return expandMavenProperty(s, props) }
	managed := map[mavenDependencyKey]mavenSelection{}
	for i := len(lineage) - 1; i >= 0; i-- {
		for _, dep := range lineage[i].Managed {
			key := mavenKey(dep, expand)
			if key.coordinates.GroupID != "" && expand(dep.Scope) != "import" {
				managed[key] = mergeMavenSelection(managed[key], dep, expand)
			}
		}
	}
	if len(visiting) >= 8 {
		return managed
	}
	seenImports := map[mavenDependencyKey]bool{}
	for _, pom := range lineage {
		var order []mavenDependencyKey
		versions := map[mavenDependencyKey]string{}
		for _, dep := range pom.Managed {
			if expand(dep.Scope) != "import" {
				continue
			}
			key := mavenKey(dep, expand)
			if key.kind != "pom" || key.coordinates.GroupID == "" || seenImports[key] {
				continue
			}
			if _, exists := versions[key]; !exists {
				order = append(order, key)
			}
			versions[key] = expand(dep.Version)
		}
		for _, key := range order {
			seenImports[key] = true
			ref := key.coordinates
			ref.Version = versions[key]
			if ref.Version == "" || visiting[ref] || *budget == 0 {
				continue
			}
			*budget -= 1
			bomLineage := bom(ref)
			if len(bomLineage) == 0 {
				continue
			}
			visiting[ref] = true
			for key, selection := range mavenManagement(bomLineage, bom, visiting, budget) {
				if _, explicit := managed[key]; !explicit {
					managed[key] = selection
				}
			}
			delete(visiting, ref)
		}
	}
	return managed
}

func mavenDeclarations(lineage []*mavenPOM, bom func(mavenCoordinates) []*mavenPOM) []localDep {
	props := mavenProperties(lineage)
	expand := func(s string) string { return expandMavenProperty(s, props) }
	budget := 32
	managed := mavenManagement(lineage, bom, map[mavenCoordinates]bool{lineage[0].coordinates(): true}, &budget)
	direct := map[mavenDependencyKey]mavenSelection{}
	var order []mavenDependencyKey
	for i := len(lineage) - 1; i >= 0; i-- {
		for _, dep := range lineage[i].Direct {
			key := mavenKey(dep, expand)
			if key.coordinates.GroupID == "" {
				continue
			}
			previous, exists := direct[key]
			if !exists {
				order = append(order, key)
			}
			direct[key] = mergeMavenSelection(previous, dep, expand)
		}
	}

	var out []localDep
	for _, key := range order {
		dep := direct[key]
		if dep.scope == "system" || dep.scope == "" && managed[key].scope == "system" {
			continue
		}
		version := dep.version
		if !dep.explicitVersion {
			version = managed[key].version
		}
		switch strings.ToUpper(version) {
		case "RELEASE", "LATEST":
			version = ""
		}
		name := key.coordinates.GroupID + ":" + key.coordinates.ArtifactID
		out = append(out, localDep{"maven", name, version})
	}
	return out
}
