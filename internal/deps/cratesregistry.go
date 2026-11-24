// crates.io registry fallback: walks the sparse index to build a dependency
// tree when deps.dev cannot answer.
//
// Uses the sparse index protocol: GET https://index.crates.io/{prefix}/{name}
// where the prefix is derived from the crate name. The response is
// newline-delimited JSON, one record per version.

package deps

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"

	"github.com/tlmcguire/aisai/internal/model"
	"github.com/tlmcguire/aisai/internal/registry"
)

// DefaultCratesIndex is the public crates.io sparse index endpoint.
const DefaultCratesIndex = "https://index.crates.io"

// cratesIndexRecord is one version record from the crates.io sparse index.
type cratesIndexRecord struct {
	Name   string           `json:"name"`
	Vers   string           `json:"vers"`
	Yanked bool             `json:"yanked"`
	Deps   []cratesIndexDep `json:"deps"`
}

// cratesIndexDep is one dependency record in a crates.io index record.
type cratesIndexDep struct {
	Name     string `json:"name"`
	Req      string `json:"req"`
	Kind     string `json:"kind"`
	Optional bool   `json:"optional"`
}

// cratesRegistryClient handles requests to the crates.io sparse index.
type cratesRegistryClient struct {
	baseURL   string
	userAgent string
	http      *http.Client
}

// newCratesRegistryClient returns a client for the crates.io sparse index.
func newCratesRegistryClient(baseURL, userAgent string, http *http.Client) *cratesRegistryClient {
	if baseURL == "" {
		baseURL = DefaultCratesIndex
	}
	return &cratesRegistryClient{
		baseURL:   strings.TrimRight(baseURL, "/"),
		userAgent: userAgent,
		http:      http,
	}
}

// cratesIndexPath builds the sparse index path for a crate name.
//
// The prefix is:
//   - len==1: "1/{name}"
//   - len==2: "2/{name}"
//   - len==3: "{first_char}/{name}"
//   - len>=4: "{first_two_chars}/{next_two_chars}/{name}"
func cratesIndexPath(name string) string {
	n := len(name)
	var prefix string
	switch {
	case n == 1:
		prefix = "1/" + name
	case n == 2:
		prefix = "2/" + name
	case n == 3:
		prefix = name[:1] + "/" + name
	default:
		prefix = name[:2] + "/" + name[2:4] + "/" + name
	}
	return prefix
}

// fetchIndex fetches the sparse index records for a crate.
func (c *cratesRegistryClient) fetchIndex(ctx context.Context, name string) ([]cratesIndexRecord, error) {
	endpoint := c.baseURL + "/" + cratesIndexPath(name)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, fmt.Errorf("deps: build request for %s: %w", endpoint, err)
	}
	req.Header.Set("User-Agent", c.userAgent)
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

	// Parse newline-delimited JSON.
	var records []cratesIndexRecord
	for _, line := range strings.Split(string(body), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		var rec cratesIndexRecord
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			log.Printf("deps: skipping malformed index line: %v", err)
			continue
		}
		records = append(records, rec)
	}
	return records, nil
}

// resolveFromCratesRegistry walks the crates.io sparse index to build a dependency tree.
func (r *Resolver) resolveFromCratesRegistry(ctx context.Context, rootName, rootVersion string) (*Resolution, error) {
	builder := newGraphBuilder(registry.Crate, rootName, rootVersion)
	builder.source = SourceCratesRegistry

	client := newCratesRegistryClient(r.cratesBaseURL, r.userAgent, r.http)

	// Cache index records to avoid re-fetching.
	indexCache := map[string][]cratesIndexRecord{}

	// getIndex returns the cached index records for a crate, fetching if needed.
	getIndex := func(ctx context.Context, name string) ([]cratesIndexRecord, error) {
		if recs, ok := indexCache[name]; ok {
			return recs, nil
		}
		fetched, err := client.fetchIndex(ctx, name)
		if err != nil {
			return nil, err
		}
		indexCache[name] = fetched
		return fetched, nil
	}

	// Add the root package, checking whether it is yanked in the index.
	rootRecords, err := getIndex(ctx, rootName)
	if err != nil {
		return nil, fmt.Errorf("deps: fetch crates index for root %s: %w", rootName, err)
	}
	rootYanked := false
	for _, rec := range rootRecords {
		if rec.Vers == rootVersion && rec.Yanked {
			rootYanked = true
			break
		}
	}
	builder.addPackageWith(rootName, rootVersion, true, "registry")
	if rootYanked {
		for i := range builder.packages {
			if builder.packages[i].Name == rootName && builder.packages[i].Version == rootVersion {
				builder.packages[i].Yanked = true
				break
			}
		}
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
			log.Printf("deps: stopped the crates registry walk at %d packages", maxFallbackPackages)
			break
		}
		key := packageKey(current.name, current.version)
		if walked[key] {
			continue
		}
		walked[key] = true

		// Fetch the index records for this crate.
		records, err := getIndex(ctx, current.name)
		if err != nil {
			log.Printf("deps: could not fetch crates index for %s: %v", current.name, err)
			continue
		}

		// Find the record for the specific version.
		var currentRecord *cratesIndexRecord
		for i := range records {
			if records[i].Vers == current.version {
				currentRecord = &records[i]
				break
			}
		}
		if currentRecord == nil {
			log.Printf("deps: version %s not found in crates index for %s", current.version, current.name)
			continue
		}

		// Follow normal dependencies (and build-deps).
		for _, dep := range currentRecord.Deps {
			if dep.Kind != "normal" && dep.Kind != "build" {
				continue
			}

			// Fetch the index for the dependency crate to resolve the requirement.
			depRecords, err := getIndex(ctx, dep.Name)
			if err != nil {
				log.Printf("deps: could not fetch crates index for %s: %v", dep.Name, err)
				continue
			}

			// Resolve the requirement to a version, preferring non-yanked versions.
			parsedReq, err := parseCargoRequirement(dep.Req)
			if err != nil {
				log.Printf("deps: could not parse requirement %q of %s@%s: %v", dep.Req, current.name, current.version, err)
				continue
			}
			var resolvedVersion string
			var isYanked bool
			for _, rec := range depRecords {
				v, err := parseCargoVersion(rec.Vers)
				if err != nil {
					continue
				}
				if !matchCargo(parsedReq, v) {
					continue
				}
				// Prefer non-yanked: if no version yet, or current is yanked and this is not,
				// or this is a higher version.
				if resolvedVersion == "" || (!rec.Yanked && isYanked) || (!isYanked && !rec.Yanked) {
					if resolvedVersion == "" {
						resolvedVersion = rec.Vers
						isYanked = rec.Yanked
					} else {
						bestV, err := parseCargoVersion(resolvedVersion)
						if err != nil {
							continue
						}
						if compareCargoVersion(v, bestV) > 0 {
							resolvedVersion = rec.Vers
							isYanked = rec.Yanked
						}
					}
				}
			}
			if resolvedVersion == "" {
				log.Printf("deps: could not resolve %q of %s@%s: no matching version", dep.Name, current.name, current.version)
				continue
			}

			builder.addPackageWith(dep.Name, resolvedVersion, false, "registry")
			if isYanked {
				// Mark the package as yanked.
				for i := range builder.packages {
					if builder.packages[i].Name == dep.Name && builder.packages[i].Version == resolvedVersion {
						builder.packages[i].Yanked = true
						break
					}
				}
			}
			builder.addEdge(model.GraphEdge{
				Source: model.PURL(model.PackageURLFor(registry.Crate, current.name, current.version)),
				Target: model.PURL(model.PackageURLFor(registry.Crate, dep.Name, resolvedVersion)),
				Kind:   "registry",
				From:   "index.crates.io",
			})

			pending = append(pending, pendingPackage{name: dep.Name, version: resolvedVersion, depth: current.depth + 1})
		}
	}
	return builder.build(), nil
}
