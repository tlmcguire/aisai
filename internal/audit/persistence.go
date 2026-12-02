package audit

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"path/filepath"
	"time"

	"github.com/tlmcguire/aisai/internal/ast"
	"github.com/tlmcguire/aisai/internal/findings"
	"github.com/tlmcguire/aisai/internal/model"
	"github.com/tlmcguire/aisai/internal/registry"
)

const auditInventoryVersion = 1

type inventoryAdvisoryDate struct {
	Tree      string
	Package   model.PURL
	ID        string
	FirstSeen time.Time
	NewSince  time.Time
}

type auditInventory struct {
	Version            int
	Audit              *model.Audit
	Edges              []model.GraphEdge
	PackageDirectories map[string]model.PURL
	Checks             []AdvisoryCheck
	AdvisoryDates      []inventoryAdvisoryDate
	Imports            map[model.PURL]*model.SourceImport
	AdvisoriesFetched  bool
	AdvisoriesChecked  int
	Historical         *registry.HistoricalTree
	HistoricalCutoff   time.Time
	CurrentPackages    []model.Package
	CurrentEdges       []model.GraphEdge
}

// saveInventory checkpoints a ready audit. A failed save leaves the in-memory
// audit usable, and a stale process cannot overwrite a newer checkpoint.
func (m *Manager) saveInventory(a *Audit) {
	if m.deps.Store == nil {
		return
	}
	a.persistMu.Lock()
	a.mu.RLock()
	err := m.saveInventoryLocked(a)
	a.mu.RUnlock()
	a.persistMu.Unlock()
	if err != nil {
		log.Printf("audit %s: save inventory: %v", a.ID, err)
		m.emit(model.Event{Type: model.EventAuditProgress, AuditID: a.ID, Phase: "ready", Percent: 1,
			Message: "The audit is open, but its latest inventory could not be saved."})
	}
}

func (m *Manager) saveInventoryLocked(a *Audit) error {
	if a.status != model.AuditReady {
		return nil
	}
	snapshot := a.snapshotLocked()
	snapshot.Root = "" // a workspace path is derived from the configured root on restore
	state := auditInventory{
		Version: auditInventoryVersion, Audit: snapshot, Edges: a.edges, PackageDirectories: a.pkgByDir,
		Checks: a.checks, Imports: a.sourceImports, AdvisoriesFetched: a.advisoriesFetched, AdvisoriesChecked: a.advisoriesChecked,
		Historical: a.historical, HistoricalCutoff: a.historicalCutoff,
		CurrentPackages: a.currentPackages, CurrentEdges: a.currentEdges,
	}
	for tree, dates := range a.firstSeen {
		for key, first := range dates {
			state.AdvisoryDates = append(state.AdvisoryDates, inventoryAdvisoryDate{
				Tree: tree, Package: key.pkg, ID: key.id, FirstSeen: first, NewSince: a.newSince[tree][key],
			})
		}
	}
	body, err := json.Marshal(state)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	next, err := m.deps.Store.SaveInventory(ctx, a.ID, findings.Inventory{
		Metadata: body, Packages: a.packages, Advisories: a.advisories, Revision: a.revision,
	})
	if err == nil {
		a.revision = next
	}
	return err
}

func (m *Manager) restoreInventories() {
	if m.deps.Config == nil || m.deps.Config.Workspace == "" || m.deps.Store == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	ids, err := m.deps.Store.InventoryIDs(ctx)
	if err != nil {
		log.Printf("load audit inventories: %v", err)
		return
	}
	for _, id := range ids {
		if len(id) != 17 || id[0] != 'a' {
			continue
		}
		if _, err := hex.DecodeString(id[1:]); err != nil {
			continue
		}
		root := filepath.Join(m.deps.Config.Workspace, id)
		if !isDirectory(root) {
			continue
		}
		a, err := m.restoreInventory(ctx, id, root)
		if err != nil {
			log.Printf("audit %s: load inventory: %v", id, err)
			continue
		}
		m.audits[id] = a
	}
}

func (m *Manager) restoreInventory(ctx context.Context, id, root string) (*Audit, error) {
	inv, err := m.deps.Store.LoadInventory(ctx, id)
	if err != nil {
		return nil, err
	}
	var state auditInventory
	if err := json.Unmarshal(inv.Metadata, &state); err != nil {
		return nil, err
	}
	snap := state.Audit
	if state.Version != auditInventoryVersion || snap == nil || snap.ID != id || snap.Status != model.AuditReady {
		return nil, fmt.Errorf("invalid or unsupported audit inventory")
	}

	deleted := snap.SourcesDeleted || !isDirectory(sandboxDir(root))
	a := &Audit{
		ID: id, Root: root, Package: snap.Package, Version: snap.Version, source: snap.Source, ecosystem: snap.Ecosystem,
		status: snap.Status, phase: snap.Phase, progress: snap.Progress, message: snap.Message,
		created: snap.CreatedAt, updated: snap.UpdatedAt, findingCount: inv.FindingCount,
		sandboxBytes: snap.SandboxBytes, sourcesDeleted: deleted, truncated: snap.Truncated, skippedRepos: snap.SkippedRepos,
		resolutionSource: snap.ResolutionSource, conflicts: snap.Conflicts, skippedNodes: snap.SkippedNodes,
		packages: inv.Packages, edges: state.Edges, pkgByDir: state.PackageDirectories,
		advisories: inv.Advisories, advisoriesFetched: state.AdvisoriesFetched, advisoriesChecked: state.AdvisoriesChecked,
		checks: state.Checks, sourceImports: state.Imports,
		historical: state.Historical, historicalCutoff: state.HistoricalCutoff,
		historicalNote: snap.HistoricalNote, historicalOn: state.Historical != nil,
		currentPackages: state.CurrentPackages, currentEdges: state.CurrentEdges,
		revision: inv.Revision, filesNeedLoading: !deleted, savedFileCount: snap.FileCount, savedChunkCount: snap.ChunkCount,
	}
	if deleted {
		a.sandboxBytes = 0
	}
	a.advisoriesByPkg = make(map[string][]model.Advisory)
	for _, adv := range a.advisories {
		id := string(adv.Package)
		a.advisoriesByPkg[id] = append(a.advisoriesByPkg[id], adv)
	}
	a.firstSeen = make(map[string]map[advKey]time.Time)
	a.newSince = make(map[string]map[advKey]time.Time)
	for _, date := range state.AdvisoryDates {
		if a.firstSeen[date.Tree] == nil {
			a.firstSeen[date.Tree] = make(map[advKey]time.Time)
			a.newSince[date.Tree] = make(map[advKey]time.Time)
		}
		key := advKey{pkg: date.Package, id: date.ID}
		a.firstSeen[date.Tree][key] = date.FirstSeen
		if !date.NewSince.IsZero() {
			a.newSince[date.Tree][key] = date.NewSince
		}
	}
	return a, nil
}

// loadFiles re-parses a restored audit's copy on its first scan. Restoring the
// audit list never opens source files or grants access to the original folder.
func (a *Audit) loadFiles() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.filesNeedLoading {
		return nil
	}
	root := sandboxDir(a.Root)
	if !isDirectory(a.Root) || !isDirectory(root) {
		return fmt.Errorf("the saved audit source copy is unavailable")
	}
	files, err := parseTree(root, a.Root, a.ID)
	if err != nil {
		return err
	}
	a.files = files
	a.filesByPath = make(map[string]*ast.File, len(files))
	for _, file := range files {
		a.filesByPath[file.Path] = file
	}
	a.filesNeedLoading = false
	return nil
}
