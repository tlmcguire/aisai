package deps

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/tlmcguire/aisai/internal/model"
	"github.com/tlmcguire/aisai/internal/registry"
)

// SourceNuGetRegistry is a graph reconstructed from public NuGet registration metadata.
const SourceNuGetRegistry = "nuget-registry"

func (r *Resolver) resolveFromNuGet(ctx context.Context, name, version string) (*Resolution, error) {
	version, err := registry.CanonicalNuGetVersion(version)
	if err != nil {
		return nil, err
	}
	client, err := registry.NewNuGet(registry.NuGetOptions{Timeout: r.http.Timeout, UserAgent: r.userAgent, Transport: r.http.Transport})
	if err != nil {
		return nil, err
	}
	graphCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	graph, err := nugetGraph(graphCtx, client, name, version)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err == nil {
		return graph, nil
	}
	root := newGraphBuilder(registry.NuGet, name, version)
	root.source = SourceRootOnly
	root.addPackageWith(name, version, true, "registry")
	root.conflicts = append(root.conflicts, "NuGet dependency graph unavailable: "+err.Error())
	return root.build(), nil
}

func nugetGraph(ctx context.Context, client *registry.NuGetRegistry, name, version string) (*Resolution, error) {
	const maxPackages = 100
	root := strings.ToLower(name)
	selected := map[string]string{root: version}
	type identity struct{ name, version string }
	queue := []identity{{root, version}}
	graph := newGraphBuilder(registry.NuGet, name, version)
	graph.source = SourceNuGetRegistry
	graph.addPackageWith(name, version, true, "registry")
	for len(queue) > 0 {
		pkg := queue[0]
		queue = queue[1:]
		requirements, err := client.Requirements(ctx, pkg.name, pkg.version)
		if err != nil {
			return nil, err
		}
		for _, req := range requirements {
			next, err := client.LowestVersion(ctx, req.Name, req.Spec)
			if err != nil {
				return nil, err
			}
			if previous, ok := selected[req.Name]; ok {
				if previous != next {
					return nil, fmt.Errorf("%s has competing version requirements; audit a project with packages.lock.json for the restored graph", req.Name)
				}
			} else {
				if len(selected) >= maxPackages {
					return nil, fmt.Errorf("registry graph exceeded %d packages", maxPackages)
				}
				selected[req.Name] = next
				queue = append(queue, identity{req.Name, next})
				graph.addPackageWith(req.Name, next, pkg.name == root, "registry")
			}
			graph.addEdge(model.GraphEdge{
				Source: model.PackageURLFor(registry.NuGet, pkg.name, pkg.version),
				Target: model.PackageURLFor(registry.NuGet, req.Name, next),
				Kind:   "registry",
				From:   SourceNuGetRegistry,
			})
		}
	}
	return graph.build(), nil
}
