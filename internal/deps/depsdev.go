// Package deps resolves the dependency graph of a PyPI package.
//
// The primary source is deps.dev, whose resolution matches what the Python
// packaging tools would install. When deps.dev cannot answer, the resolver
// falls back to walking the PyPI `requires_dist` metadata recursively. A
// partial tree is never returned silently: when both sources fail the
// resolver returns an error describing both failures.
package deps

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/tlmcguire/aisai/internal/model"
	"github.com/tlmcguire/aisai/internal/purl"
	"github.com/tlmcguire/aisai/internal/pypi"
	"github.com/tlmcguire/aisai/internal/registry"
)

// DefaultBaseURL is the public deps.dev API endpoint.
const DefaultBaseURL = "https://api.deps.dev"

// DefaultTimeout is the default request timeout of a Resolver.
const DefaultTimeout = 30 * time.Second

// Ecosystem is the ecosystem label of every resolved package.
const Ecosystem = "pypi"

// Resolution sources.
const (
	// SourceDepsDev marks a resolution that came from deps.dev.
	SourceDepsDev = "deps.dev"
	// SourcePyPIMetadata marks a resolution derived from PyPI metadata.
	SourcePyPIMetadata = "pypi-metadata"
	// SourceNPMRegistry marks a resolution derived from the npm registry.
	SourceNPMRegistry = "npm-registry"
	// SourceCratesRegistry marks a resolution derived from the crates.io index.
	SourceCratesRegistry = "crates-registry"
	// SourceGemRegistry marks a graph reconstructed from RubyGems metadata.
	SourceGemRegistry = "rubygems-registry"
	// SourceRootOnly marks a graph reduced to the root package because no
	// resolver could answer.
	SourceRootOnly = "root-only"
)

// maxFallbackDepth bounds the recursion of the PyPI metadata fallback.
const maxFallbackDepth = 25

// maxFallbackPackages bounds the number of packages the fallback collects.
const maxFallbackPackages = 2000

// Options configures a Resolver.
type Options struct {
	// BaseURL is the deps.dev API root. It defaults to "https://api.deps.dev".
	BaseURL string
	// Timeout bounds a single request. It defaults to 30s.
	Timeout time.Duration
	// Transport optionally supplies the transport for the resolver's HTTP requests.
	Transport http.RoundTripper
	// UserAgent is sent with every request.
	UserAgent string
	// PyPI is the client used for metadata lookups. When nil a default
	// client is created.
	PyPI *pypi.Client
	// NPMRegistry is the npm registry root. It defaults to "https://registry.npmjs.org".
	NPMRegistry string
	// CratesIndex is the crates.io sparse index root. It defaults to "https://index.crates.io".
	CratesIndex string
	// GemRegistry is the RubyGems API root. An empty value uses the public registry.
	GemRegistry string
	// CacheDir enables an on-disk cache of exact versions. Empty disables it.
	CacheDir string
	// CacheTTL is the lifetime of an entry, defaulting to 24 hours.
	CacheTTL time.Duration
}

// Resolution is the resolved dependency graph of one root package.
type Resolution struct {
	// Packages are the resolved packages, including the root package.
	Packages []model.Package
	// Edges are the dependency relations, from dependent to dependency.
	Edges []model.GraphEdge
	// Conflicts describes packages that appear with more than one version.
	Conflicts []string
	// Skipped describes requirements that could not become package nodes.
	Skipped []model.SkippedNode
	// Source records which resolver produced the graph.
	Source string
}

// Resolver resolves dependency graphs.
type Resolver struct {
	baseURL       string
	userAgent     string
	http          *http.Client
	pypi          *pypi.Client
	npmBaseURL    string
	cratesBaseURL string
	gemBaseURL    string
	cacheDir      string
	cacheTTL      time.Duration
}

// NewResolver returns a resolver configured by opts.
func NewResolver(opts Options) *Resolver {
	base := strings.TrimRight(strings.TrimSpace(opts.BaseURL), "/")
	if base == "" {
		base = DefaultBaseURL
	}
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	agent := strings.TrimSpace(opts.UserAgent)
	if agent == "" {
		agent = "aisai/0.1 (+https://github.com/tlmcguire/aisai)"
	}
	client := opts.PyPI
	if client == nil {
		client = pypi.NewClient(pypi.ClientOptions{Timeout: timeout, UserAgent: agent})
	}
	npmBase := strings.TrimRight(strings.TrimSpace(opts.NPMRegistry), "/")
	cratesBase := strings.TrimRight(strings.TrimSpace(opts.CratesIndex), "/")
	ttl := opts.CacheTTL
	if ttl <= 0 {
		ttl = defaultCacheTTL
	}
	return &Resolver{
		baseURL:       base,
		userAgent:     agent,
		http:          &http.Client{Timeout: timeout, Transport: opts.Transport},
		pypi:          client,
		npmBaseURL:    npmBase,
		cratesBaseURL: cratesBase,
		gemBaseURL:    opts.GemRegistry,
		cacheDir:      opts.CacheDir,
		cacheTTL:      ttl,
	}
}

// Resolve returns the resolved dependency graph for a PyPI name@version.
//
// The root package is included in the returned packages and is the only
// package marked as a direct dependency.
func (r *Resolver) Resolve(ctx context.Context, name, version string) (*Resolution, error) {
	return r.ResolveFor(ctx, Ecosystem, name, version)
}

// ResolveFor resolves the dependency graph of a package of any ecosystem.
//
// PyPI falls back to walking the index metadata when deps.dev cannot answer.
// Other ecosystems have no such fallback: a version range of npm or Cargo
// cannot be resolved without the full resolver of that tool, so when deps.dev
// fails the graph is reduced to the root package and Source says so. That is
// reported, never hidden: the audit still downloads and scans the package.
// For those ecosystems the version must be given.
func (r *Resolver) ResolveFor(ctx context.Context, eco, name, version string) (*Resolution, error) {
	eco = registry.Normalize(eco)
	name = strings.TrimSpace(name)
	if name == "" {
		return nil, fmt.Errorf("deps: package name is required")
	}
	version = strings.TrimSpace(version)
	if version == "" {
		if eco != Ecosystem {
			return nil, fmt.Errorf("deps: a version is required to resolve %s packages", eco)
		}
		resolved, err := r.pypi.Package(ctx, name, "")
		if err != nil {
			return nil, fmt.Errorf("deps: cannot determine the latest version of %q: %w", name, err)
		}
		version = resolved.Version
	}
	if r.cacheDir == "" {
		return r.resolveExact(ctx, eco, name, version)
	}
	path := r.cachePath(eco, name, version)
	if cached := r.cached(path); cached != nil {
		return cached, nil
	}
	res, err := r.resolveExact(ctx, eco, name, version)
	if err == nil && ctx.Err() == nil && res.Source != SourceRootOnly {
		r.store(path, res)
	}
	return res, err
}

func (r *Resolver) resolveExact(ctx context.Context, eco, name, version string) (*Resolution, error) {
	if eco == registry.NuGet {
		return r.resolveFromNuGet(ctx, name, version)
	}
	if eco == registry.Gem {
		// deps.dev exposes RubyGems requirements, but no resolved graph.
		return r.resolveFromGemRegistry(ctx, name, version)
	}
	if eco != Ecosystem {
		res, err := r.resolveFromDepsDev(ctx, eco, name, version)
		if err == nil {
			return res, nil
		}
		log.Printf("deps: deps.dev resolution failed for %s %s@%s: %v", eco, name, version, err)
		// Try ecosystem-specific registry fallbacks.
		switch eco {
		case registry.NPM:
			res, fallbackErr := r.resolveFromNPMRegistry(ctx, name, version)
			if fallbackErr == nil {
				return res, nil
			}
			log.Printf("deps: npm registry fallback failed for %s@%s: %v; scanning the root package only", name, version, fallbackErr)
		case registry.Crate:
			res, fallbackErr := r.resolveFromCratesRegistry(ctx, name, version)
			if fallbackErr == nil {
				return res, nil
			}
			log.Printf("deps: crates registry fallback failed for %s@%s: %v; scanning the root package only", name, version, fallbackErr)
		}
		b := newGraphBuilder(eco, name, version)
		b.addPackage(name, version, true)
		b.source = SourceRootOnly
		return b.build(), nil
	}
	res, primaryErr := r.resolveFromDepsDev(ctx, eco, name, version)
	if primaryErr == nil {
		return res, nil
	}
	log.Printf("deps: deps.dev resolution failed for %s@%s: %v; falling back to PyPI metadata", name, version, primaryErr)

	res, fallbackErr := r.resolveFromPyPIMetadata(ctx, name, version)
	if fallbackErr == nil {
		return res, nil
	}
	return nil, fmt.Errorf("deps: cannot resolve %s@%s: deps.dev: %v; pypi metadata fallback: %w",
		name, version, primaryErr, fallbackErr)
}

// ---------------------------------------------------------------------------
// deps.dev
// ---------------------------------------------------------------------------

// depsVersionKey identifies one package version in a deps.dev graph.
type depsVersionKey struct {
	System  string `json:"system"`
	Name    string `json:"name"`
	Version string `json:"version"`
}

// depsChild is a dependency node of a deps.dev graph node.
type depsChild struct {
	VersionKey  depsVersionKey `json:"versionKey"`
	Dependency  string         `json:"dependency"`
	Requirement string         `json:"requirement"`
}

// depsEdge is an edge of a deps.dev graph node.
type depsEdge struct {
	From        depsVersionKey `json:"from"`
	To          depsVersionKey `json:"to"`
	FromNode    depsVersionKey `json:"fromNode"`
	ToNode      depsVersionKey `json:"toNode"`
	Dependency  string         `json:"dependency"`
	Requirement string         `json:"requirement"`
}

// depsNode is one node of a deps.dev graph.
//
// The ":dependencies" endpoint returns a flat graph: every node is listed
// once with a "relation" of SELF, DIRECT or INDIRECT, and the edges are a
// separate top-level array that refers to nodes by index. The nested
// "nodes"/"edges" fields are accepted too, because other deps.dev endpoints
// use that shape.
type depsNode struct {
	VersionKey depsVersionKey `json:"versionKey"`
	Relation   string         `json:"relation"`
	Bundled    bool           `json:"bundled"`
	Nodes      []depsChild    `json:"nodes"`
	Edges      []depsEdge     `json:"edges"`
}

// depsFlatEdge is an edge of the flat deps.dev graph. It refers to the
// endpoints by their index in the top-level nodes array.
type depsFlatEdge struct {
	FromNode    int    `json:"fromNode"`
	ToNode      int    `json:"toNode"`
	Requirement string `json:"requirement"`
}

// depsResponse is the deps.dev v3 dependencies response.
type depsResponse struct {
	Nodes []depsNode     `json:"nodes"`
	Edges []depsFlatEdge `json:"edges"`
	Error string         `json:"error"`
}

// resolveFromDepsDev resolves the graph through the deps.dev API.
func (r *Resolver) resolveFromDepsDev(ctx context.Context, eco, name, version string) (*Resolution, error) {
	endpoint := fmt.Sprintf("%s/v3/systems/%s/packages/%s/versions/%s:dependencies",
		r.baseURL, registry.DepsDevSystem(eco), url.PathEscape(name), url.PathEscape(version))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, fmt.Errorf("deps: build request for %s: %w", endpoint, err)
	}
	req.Header.Set("User-Agent", r.userAgent)
	req.Header.Set("Accept", "application/json")
	resp, err := r.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("deps: GET %s: %w", endpoint, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return nil, fmt.Errorf("deps: GET %s: not found", endpoint)
	}
	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("deps: GET %s: unexpected status %s", endpoint, resp.Status)
	}
	var payload depsResponse
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return nil, fmt.Errorf("deps: decode %s: %w", endpoint, err)
	}
	return resolutionFromDepsResponseFor(eco, &payload, name, version)
}

// resolutionFromDepsResponse converts a deps.dev graph into a Resolution.
func resolutionFromDepsResponse(payload *depsResponse, name, version string) (*Resolution, error) {
	return resolutionFromDepsResponseFor(Ecosystem, payload, name, version)
}

// resolutionFromDepsResponseFor converts a deps.dev graph of any ecosystem.
func resolutionFromDepsResponseFor(eco string, payload *depsResponse, name, version string) (*Resolution, error) {
	if len(payload.Nodes) == 0 {
		return nil, fmt.Errorf("deps: deps.dev returned no nodes for %s@%s", name, version)
	}

	// Index every node by its version key and collect all edges.
	nodes := map[string]depsNode{}
	edges := map[string][]model.GraphEdge{}
	for _, node := range payload.Nodes {
		key := versionKeyID(eco, node.VersionKey)
		if key == "" {
			continue
		}
		if _, seen := nodes[key]; !seen {
			nodes[key] = node
		}
		for _, child := range node.Nodes {
			target := versionKeyID(eco, child.VersionKey)
			if target == "" {
				continue
			}
			edges[key] = append(edges[key], model.GraphEdge{
				Source: model.PURL(model.PackageURLFor(eco, node.VersionKey.Name, node.VersionKey.Version)),
				Target: model.PURL(model.PackageURLFor(eco, child.VersionKey.Name, child.VersionKey.Version)),
			})
		}
		for _, edge := range node.Edges {
			from := edge.From
			if from.Name == "" {
				from = edge.FromNode
			}
			to := edge.To
			if to.Name == "" {
				to = edge.ToNode
			}
			fromKey := versionKeyID(eco, from)
			toKey := versionKeyID(eco, to)
			if fromKey == "" || toKey == "" {
				continue
			}
			edges[fromKey] = append(edges[fromKey], model.GraphEdge{
				Source: model.PURL(model.PackageURLFor(eco, from.Name, from.Version)),
				Target: model.PURL(model.PackageURLFor(eco, to.Name, to.Version)),
			})
		}
	}

	// The ":dependencies" endpoint returns a flat graph whose edges live at
	// the top level and refer to the endpoints by their index in the nodes
	// array. Without this the whole transitive tree is silently dropped.
	for _, flat := range payload.Edges {
		if flat.FromNode < 0 || flat.ToNode < 0 {
			continue
		}
		if flat.FromNode >= len(payload.Nodes) || flat.ToNode >= len(payload.Nodes) {
			continue
		}
		from := payload.Nodes[flat.FromNode].VersionKey
		to := payload.Nodes[flat.ToNode].VersionKey
		fromKey := versionKeyID(eco, from)
		toKey := versionKeyID(eco, to)
		if fromKey == "" || toKey == "" {
			continue
		}
		edges[fromKey] = append(edges[fromKey], model.GraphEdge{
			Source: model.PURL(model.PackageURLFor(eco, from.Name, from.Version)),
			Target: model.PURL(model.PackageURLFor(eco, to.Name, to.Version)),
		})
	}

	rootKey := findRootKey(eco, nodes, name, version)
	if rootKey == "" {
		return nil, fmt.Errorf("deps: deps.dev response does not contain %s@%s", name, version)
	}

	builder := newGraphBuilder(eco, name, version)
	builder.addPackage(name, version, true)

	// deps.dev marks the root's immediate dependencies with a relation of
	// DIRECT; everything else is INDIRECT.
	directRel := map[string]bool{}
	for _, node := range payload.Nodes {
		if strings.EqualFold(node.Relation, "DIRECT") {
			directRel[ecosystemPackageKey(eco, node.VersionKey.Name, node.VersionKey.Version)] = true
		}
	}

	visited := map[string]bool{rootKey: true}
	queue := []string{rootKey}
	for len(queue) > 0 {
		current := queue[0]
		queue = queue[1:]
		if _, ok := nodes[current]; !ok {
			continue
		}
		for _, edge := range edges[current] {
			builder.addEdge(edge)
			targetName := edge.Target.Name()
			if eco == registry.Maven {
				// Maven's PURL spells the group as a namespace. Registry and
				// advisory requests take the group:artifact coordinate instead.
				targetName = strings.Replace(targetName, "/", ":", 1)
			}
			targetVersion := edge.Target.Version()
			targetKey := ecosystemPackageKey(eco, targetName, targetVersion)
			builder.addPackage(targetName, targetVersion, directRel[targetKey])
			if !visited[targetKey] {
				visited[targetKey] = true
				queue = append(queue, targetKey)
			}
		}
	}
	builder.source = SourceDepsDev
	return builder.build(), nil
}

// findRootKey locates the node matching the requested root package.
func findRootKey(eco string, nodes map[string]depsNode, name, version string) string {
	want := ecosystemName(eco, name)
	for key, node := range nodes {
		if ecosystemName(eco, node.VersionKey.Name) != want {
			continue
		}
		if version == "" || node.VersionKey.Version == version {
			return key
		}
	}
	// Fall back to a name-only match so a slightly different version
	// spelling still resolves.
	for key, node := range nodes {
		if ecosystemName(eco, node.VersionKey.Name) == want {
			return key
		}
	}
	return ""
}

// versionKeyID builds the identity of a deps.dev version key.
func versionKeyID(eco string, key depsVersionKey) string {
	if key.Name == "" {
		return ""
	}
	return ecosystemPackageKey(eco, key.Name, key.Version)
}

// packageKey builds the identity of a package name and version.
func packageKey(name, version string) string {
	return purl.NormalizeName(name) + "@" + version
}

func ecosystemName(eco, name string) string {
	if eco == registry.Composer {
		return strings.ToLower(name)
	}
	if eco == registry.NuGet {
		return strings.ToLower(name)
	}
	if eco == registry.Go || eco == registry.Maven || eco == registry.Gem {
		return name
	}
	return purl.NormalizeName(name)
}

func ecosystemPackageKey(eco, name, version string) string {
	return ecosystemName(eco, name) + "@" + version
}

// ---------------------------------------------------------------------------
// Graph assembly
// ---------------------------------------------------------------------------

// graphBuilder accumulates packages, edges and version conflicts.
type graphBuilder struct {
	eco       string
	packages  []model.Package
	seen      map[string]bool
	edges     []model.GraphEdge
	edgeSeen  map[string]bool
	versions  map[string]map[string]bool
	conflicts []string
	source    string
}

// newGraphBuilder returns a builder for a graph rooted at name@version.
func newGraphBuilder(eco, name, version string) *graphBuilder {
	return &graphBuilder{
		eco:      eco,
		seen:     map[string]bool{},
		edgeSeen: map[string]bool{},
		versions: map[string]map[string]bool{},
	}
}

// addPackage records a package, tracking version conflicts per name.
func (b *graphBuilder) addPackage(name, version string, direct bool) {
	b.addPackageWith(name, version, direct, "")
}

// addPackageWith records a package with an explicit resolution source.
//
// resolution is the value stored in Package.Resolution. An empty value leaves
// the field unset. Callers in the registry fallback pass "registry" so the
// rendered graph can show how each node's version was established.
func (b *graphBuilder) addPackageWith(name, version string, direct bool, resolution string) {
	key := ecosystemPackageKey(b.eco, name, version)
	if b.seen[key] {
		return
	}
	b.seen[key] = true
	normalized := ecosystemName(b.eco, name)
	if b.versions[normalized] == nil {
		b.versions[normalized] = map[string]bool{}
	}
	if !b.versions[normalized][version] {
		b.versions[normalized][version] = true
		if len(b.versions[normalized]) > 1 {
			b.recordConflict(normalized)
		}
	}
	pkg := model.Package{
		PURL:        model.PackageURLFor(b.eco, name, version),
		Name:        name,
		Version:     version,
		Ecosystem:   b.eco,
		Direct:      direct,
		MaxSeverity: model.SeverityInfo,
	}
	if resolution != "" {
		pkg.Resolution = resolution
	}
	b.packages = append(b.packages, pkg)
}

// recordConflict notes that a package name appears with several versions.
func (b *graphBuilder) recordConflict(name string) {
	versions := make([]string, 0, len(b.versions[name]))
	for v := range b.versions[name] {
		versions = append(versions, v)
	}
	sort.Strings(versions)
	entry := name + ": " + strings.Join(versions, ", ")
	for _, existing := range b.conflicts {
		if existing == entry {
			return
		}
	}
	b.conflicts = append(b.conflicts, entry)
}

// addEdge records a dependency edge, ignoring duplicates.
func (b *graphBuilder) addEdge(edge model.GraphEdge) {
	key := string(edge.Source) + "->" + string(edge.Target)
	if b.edgeSeen[key] {
		return
	}
	b.edgeSeen[key] = true
	b.edges = append(b.edges, edge)
}

// build returns the finished resolution.
func (b *graphBuilder) build() *Resolution {
	return &Resolution{
		Packages:  b.packages,
		Edges:     b.edges,
		Conflicts: b.conflicts,
		Source:    b.source,
	}
}
