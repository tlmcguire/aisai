package audit

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/tlmcguire/aisai/internal/model"
	"github.com/tlmcguire/aisai/internal/registry"
)

// ErrHistoricalUnavailable is returned when a historical resolution is asked
// of an audit that is not a published package on a registry: a local folder
// or a git checkout has no release history to resolve against.
var ErrHistoricalUnavailable = errors.New("historical resolution needs a package published on a registry")

// ResolveHistorical builds the dependency tree of an audited package as it
// would have resolved at cutoff (W13) and attaches it to the audit.
//
// When the registry cannot date its releases, or cannot be reached, the audit
// keeps its current tree and records a note saying so: the returned error is
// the reason, and the snapshot shows "current, not historical". Any earlier
// historical tree is replaced, so the audit never mixes two cutoffs.
func (m *Manager) ResolveHistorical(ctx context.Context, id string, cutoff time.Time) (*registry.HistoricalTree, error) {
	if m.offline() {
		return nil, ErrOffline
	}
	a, err := m.audit(id)
	if err != nil {
		return nil, err
	}
	a.mu.RLock()
	eco, name, version, source := a.ecosystem, a.Package, a.Version, a.source
	a.mu.RUnlock()
	if source == sourceLocal || source == sourceGit || eco == "" {
		return nil, ErrHistoricalUnavailable
	}

	tree, err := m.historicalTree(ctx, eco, name, version, cutoff, &a.historicalEvidence)

	defer m.saveInventory(a)
	a.mu.Lock()
	defer a.mu.Unlock()
	if err != nil {
		a.restoreCurrentTreeLocked()
		a.historicalNote = "current, not historical: " + err.Error()
		return nil, err
	}
	if !a.historicalOn {
		a.currentPackages = append([]model.Package(nil), a.packages...)
		a.currentEdges = append([]model.GraphEdge(nil), a.edges...)
	}
	a.packages, a.edges = historicalGraph(a.packages, a.Package, a.Version, a.ecosystem, tree)
	a.historicalOn = true
	a.resetAdvisoriesLocked()
	a.historical = tree
	a.historicalCutoff = cutoff
	a.historicalNote = ""
	return tree, nil
}

// ClearHistorical returns an audit to its current tree, dropping the
// historical one. The advisories are looked up again on the next request.
func (m *Manager) ClearHistorical(id string) error {
	a, err := m.audit(id)
	if err != nil {
		return err
	}
	defer m.saveInventory(a)
	a.mu.Lock()
	defer a.mu.Unlock()
	a.restoreCurrentTreeLocked()
	a.historicalNote = ""
	return nil
}

func (a *Audit) restoreCurrentTreeLocked() {
	if a.historicalOn {
		a.packages = a.currentPackages
		a.edges = a.currentEdges
		a.currentPackages, a.currentEdges = nil, nil
		a.historicalOn = false
		a.resetAdvisoriesLocked()
	}
	a.historical = nil
	a.historicalCutoff = time.Time{}
}

// resetAdvisoriesLocked forgets the advisory lookup and the vulnerability
// counts on the packages, because they were looked up for the other tree.
// The caller holds a.mu.
func (a *Audit) resetAdvisoriesLocked() {
	a.advisories = nil
	a.advisoriesByPkg = nil
	a.sourceImports = nil
	a.advisoriesFetched = false
	a.advisoriesChecked = 0
	for i := range a.packages {
		a.packages[i].Vulnerabilities = nil
		a.packages[i].MaxSeverity = ""
	}
}

// historicalGraph builds the packages and edges of the audit from a historical
// tree. The audited package keeps its place as the root; every node of the
// tree becomes a package with Resolution "historical", and each parent link
// becomes an edge. The packages of the current tree are not reused: a
// historical version is a different package.
func historicalGraph(current []model.Package, rootName, rootVersion, ecosystem string, tree *registry.HistoricalTree) ([]model.Package, []model.GraphEdge) {
	rootPURL := model.PackageURLFor(ecosystem, rootName, rootVersion)
	rootPkg := model.Package{PURL: rootPURL, Name: rootName, Version: rootVersion, Ecosystem: ecosystem, Direct: true, Resolution: "historical"}
	for _, p := range current {
		if strings.EqualFold(p.Name, rootName) {
			rootPkg = p
			break
		}
	}
	rootPkg.Vulnerabilities = nil
	rootPkg.MaxSeverity = ""
	rootPkg.Resolution = "historical"

	pkgs := []model.Package{rootPkg}
	byRef := map[string]model.PURL{rootName + "@" + rootVersion: rootPURL}
	for _, n := range tree.Nodes {
		p := model.PackageURLFor(n.Ecosystem, n.Name, n.Version)
		byRef[n.Name+"@"+n.Version] = p
		pkgs = append(pkgs, model.Package{
			PURL:             p,
			Name:             n.Name,
			Version:          n.Version,
			Ecosystem:        n.Ecosystem,
			Direct:           n.Parent == rootName+"@"+rootVersion,
			Resolution:       "historical",
			ResolutionReason: n.Reason,
		})
	}
	var edges []model.GraphEdge
	seen := map[[2]model.PURL]bool{}
	for _, n := range tree.Nodes {
		parent, ok := byRef[n.Parent]
		if !ok {
			continue
		}
		child := byRef[n.Name+"@"+n.Version]
		if seen[[2]model.PURL{parent, child}] {
			continue
		}
		seen[[2]model.PURL{parent, child}] = true
		edges = append(edges, model.GraphEdge{Source: parent, Target: child, Kind: "registry"})
	}
	return pkgs, edges
}

func (m *Manager) historicalTree(ctx context.Context, eco, name, version string, cutoff time.Time, evidence *historicalEvidence) (*registry.HistoricalTree, error) {
	reg, err := m.registry(eco)
	if err != nil {
		return nil, err
	}
	h, ok := reg.(registry.Historian)
	if !ok {
		return nil, fmt.Errorf("%s: %w", eco, registry.ErrNoTimestamps)
	}
	h = recordedHistorian{source: h, evidence: evidence}
	roots, notes, err := h.Requirements(ctx, name, version)
	if err != nil {
		return nil, fmt.Errorf("the root's requirements: %w", err)
	}
	tree, err := registry.ResolveAt(ctx, h, eco, roots, cutoff, 0)
	if err != nil {
		return nil, err
	}
	// The roots are the audited package's own requirements, so they name the
	// audited package as their parent.
	for i := range tree.Nodes {
		if tree.Nodes[i].Parent == "" {
			tree.Nodes[i].Parent = name + "@" + version
		}
	}
	for _, n := range notes {
		tree.Notes = append(tree.Notes, name+"@"+version+": "+n)
	}
	return tree, nil
}
