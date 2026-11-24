package deps

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"

	"github.com/tlmcguire/aisai/internal/registry"
)

// depsOnlyResponse is the deps.dev ":dependencies" document reduced to the
// fields one dependency list needs. It is the same endpoint the resolver
// walks, but this path reads it flat: every node once, and each node's
// direct dependencies from its own "nodes" field.
type depsOnlyResponse struct {
	Nodes []struct {
		VersionKey depsVersionKey `json:"versionKey"`
		Nodes      []depsChild    `json:"nodes"`
	} `json:"nodes"`
	Error string `json:"error"`
}

// DependenciesFor returns the names of the packages that one package
// version depends on, straight from deps.dev. It is the one-node view of
// the resolver: the full graph is walked for an audit, but a single
// package's dependency list is enough for enrichment passes that only need
// to connect packages already in a lockfile.
//
// The version must be exact; a range cannot be looked up. The ecosystem is
// the deps.dev system spelling ("PYPI", "NPM", "CARGO"), and an empty
// ecosystem means PyPI. The list is deduplicated and sorted. An empty list
// with a nil error means the index knows the package and it has no
// recorded dependencies; a non-nil error means the index could not be
// asked.
//
// resolver overrides the deps.dev client; the production call passes
// DefaultResolver. A custom resolver is how a test points the lookup at a
// local server.
var DependenciesFor = func(ctx context.Context, ecosystem, name, version string, resolver *Resolver) ([]string, error) {
	if resolver == nil {
		resolver = NewResolver(Options{})
	}
	return resolver.dependenciesFor(ctx, ecosystem, name, version)
}

// DefaultResolver is the deps.dev client the production code shares, so one
// process has one set of connections to the index.
var DefaultResolver = NewResolver(Options{})

// dependenciesFor lists the direct dependencies of one package version from
// the deps.dev response.
func (r *Resolver) dependenciesFor(ctx context.Context, ecosystem, name, version string) ([]string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return nil, fmt.Errorf("deps: package name is required")
	}
	if strings.TrimSpace(version) == "" {
		return nil, fmt.Errorf("deps: a version is required to list the dependencies of %s", name)
	}
	system := strings.ToUpper(strings.TrimSpace(ecosystem))
	if system == "" {
		system = registry.DepsDevSystem("pypi")
	}
	endpoint := fmt.Sprintf("%s/v3/systems/%s/packages/%s/versions/%s:dependencies",
		r.baseURL, system, url.PathEscape(name), url.PathEscape(version))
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
	var payload depsOnlyResponse
	if err := json.NewDecoder(io.LimitReader(resp.Body, 32<<20)).Decode(&payload); err != nil {
		return nil, fmt.Errorf("deps: decode %s: %w", endpoint, err)
	}
	if payload.Error != "" {
		return nil, fmt.Errorf("deps: %s", payload.Error)
	}

	// The node for the requested version is the one whose name matches; its
	// "nodes" field is its direct dependency list. The flat top-level edges
	// are for the resolver's walk and are not needed here.
	seen := map[string]bool{}
	var out []string
	for _, node := range payload.Nodes {
		if !strings.EqualFold(node.VersionKey.Name, name) {
			continue
		}
		for _, child := range node.Nodes {
			if child.VersionKey.Name == "" {
				continue
			}
			key := strings.ToLower(child.VersionKey.Name)
			if seen[key] {
				continue
			}
			seen[key] = true
			out = append(out, child.VersionKey.Name)
		}
	}
	sort.Strings(out)
	return out, nil
}
