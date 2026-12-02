package deps

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/tlmcguire/aisai/internal/model"
	"github.com/tlmcguire/aisai/internal/registry"
)

// resolveFromGemRegistry follows exact releases' runtime declarations. Gem
// versions are selected for each requirement independently. A Gemfile.lock
// audit is needed to reproduce Bundler's global or platform-specific choices.
func (r *Resolver) resolveFromGemRegistry(ctx context.Context, rootName, rootVersion string) (*Resolution, error) {
	client, err := registry.NewGem(registry.GemOptions{
		BaseURL: r.gemBaseURL, UserAgent: r.userAgent, Timeout: r.http.Timeout, Transport: r.http.Transport,
	})
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	builder := newGraphBuilder(registry.Gem, rootName, rootVersion)
	builder.source = SourceGemRegistry
	builder.addPackageWith(rootName, rootVersion, true, "registry")
	nodes := map[model.PURL]int{builder.packages[0].PURL: 0}
	versions := map[string]*registry.Info{}
	versionsErr := map[string]error{}
	pending := []pendingPackage{{name: rootName, version: rootVersion}}
	for len(pending) > 0 {
		if err := ctx.Err(); err != nil {
			if len(builder.packages) == 1 || ctx.Err() == context.Canceled {
				return nil, err
			}
			builder.conflicts = append(builder.conflicts, "RubyGems runtime graph reached its time limit")
			break
		}
		current := pending[0]
		pending = pending[1:]
		release, err := client.Release(ctx, current.name, current.version)
		if err != nil {
			if current.depth == 0 {
				return nil, err
			}
			builder.conflicts = append(builder.conflicts, fmt.Sprintf("RubyGems requirements unavailable for %s@%s: %v", current.name, current.version, err))
			continue
		}
		id := model.PackageURLFor(registry.Gem, current.name, current.version)
		node := &builder.packages[nodes[id]]
		node.Summary, node.License, node.Homepage = release.Summary, strings.Join(release.Licenses, ", "), release.Homepage
		if current.depth == 0 {
			node.ResolutionReason = "Audited RubyGems release; dependency edges are based on portable runtime requirements."
		}
		if current.depth == maxFallbackDepth && len(release.Deps.Runtime) > 0 {
			builder.conflicts = append(builder.conflicts, fmt.Sprintf("RubyGems runtime graph reached the depth limit at %s@%s", current.name, current.version))
			continue
		}
		deps := release.Deps.Runtime
		sort.SliceStable(deps, func(i, j int) bool { return deps[i].Name < deps[j].Name })
		for _, dependency := range deps {
			if ctx.Err() != nil {
				break
			}
			if _, seen := versions[dependency.Name]; !seen {
				versions[dependency.Name], versionsErr[dependency.Name] = client.Lookup(ctx, dependency.Name)
			}
			if err := versionsErr[dependency.Name]; err != nil {
				builder.conflicts = append(builder.conflicts, unavailableGem(current, dependency.Name, dependency.Requirements, err))
				continue
			}
			version, err := registry.SelectGemVersion(versions[dependency.Name].Versions, dependency.Requirements)
			if err != nil || version == "" {
				if err == nil {
					err = fmt.Errorf("no matching portable release")
				}
				builder.conflicts = append(builder.conflicts, unavailableGem(current, dependency.Name, dependency.Requirements, err))
				continue
			}
			depID := model.PackageURLFor(registry.Gem, dependency.Name, version)
			if _, existing := nodes[depID]; !existing {
				if len(builder.packages) >= maxFallbackPackages {
					builder.conflicts = append(builder.conflicts, fmt.Sprintf("RubyGems runtime graph reached the %d-package limit", maxFallbackPackages))
					return builder.build(), nil
				}
				nodes[depID] = len(builder.packages)
				builder.addPackageWith(dependency.Name, version, current.depth == 0, "registry")
				builder.packages[nodes[depID]].ResolutionReason = fmt.Sprintf("Highest portable release satisfying RubyGems runtime requirement %q from %s@%s.", dependency.Requirements, current.name, current.version)
				pending = append(pending, pendingPackage{name: dependency.Name, version: version, depth: current.depth + 1})
			}
			builder.addEdge(model.GraphEdge{Source: id, Target: depID, Kind: "registry", From: "rubygems.org"})
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return builder.build(), nil
}

func unavailableGem(parent pendingPackage, name, requirement string, err error) string {
	return fmt.Sprintf("%s@%s requires %s %q: %v", parent.name, parent.version, name, requirement, err)
}
