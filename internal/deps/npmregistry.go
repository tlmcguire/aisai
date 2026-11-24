// npm registry fallback: walks the npm registry packuments to build a
// dependency tree when deps.dev cannot answer.
//
// Uses the abbreviated packument format (Accept: application/vnd.npm.install-v1+json)
// which keeps payloads small. The shape is a versions map with dependencies,
// optionalDependencies, and a dist-tags object.

package deps

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"sort"
	"strings"

	"github.com/tlmcguire/aisai/internal/model"
	"github.com/tlmcguire/aisai/internal/registry"
)

// DefaultNPMRegistry is the public npm registry endpoint.
const DefaultNPMRegistry = "https://registry.npmjs.org"

// npmPackument is the abbreviated npm registry packument.
type npmPackument struct {
	DistTags map[string]string              `json:"dist-tags"`
	Versions map[string]npmPackumentVersion `json:"versions"`
}

// npmPackumentVersion is one version entry in the packument.
type npmPackumentVersion struct {
	Name                 string            `json:"name"`
	Version              string            `json:"version"`
	Dependencies         map[string]string `json:"dependencies"`
	OptionalDependencies map[string]string `json:"optionalDependencies"`
}

// npmRegistryClient handles requests to the npm registry.
type npmRegistryClient struct {
	baseURL   string
	userAgent string
	http      *http.Client
}

// newNPMRegistryClient returns a client for the npm registry.
func newNPMRegistryClient(baseURL, userAgent string, http *http.Client) *npmRegistryClient {
	if baseURL == "" {
		baseURL = DefaultNPMRegistry
	}
	return &npmRegistryClient{
		baseURL:   strings.TrimRight(baseURL, "/"),
		userAgent: userAgent,
		http:      http,
	}
}

// fetchPackument fetches the abbreviated packument for a package.
func (c *npmRegistryClient) fetchPackument(ctx context.Context, name string) (*npmPackument, error) {
	endpoint := c.baseURL + "/" + url.PathEscape(name)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, fmt.Errorf("deps: build request for %s: %w", endpoint, err)
	}
	req.Header.Set("User-Agent", c.userAgent)
	req.Header.Set("Accept", "application/vnd.npm.install-v1+json")
	resp, err := c.http.Do(req)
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
	body, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if err != nil {
		return nil, fmt.Errorf("deps: read %s: %w", endpoint, err)
	}
	var pack npmPackument
	if err := json.Unmarshal(body, &pack); err != nil {
		return nil, fmt.Errorf("deps: decode %s: %w", endpoint, err)
	}
	return &pack, nil
}

// versions returns the sorted list of version strings from the packument.
func (p *npmPackument) versions() []string {
	out := make([]string, 0, len(p.Versions))
	for v := range p.Versions {
		out = append(out, v)
	}
	sort.Strings(out)
	return out
}

// resolveFromNPMRegistry walks the npm registry to build a dependency tree.
func (r *Resolver) resolveFromNPMRegistry(ctx context.Context, rootName, rootVersion string) (*Resolution, error) {
	builder := newGraphBuilder(registry.NPM, rootName, rootVersion)
	builder.source = SourceNPMRegistry
	builder.addPackageWith(rootName, rootVersion, true, "registry")

	client := newNPMRegistryClient(r.npmBaseURL, r.userAgent, r.http)

	// Cache packuments to avoid re-fetching.
	packumentCache := map[string]*npmPackument{}

	// getPackument fetches (or returns the cached) packument for a package.
	getPackument := func(ctx context.Context, name string) (*npmPackument, error) {
		if p, ok := packumentCache[name]; ok {
			return p, nil
		}
		fetched, err := client.fetchPackument(ctx, name)
		if err != nil {
			return nil, err
		}
		packumentCache[name] = fetched
		return fetched, nil
	}

	// pending packages to walk
	pending := []pendingPackage{{name: rootName, version: rootVersion, depth: 0}}
	walked := map[string]bool{}

	for len(pending) > 0 {
		current := pending[0]
		pending = pending[1:]
		if current.depth > maxFallbackDepth {
			log.Printf("deps: stopped walking %s@%s at the maximum depth", current.name, current.version)
			continue
		}
		if len(builder.packages) >= maxFallbackPackages {
			log.Printf("deps: stopped the npm registry walk at %d packages", maxFallbackPackages)
			break
		}
		key := packageKey(current.name, current.version)
		if walked[key] {
			continue
		}
		walked[key] = true

		// Fetch the packument for this package.
		pack, err := getPackument(ctx, current.name)
		if err != nil {
			log.Printf("deps: could not fetch npm packument for %s: %v", current.name, err)
			continue
		}

		// Find the specific version's dependencies.
		versionData, ok := pack.Versions[current.version]
		if !ok {
			log.Printf("deps: version %s not found in packument for %s", current.version, current.name)
			continue
		}

		// Collect all dependencies (normal + optional).
		deps := map[string]string{}
		for name, rng := range versionData.Dependencies {
			deps[name] = rng
		}
		for name, rng := range versionData.OptionalDependencies {
			deps[name] = rng
		}

		for depName, depRange := range deps {
			// Resolve the range against the dependency's own packument.
			depPack, err := getPackument(ctx, depName)
			if err != nil {
				log.Printf("deps: could not fetch npm packument for dependency %s: %v", depName, err)
				continue
			}
			resolvedVersion := HighestSemver(depPack.versions(), depRange, depPack.DistTags)
			if resolvedVersion == "" {
				log.Printf("deps: could not resolve %q of %s@%s: no matching version", depName, current.name, current.version)
				continue
			}

			builder.addPackageWith(depName, resolvedVersion, false, "registry")
			builder.addEdge(model.GraphEdge{
				Source: model.PURL(model.PackageURLFor(registry.NPM, current.name, current.version)),
				Target: model.PURL(model.PackageURLFor(registry.NPM, depName, resolvedVersion)),
				Kind:   "registry",
				From:   "registry.npmjs.org",
			})

			pending = append(pending, pendingPackage{name: depName, version: resolvedVersion, depth: current.depth + 1})
		}
	}
	return builder.build(), nil
}
