// Package audit orchestrates an analysis of one package version.
//
// The lifecycle is:
//
//	create -> acquire -> index -> ready
//
// "acquire" resolves the dependency graph and downloads and safely extracts
// the source of every dependency into an isolated workspace. "index" parses
// the Python files into semantic chunks and builds the retrieval index.
// "ready" means the audit can be scanned, browsed and chatted with.
package audit

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/tlmcguire/aisai/internal/advisory"
	"github.com/tlmcguire/aisai/internal/ast"
	"github.com/tlmcguire/aisai/internal/config"
	"github.com/tlmcguire/aisai/internal/deps"
	"github.com/tlmcguire/aisai/internal/findings"
	"github.com/tlmcguire/aisai/internal/gitsrc"
	"github.com/tlmcguire/aisai/internal/index"
	"github.com/tlmcguire/aisai/internal/llm"
	"github.com/tlmcguire/aisai/internal/localsrc"
	"github.com/tlmcguire/aisai/internal/model"
	"github.com/tlmcguire/aisai/internal/purl"
	"github.com/tlmcguire/aisai/internal/pypi"
	"github.com/tlmcguire/aisai/internal/registry"
	"github.com/tlmcguire/aisai/internal/sast"
	"github.com/tlmcguire/aisai/internal/scan"
)

// Emitter receives progress events. It is normally the server's event hub.
type Emitter func(model.Event)

// Deps are the collaborators an audit Manager needs.
type Deps struct {
	Config *config.Config
	PyPI   *pypi.Client
	// NVD reads CVSS vectors and CWE lists for CVEs the advisory sources lack.
	// It is nil unless the configuration enables it; see SetNVD.
	NVD *advisory.NVDClient
	// Registries are the package indexes sources can be downloaded from. When
	// nil, only PyPI (through the PyPI client) is available.
	Registries *registry.Set
	Resolver   *deps.Resolver
	SAST       *sast.Engine
	Store      *findings.Store
	Index      *index.Index
	LLM        llm.Provider
	// Advisory queries for known vulnerabilities. It is nil when advisory
	// lookups are disabled.
	Advisory *advisory.Client
	// GitProtocols is git's transport allow-list for repository audits;
	// "https" when empty. Only tests change it.
	GitProtocols string
	// Detector runs the LLM detection pipeline. It is nil when LLM features
	// are disabled.
	Detector *scan.Detector
	Emit     Emitter
	// Extract is the archive extraction runner. Embedded users can omit it
	// to use the in-process extractor with the same format and path checks.
	Extract func(context.Context, string, string) error
	// AutoCheckLocal runs the advisory check of a local project as soon as
	// the project is opened. Off by default: it sends package names and
	// versions to the advisory source (never in offline mode).
	AutoCheckLocal bool
	// Recheck is the scheduled re-check policy and the rate limit on online
	// advisory requests made by re-checks.
	Recheck RecheckPolicy
}

// Manager owns the set of audits for the process.
type Manager struct {
	deps Deps
	epss map[string]model.EPSS
	kev  map[string]model.KEV

	mu     sync.RWMutex
	audits map[string]*Audit

	// nvd is the NVD client in use, set by SetNVD; nvdMu guards it because the
	// configuration can change while the server runs.
	nvd   *advisory.NVDClient
	nvdMu sync.RWMutex
	// now is the clock. Tests replace it to exercise the rate limit.
	now func() time.Time
	// rateMu guards lastOnline, the start of the last online advisory request
	// made by a re-check.
	rateMu     sync.Mutex
	lastOnline time.Time
	// notesMu guards the in-app notification list.
	notesMu    sync.Mutex
	notes      []Notification
	nextNoteID int
}

// The sources an audit can be created from.
const (
	// sourcePyPI is an audit of a package published on the package index.
	sourcePyPI = "pypi"
	// sourceLocal is an audit of a project folder on the local disk.
	sourceLocal = "local"
	// sourceGit is an audit of a cloned repository.
	sourceGit = "git"
)

// Audit is one in-flight or completed analysis.
type Audit struct {
	ID      string
	Package string
	Version string
	Root    string
	// ecosystem is the package index of a published package.
	ecosystem string
	// repo is the repository of a git audit.
	repo gitsrc.Repo

	// source says where the code came from: sourcePyPI or sourceLocal.
	source string
	// sourceDir is the folder a local audit was copied from. It never leaves
	// the backend.
	sourceDir string
	// resolveOnline opts a project audit into registry lookups for its dependency graph.
	resolveOnline bool

	mu       sync.RWMutex
	status   model.AuditStatus
	phase    string
	progress float64
	message  string
	failure  string
	created  time.Time
	updated  time.Time

	packages []model.Package
	edges    []model.GraphEdge
	files    []*ast.File

	// filesByPath caches the parsed files by their workspace-relative path.
	// Opening the syntax tree of a file must not parse it again.
	filesByPath map[string]*ast.File
	// Restored audits reparse the copied source only when an analysis needs it.
	filesNeedLoading bool
	savedFileCount   int
	savedChunkCount  int
	// persistMu serializes checkpoints and guards the database revision.
	persistMu sync.Mutex
	revision  int64

	// sandboxBytes is the size of the downloaded sources of the audit.
	sandboxBytes int64
	// sourcesDeleted reports that the downloaded sources were deleted.
	sourcesDeleted bool
	// advisoriesChecked is how many packages the last advisory lookup queried.
	advisoriesChecked int
	// advisoriesRunning is true while a lookup is in flight.
	advisoriesRunning bool
	// truncated reports that a local folder was larger than the copy limits
	// (20,000 files or 256 MB), so only part of it is audited.
	truncated bool
	// skippedRepos are the nested repositories left out of a local folder.
	skippedRepos []string
	// resolutionSource names the level the dependency tree was built at:
	// "lockfile", "go-mod", "manifest", "registry" or "root".
	resolutionSource string
	// conflicts lists packages that appear at more than one version in the
	// resolved tree, as "name: v1, v2".
	conflicts []string
	// skippedNodes are dependencies that did not become graph nodes, with
	// the reason for each (a git or path reference, an unresolved range).
	skippedNodes []model.SkippedNode

	// findingCount is the number of findings the last scan stored.
	findingCount int

	// historical is the W13 tree resolved at historicalCutoff, when a
	// historical resolution ran; historicalNote explains a fallback.
	historical         *registry.HistoricalTree
	historicalCutoff   time.Time
	historicalNote     string
	historicalEvidence historicalEvidence
	// currentPackages and currentEdges hold the tree the audit was built with,
	// kept while a historical tree is shown so the audit can return to it.
	currentPackages []model.Package
	currentEdges    []model.GraphEdge
	historicalOn    bool

	// pkgByDir maps a package directory name under "pkgs" to its PURL. It is
	// what lets a finding be attributed to the package it came from, so the
	// dependency graph can show a finding count per node.
	pkgByDir map[string]model.PURL

	// advisories holds the flattened advisory list fetched for this audit,
	// and advisoriesByPkg the same advisories keyed by package PURL.
	advisories      []model.Advisory
	advisoriesByPkg map[string][]model.Advisory
	sourceImports   map[model.PURL]*model.SourceImport
	// advisoriesFetched distinguishes "fetched and found nothing" from
	// "never fetched". Without it an audit whose packages have no known
	// advisories would re-query the source on every request.
	advisoriesFetched bool
	// checks are the dated records of every advisory check, oldest first.
	checks []AdvisoryCheck
	// firstSeen is when each advisory was first found, and newSince the time
	// a re-check first found it (absent for the advisories of the first check).
	// Both are kept per tree, keyed by the tree label, so a check of the
	// historical tree never reads the current tree's history as its own.
	firstSeen map[string]map[advKey]time.Time
	newSince  map[string]map[advKey]time.Time
}

// NewManager creates an audit manager.
func NewManager(d Deps) *Manager {
	if d.Config != nil && d.Config.Offline {
		d.PyPI = nil
		d.Registries = nil
		d.Resolver = nil
		_, loopback := d.LLM.(*llm.LoopbackOllama)
		if !d.Config.OfflineOllamaEnabled() || !loopback {
			d.LLM = nil
			d.Detector = nil
		}
		if d.Advisory == nil || !d.Advisory.Offline() {
			d.Advisory = advisory.New(advisory.Options{OfflineDBPath: d.Config.AdvisoryDBPath()})
		}
	}
	m := &Manager{deps: d, audits: map[string]*Audit{}, now: time.Now}
	if d.Config != nil {
		if path := d.Config.EPSSSnapshot; path != "" {
			scores, _, err := advisory.LoadEPSSSnapshot(path)
			if err != nil {
				log.Printf("advisory: cannot load EPSS snapshot: %v", err)
			}
			m.epss = scores
		}
		if path := d.Config.KEVSnapshot; path != "" {
			listings, _, err := advisory.LoadKEVSnapshot(path)
			if err != nil {
				log.Printf("advisory: cannot load KEV snapshot: %v", err)
			}
			m.kev = listings
		}
	}
	m.restoreInventories()
	return m
}

// ErrOffline is returned when an operation requires online mode.
var ErrOffline = errors.New("this operation is unavailable in offline mode")

func (m *Manager) offline() bool { return m.deps.Config != nil && m.deps.Config.Offline }

// Create allocates an audit of a published package and its workspace, but
// does not start work.
func (m *Manager) Create(ctx context.Context, pkg, version string) (*model.Audit, error) {
	return m.CreateFor(ctx, registry.PyPI, pkg, version)
}

// CreateFor allocates an audit of a package published on the index of an
// ecosystem (pypi, npm, cargo), but does not start work.
func (m *Manager) CreateFor(ctx context.Context, ecosystem, pkg, version string) (*model.Audit, error) {
	if m.offline() {
		return nil, ErrOffline
	}
	ecosystem = registry.Normalize(ecosystem)
	// PyPI is always accepted (its absence is reported when the audit runs,
	// as it always was); any other ecosystem must have a configured index.
	if ecosystem != registry.PyPI {
		if _, err := m.registry(ecosystem); err != nil {
			return nil, fmt.Errorf("%w: %s", ErrBadSource, err)
		}
	}
	return m.create(pkg, version, ecosystem, "", false)
}

// registry returns the index of an ecosystem, falling back to the PyPI client
// for PyPI when no registry set was configured.
func (m *Manager) registry(ecosystem string) (registry.Registry, error) {
	if m.deps.Registries != nil {
		return m.deps.Registries.Get(ecosystem)
	}
	if registry.Normalize(ecosystem) == registry.PyPI && m.deps.PyPI != nil {
		return registry.NewPyPI(m.deps.PyPI), nil
	}
	return nil, registry.ErrUnknownEcosystem
}

// CreateLocal allocates an audit of a project folder on the local disk and its
// workspace, but does not start work.
//
// The folder is validated here so that a bad choice is reported to the caller
// at once instead of as a failed audit. The files are copied when the audit
// runs: the audit works on the copy and never touches the original.
func (m *Manager) CreateLocal(_ context.Context, dir string) (*model.Audit, error) {
	return m.createLocal(dir, false)
}

// CreateLocalWithRegistryResolution allows dependency metadata requests while auditing a folder.
func (m *Manager) CreateLocalWithRegistryResolution(_ context.Context, dir string) (*model.Audit, error) {
	if m.offline() {
		return nil, ErrOffline
	}
	return m.createLocal(dir, true)
}

func (m *Manager) createLocal(dir string, resolveOnline bool) (*model.Audit, error) {
	abs, err := localsrc.Validate(dir)
	if err != nil {
		return nil, fmt.Errorf("%w: %s", ErrBadSource, err)
	}
	return m.create(localsrc.Name(abs), "", sourceLocal, abs, resolveOnline)
}

// CreateRepo allocates an audit of a git repository and its workspace, but
// does not start work. The repository is cloned when the audit runs.
func (m *Manager) CreateRepo(ctx context.Context, repo gitsrc.Repo) (*model.Audit, error) {
	if m.offline() {
		return nil, ErrOffline
	}
	snap, err := m.create(repo.Name, repo.Ref, sourceGit, "", true)
	if err != nil {
		return nil, err
	}
	m.mu.RLock()
	a := m.audits[snap.ID]
	m.mu.RUnlock()
	a.mu.Lock()
	a.repo = repo
	a.mu.Unlock()
	return snap, nil
}

// ErrBadSource is returned when the folder chosen for a local audit cannot be
// inspected.
var ErrBadSource = errors.New("cannot inspect that folder")

// create allocates an audit and its workspace.
func (m *Manager) create(pkg, version, source, sourceDir string, resolveOnline bool) (*model.Audit, error) {
	id, err := newAuditID()
	if err != nil {
		return nil, err
	}
	root := filepath.Join(m.deps.Config.Workspace, id)
	if err := os.MkdirAll(filepath.Join(root, "pkgs"), 0o755); err != nil {
		return nil, fmt.Errorf("create audit workspace: %w", err)
	}

	eco := ""
	if source != sourceLocal && source != sourceGit {
		eco = source
	}
	a := &Audit{
		ID:        id,
		Package:   pkg,
		Version:   version,
		Root:      root,
		source:    source,
		ecosystem: eco,

		sourceDir:     sourceDir,
		resolveOnline: resolveOnline,
		status:        model.AuditPending,
		created:       time.Now().UTC(),
		updated:       time.Now().UTC(),
	}
	m.mu.Lock()
	m.audits[id] = a
	m.mu.Unlock()

	return a.snapshot(), nil
}

// Run performs the acquisition and indexing phases. It is safe to call
// concurrently with reads.
func (m *Manager) Run(ctx context.Context, id string) error {
	m.mu.RLock()
	a := m.audits[id]
	m.mu.RUnlock()
	if a == nil {
		return findings.ErrNotFound
	}

	// Refuse a nearly full disk up front, and explain a disk that fills up
	// half way, instead of failing with a bare write error.
	if err := checkDiskSpace(a.Root); err != nil {
		a.fail(err)
		return err
	}
	err := m.run(ctx, a)
	if explained := explainDiskFull(err, a.Root); explained != err {
		_ = os.RemoveAll(sandboxDir(a.Root))
		a.fail(explained)
		return explained
	}
	return err
}

// run is Run after the checks.
func (m *Manager) run(ctx context.Context, a *Audit) error {

	if a.source == sourceLocal {
		return m.runLocal(ctx, a)
	}
	if m.offline() {
		a.fail(ErrOffline)
		return ErrOffline
	}
	if a.source == sourceGit {
		return m.runGit(ctx, a)
	}

	a.setStatus(model.AuditAcquiring, "acquiring", 0.05, "Resolving dependencies")

	if m.deps.Resolver == nil {
		err := errors.New("no dependency resolver configured")
		a.fail(err)
		return err
	}

	eco := a.ecosystem
	if eco == "" {
		eco = registry.PyPI
	}
	reg, err := m.registry(eco)
	if err != nil {
		a.fail(err)
		return err
	}
	if a.Version == "" && eco != registry.PyPI && eco != registry.Composer {
		// Only PyPI resolves its own latest version; the others are asked.
		info, lerr := reg.Lookup(ctx, a.Package)
		if lerr != nil {
			a.fail(fmt.Errorf("look up %s: %w", a.Package, lerr))
			return lerr
		}
		a.mu.Lock()
		a.Version = info.Latest
		a.Package = info.Name
		a.mu.Unlock()
	}

	var res *deps.Resolution
	if eco == registry.Composer {
		catalog, ok := reg.(registry.ComposerCatalog)
		if !ok {
			err = errors.New("Packagist release metadata is unavailable")
		} else {
			res, err = deps.ResolveComposer(ctx, catalog, a.Package, a.Version)
		}
	} else {
		res, err = m.deps.Resolver.ResolveFor(ctx, eco, a.Package, a.Version)
	}
	if err != nil {
		a.fail(fmt.Errorf("resolve dependencies: %w", err))
		return err
	}
	if eco == registry.Go && res.Source == deps.SourceRootOnly {
		if err := addGoModuleRequirements(ctx, reg, res); err != nil {
			if errors.Is(err, registry.ErrChecksum) {
				a.fail(err)
				return err
			}
			res.Conflicts = append(res.Conflicts, "Go module dependency metadata unavailable: "+err.Error())
		}
	}
	if res.Source == deps.SourceDepsDev && !m.deps.Config.AdvisoryOffline {
		for i, pkg := range res.Packages {
			if pkg.Direct && strings.EqualFold(pkg.Name, a.Package) {
				metadataCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
				res.Packages[i] = m.deps.Resolver.EnrichProject(metadataCtx, pkg)
				cancel()
				break
			}
		}
	}

	a.mu.Lock()
	a.packages = res.Packages
	a.edges = res.Edges
	// Adopt the resolved root version so the UI shows the real version.
	for _, p := range res.Packages {
		if strings.EqualFold(p.Name, a.Package) {
			if eco == registry.Composer {
				a.Package = p.Name
			}
			a.Version = p.Version
			break
		}
	}
	a.conflicts = res.Conflicts
	a.skippedNodes = res.Skipped
	switch res.Source {
	case "deps.dev", "pypi-metadata":
		a.resolutionSource = "registry"
	case deps.SourceComposerMetadata:
		a.resolutionSource = res.Source
	case "go-mod":
		a.resolutionSource = res.Source
	case deps.SourceGemRegistry, deps.SourceNuGetRegistry:
		a.resolutionSource = deps.SourceGemRegistry
	case "root-only":
		a.resolutionSource = "root"
	}
	a.mu.Unlock()

	a.setStatus(model.AuditAcquiring, "acquiring", 0.2, "Downloading sources")

	files, err := m.acquire(ctx, a, res)
	if err != nil {
		a.fail(err)
		return err
	}

	return m.finishRun(ctx, a, files)
}

// runGit clones a repository, copies its source files into the sandbox, parses
// them and makes the audit ready.
//
// The clone is made in the scratch space outside the sandbox and then copied
// through the same snapshot as a local folder, which leaves out .git, symlinks,
// dependency folders and large files and caps the size. Nothing is executed.
func (m *Manager) runGit(ctx context.Context, a *Audit) error {
	a.mu.RLock()
	repo := a.repo
	a.mu.RUnlock()
	a.setStatus(model.AuditAcquiring, "acquiring", 0.1, "Cloning "+repo.Display())
	m.emit(model.Event{Type: model.EventAuditProgress, AuditID: a.ID, Phase: "acquiring", Percent: 0.1, Message: "Cloning " + repo.Display()})

	scratchRoot := downloadDir(a.Root)
	if err := os.MkdirAll(scratchRoot, 0o700); err != nil {
		a.fail(err)
		return err
	}
	defer os.RemoveAll(scratchRoot)
	scratch := filepath.Join(scratchRoot, "clone")
	if err := gitsrc.Clone(ctx, repo, scratch, gitsrc.Options{Protocols: m.deps.GitProtocols}); err != nil {
		a.fail(err)
		return err
	}

	dirName := safeDirName(repo.Name, "")
	dest := filepath.Join(sandboxDir(a.Root), dirName)
	res, err := localsrc.Snapshot(ctx, scratch, dest, isInterestingTextFile, localsrc.Limits{})
	if err != nil {
		a.fail(fmt.Errorf("copy the repository: %w", err))
		return err
	}
	if res.Files == 0 {
		err := errors.New("no source files were found in that repository")
		a.fail(err)
		return err
	}
	if err := hardenSandbox(dest); err != nil {
		a.fail(fmt.Errorf("harden the copy: %w", err))
		return err
	}
	msg := fmt.Sprintf("Cloned %d files", res.Files)
	if res.Truncated {
		msg += " (the repository is larger than the limit, so the copy is partial)"
	}
	a.setStatus(model.AuditAcquiring, "acquiring", 0.4, msg)
	m.emit(model.Event{Type: model.EventAuditProgress, AuditID: a.ID, Phase: "acquiring", Percent: 0.4, Message: msg})

	files, err := parseTree(dest, a.Root, a.ID)
	if err != nil {
		a.fail(fmt.Errorf("parse the repository: %w", err))
		return err
	}

	version := repo.Ref
	if version == "" {
		version = "HEAD"
	}
	purl := model.PURL("pkg:generic/" + strings.ToLower(dirName))
	rootPkg := model.Package{PURL: purl, Name: repo.Name, Version: version, Ecosystem: "git", Direct: true}
	pkgs, edges, skipped, resolutionSource := m.buildProjectGraph(ctx, scratch, rootPkg, a.resolveOnline)

	a.mu.Lock()
	a.packages = pkgs
	a.edges = edges
	a.skippedNodes = skipped
	a.resolutionSource = resolutionSource
	a.pkgByDir = map[string]model.PURL{dirName: purl}
	a.sandboxBytes = sandboxSize(a.Root)
	a.truncated = res.Truncated
	a.skippedRepos = res.NestedRepos
	a.mu.Unlock()

	return m.finishRun(ctx, a, files)
}

// buildProjectGraph enumerates dependencies for a local folder or cloned
// repository from its lockfiles and manifests.
func (m *Manager) buildProjectGraph(ctx context.Context, dir string, rootPkg model.Package, resolveOnline bool) ([]model.Package, []model.GraphEdge, []model.SkippedNode, string) {
	resolveOnline = resolveOnline && !m.offline()
	pkgs := []model.Package{rootPkg}
	var edges []model.GraphEdge
	var manifestPkgs []model.Package
	var manifestEdges []model.GraphEdge
	var skipped []model.SkippedNode
	manifestSeen := map[model.PURL]bool{}
	skipSeen := map[model.PURL]bool{}
	resolutionSource := "manifest"
	enrichCtx, cancelEnrichment := context.WithTimeout(ctx, pipfileEnrichTimeout)
	defer cancelEnrichment()
	components := projectDirs(ctx, dir)
	var mavenSource mavenPOMSource
	if resolveOnline {
		reg, _ := m.deps.Registries.Get(registry.Maven)
		mavenSource, _ = reg.(mavenPOMSource)
	}
	readMaven := projectMavenDeclarations(enrichCtx, components, mavenSource)
	for _, component := range components {
		if ctx.Err() != nil {
			break
		}
		declared, manifests := readLocalDeps(component, readMaven)
		locked := readLockfilesIn(component, declared)
		manifest := manifestForManifests(manifests)
		switch {
		case hasRealLockfile(locked):
			resolutionSource = "lockfile"
			componentPkgs, componentEdges, _ := lockedGraph(rootPkg, locked, "", manifest)
			if resolveOnline && hasPipfileLock(locked) {
				componentEdges = append(componentEdges, m.enrichPipfileEdges(enrichCtx, componentPkgs)...)
			}
			pkgs = append(pkgs, componentPkgs[1:]...)
			edges = append(edges, componentEdges...)
		case hasGoModLock(locked):
			if resolutionSource == "manifest" {
				resolutionSource = "go-mod"
			}
			componentPkgs, componentEdges := goModGraph(rootPkg, locked)
			if resolveOnline && component == dir {
				if graph, ok := goModTree(ctx, dir, goModulePath(dir), rootPkg.PURL); ok {
					componentEdges = replaceSynthesizedRootEdges(componentEdges, graph)
				}
			}
			pkgs = append(pkgs, componentPkgs[1:]...)
			edges = append(edges, componentEdges...)
		}

		componentPkgs, componentEdges, componentSkipped := localGraph(rootPkg, unlockedDeclarations(declared, locked), manifest)
		for _, pkg := range componentPkgs[1:] {
			if !manifestSeen[pkg.PURL] {
				manifestSeen[pkg.PURL] = true
				manifestPkgs = append(manifestPkgs, pkg)
			}
		}
		manifestEdges = append(manifestEdges, componentEdges...)
		for _, skip := range componentSkipped {
			id := model.PackageURLFor(skip.Ecosystem, skip.Name, skip.Version)
			if !skipSeen[id] {
				skipSeen[id] = true
				skipped = append(skipped, skip)
			}
		}
	}

	original := make([]model.PURL, len(manifestPkgs))
	for i, pkg := range manifestPkgs {
		original[i] = pkg.PURL
	}
	if resolveOnline {
		skipped = m.resolveRanges(ctx, skipped, manifestPkgs)
	}
	resolved := make(map[model.PURL]model.PURL, len(original))
	for i, id := range original {
		if id != manifestPkgs[i].PURL {
			resolved[id] = manifestPkgs[i].PURL
		}
	}
	for i := range manifestEdges {
		if id := resolved[manifestEdges[i].Target]; id != "" {
			manifestEdges[i].Target = id
		}
	}
	pkgs = append(pkgs, manifestPkgs...)
	edges = append(edges, manifestEdges...)

	positions := make(map[model.PURL]int, len(pkgs))
	unique := pkgs[:0]
	for _, pkg := range pkgs {
		if pos, exists := positions[pkg.PURL]; exists {
			unique[pos].Direct = unique[pos].Direct || pkg.Direct
			continue
		}
		positions[pkg.PURL] = len(unique)
		unique = append(unique, pkg)
	}
	seen := make(map[[2]model.PURL]bool, len(edges))
	uniqueEdges := edges[:0]
	for _, edge := range edges {
		key := [2]model.PURL{edge.Source, edge.Target}
		if !seen[key] {
			seen[key] = true
			uniqueEdges = append(uniqueEdges, edge)
		}
	}
	return unique, uniqueEdges, skipped, resolutionSource
}

// runLocal copies a project folder into the workspace, parses it and makes
// the audit ready.
//
// The graph is built in whatever order the project's files give. A real
// lockfile (Cargo.lock, package-lock.json, poetry.lock, uv.lock, yarn, pnpm)
// is the whole resolved tree with exact versions, and the audit records its
// source as the lockfile. A go.mod without a go.sum gets its module tree
// from the manifest, recorded as "go-mod". With neither, the graph is what the
// manifests declare, one level deep and unresolved, recorded as "manifest".
//
// Sources come from the folder itself. Explicit registry resolution can query
// package indexes and the Go module proxy to refine the graph.
func (m *Manager) runLocal(ctx context.Context, a *Audit) error {
	a.setStatus(model.AuditAcquiring, "acquiring", 0.1, "Copying the project")

	dirName := safeDirName(a.Package, "")
	dest := filepath.Join(sandboxDir(a.Root), dirName)
	res, err := localsrc.Snapshot(ctx, a.sourceDir, dest, isInterestingTextFile, localsrc.Limits{})
	if err != nil {
		a.fail(fmt.Errorf("copy the project: %w", err))
		return err
	}
	if res.Files == 0 {
		err := errors.New("no source files were found in that folder")
		a.fail(err)
		return err
	}
	if err := hardenSandbox(dest); err != nil {
		a.fail(fmt.Errorf("harden the copy: %w", err))
		return err
	}

	msg := fmt.Sprintf("Copied %d files", res.Files)
	if res.Truncated {
		msg += " (the folder is larger than the limit, so the copy is partial)"
	}
	a.setStatus(model.AuditAcquiring, "acquiring", 0.4, msg)
	m.emit(model.Event{Type: model.EventAuditProgress, AuditID: a.ID, Phase: "acquiring", Percent: 0.4, Message: msg})

	files, err := parseTree(dest, a.Root, a.ID)
	if err != nil {
		a.fail(fmt.Errorf("parse the project: %w", err))
		return err
	}

	purl := model.PURL("pkg:generic/" + strings.ToLower(dirName))
	rootPkg := model.Package{
		PURL:      purl,
		Name:      a.Package,
		Version:   "local",
		Ecosystem: "local",
		Direct:    true,
	}
	pkgs, edges, skipped, resolutionSource := m.buildProjectGraph(ctx, a.sourceDir, rootPkg, a.resolveOnline)

	a.mu.Lock()
	a.packages = pkgs // resolveRanges mutates this slice, so it sees the same backing array
	a.edges = edges
	a.skippedNodes = skipped
	a.resolutionSource = resolutionSource
	a.pkgByDir = map[string]model.PURL{dirName: purl}
	a.sandboxBytes = sandboxSize(a.Root)
	a.truncated = res.Truncated
	a.skippedRepos = res.NestedRepos
	a.mu.Unlock()

	if err := m.finishRun(ctx, a, files); err != nil {
		return err
	}
	if m.deps.AutoCheckLocal && m.deps.Advisory != nil {
		m.autoCheckLocal(a.ID)
	}
	return nil
}

// finishRun stores the parsed files of an audit, builds the retrieval index
// and marks the audit ready. Both kinds of audit end here.
func (m *Manager) finishRun(ctx context.Context, a *Audit, files []*ast.File) error {
	a.mu.Lock()
	a.files = files
	a.filesByPath = make(map[string]*ast.File, len(files))
	for _, f := range files {
		a.filesByPath[f.Path] = f
	}
	a.mu.Unlock()

	a.setStatus(model.AuditIndexing, "indexing", 0.7, "Parsing and indexing")

	chunks := make([]model.Chunk, 0, len(files)*8)
	for _, f := range files {
		chunks = append(chunks, f.Chunks...)
	}

	if m.deps.Index != nil {
		if err := m.deps.Index.AddChunks(a.ID, chunks); err != nil {
			// A broken index must not fail the audit: keyword search still
			// degrades gracefully and the code view is unaffected.
			m.emit(model.Event{
				Type:    model.EventAuditProgress,
				AuditID: a.ID,
				Phase:   "indexing",
				Percent: 0.9,
				Message: "Indexing unavailable: " + err.Error(),
			})
		}
	}

	a.mu.Lock()
	a.status = model.AuditReady
	a.phase = "ready"
	a.progress = 1
	a.message = "Ready"
	a.updated = time.Now().UTC()
	a.mu.Unlock()
	m.saveInventory(a)

	m.emit(model.Event{Type: model.EventAuditDone, AuditID: a.ID})

	// Advisories are fetched in the background: the audit is already usable
	// and the graph must not appear to show "0 vulnerabilities" while the
	// lookup is still in flight. The client is told when it lands.
	if m.deps.Advisory != nil && a.source != sourceLocal && a.source != sourceGit {
		go func() {
			// The audit request may have been cancelled by the time the
			// graph is drawn; the advisory lookup outlives it.
			bgCtx := context.WithoutCancel(ctx)
			advisories, err := m.FetchAdvisories(bgCtx, a.ID, false)
			if err != nil {
				m.emit(model.Event{
					Type:    model.EventAuditProgress,
					AuditID: a.ID,
					Phase:   "advisories",
					Error:   err.Error(),
				})
				return
			}
			m.emit(model.Event{
				Type:    model.EventAdvisories,
				AuditID: a.ID,
				Data:    map[string]any{"count": len(advisories), "mode": m.AdvisoryMode()},
			})
		}()
	}
	return nil
}

// acquireDownloads is the number of packages that are fetched at the same
// time.
//
// The downloads dominate the time an audit takes: each one is a round trip
// to the package index, and a package with twenty dependencies would spend
// most of the audit waiting on the network. Fetching a few at a time turns
// that waiting into overlapping waiting.
const acquireDownloads = 4

// downloadState is the payload of a per-package download event.
func downloadState(p model.Package, state, detail string, done, total int, bytes int64) map[string]any {
	return map[string]any{
		"download": map[string]any{
			"package": p.Name,
			"version": p.Version,
			"state":   state,
			"detail":  detail,
			"done":    done,
			"total":   total,
			"bytes":   bytes,
		},
	}
}

// acquire downloads and safely extracts the source of every resolved package.
func (m *Manager) acquire(ctx context.Context, a *Audit, res *deps.Resolution) ([]*ast.File, error) {
	pkgs := append([]model.Package(nil), res.Packages...)
	sort.Slice(pkgs, func(i, j int) bool { return pkgs[i].Name < pkgs[j].Name })

	// A full disk stops every download at once: carrying on would skip each
	// remaining package with the same error and leave a broken audit.
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	var diskErr error

	type fetched struct {
		files []*ast.File
	}

	var (
		wg        sync.WaitGroup
		sem       = make(chan struct{}, acquireDownloads)
		results   = make([]fetched, len(pkgs))
		mu        sync.Mutex
		completed int
		// refused is the first archive that failed its checksum. Unlike a
		// package that cannot be downloaded, a tampered one ends the audit.
		refused error
	)

	pkgByDir := make(map[string]model.PURL, len(pkgs))
	for i, p := range pkgs {
		dirName := safePackageDirName(p.Name, p.Version, p.Ecosystem)
		// Record the directory before the download: even a package whose
		// source cannot be fetched still belongs in the graph.
		pkgByDir[dirName] = p.PURL

		wg.Add(1)
		go func(i int, p model.Package, dirName string) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()

			if ctx.Err() != nil {
				return
			}

			// The app's download tracker lists every package with its state.
			m.emit(model.Event{
				Type:    model.EventAuditProgress,
				AuditID: a.ID,
				Phase:   "acquiring",
				Message: fmt.Sprintf("Downloading %s %s", p.Name, p.Version),
				Data:    downloadState(p, "downloading", "", 0, len(pkgs), 0),
			})

			files, size, err := m.fetchPackage(ctx, a, p, dirName)
			if err != nil && (isNoSpace(err) || errors.Is(err, errArchiveDiskFull)) {
				mu.Lock()
				if diskErr == nil {
					diskErr = err
				}
				mu.Unlock()
				stop()
			}
			if err != nil && (errors.Is(err, registry.ErrChecksum) ||
				(registry.Normalize(p.Ecosystem) == registry.Composer && p.Name == a.Package && p.Version == a.Version && len(files) == 0)) {
				mu.Lock()
				if refused == nil {
					refused = err
				}
				mu.Unlock()
				stop()
			}

			mu.Lock()
			completed++
			done := completed
			if len(files) > 0 {
				results[i] = fetched{files: files}
			}
			mu.Unlock()

			percent := 0.2 + 0.45*float64(done)/float64(max(1, len(pkgs)))
			switch {
			case err != nil && len(files) == 0:
				// A package we cannot fetch is not fatal — the rest of the
				// graph is still worth scanning. Record and continue.
				m.emit(model.Event{
					Type:    model.EventAuditProgress,
					AuditID: a.ID,
					Phase:   "acquiring",
					Percent: percent,
					Message: fmt.Sprintf("Skipped %s: %v", p.Name, err),
					Data:    downloadState(p, "failed", err.Error(), done, len(pkgs), size),
				})
			case err != nil:
				m.emit(model.Event{
					Type:    model.EventAuditProgress,
					AuditID: a.ID,
					Phase:   "acquiring",
					Percent: percent,
					Message: fmt.Sprintf("Fetched %s with warnings: %v", p.Name, err),
					Data:    downloadState(p, "warning", err.Error(), done, len(pkgs), size),
				})
			default:
				m.emit(model.Event{
					Type:    model.EventAuditProgress,
					AuditID: a.ID,
					Phase:   "acquiring",
					Percent: percent,
					Message: fmt.Sprintf("Fetched %s %s", p.Name, p.Version),
					Data:    downloadState(p, "done", "", done, len(pkgs), size),
				})
			}
		}(i, p, dirName)
	}
	wg.Wait()

	// The scratch space of the downloads is not needed any more.
	_ = os.RemoveAll(downloadDir(a.Root))

	if diskErr != nil {
		return nil, explainDiskFull(diskErr, a.Root)
	}
	if refused != nil {
		return nil, refused
	}

	if err := ctx.Err(); err != nil {
		return nil, err
	}

	var files []*ast.File
	for _, r := range results {
		files = append(files, r.files...)
	}

	a.mu.Lock()
	a.pkgByDir = pkgByDir
	a.sandboxBytes = sandboxSize(a.Root)
	a.mu.Unlock()

	return files, nil
}

// fetchPackage downloads, extracts and parses the source of one package.
//
// The archive is downloaded into a scratch space outside the sandbox and
// deleted as soon as it has been extracted, so the sandbox only ever holds
// source files. The extracted files are hardened before they are parsed:
// nothing that came out of an archive is allowed to be executable.
func (m *Manager) fetchPackage(ctx context.Context, a *Audit, p model.Package, dirName string) ([]*ast.File, int64, error) {
	dest := filepath.Join(sandboxDir(a.Root), dirName)
	scratch := filepath.Join(downloadDir(a.Root), dirName)
	if err := os.MkdirAll(scratch, 0o700); err != nil {
		return nil, 0, err
	}
	defer os.RemoveAll(scratch)

	eco := p.Ecosystem
	if eco == "" {
		eco = a.ecosystem
	}
	reg, err := m.registry(eco)
	if err != nil {
		return nil, 0, err
	}
	tarball, _, err := reg.Download(ctx, p.Name, p.Version, scratch)
	if err != nil {
		return nil, 0, err
	}
	var size int64
	if info, statErr := os.Stat(tarball); statErr == nil {
		size = info.Size()
	}
	if registry.Normalize(eco) == registry.PyPI && pythonMetadataOnly(tarball) {
		return nil, size, nil
	}
	if err := os.MkdirAll(dest, 0o755); err != nil {
		return nil, 0, err
	}
	if m.deps.Extract != nil {
		err = m.deps.Extract(ctx, tarball, dest)
	} else {
		err = extractTarball(tarball, dest)
	}
	if err != nil {
		return nil, 0, err
	}
	// A source distribution wraps everything in a directory named after the
	// project; the file tree is easier to read without it.
	if registry.Normalize(eco) != registry.Gem {
		if err := flattenSingleRoot(dest); err != nil {
			return nil, 0, err
		}
	}
	if err := hardenSandbox(dest); err != nil {
		return nil, 0, err
	}
	parsed, err := parseTree(dest, a.Root, a.ID)
	if err != nil {
		return parsed, size, err
	}
	return parsed, size, nil
}

// Scan runs the SAST engine over the audit's parsed files and stores the
// results.
func (m *Manager) Scan(ctx context.Context, id string) ([]model.Finding, error) {
	return m.ScanWithTools(ctx, id, nil)
}

// ScanWithTools includes the local external scanners selected for this scan.
func (m *Manager) ScanWithTools(ctx context.Context, id string, tools []string) ([]model.Finding, error) {
	if m.offline() && len(tools) > 0 {
		return nil, ErrOffline
	}
	m.mu.RLock()
	a := m.audits[id]
	m.mu.RUnlock()
	if a == nil {
		return nil, findings.ErrNotFound
	}
	if err := a.loadFiles(); err != nil {
		return nil, err
	}

	a.mu.RLock()
	files := append([]*ast.File(nil), a.files...)
	pkgByDir := a.pkgByDir
	sourceDir := a.sourceDir
	a.mu.RUnlock()

	if len(files) == 0 {
		return nil, nil
	}
	if m.deps.SAST == nil {
		return nil, errors.New("no static analysis engine configured")
	}

	scanID := fmt.Sprintf("scan-%d", time.Now().UnixNano())
	started := time.Now()

	m.emit(model.Event{
		Type:    model.EventScanProgress,
		AuditID: id,
		Phase:   "sast",
		Percent: 0.1,
		Message: fmt.Sprintf("Scanning %d files", len(files)),
	})

	raw := m.deps.SAST.Scan(files)
	var externalErr error
	if len(tools) > 0 {
		packages := make(map[model.PURL][]*ast.File)
		for _, file := range files {
			pkg := packageForPath(pkgByDir, file.Path)
			packages[pkg] = append(packages[pkg], file)
		}
		var external []model.Finding
		external, externalErr = sast.ScanExternal(ctx, tools, packages, a.Root, sourceDir)
		raw = append(raw, external...)
	}

	out := m.normalizeFindings(raw, pkgByDir)

	if _, err := m.deps.Store.Upsert(ctx, id, out); err != nil {
		return nil, err
	}
	// The audit reports how many findings it holds, which includes the ones
	// that earlier scans stored.
	total := len(out)
	if list, err := m.deps.Store.List(ctx, id, findings.Filter{}); err == nil {
		total = len(list)
	}
	a.mu.Lock()
	a.findingCount = total
	a.mu.Unlock()
	if err := m.deps.Store.RecordScan(ctx, id, scanID, "sast", len(out), started, time.Now()); err != nil {
		m.emit(model.Event{Type: model.EventAuditError, AuditID: id, Error: err.Error()})
	}

	for i := range out {
		f := out[i]
		m.emit(model.Event{Type: model.EventFinding, AuditID: id, Finding: &f})
	}
	m.emit(model.Event{
		Type:    model.EventScanProgress,
		AuditID: id,
		Phase:   "sast",
		Percent: 1,
		Message: fmt.Sprintf("Found %d issues", len(out)),
	})
	return out, externalErr
}

// Graph returns the dependency graph, annotated with finding and advisory
// counts.
func (m *Manager) Graph(ctx context.Context, id string) (*model.Graph, error) {
	m.mu.RLock()
	a := m.audits[id]
	m.mu.RUnlock()
	if a == nil {
		return nil, findings.ErrNotFound
	}

	a.mu.RLock()
	pkgs := append([]model.Package(nil), a.packages...)
	edges := append([]model.GraphEdge(nil), a.edges...)
	rootName := purl.NormalizeName(a.Package)
	currentFallback := a.historicalNote != ""
	sourceImports := a.sourceImports
	explicitRoot := a.source == sourceLocal || a.source == sourceGit || a.source == registry.Go
	a.mu.RUnlock()

	counts := map[string]int{}
	sev := map[string]model.Severity{}
	if m.deps.Store != nil {
		list, err := m.deps.Store.List(ctx, id, findings.Filter{})
		if err == nil {
			for _, f := range list {
				key := string(f.Package)
				if key == "" {
					continue
				}
				counts[key]++
				sev[key] = model.MaxSeverity(sev[key], f.Severity)
			}
		}
	}

	nodes := make([]model.GraphNode, 0, len(pkgs))
	for i, p := range pkgs {
		key := string(p.PURL)
		node := model.GraphNode{
			ID:               p.PURL,
			Label:            fmt.Sprintf("%s\nv%s", p.Name, p.Version),
			Name:             p.Name,
			Version:          p.Version,
			Direct:           p.Direct,
			Summary:          p.Summary,
			License:          p.License,
			Homepage:         p.Homepage,
			Scorecard:        p.Scorecard,
			Root:             (explicitRoot && i == 0) || (!explicitRoot && purl.NormalizeName(p.Name) == rootName),
			MaxSeverity:      p.MaxSeverity,
			FindingCount:     counts[key],
			VulnCount:        len(p.Vulnerabilities),
			Resolution:       p.Resolution,
			ResolutionReason: p.ResolutionReason,
			SourceImport:     sourceImports[p.PURL],
		}
		if currentFallback {
			node.Resolution = "current"
		}
		if s, ok := sev[key]; ok {
			node.MaxSeverity = model.MaxSeverity(node.MaxSeverity, s)
		}
		nodes = append(nodes, node)
	}
	// Count the vulnerable packages below each package, so a dependency that
	// brings one in shows it even when it is itself clean.
	vulnerable := make([]model.PURL, 0)
	for _, p := range pkgs {
		if len(p.Vulnerabilities) > 0 {
			vulnerable = append(vulnerable, p.PURL)
		}
	}
	if len(vulnerable) > 0 {
		below := transitiveVulnCounts(edges, vulnerable)
		for i := range nodes {
			nodes[i].TransitiveVulns = below[nodes[i].ID]
		}
	}
	sort.Slice(nodes, func(i, j int) bool { return nodes[i].Name < nodes[j].Name })

	return &model.Graph{Nodes: nodes, Edges: edges, Cycles: dependencyCycles(nodes, edges)}, nil
}

// FileTree returns the workspace file tree with finding counts.
func (m *Manager) FileTree(ctx context.Context, id string) (*model.FileNode, error) {
	m.mu.RLock()
	a := m.audits[id]
	m.mu.RUnlock()
	if a == nil {
		return nil, findings.ErrNotFound
	}

	counts := map[string]int{}
	sev := map[string]model.Severity{}
	if m.deps.Store != nil {
		list, err := m.deps.Store.List(ctx, id, findings.Filter{})
		if err == nil {
			for _, f := range list {
				counts[f.File]++
				sev[f.File] = model.MaxSeverity(sev[f.File], f.Severity)
			}
		}
	}

	root := &model.FileNode{Name: filepath.Base(a.Root), Path: "", Type: "dir"}
	a.mu.RLock()
	pkgByDir := a.pkgByDir
	a.mu.RUnlock()
	if err := buildTree(root, a.Root, a.Root, counts, sev, pkgByDir); err != nil {
		return nil, err
	}
	return root, nil
}

// File returns the content of one workspace file plus its findings.
func (m *Manager) File(ctx context.Context, id, relPath string) (*model.FileContent, error) {
	m.mu.RLock()
	a := m.audits[id]
	m.mu.RUnlock()
	if a == nil {
		return nil, findings.ErrNotFound
	}

	abs, err := ResolvePath(a.Root, relPath)
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(abs)
	if err != nil {
		return nil, findings.ErrNotFound
	}

	lines := strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n")
	out := &model.FileContent{
		Path:                model.RelPath(relPath),
		Language:            languageFor(abs),
		Lines:               lines,
		PythonSyntaxMinimum: ast.PythonSyntaxMinimum(abs, data),
	}
	if m.deps.Store != nil {
		list, err := m.deps.Store.List(ctx, id, findings.Filter{Files: []string{model.RelPath(relPath)}})
		if err == nil {
			out.Findings = list
		}
	}
	return out, nil
}

// AST returns the parsed syntax tree for one file.
func (m *Manager) AST(ctx context.Context, id, relPath string) (*model.AST, error) {
	m.mu.RLock()
	a := m.audits[id]
	m.mu.RUnlock()
	if a == nil {
		return nil, findings.ErrNotFound
	}

	abs, err := ResolvePath(a.Root, relPath)
	if err != nil {
		return nil, err
	}
	rel := model.RelPath(relPath)
	f := m.parsedFile(a, rel, abs)
	if f == nil {
		return nil, findings.ErrNotFound
	}
	return &model.AST{Path: rel, Language: f.Language, Nodes: f.Nodes, Edges: f.Edges}, nil
}

// parsedFile returns the parsed file of a workspace path.
//
// The files parsed during the acquisition are cached, so opening the syntax
// tree of a file does not parse it a second time. A file that was not part
// of the acquisition — one that was patched, or one that was added to the
// workspace — is parsed on demand and cached as well.
func (m *Manager) parsedFile(a *Audit, rel, abs string) *ast.File {
	a.mu.RLock()
	cached, ok := a.filesByPath[rel]
	a.mu.RUnlock()
	if ok {
		return cached
	}
	f, err := ast.Parse(abs)
	if err != nil || f == nil {
		return nil
	}
	f.Path = rel
	for i := range f.Chunks {
		f.Chunks[i].AuditID = a.ID
		f.Chunks[i].File = rel
		f.Chunks[i].ID = model.FindingID(rel, f.Chunks[i].StartLine, "", f.Chunks[i].SymbolPath)
	}
	a.mu.Lock()
	if a.filesByPath == nil {
		a.filesByPath = map[string]*ast.File{}
	}
	a.filesByPath[rel] = f
	a.mu.Unlock()
	return f
}

// Chunks returns the semantic chunks for one file.
func (m *Manager) Chunks(ctx context.Context, id, relPath string) ([]model.Chunk, error) {
	m.mu.RLock()
	a := m.audits[id]
	m.mu.RUnlock()
	if a == nil {
		return nil, findings.ErrNotFound
	}
	abs, err := ResolvePath(a.Root, relPath)
	if err != nil {
		return nil, err
	}
	rel := model.RelPath(relPath)
	f := m.parsedFile(a, rel, abs)
	if f == nil {
		return nil, findings.ErrNotFound
	}
	return f.Chunks, nil
}

// Packages returns the resolved dependency packages of an audit.
func (m *Manager) Packages(ctx context.Context, id string) ([]model.Package, error) {
	m.mu.RLock()
	a := m.audits[id]
	m.mu.RUnlock()
	if a == nil {
		return nil, findings.ErrNotFound
	}
	a.mu.RLock()
	defer a.mu.RUnlock()
	return append([]model.Package(nil), a.packages...), nil
}

// Snapshot returns the audit's public state.
func (m *Manager) Snapshot(id string) (*model.Audit, error) {
	m.mu.RLock()
	a := m.audits[id]
	m.mu.RUnlock()
	if a == nil {
		return nil, findings.ErrNotFound
	}
	return a.snapshot(), nil
}

// List returns all audits, newest first.
func (m *Manager) List() []*model.Audit {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]*model.Audit, 0, len(m.audits))
	for _, a := range m.audits {
		out = append(out, a.snapshot())
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	return out
}

// DeleteSources removes the downloaded sources of an audit.
//
// The findings, the graph and the report of the audit are kept: only the
// sandbox of downloaded code is removed, so the disk space is freed without
// losing the result of the inspection.
//
// It returns the number of bytes that were freed.
func (m *Manager) DeleteSources(ctx context.Context, id string) (int64, error) {
	m.mu.RLock()
	a := m.audits[id]
	m.mu.RUnlock()
	if a == nil {
		return 0, findings.ErrNotFound
	}

	size := sandboxSize(a.Root)
	if err := os.RemoveAll(sandboxDir(a.Root)); err != nil {
		return 0, fmt.Errorf("delete audit sources: %w", err)
	}
	// The scratch space of the downloads goes with them.
	if err := os.RemoveAll(downloadDir(a.Root)); err != nil {
		return 0, fmt.Errorf("delete audit downloads: %w", err)
	}

	a.mu.Lock()
	a.files = nil
	a.filesByPath = nil
	a.filesNeedLoading = false
	a.sourcesDeleted = true
	a.sandboxBytes = 0
	a.updated = time.Now().UTC()
	a.mu.Unlock()
	m.saveInventory(a)

	return size, nil
}

// SandboxSize returns the size of the downloaded sources of an audit.
func (m *Manager) SandboxSize(id string) (int64, error) {
	m.mu.RLock()
	a := m.audits[id]
	m.mu.RUnlock()
	if a == nil {
		return 0, findings.ErrNotFound
	}
	a.mu.RLock()
	defer a.mu.RUnlock()
	if a.sourcesDeleted {
		return 0, nil
	}
	return sandboxSize(a.Root), nil
}

// WorkspaceRoot returns the workspace directory of an audit.
func (m *Manager) WorkspaceRoot(id string) (string, error) {
	m.mu.RLock()
	a := m.audits[id]
	m.mu.RUnlock()
	if a == nil {
		return "", findings.ErrNotFound
	}
	return a.Root, nil
}

// ResolvePath resolves a workspace-relative path against the audit root and
// refuses anything that escapes it.
//
// This is the single chokepoint for path traversal: every file-serving
// endpoint goes through it.
func ResolvePath(root, rel string) (string, error) {
	clean := model.RelPath(rel)
	if clean == "" {
		return "", fmt.Errorf("empty path")
	}
	abs := filepath.Join(root, filepath.FromSlash(clean))
	rootAbs := filepath.Clean(root)
	if abs != rootAbs && !strings.HasPrefix(abs, rootAbs+string(os.PathSeparator)) {
		return "", fmt.Errorf("path escapes the audit workspace")
	}
	// Resolve symlinks where the path exists, to catch a symlink pointing
	// outside the workspace.
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		rootResolved, rerr := filepath.EvalSymlinks(rootAbs)
		if rerr == nil {
			if resolved != rootResolved && !strings.HasPrefix(resolved, rootResolved+string(os.PathSeparator)) {
				return "", fmt.Errorf("path escapes the audit workspace")
			}
		}
	}
	return abs, nil
}

func (a *Audit) snapshot() *model.Audit {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.snapshotLocked()
}

func (a *Audit) snapshotLocked() *model.Audit {
	files, chunks := len(a.files), totalChunks(a.files)
	if a.filesNeedLoading {
		files, chunks = a.savedFileCount, a.savedChunkCount
	}
	snap := &model.Audit{
		ID:           a.ID,
		Package:      a.Package,
		Version:      a.Version,
		Status:       a.status,
		Phase:        a.phase,
		Progress:     a.progress,
		Message:      a.message,
		Error:        a.failure,
		CreatedAt:    a.created,
		UpdatedAt:    a.updated,
		Root:         a.Root,
		FileCount:    files,
		ChunkCount:   chunks,
		FindingCount: a.findingCount,
		Source:       a.source,
		Ecosystem:    a.ecosystem,

		SandboxBytes:     a.sandboxBytes,
		SourcesDeleted:   a.sourcesDeleted,
		Truncated:        a.truncated,
		SkippedRepos:     append([]string(nil), a.skippedRepos...),
		ResolutionSource: a.resolutionSource,
		Conflicts:        append([]string(nil), a.conflicts...),
		SkippedNodes:     append([]model.SkippedNode(nil), a.skippedNodes...),

		HistoricalNote:      a.historicalNote,
		AdvisoryMode:        lastCheckMode(a.checks, a.activeTreeLocked()),
		AdvisoryDataVersion: lastCheckVersion(a.checks, a.activeTreeLocked()),
		AdvisoryCheckedAt:   lastCheckTime(a.checks, a.activeTreeLocked()),
	}
	if a.historical != nil {
		snap.HistoricalCutoff = a.historicalCutoff.UTC().Format(time.RFC3339)
		snap.HistoricalStrategy = a.historical.Strategy
		snap.HistoricalNotes = append([]string(nil), a.historical.Notes...)
		for _, n := range a.historical.Nodes {
			snap.HistoricalNodes = append(snap.HistoricalNodes, model.HistoricalNode{
				Name: n.Name, Version: n.Version, Requirement: n.Requirement, Parent: n.Parent,
				Candidates: n.Candidates, Yanked: n.Yanked, Removed: n.Removed, Reason: n.Reason,
			})
		}
	}
	return snap
}

func (a *Audit) setStatus(status model.AuditStatus, phase string, progress float64, message string) {
	a.mu.Lock()
	a.status = status
	a.phase = phase
	a.progress = progress
	a.message = message
	a.updated = time.Now().UTC()
	a.mu.Unlock()
}

func (a *Audit) fail(err error) {
	a.mu.Lock()
	a.status = model.AuditFailed
	a.failure = err.Error()
	a.updated = time.Now().UTC()
	a.mu.Unlock()
}

func (m *Manager) emit(ev model.Event) {
	if m.deps.Emit != nil {
		m.deps.Emit(ev)
	}
}

func totalChunks(files []*ast.File) int {
	n := 0
	for _, f := range files {
		n += len(f.Chunks)
	}
	return n
}

func safePackageDirName(name, version, eco string) string {
	if registry.Normalize(eco) == registry.Composer {
		name = strings.Replace(name, "/", ":", 1)
	}
	return safeDirName(name, version)
}

// safeDirName builds a filesystem-safe directory name for a package.
func safeDirName(name, version string) string {
	clean := func(s string) string {
		s = strings.Map(func(r rune) rune {
			switch {
			case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
				return r
			case r == '.', r == '-', r == '_':
				return r
			default:
				return '-'
			}
		}, s)
		return strings.Trim(s, "-")
	}
	n := clean(name)
	v := clean(version)
	if n == "" {
		n = "package"
	}
	if strings.Contains(name, ":") {
		// Maven coordinates such as org.foo:a-b and org.foo-a:b have
		// the same sanitized name but must never share an extraction path.
		suffix := sha256.Sum256([]byte(name + "@" + version))
		n = fmt.Sprintf("%s-%x", n, suffix[:8])
	}
	if v == "" {
		return n
	}
	return n + "-" + v
}

func languageFor(path string) string {
	if lang := ast.LanguageForPath(path); lang != nil {
		return lang.ID
	}
	switch strings.ToLower(filepath.Ext(path)) {
	case ".py":
		return "python"
	case ".toml":
		return "toml"
	case ".cfg", ".ini":
		return "ini"
	case ".json":
		return "json"
	case ".yaml", ".yml":
		return "yaml"
	case ".md":
		return "markdown"
	case ".txt":
		return "text"
	default:
		return ""
	}
}

// packageForPath returns the PURL of the package a workspace-relative file
// path belongs to.
//
// Workspace files live under "pkgs/<package directory>/...", so the package
// directory name identifies the owner. The mapping is recorded when the
// sources are acquired rather than parsed back out of the name, because a
// package name may itself contain a dash and the version may be a
// pre-release.
func packageForPath(pkgByDir map[string]model.PURL, file string) model.PURL {
	parts := strings.Split(file, "/")
	if len(parts) < 2 || parts[0] != "pkgs" {
		return ""
	}
	return pkgByDir[parts[1]]
}

// buildTree walks a directory into a model.FileNode tree, annotating counts.
// Paths are relative to root, which is the audit workspace root. They are the
// same paths the findings store uses, so a finding count lines up with the
// file it belongs to.
func buildTree(node *model.FileNode, dir, root string, counts map[string]int, sev map[string]model.Severity, pkgByDir map[string]model.PURL) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, e := range entries {
		name := e.Name()
		if strings.HasPrefix(name, ".") {
			continue
		}
		full := filepath.Join(dir, name)
		rel := relToRoot(root, full)
		if e.IsDir() {
			child := &model.FileNode{Name: name, Path: rel, Type: "dir", Package: packageForPath(pkgByDir, rel)}
			if err := buildTree(child, full, root, counts, sev, pkgByDir); err != nil {
				continue
			}
			child.FindingCount = sumSubtree(child)
			node.Children = append(node.Children, child)
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		child := &model.FileNode{
			Package:      packageForPath(pkgByDir, rel),
			Name:         name,
			Path:         rel,
			Type:         "file",
			Size:         info.Size(),
			FindingCount: counts[rel],
			MaxSeverity:  sev[rel],
		}
		node.Children = append(node.Children, child)
	}
	sort.Slice(node.Children, func(i, j int) bool {
		if node.Children[i].Type != node.Children[j].Type {
			return node.Children[i].Type == "dir"
		}
		return node.Children[i].Name < node.Children[j].Name
	})
	return nil
}

func sumSubtree(n *model.FileNode) int {
	total := n.FindingCount
	for _, c := range n.Children {
		total += sumSubtree(c)
	}
	return total
}

func max(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func newAuditID() (string, error) {
	buf := make([]byte, 8)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return "a" + hex.EncodeToString(buf), nil
}

// ErrNotLocal is returned when a debugger is asked for on code that was not
// opened from a folder on this computer.
var ErrNotLocal = errors.New("the debugger runs code, so it is only offered for project folders you opened yourself, not for downloaded packages")

// DebugTarget is where a local project can be run under the debugger.
type DebugTarget struct {
	// Root is the audit workspace; every path the renderer sends is
	// relative to it.
	Root string
	// ProjectDir is the copy of the project inside the workspace. The program
	// runs here, so the code that runs is the code the editor shows.
	ProjectDir string
	// SourceDir is the original folder. Only its virtual environment is
	// used, to find the project's own interpreter.
	SourceDir string
}

// DebugTarget returns where the project of a local audit can be debugged. It
// refuses any audit that is not a local folder: a downloaded package is
// untrusted and is never run.
func (m *Manager) DebugTarget(id string) (DebugTarget, error) {
	m.mu.RLock()
	a := m.audits[id]
	m.mu.RUnlock()
	if a == nil {
		return DebugTarget{}, findings.ErrNotFound
	}
	if a.source != sourceLocal || a.sourceDir == "" {
		return DebugTarget{}, ErrNotLocal
	}
	snap := a.snapshot()
	if snap.SourcesDeleted {
		return DebugTarget{}, errors.New("the copy of the project was deleted; open the folder again to debug it")
	}
	return DebugTarget{
		Root:       a.Root,
		ProjectDir: filepath.Join(sandboxDir(a.Root), safeDirName(a.Package, "")),
		SourceDir:  a.sourceDir,
	}, nil
}
