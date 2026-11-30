package deps

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/tlmcguire/aisai/internal/model"
	"github.com/tlmcguire/aisai/internal/registry"
)

// SourceComposerMetadata identifies independently selected stable candidates
// from Composer requirements, as opposed to an installed dependency set.
const SourceComposerMetadata = "packagist-metadata"

// ResolveComposer builds a bounded graph of declared runtime requirements.
// Each edge receives a matching stable release when the metadata allows it.
// The walk does not select one compatible install across all requirements.
func ResolveComposer(ctx context.Context, catalog registry.ComposerCatalog, name, version string) (*Resolution, error) {
	name, err := registry.CanonicalComposerName(name)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	rootReleases, err := catalog.ComposerReleases(ctx, name)
	if err != nil {
		return nil, err
	}
	root, err := registry.SelectComposerRelease(rootReleases, version)
	if err != nil {
		return nil, err
	}
	const nodeLimit = 128
	const depthLimit = 16
	const requirementLimit = 1024
	b := newGraphBuilder(registry.Composer, name, root.Version)
	b.source = SourceComposerMetadata
	b.addPackageWith(name, root.Version, true, "registry")
	rootID := b.packages[0].PURL
	b.packages[0].Summary = root.Description
	type work struct {
		name    string
		release registry.ComposerRelease
		depth   int
	}
	queue := []work{{name, root, 0}}
	type catalogEntry struct {
		releases []registry.ComposerRelease
		err      error
	}
	cached := map[string]catalogEntry{name: {releases: rootReleases}}
	var skipped []model.SkippedNode
	var requirements int
	skip := func(name, requirement, note string) {
		skipped = append(skipped, model.SkippedNode{
			Ecosystem: registry.Composer, Name: name, Version: requirement, Reason: "unresolved-range", Note: note,
		})
	}
	for len(queue) > 0 && requirements < requirementLimit {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		item := queue[0]
		queue = queue[1:]
		from := model.PackageURLFor(registry.Composer, item.name, item.release.Version)
		for _, rawDep := range slices.Sorted(maps.Keys(item.release.Require)) {
			dep, err := registry.CanonicalComposerName(rawDep)
			if err != nil {
				// Composer platform constraints such as php and ext-json
				// are not downloadable Packagist libraries.
				continue
			}
			requirement := item.release.Require[rawDep]
			requirements++
			if requirements > requirementLimit {
				skip(dep, "", "Composer requirement traversal limit reached")
				break
			}
			entry, ok := cached[dep]
			if item.depth >= depthLimit || (!ok && len(cached) >= nodeLimit) {
				skip(dep, requirement, "Composer dependency graph limit reached")
				continue
			}
			if !ok {
				entry.releases, entry.err = catalog.ComposerReleases(ctx, dep)
				cached[dep] = entry
			}
			if entry.err != nil {
				skip(dep, requirement, "Packagist release metadata unavailable; this may be a virtual package")
				continue
			}
			candidate, err := registry.ChooseComposerCandidate(entry.releases, requirement)
			if err != nil {
				skip(dep, requirement, err.Error())
				continue
			}
			key := ecosystemPackageKey(registry.Composer, dep, candidate.Version)
			if !b.seen[key] {
				if len(b.packages) >= nodeLimit {
					skip(dep, requirement, "Composer dependency graph limit reached")
					continue
				}
				b.addPackageWith(dep, candidate.Version, from == rootID, "range")
				p := &b.packages[len(b.packages)-1]
				p.Summary = candidate.Description
				p.ResolutionReason = fmt.Sprintf("Stable candidate for %s; Composer install compatibility was not evaluated", requirement)
				queue = append(queue, work{dep, candidate, item.depth + 1})
			}
			b.addEdge(model.GraphEdge{
				Source: from, Target: model.PackageURLFor(registry.Composer, dep, candidate.Version),
				Kind: "registry", From: "Packagist metadata",
			})
		}
	}
	if len(queue) > 0 && requirements >= requirementLimit {
		skip(queue[0].name, "", "Composer requirement traversal limit reached")
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	res := b.build()
	res.Skipped = skipped
	return res, nil
}
