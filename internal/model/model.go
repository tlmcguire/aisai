// Package model defines the canonical data types shared across the AISAI
// backend. These types are the single source of truth: the HTTP/WS API, the
// Electron renderer contract, SARIF/CycloneDX export, and the MCP tool
// surface all speak in terms of these structures.
//
// Design rules encoded here:
//   - Package identity is a PURL (pkg:pypi/name@version), never a bare name.
//     A package name alone cannot distinguish two versions of the same
//     dependency, and cannot be joined against OSV/CycloneDX/SPDX data.
//   - Every Finding carries a machine-joinable CWE id, a severity, and a
//     confidence score. Without those three, findings cannot be deduplicated,
//     triaged, or ranked.
//   - File paths are always relative to the audit workspace root, so a stored
//     finding survives the workspace being moved on disk.
package model

import (
	"fmt"
	"path"
	"strings"
	"time"
)

// Severity is the normalized severity scale used across every scanner.
type Severity string

const (
	// SeverityCritical is the most severe level. It is reserved for
	// findings that are both exploitable and severe, such as remote code
	// execution reachable from untrusted input.
	SeverityCritical Severity = "critical"
	// SeverityHigh is a serious finding, such as a command injection or a
	// deserialization of untrusted data.
	SeverityHigh Severity = "high"
	// SeverityMedium is a real weakness with a narrower precondition, such
	// as an injection that requires a privileged context.
	SeverityMedium Severity = "medium"
	// SeverityLow is a weakness with limited impact or an unlikely
	// precondition. The application counts low findings: filtering them
	// out is what made the legacy app and its benchmark disagree.
	SeverityLow Severity = "low"
	// SeverityInfo is an informational observation, such as a weak hash or
	// an outdated dependency reference.
	SeverityInfo Severity = "info"
)

// severityRank orders severities from most to least severe. Higher is worse.
var severityRank = map[Severity]int{
	SeverityCritical: 5,
	SeverityHigh:     4,
	SeverityMedium:   3,
	SeverityLow:      2,
	SeverityInfo:     1,
}

// Rank returns the numeric ordering of a severity. Unknown severities rank 0.
func (s Severity) Rank() int { return severityRank[s] }

// Valid reports whether s is a recognized severity value.
func (s Severity) Valid() bool {
	_, ok := severityRank[s]
	return ok
}

// AtLeast reports whether s is at least as severe as other.
func (s Severity) AtLeast(other Severity) bool { return s.Rank() >= other.Rank() }

// MaxSeverity returns the most severe of the two, treating an unknown value
// as less severe than a known one.
func MaxSeverity(a, b Severity) Severity {
	if b.Rank() > a.Rank() {
		return b
	}
	return a
}

// PURL is a Package URL: an ecosystem-agnostic component identifier.
// The canonical form used here is pkg:pypi/<name>@<version>.
type PURL string

// PackageURL builds a PURL for a PyPI package.
func PackageURL(name, version string) PURL {
	return PackageURLFor("pypi", name, version)
}

// PackageURLFor builds a PURL for a package of any ecosystem
// (pkg:<ecosystem>/<name>@<version>). The name is lower-cased, which is how
// PyPI and crates.io treat names; npm names are lower-case by rule. Go module
// paths, RubyGems names, and Maven coordinates keep their original case.
// Maven accepts the group:artifact spelling used by OSV and stores the group
// as the PURL namespace.
func PackageURLFor(ecosystem, name, version string) PURL {
	if ecosystem == "" {
		ecosystem = "pypi"
	}
	switch ecosystem {
	case "maven":
		name = strings.Replace(name, ":", "/", 1)
	case "golang", "gem":
	default:
		name = strings.ToLower(name)
	}
	s := "pkg:" + ecosystem + "/" + name
	if version != "" {
		s += "@" + version
	}
	return PURL(s)
}

// Ecosystem returns the ecosystem portion of the PURL ("pypi" when absent).
func (p PURL) Ecosystem() string {
	s := strings.TrimPrefix(string(p), "pkg:")
	if i := strings.Index(s, "/"); i > 0 {
		return s[:i]
	}
	return "pypi"
}

// body is the part of the PURL after "pkg:<ecosystem>/".
func (p PURL) body() string {
	s := strings.TrimPrefix(string(p), "pkg:")
	if i := strings.Index(s, "/"); i >= 0 {
		return s[i+1:]
	}
	return s
}

// versionAt is the index of the "@" that starts the version. A scoped npm
// name (@scope/name) begins with an "@" of its own, so only an "@" after the
// last "/" counts.
func (p PURL) versionAt() int {
	b := p.body()
	slash := strings.LastIndex(b, "/")
	if i := strings.Index(b[slash+1:], "@"); i >= 0 {
		return slash + 1 + i
	}
	return -1
}

// Name returns the package name portion of the PURL.
func (p PURL) Name() string {
	b := p.body()
	if i := p.versionAt(); i >= 0 {
		return b[:i]
	}
	return b
}

// Version returns the version portion of the PURL, or "" when absent.
func (p PURL) Version() string {
	if i := p.versionAt(); i >= 0 {
		return p.body()[i+1:]
	}
	return ""
}

// String implements fmt.Stringer.
func (p PURL) String() string { return string(p) }

// Advisory is a known vulnerability affecting a package version.
type Advisory struct {
	ID       string   `json:"id"`     // e.g. GHSA-xxxx, PYSEC-xxxx, CVE-xxxx
	Source   string   `json:"source"` // osv | pypi
	Summary  string   `json:"summary"`
	Severity Severity `json:"severity"`
	CWE      []string `json:"cwe,omitempty"`
	// CVSSVector and CVSSScore are the CVSS base metrics NVD gives for a CVE
	// (W15); empty when no source gave them.
	CVSSVector string   `json:"cvssVector,omitempty"`
	CVSSScore  float64  `json:"cvssScore,omitempty"`
	FixedIn    []string `json:"fixedIn,omitempty"`
	URL        string   `json:"url,omitempty"`
	// Package is the PURL of the package the advisory affects. It is empty
	// in a flat list that is not scoped to an audit.
	Package PURL `json:"package,omitempty"`
	// Via is the shortest chain of packages from the audited project to the
	// affected one, by name, starting with a direct dependency and ending
	// with the affected package. One name means the project depends on it
	// directly; more means it is a transitive dependency, and the chain
	// says which direct dependency to update.
	Via []string `json:"via,omitempty"`
	// Aliases are the other identifiers databases use for the same
	// vulnerability, e.g. a CVE id next to a GHSA id.
	Aliases []string `json:"aliases,omitempty"`
	// Sources lists every advisory database this record was merged from.
	// Source names the primary one.
	Sources []string         `json:"sources,omitempty"`
	Records []AdvisoryRecord `json:"records,omitempty"`
	// Affected is the most specific source statement covering this release.
	// Each source keeps its original statements in Records.
	Affected *AffectedRange `json:"affected,omitempty"`
	// Published and Modified are the record dates as the source reports
	// them (RFC 3339), when the source provides them.
	Published string `json:"published,omitempty"`
	Modified  string `json:"modified,omitempty"`
	// Withdrawn reports that the source withdrew the advisory.
	Withdrawn bool `json:"withdrawn,omitempty"`
	// Symbols are the functions or modules the source names as affected,
	// when it names them. Reachability classification (W11) consumes them.
	Symbols []string `json:"symbols,omitempty"`
	// SymbolSource is where Symbols came from: "osv", "ghsa" or
	// "go-vuln-db". It is empty when Symbols is empty.
	SymbolSource string `json:"symbolSource,omitempty"`
	// Kind separates the risk kinds the UI shows: "cve" for a known
	// vulnerability, "malicious" for a package signal (W12). Empty means
	// "cve", so older records keep working.
	Kind string `json:"kind,omitempty"`
	// Evidence holds the file-and-line evidence behind a malicious-package
	// signal; it is empty for CVE records.
	Evidence []AdvisoryEvidence `json:"evidence,omitempty"`
	// EPSS and KEV are exploitation-likelihood signals (W15), when fetched.
	EPSS *EPSS `json:"epss,omitempty"`
	KEV  *KEV  `json:"kev,omitempty"`
	// Reach is the reachability classification of the advisory's symbols
	// against the audited code (W11).
	Reach *AdvisoryReach `json:"reach,omitempty"`
	// NewSince is the time of the first re-check that found this advisory
	// for the package. It is zero for advisories present since the first
	// lookup of the audit.
	NewSince time.Time `json:"newSince,omitzero"`
	// Label says which version the advisory applies to in the check that
	// found it: the audited version (historical tree) or the current version.
	Label string `json:"label,omitempty"`
}

// SkippedNode is a dependency that was not turned into a graph node, with
// the reason: "git", "path", "url" or "unresolved-range".
type SkippedNode struct {
	Ecosystem string `json:"ecosystem"`
	Name      string `json:"name"`
	// Version is the requirement or reference as written in the manifest.
	Version string `json:"version,omitempty"`
	Reason  string `json:"reason"`
	Note    string `json:"note,omitempty"`
}

// AdvisoryReach is the result of reachability analysis (W11) for one
// advisory: whether the vulnerable symbols are actually used by the
// audited code.
type AdvisoryReach struct {
	// Level is the deepest analysis performed: "import", "symbol" or
	// "call".
	Level string `json:"level"`
	// Status is the classification at that level:
	//   import: "imported" | "not-imported" | "unknown"
	//   symbol: "referenced" | "not-referenced" | "unknown"
	//   call:   "reachable" | "unreachable" | "unknown"
	Status string `json:"status"`
	// Reason explains an "unknown" or any claim of "unreachable".
	Reason string `json:"reason,omitempty"`
	// CallPath is the shortest path from an entry point to a vulnerable
	// symbol, as file:line steps, when call-level analysis found one.
	CallPath []string `json:"callPath,omitempty"`
}

// AdvisoryRecord preserves provenance after advisories are combined by alias.
type AdvisoryRecord struct {
	Source     string          `json:"source"`
	ID         string          `json:"id"`
	Published  string          `json:"published,omitempty"`
	Modified   string          `json:"modified,omitempty"`
	Severity   []string        `json:"severity,omitempty"`
	Version    string          `json:"version,omitempty"`
	ObservedAt time.Time       `json:"observedAt,omitzero"`
	Ranges     []AffectedRange `json:"ranges,omitempty"`
}

// AffectedRange states the version or interval reported by one advisory source.
type AffectedRange struct {
	Source     string `json:"source"`
	Exact      string `json:"exact,omitempty"`
	Introduced string `json:"introduced,omitempty"`
	Fixed      string `json:"fixed,omitempty"`
	Last       string `json:"lastAffected,omitempty"`
	Limit      string `json:"limit,omitempty"`
}

// AdvisoryEvidence is one concrete observation behind a malicious-package
// signal: the file and line where the behaviour was seen.
type AdvisoryEvidence struct {
	File string `json:"file"`
	Line int    `json:"line,omitempty"`
	Note string `json:"note"`
}

// EPSS is the Exploit Prediction Scoring System score for one CVE.
type EPSS struct {
	Score      float64 `json:"score"`
	Percentile float64 `json:"percentile"`
	// Date is the date of the EPSS snapshot the score came from.
	Date string `json:"date"`
}

// KEV reports that a CVE is listed in the CISA Known Exploited
// Vulnerabilities catalog.
type KEV struct {
	// ListedOn is the date the CVE entered the catalog.
	ListedOn string `json:"listedOn"`
}

// ProjectScorecard records the OpenSSF point-in-time project assessment.
type ProjectScorecard struct {
	Date         string  `json:"date"`
	OverallScore float64 `json:"overallScore"`
}

// Package is one node of the dependency graph.
type Package struct {
	PURL      PURL              `json:"purl"`
	Name      string            `json:"name"`
	Version   string            `json:"version"`
	Ecosystem string            `json:"ecosystem"`
	Direct    bool              `json:"direct"`
	LocalPath string            `json:"localPath,omitempty"`
	Summary   string            `json:"summary,omitempty"`
	License   string            `json:"license,omitempty"`
	Homepage  string            `json:"homepage,omitempty"`
	Scorecard *ProjectScorecard `json:"scorecard,omitempty"`
	// Source is where a locked package comes from: "registry", "git" or
	// "path". Only a registry package can be looked up in an advisory database.
	Source string `json:"source,omitempty"`
	// Resolution is how this node's version was established: "lockfile",
	// "manifest", "range" (a range resolved to a version), "registry"
	// (resolved live), "historical" (resolved at the audit's cutoff date)
	// or "git"/"path" (matching Source).
	Resolution       string `json:"resolution,omitempty"`
	ResolutionReason string `json:"resolutionReason,omitempty"`
	// Yanked reports that the registry yanked the version this node pins.
	Yanked          bool       `json:"yanked,omitempty"`
	Vulnerabilities []Advisory `json:"vulnerabilities,omitempty"`
	MaxSeverity     Severity   `json:"maxSeverity"`
}

// GraphNode is a renderable dependency node.
type GraphNode struct {
	ID        PURL              `json:"id"`
	Label     string            `json:"label"`
	Name      string            `json:"name"`
	Version   string            `json:"version"`
	Direct    bool              `json:"direct"`
	Summary   string            `json:"summary,omitempty"`
	License   string            `json:"license,omitempty"`
	Homepage  string            `json:"homepage,omitempty"`
	Scorecard *ProjectScorecard `json:"scorecard,omitempty"`
	// Root marks the package being studied: the one the audit was started on.
	Root         bool     `json:"root,omitempty"`
	MaxSeverity  Severity `json:"maxSeverity"`
	FindingCount int      `json:"findingCount"`
	VulnCount    int      `json:"vulnCount"`
	// TransitiveVulns counts the vulnerable packages somewhere below this
	// one in the graph (not counting itself), so a direct dependency that
	// brings in a vulnerable package shows it.
	TransitiveVulns int `json:"transitiveVulns,omitempty"`
	// Resolution passes the node's resolution source through for rendering
	// (see Package.Resolution).
	Resolution       string `json:"resolution,omitempty"`
	ResolutionReason string `json:"resolutionReason,omitempty"`
	// SourceImport records root-source import evidence for this dependency.
	SourceImport *SourceImport `json:"sourceImport,omitempty"`
}

// SourceImport describes import-level evidence independently of any advisory.
type SourceImport struct {
	Status string `json:"status"`
	Reason string `json:"reason,omitempty"`
}

// GraphEdge is a dependency relationship from dependent to dependency.
type GraphEdge struct {
	Source PURL `json:"source"`
	Target PURL `json:"target"`
	// Kind is where this edge was recorded: "lockfile" (a lockfile lists
	// it), "manifest" (a manifest declares it), "registry" (a live
	// resolution reported it) or "inferred" (it was synthesized because
	// nothing else recorded it).
	Kind string `json:"kind,omitempty"`
	// From names the file or service the edge came from: a lockfile or
	// manifest name, "deps.dev", "registry.npmjs.org", "index.crates.io"
	// or "inferred".
	From string `json:"from,omitempty"`
}

// Graph is the full dependency graph for an audit.
type Graph struct {
	Cycles [][]PURL    `json:"cycles,omitempty"`
	Nodes  []GraphNode `json:"nodes"`
	Edges  []GraphEdge `json:"edges"`
}

// Evidence captures why a finding was reported.
type Evidence struct {
	PromptVersion string   `json:"promptVersion,omitempty"`
	Source        string   `json:"source,omitempty"`
	Sink          string   `json:"sink,omitempty"`
	Flow          []string `json:"flow,omitempty"`
	Note          string   `json:"note,omitempty"`
}

// Reachability describes whether a finding's sink is reachable from an entry point.
const (
	ReachReachable   = "reachable"
	ReachUnreachable = "unreachable"
	ReachUnknown     = "unknown"
)

// FindingState is the triage state of a finding.
const (
	StateOpen       = "open"
	StateConfirmed  = "confirmed"
	StateSuppressed = "suppressed"
	StateFixed      = "fixed"
)

// Finding is a single vulnerability observation, regardless of which engine
// produced it.
type Finding struct {
	ID              string     `json:"id"`
	Rule            string     `json:"rule"`
	Tool            string     `json:"tool"`
	CWE             string     `json:"cwe,omitempty"`
	Severity        Severity   `json:"severity"`
	Confidence      float64    `json:"confidence"`
	File            string     `json:"file"`
	StartLine       int        `json:"startLine"`
	EndLine         int        `json:"endLine"`
	Code            string     `json:"code,omitempty"`
	Message         string     `json:"message"`
	Evidence        Evidence   `json:"evidence"`
	Remediation     string     `json:"remediation,omitempty"`
	Patch           string     `json:"patch,omitempty"`
	Reachability    string     `json:"reachability,omitempty"`
	State           string     `json:"state"`
	SuppressedUntil *time.Time `json:"suppressedUntil,omitempty"`
	Package         PURL       `json:"package,omitempty"`
	Verified        bool       `json:"verified"`
	VerifierNote    string     `json:"verifierNote,omitempty"`
}

// ChunkType enumerates the semantic boundaries used for chunking.
const (
	ChunkModule = "module"
	ChunkFile   = "file"
	ChunkClass  = "class"
	ChunkFunc   = "function"
	ChunkBlock  = "block"
)

// Chunk is a semantic unit of code: the retrieval and scanning unit.
type Chunk struct {
	ID         string   `json:"id"`
	AuditID    string   `json:"auditId"`
	File       string   `json:"file"`
	StartLine  int      `json:"startLine"`
	EndLine    int      `json:"endLine"`
	Type       string   `json:"type"`
	SymbolPath string   `json:"symbolPath"`
	Docstring  string   `json:"docstring,omitempty"`
	Content    string   `json:"content"`
	ParentID   string   `json:"parentId,omitempty"`
	Calls      []string `json:"calls,omitempty"`
	Imports    []string `json:"imports,omitempty"`
	Language   string   `json:"language,omitempty"`
}

// AuditStatus is the lifecycle state of an audit.
type AuditStatus string

const (
	// AuditPending means the audit has been accepted but has not started
	// fetching the package yet.
	AuditPending AuditStatus = "pending"
	// AuditAcquiring means the package source is being downloaded and
	// extracted.
	AuditAcquiring AuditStatus = "acquiring"
	// AuditIndexing means the source tree is being chunked and indexed for
	// retrieval.
	AuditIndexing AuditStatus = "indexing"
	// AuditScanning means the detection engines are running.
	AuditScanning AuditStatus = "scanning"
	// AuditReady means the audit finished and its findings are available.
	AuditReady AuditStatus = "ready"
	// AuditFailed means the audit stopped with an error. The reason is
	// carried by the audit's error field, not by the status.
	AuditFailed AuditStatus = "failed"
)

// Audit is one analysis of one package version.
type Audit struct {
	ID      string `json:"id"`
	Package string `json:"package"`
	Version string `json:"version,omitempty"`
	// Source says where the code came from: "pypi" for a published package
	// and "local" for a project folder.
	Source string `json:"source,omitempty"`
	// Ecosystem is the package index the code came from: "pypi", "npm" or
	// "cargo". It is empty for a local folder.
	Ecosystem    string      `json:"ecosystem,omitempty"`
	Status       AuditStatus `json:"status"`
	Phase        string      `json:"phase,omitempty"`
	Progress     float64     `json:"progress"`
	Message      string      `json:"message,omitempty"`
	Error        string      `json:"error,omitempty"`
	CreatedAt    time.Time   `json:"createdAt"`
	UpdatedAt    time.Time   `json:"updatedAt"`
	Root         string      `json:"root"`
	FileCount    int         `json:"fileCount"`
	ChunkCount   int         `json:"chunkCount"`
	FindingCount int         `json:"findingCount"`
	// SandboxBytes is the size of the downloaded sources of the audit.
	SandboxBytes int64 `json:"sandboxBytes"`
	// SourcesDeleted reports that the downloaded sources were deleted.
	SourcesDeleted bool `json:"sourcesDeleted"`
	// Truncated reports that a local folder exceeded the copy limits, so the
	// audit covers only part of it.
	Truncated bool `json:"truncated,omitempty"`
	// SkippedRepos lists nested repositories (worktrees, submodules, copies)
	// that were left out of a local folder's audit.
	SkippedRepos []string `json:"skippedRepos,omitempty"`
	// ResolutionSource is the level used to build the dependency tree:
	// "lockfile", "go-mod", "manifest", "registry" (a live fallback
	// resolution) or "root" (only the root is known).
	ResolutionSource string `json:"resolutionSource,omitempty"`
	// Conflicts lists packages that appear at more than one version in the
	// tree, as "name: v1, v2".
	Conflicts []string `json:"conflicts,omitempty"`
	// SkippedNodes are dependencies that did not become graph nodes, with
	// the reason for each.
	SkippedNodes []SkippedNode `json:"skippedNodes,omitempty"`
	// HistoricalCutoff is the RFC 3339 date the tree was resolved at, when
	// the audit used historical resolution (W13); empty for a current tree.
	HistoricalCutoff string `json:"historicalCutoff,omitempty"`
	// HistoricalStrategy names the per-ecosystem resolution strategy that
	// produced the historical tree.
	HistoricalStrategy string `json:"historicalStrategy,omitempty"`
	// HistoricalNote says why a historical resolution was not used, when it
	// was asked for: the audit then shows "current, not historical".
	HistoricalNote string `json:"historicalNote,omitempty"`
	// HistoricalNodes is the historical tree, one entry per package, with the
	// reason each version was chosen.
	HistoricalNodes []HistoricalNode `json:"historicalNodes,omitempty"`
	// HistoricalNotes names what the historical resolution ignored.
	HistoricalNotes []string `json:"historicalNotes,omitempty"`
	// AdvisoryDataVersion identifies the advisory data the last advisory
	// check ran against (the offline snapshot's date, or "online").
	AdvisoryDataVersion string `json:"advisoryDataVersion,omitempty"`
	// LastAdvisoryCheck is when advisories were last fetched for the audit.
	LastAdvisoryCheck string `json:"lastAdvisoryCheck,omitempty"`
	// AdvisoryCheckedAt is the time of the last advisory check of the audit,
	// and AdvisoryDataVersion the advisory data that check used. Both are
	// empty until the first check.
	AdvisoryCheckedAt *time.Time `json:"advisoryCheckedAt,omitempty"`
	// AdvisoryMode is "online" or "offline": where the last check got its data.
	AdvisoryMode string `json:"advisoryMode,omitempty"`
}

// PackageLookup is the result of resolving a package name on the index.
//
// It is what the package picker shows: the summary of the project and the
// versions that can be audited.
type PackageLookup struct {
	// Ecosystem is the index that was asked.
	Ecosystem string `json:"ecosystem,omitempty"`
	// Name is the canonical name of the project.
	Name string `json:"name"`
	// Summary is the short description of the project.
	Summary string `json:"summary,omitempty"`
	// Latest is the newest stable version.
	Latest string `json:"latest,omitempty"`
	// Versions are the published versions, newest first.
	Versions []string `json:"versions,omitempty"`
	// Error explains why the project could not be resolved.
	Error string `json:"error,omitempty"`
}

// FileNode is a node in the file tree.
type FileNode struct {
	Name         string      `json:"name"`
	Path         string      `json:"path"`
	Type         string      `json:"type"` // "dir" | "file"
	Package      PURL        `json:"package,omitempty"`
	Size         int64       `json:"size,omitempty"`
	Children     []*FileNode `json:"children,omitempty"`
	FindingCount int         `json:"findingCount,omitempty"`
	MaxSeverity  Severity    `json:"maxSeverity,omitempty"`
}

// FileContent is a source file returned to the renderer.
type FileContent struct {
	Path     string    `json:"path"`
	Language string    `json:"language"`
	Lines    []string  `json:"lines"`
	Findings []Finding `json:"findings,omitempty"`
	// PythonSyntaxMinimum is the minimum version required by recognized syntax.
	PythonSyntaxMinimum string `json:"pythonSyntaxMinimum,omitempty"`
}

// Patch is a proposed fix for a finding.
//
// The unified diff is the point of the type: a fix that cannot be reviewed,
// applied and verified is just prose. See F§6.
type Patch struct {
	FindingID string `json:"findingId"`
	// Unified is the unified diff. Empty when the model produced prose
	// instead of a usable diff.
	Unified string `json:"unified"`
	// Valid reports whether the diff parses and applies to the current
	// content of the target file.
	Valid bool `json:"valid"`
	// Error explains why an invalid diff was rejected.
	Error string `json:"error"`
	// Summary is the prose remediation, shown when the diff is unusable.
	Summary string `json:"summary"`
}

// Change is a patch that was applied inside an audit workspace.
type Change struct {
	Path      string    `json:"path"`
	Unified   string    `json:"unified"`
	AppliedAt time.Time `json:"appliedAt"`
	// Backup is the workspace-relative path of the pre-patch copy, which
	// is what makes the change revertible.
	Backup string `json:"backup,omitempty"`
	// Reverted reports that the change was rolled back.
	Reverted bool `json:"reverted,omitempty"`
}

// Rescan is the difference between the findings of a file before and after
// a patch was applied.
//
// It is the evidence that a proposed fix actually fixed something.
type Rescan struct {
	// Resolved lists the ids of findings that are gone after the patch.
	Resolved []string `json:"resolved"`
	// Introduced lists the ids of findings the patch introduced.
	Introduced []string `json:"introduced"`
	// Unchanged counts the findings present both before and after.
	Unchanged int `json:"unchanged"`
}

// ASTNode is one node of a rendered syntax tree.
type ASTNode struct {
	ID        string `json:"id"`
	Type      string `json:"type"`
	Label     string `json:"label"`
	StartLine int    `json:"startLine"`
	EndLine   int    `json:"endLine"`
	Depth     int    `json:"depth"`
	ParentID  string `json:"parentId,omitempty"`
	Symbol    string `json:"symbol,omitempty"`
}

// ASTEdge is a parent/child relation between AST nodes.
type ASTEdge struct {
	Source string `json:"source"`
	Target string `json:"target"`
}

// AST is a rendered syntax tree.
type AST struct {
	Path  string    `json:"path"`
	Nodes []ASTNode `json:"nodes"`
	Edges []ASTEdge `json:"edges"`
	// Language is the language the file was parsed with.
	Language string `json:"language,omitempty"`
}

// ProviderInfo describes the status of an LLM provider.
type ProviderInfo struct {
	ID     string   `json:"id"`
	Kind   string   `json:"kind"` // "ollama" | "openai"
	URL    string   `json:"url,omitempty"`
	OK     bool     `json:"ok"`
	Models []string `json:"models,omitempty"`
	Error  string   `json:"error,omitempty"`
}

// ModelInfo describes one model installed on the Ollama server.
//
// It carries enough detail for the model picker to show what a model will
// cost the machine before it is selected: the download size, the parameter
// count and the quantization level.
type ModelInfo struct {
	// Name is the tag to pass to Ollama, for example "qwen3.5:4b".
	Name string `json:"name"`
	// Size is the size of the model on disk, in bytes.
	Size int64 `json:"size"`
	// SizeText is the human readable size, for example "3.3GB".
	SizeText string `json:"sizeText"`
	// Family is the model family, for example "qwen3".
	Family string `json:"family,omitempty"`
	// ParameterSize is the parameter count, for example "4.0B".
	ParameterSize string `json:"parameterSize,omitempty"`
	// QuantizationLevel is the quantization, for example "Q4_K_M".
	QuantizationLevel string `json:"quantizationLevel,omitempty"`
	// ModifiedAt is when the model was pulled, in RFC 3339.
	ModifiedAt string `json:"modifiedAt,omitempty"`
}

// Config is the effective server configuration.
type Config struct {
	Workspace  string         `json:"workspace"`
	Providers  []ProviderInfo `json:"providers"`
	OllamaURL  string         `json:"ollamaUrl"`
	ChatModel  string         `json:"chatModel"`
	EmbedModel string         `json:"embedModel"`
	ScanModel  string         `json:"scanModel"`
	NumCtx     int            `json:"numCtx"`
}

// Event is a server-pushed event on the WebSocket channel.
type Event struct {
	Type    string      `json:"type"`
	AuditID string      `json:"auditId,omitempty"`
	JobID   string      `json:"jobId,omitempty"`
	Phase   string      `json:"phase,omitempty"`
	Percent float64     `json:"percent,omitempty"`
	Message string      `json:"message,omitempty"`
	Error   string      `json:"error,omitempty"`
	Finding *Finding    `json:"finding,omitempty"`
	Data    interface{} `json:"data,omitempty"`
}

// Event type constants.
const (
	EventAuditProgress = "audit.progress"
	EventAuditDone     = "audit.done"
	EventAuditError    = "audit.error"
	EventScanProgress  = "scan.progress"
	// EventScanDone and EventScanError end a scan job (JobID set).
	EventScanDone   = "scan.done"
	EventScanError  = "scan.error"
	EventFinding    = "finding.created"
	EventAdvisories = "advisories.ready"
	EventChatToken  = "chat.token"
	// EventChatStep reports the model's thinking and tool calls (Data is a
	// server.ChatStep).
	EventChatStep = "chat.step"
	// EventTerminalData carries output of a terminal session (base64 in
	// Data["data"]); EventTerminalExit reports that its shell ended.
	EventTerminalData = "terminal.data"
	EventTerminalExit = "terminal.exit"
	// EventDebugEvent carries a debugger event (Data is the event: stopped,
	// continued, scope, evaluated, breakpoints); EventDebugOutput carries
	// what the program printed (Data["stream"], Data["text"]); EventDebugExit
	// reports that the program ended (Data["code"]). JobID is the session.
	EventDebugEvent  = "debug.event"
	EventDebugOutput = "debug.output"
	EventDebugExit   = "debug.exit"
	// EventCheckProgress and EventCheckDone stream pre-prod check results (W19).
	EventCheckProgress = "check.progress"
	EventCheckDone     = "check.done"
	EventChatDone      = "chat.done"
	EventChatError     = "chat.error"
)

// RelPath normalizes a path to be relative and slash-separated, so that
// paths stored in findings stay stable and comparable regardless of the
// host OS. A leading slash is trimmed so the result is always relative;
// callers that need to resolve a path against a root should join it
// explicitly rather than relying on this function to preserve absoluteness.
func RelPath(p string) string {
	p = strings.ReplaceAll(p, "\\", "/")
	p = strings.TrimPrefix(p, "./")
	p = strings.TrimLeft(p, "/")
	p = path.Clean(p)
	if p == "." {
		return ""
	}
	return p
}

// FindingID derives a stable identifier for a finding from its location and
// classification. The same vulnerability in the same file always produces the
// same id, which is what makes deduplication and re-scan diffing possible.
func FindingID(file string, startLine int, cwe, rule string) string {
	h := fnv64(fmt.Sprintf("%s:%d:%s:%s", RelPath(file), startLine, cwe, rule))
	return fmt.Sprintf("%s-%012x", sanitiseID(cweOrRule(cwe, rule)), h)
}

func cweOrRule(cwe, rule string) string {
	if cwe != "" {
		return cwe
	}
	return rule
}

func sanitiseID(s string) string {
	s = strings.ToLower(s)
	var b strings.Builder
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		} else {
			b.WriteByte('-')
		}
	}
	return strings.Trim(b.String(), "-")
}

// fnv64 is a small FNV-1a hash used for stable identifier derivation.
func fnv64(s string) uint64 {
	const offset64 = 14695981039346656037
	const prime64 = 1099511628211
	var h uint64 = offset64
	for i := 0; i < len(s); i++ {
		h ^= uint64(s[i])
		h *= prime64
	}
	return h
}

// HistoricalNode is one package of a historical (W13) tree.
type HistoricalNode struct {
	Name        string `json:"name"`
	Version     string `json:"version"`
	Requirement string `json:"requirement,omitempty"`
	Parent      string `json:"parent,omitempty"`
	Candidates  int    `json:"candidates"`
	Yanked      bool   `json:"yanked,omitempty"`
	Removed     bool   `json:"removed,omitempty"`
	Reason      string `json:"reason"`
}
