package audit

import (
	"context"
	"log"
	"strings"
	"time"

	"github.com/tlmcguire/aisai/internal/deps"
	"github.com/tlmcguire/aisai/internal/model"
)

// pipfileEnrichTimeout bounds the whole enrichment pass for one
// Pipfile.lock: the budget is shared so the pass cannot stall the audit.
const pipfileEnrichTimeout = 60 * time.Second

// pipfileEnrichWorkers is how many dependency lookups run at the same time.
const pipfileEnrichWorkers = 4

// enrichPipfileEdges adds the edges between the locked packages of a
// Pipfile.lock. Pipfile.lock records no tree at all — only the top-level
// pins — so without this pass its graph is the project and flat orphan
// edges. For each locked package the pass asks deps.dev which packages that
// exact version depends on, and records an edge to every dependency that is
// itself in the locked set.
//
// It is best-effort: a package deps.dev does not know about keeps its
// inferred edges, and no failure can fail the audit. The returned edges are
// the new ones only, with Kind "registry" and From "deps.dev".
func (m *Manager) enrichPipfileEdges(ctx context.Context, pkgs []model.Package) []model.GraphEdge {
	if m.deps.Resolver == nil {
		return nil
	}
	cctx, cancel := context.WithTimeout(ctx, pipfileEnrichTimeout)
	defer cancel()

	locked := map[string]model.Package{} // normalized name -> locked package
	for _, p := range pkgs {
		if p.Ecosystem == "local" {
			continue
		}
		key := strings.ToLower(p.Name)
		if _, exists := locked[key]; !exists {
			locked[key] = p
		}
	}
	if len(locked) == 0 {
		return nil
	}

	type target struct {
		p   model.Package
		eco string
	}
	var targets []target
	for _, p := range pkgs {
		if p.Ecosystem != "pypi" || p.Version == "" {
			continue
		}
		targets = append(targets, target{p: p, eco: "PYPI"})
	}

	type result struct {
		from model.PURL
		deps []string
	}
	results := make(chan result, len(targets))
	sem := make(chan struct{}, pipfileEnrichWorkers)
	for _, t := range targets {
		sem <- struct{}{}
		go func(t target) {
			defer func() { <-sem }()
			list, err := deps.DependenciesFor(cctx, t.eco, t.p.Name, t.p.Version, m.deps.Resolver)
			if err != nil {
				log.Printf("audit: deps.dev did not list the dependencies of %s %s: %v", t.p.Name, t.p.Version, err)
				return
			}
			results <- result{from: t.p.PURL, deps: list}
		}(t)
	}

	var edges []model.GraphEdge
	seen := map[string]bool{}
	for i := 0; i < len(targets); i++ {
		select {
		case r := <-results:
			for _, dn := range r.deps {
				target, exists := locked[strings.ToLower(dn)]
				if !exists {
					continue
				}
				key := string(r.from) + "->" + string(target.PURL)
				if seen[key] {
					continue
				}
				seen[key] = true
				edges = append(edges, model.GraphEdge{Source: r.from, Target: target.PURL, Kind: "registry", From: "deps.dev"})
			}
		case <-cctx.Done():
			// The budget is spent: the rest of the pass finishes into the
			// buffered channel and is dropped.
			return edges
		}
	}
	return edges
}
