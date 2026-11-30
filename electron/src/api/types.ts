/**
 * TypeScript mirror of the AISAI Go backend data model.
 *
 * MIRRORS: internal/model/model.go  (and docs/API.md for the request/response
 * envelopes, which are not Go structs but are part of the same contract).
 *
 * Rules for this file:
 *   - Field names and JSON tags are byte-for-byte the Go ones. A contract test
 *     fails CI if this file and model.go drift.
 *   - `Severity` and `AuditStatus` are closed string unions, matching the Go
 *     constant sets exactly.
 *   - Go `time.Time` fields are RFC 3339 UTC strings (per docs/API.md).
 *   - Go `*time.Time` (pointer) fields are optional strings.
 *   - Go `interface{}` is `unknown`.
 *   - Go `[]string` / `[]T` are `T[]`.
 *
 * KNOWN GAP: docs/API.md refers to `model.Patch` and `model.Change`, but
 * internal/model/model.go does not define them. The two interfaces below are
 * derived from the JSON samples in docs/API.md and are marked as such.
 */

/* ------------------------------------------------------------------ */
/* Enumerations                                                        */
/* ------------------------------------------------------------------ */

/** Mirrors model.Severity and its severityRank map. */
export type Severity = 'critical' | 'high' | 'medium' | 'low' | 'info';

/** Mirrors model.AuditStatus. */
export type AuditStatus =
  | 'pending'
  | 'acquiring'
  | 'indexing'
  | 'scanning'
  | 'ready'
  | 'failed';

/** Mirrors model.FindingState constants (open | confirmed | suppressed | fixed). */
export type FindingState = 'open' | 'confirmed' | 'suppressed' | 'fixed';

/** Mirrors model.Reachability constants. */
export type Reachability = 'reachable' | 'unreachable' | 'unknown';

/** Mirrors model.ChunkType constants. */
export type ChunkType = 'module' | 'file' | 'class' | 'function' | 'block';

/** Mirrors model.EventType constants. */
export type EventType =
  | 'audit.progress'
  | 'audit.done'
  | 'audit.error'
  | 'scan.progress'
  | 'scan.done'
  | 'scan.error'
  | 'finding.created'
  | 'chat.token'
  | 'chat.step'
  | 'chat.done'
  | 'chat.error'
  | 'advisories.ready'
  | 'terminal.data'
  | 'terminal.exit'
  | 'debug.event'
  | 'debug.output'
  | 'debug.exit'
  | 'check.progress'
  | 'check.done';

/** Mirrors model.PURL — canonical form `pkg:pypi/<name>@<version>`. */
export type PURL = string;

/** Mirrors model.FileNode.Type. */
export type FileNodeType = 'dir' | 'file';

export const SEVERITIES: readonly Severity[] = ['critical', 'high', 'medium', 'low', 'info'];

export const FINDING_STATES: readonly FindingState[] = [
  'open',
  'confirmed',
  'suppressed',
  'fixed',
];

export const EVENT_TYPES: readonly EventType[] = [
  'audit.progress',
  'audit.done',
  'audit.error',
  'scan.progress',
  'finding.created',
  'chat.token',
  'chat.done',
  'chat.error',
];

/** Mirrors model.severityRank — higher is worse. */
export const SEVERITY_RANK: Record<Severity, number> = {
  critical: 5,
  high: 4,
  medium: 3,
  low: 2,
  info: 1,
};

/* ------------------------------------------------------------------ */
/* Core model types                                                    */
/* ------------------------------------------------------------------ */

/** Mirrors model.AdvisoryReach (W11). */
export interface AdvisoryReach {
  level: 'import' | 'symbol' | 'call' | string;
  status: string;
  reason?: string;
  callPath?: string[];
}

/** Mirrors model.AdvisoryEvidence (W12). */
export interface AdvisoryEvidence {
  file: string;
  line?: number;
  note: string;
}

/** Mirrors model.EPSS (W15). */
export interface EPSS {
  score: number;
  percentile: number;
  date: string;
}

/** Mirrors model.KEV (W15). */
export interface KEV {
  listedOn: string;
}

/** Mirrors model.Advisory. */
export interface AffectedRange {
  source: string;
  exact?: string;
  introduced?: string;
  fixed?: string;
  lastAffected?: string;
  limit?: string;
}

export interface Advisory {
  /** First recheck that discovered this advisory for the audited tree. */
  newSince?: string;
  label?: string;
  id: string;
  source: string;
  summary: string;
  severity: Severity;
  cwe?: string[];
  fixedIn?: string[];
  url?: string;
  /** The package the advisory affects. */
  package?: PURL;
  /**
   * The chain of package names from the audited project to the affected one,
   * starting with a direct dependency. One name means a direct dependency;
   * more means a transitive one, and the first name is the one to update.
   */
  via?: string[];
  aliases?: string[];
  sources?: string[];
  records?: { source: string; id: string; published?: string; modified?: string; severity?: string[]; version?: string; observedAt?: string; ranges?: AffectedRange[] }[];
  affected?: AffectedRange;
  published?: string;
  modified?: string;
  withdrawn?: boolean;
  symbols?: string[];
  symbolSource?: string;
  kind?: 'cve' | 'malicious' | string;
  evidence?: AdvisoryEvidence[];
  epss?: EPSS;
  kev?: KEV;
  reach?: AdvisoryReach;
}

/** A new advisory found during a re-check. */
export interface AdvisoryNotification {
  id: number;
  auditId: string;
  auditName: string;
  advisoryId: string;
  severity: Severity;
  date: string;
  read: boolean;
}

/** Mirrors model.SkippedNode (W14). */
export interface SkippedNode {
  ecosystem: string;
  name: string;
  version?: string;
  reason: string;
  note?: string;
}

/** Mirrors model.ProjectScorecard. */
export interface ProjectScorecard {
  date: string;
  overallScore: number;
}

/** Mirrors model.Package. */
export interface Package {
  purl: PURL;
  name: string;
  version: string;
  ecosystem: string;
  direct: boolean;
  localPath?: string;
  summary?: string;
  license?: string;
  homepage?: string;
  scorecard?: ProjectScorecard;
  source?: string;
  resolution?: string;
  yanked?: boolean;
  vulnerabilities?: Advisory[];
  maxSeverity: Severity;
}

/** Mirrors model.GraphNode. */
export interface GraphNode {
  id: PURL;
  label: string;
  name: string;
  version: string;
  direct: boolean;
  summary?: string;
  license?: string;
  homepage?: string;
  scorecard?: ProjectScorecard;
  /** The package being studied: the one the audit was started on. */
  root?: boolean;
  maxSeverity: Severity;
  findingCount: number;
  vulnCount: number;
  /** Vulnerable packages somewhere below this one (not counting itself). */
  transitiveVulns?: number;
  /** Resolution source: lockfile, historical, current, range, registry, etc. (W13/W14). */
  resolution?: string;
  resolutionReason?: string;
  /** Root source evidence from the most recent advisory check. */
  sourceImport?: SourceImport;
}

/** Mirrors model.SourceImport. */
export interface SourceImport {
  status: string;
  reason?: string;
}

/** Mirrors model.GraphEdge — source depends on target. */
export interface GraphEdge {
  source: PURL;
  target: PURL;
  kind?: string;
  from?: string;
}

/** Mirrors model.Graph. */
export interface Graph {
  cycles?: PURL[][];
  nodes: GraphNode[];
  edges: GraphEdge[];
}

/** Mirrors model.Evidence. */
export interface Evidence {
  promptVersion?: string;
  source?: string;
  sink?: string;
  flow?: string[];
  note?: string;
}

/** Mirrors model.Finding. */
export interface Finding {
  id: string;
  rule: string;
  tool: string;
  cwe?: string;
  severity: Severity;
  confidence: number;
  file: string;
  startLine: number;
  endLine: number;
  code?: string;
  message: string;
  evidence: Evidence;
  remediation?: string;
  patch?: string;
  reachability?: Reachability;
  state: FindingState;
  suppressedUntil?: string;
  package?: PURL;
  verified: boolean;
  verifierNote?: string;
}

/** Mirrors model.Chunk. */
export interface Chunk {
  id: string;
  auditId: string;
  file: string;
  startLine: number;
  endLine: number;
  type: ChunkType;
  symbolPath: string;
  docstring?: string;
  content: string;
  parentId?: string;
  calls?: string[];
  imports?: string[];
  language?: string;
}

/** Mirrors model.Audit. */
export interface Audit {
  id: string;
  package: string;
  version?: string;
  /** Where the code came from: a published package or a local folder. */
  source?: string;
  /** The package index of a published package: pypi, npm or cargo. */
  ecosystem?: Ecosystem;
  status: AuditStatus;
  phase?: string;
  progress: number;
  message?: string;
  error?: string;
  createdAt: string;
  updatedAt: string;
  root: string;
  fileCount: number;
  chunkCount: number;
  findingCount: number;
  /** The size of the downloaded sources of the audit, in bytes. */
  sandboxBytes: number;
  /** Whether the downloaded sources were deleted. */
  sourcesDeleted: boolean;
  /** A local folder was larger than the copy limits, so only part of it is audited. */
  truncated?: boolean;
  /** Nested repositories (worktrees, submodules) left out of a local folder's audit. */
  skippedRepos?: string[];
  resolutionSource?: string;
  conflicts?: string[];
  skippedNodes?: SkippedNode[];
  historicalCutoff?: string;
  historicalStrategy?: string;
  /** Why a historical tree was not used ("current, not historical: ..."). */
  historicalNote?: string;
  /** The historical tree, when one is shown. */
  historicalNodes?: HistoricalNode[];
  historicalNotes?: string[];
  advisoryDataVersion?: string;
  lastAdvisoryCheck?: string;
  advisoryCheckedAt?: string;
  advisoryMode?: string;
}

/** One package of a historical (W13) tree, with the reason its version was chosen. */
export interface HistoricalNode {
  name: string;
  version: string;
  requirement?: string;
  parent?: string;
  candidates: number;
  yanked?: boolean;
  removed?: boolean;
  reason: string;
}

/** The package indexes an audit can start from. */
export type Ecosystem = 'pypi' | 'npm' | 'cargo' | 'golang' | 'maven' | 'gem' | 'nuget' | 'composer';

/** Mirrors model.PackageLookup — a package name resolved on the index. */
export interface PackageLookup {
  name: string;
  ecosystem?: Ecosystem;
  summary?: string;
  latest?: string;
  versions?: string[];
  error?: string;
}

/** The response of the package lookup endpoint. */
export interface PackageLookupResponse {
  package: PackageLookup;
}

/** Mirrors model.FileNode. */
export interface FileNode {
  name: string;
  path: string;
  type: FileNodeType;
  package?: PURL;
  size?: number;
  children?: FileNode[];
  findingCount?: number;
  maxSeverity?: Severity;
}

/** Mirrors model.FileContent. */
export interface FileContent {
  path: string;
  language: string;
  lines: string[];
  findings?: Finding[];
  pythonSyntaxMinimum?: string;
}

/** Mirrors model.ASTNode. */
export interface ASTNode {
  id: string;
  type: string;
  label: string;
  startLine: number;
  endLine: number;
  depth: number;
  parentId?: string;
  symbol?: string;
}

/** Mirrors model.ASTEdge — source is the parent, target the child. */
export interface ASTEdge {
  source: string;
  target: string;
}

/** Mirrors model.AST. */
export interface AST {
  path: string;
  nodes: ASTNode[];
  edges: ASTEdge[];
  /** The language the file was parsed with. */
  language?: string;
}

/** Mirrors model.ProviderInfo. */
export interface ProviderInfo {
  id: string;
  kind: string;
  url?: string;
  ok: boolean;
  models?: string[];
  error?: string;
}

/** Mirrors model.Config — never contains API keys. */
export interface Config {
  workspace: string;
  /** The backend only admits local operations when offline. */
  offline?: boolean;
  /** NVD lookups for CVSS and CWE data are on (W15). */
  nvdEnabled?: boolean;
  providers: ProviderInfo[];
  ollamaUrl: string;
  chatModel: string;
  embedModel: string;
  scanModel: string;
  numCtx: number;
  /** How long Ollama keeps a model in memory after the last request. */
  keepAlive?: string;
  /** Whether the assistant may search the web. */
  webSearch?: boolean;
}

/** Mirrors model.ModelInfo — one model installed on the Ollama server. */
export interface ModelInfo {
  name: string;
  size: number;
  sizeText: string;
  family?: string;
  parameterSize?: string;
  quantizationLevel?: string;
  modifiedAt?: string;
}

/** The response of the model endpoints: installed and selected models. */
export interface ModelState {
  models: ModelInfo[];
  chatModel: string;
  scanModel: string;
  embedModel: string;
  numCtx: number;
  keepAlive: string;
  error?: string;
}

/** The body of POST /api/models. Empty names leave a role unchanged. */
export interface ModelSelection {
  chatModel?: string;
  scanModel?: string;
  embedModel?: string;
  numCtx?: number;
  keepAlive?: string;
}

/** Mirrors model.Event. */
/** The provider families the settings can configure. */
export type ProviderKind =
  | 'ollama'
  | 'vllm'
  | 'llamacpp'
  | 'lmstudio'
  | 'openai'
  | 'anthropic'
  | 'gemini'
  | 'openrouter'
  | 'groq'
  | 'mistral';

/** The request body of POST /api/providers and /api/providers/test. */
export interface ProviderRequest {
  kind: ProviderKind;
  url: string;
  model?: string;
  apiKey?: string;
}

/** The payload of a per-package download event (Event.data.download). */
export interface DownloadEvent {
  package: string;
  version: string;
  state: 'downloading' | 'done' | 'warning' | 'failed';
  detail?: string;
  done: number;
  total: number;
  /** Size of the downloaded archive, once it is fetched. */
  bytes?: number;
}

export interface Event {
  type: EventType;
  auditId?: string;
  jobId?: string;
  phase?: string;
  percent?: number;
  message?: string;
  error?: string;
  finding?: Finding;
  data?: unknown;
}

/**
 * NOT in model.go — inferred from docs/API.md `POST /api/audits/{id}/propose-fix`.
 */
export interface Patch {
  findingId: string;
  unified: string;
  valid: boolean;
  error: string;
  summary: string;
}

/**
 * NOT in model.go — inferred from docs/API.md `GET /api/audits/{id}/changes`.
 */
export interface Change {
  path: string;
  unified: string;
  appliedAt: string;
}

/* ------------------------------------------------------------------ */
/* HTTP envelopes (docs/API.md)                                        */
/* ------------------------------------------------------------------ */

/** The error body every non-2xx response carries. */
export interface ApiErrorBody {
  error: {
    code: string;
    message: string;
  };
}

/** Error codes documented in docs/API.md. */
export type ApiErrorCode =
  | 'bad_request'
  | 'not_found'
  | 'path_escape'
  | 'conflict'
  | 'upstream_unavailable'
  | 'disabled'
  | 'internal';

export interface HealthResponse {
  ok: boolean;
  version: string;
  workspace: string;
  uptimeSeconds: number;
  providers: ProviderInfo[];
}

export interface ConfigResponse {
  config: Config;
}

export interface ProvidersResponse {
  providers: ProviderInfo[];
}

export interface ProviderTestResponse {
  provider: ProviderInfo;
}

export type ModelsResponse = ModelState;

export interface UnloadResponse {
  unloaded: string[];
}

export interface AuditsResponse {
  audits: Audit[];
}

export interface AuditResponse {
  audit: Audit;
}

export interface GraphResponse {
  graph: Graph;
}

export interface FilesResponse {
  tree: FileNode;
}

export interface FileResponse {
  file: FileContent;
}

export interface AstResponse {
  ast: AST;
}

export interface ChunksResponse {
  chunks: Chunk[];
}

export interface FindingsResponse {
  findings: Finding[];
  total: number;
}

export interface FindingResponse {
  finding: Finding;
}

export interface FindingStateResponse {
  finding: Finding;
}

export interface PatchResponse {
  patch: Patch;
}

export interface ApplyPatchResponse {
  applied: boolean;
  rescan: {
    resolved: string[];
    introduced: string[];
    unchanged: number;
    llmError?: string;
  } | null;
  error?: string;
}

export interface ChangesResponse {
  changes: Change[];
}

export interface ScannerImportRun {
  tool: string;
  imported: number;
  duplicates: number;
  invalid: number;
  resultBytes: number;
  at: string;
  failed: boolean;
}

export interface ScannerStatus {
  enabled: boolean;
  last?: ScannerImportRun | null;
}

export interface AdvisoriesResponse {
  advisories: Advisory[];
  mode?: string;
}

export interface AdvisoryStatusResponse {
  mode: string;
  osv: {
    available: boolean;
    updatedAt: string;
    count: number;
  };
}

export interface JobResponse {
  jobId: string;
}

export interface IndexStatusResponse {
  ready: boolean;
  phase: string;
  progress: number;
  chunks: number;
  embedded: number;
  keywordOnly: boolean;
  embedModel: string;
}

/* ------------------------------------------------------------------ */
/* Chat payloads                                                       */
/* ------------------------------------------------------------------ */

/** Payload of a `chat.token` event. */
export interface ChatTokenData {
  delta: string;
}

/** Payload of a `chat.done` event. */
export interface ChatDoneData {
  citations: string[];
  chunksUsed: string[];
}

/** One turn of chat history sent to `POST /api/chat`. */
export interface ChatTurn {
  role: 'user' | 'assistant';
  content: string;
}

/* ------------------------------------------------------------------ */
/* Small helpers mirroring Go methods                                 */
/* ------------------------------------------------------------------ */

function purlBody(purl: PURL): string {
  const s = purl.startsWith('pkg:') ? purl.slice('pkg:'.length) : purl;
  const slash = s.indexOf('/');
  return slash >= 0 ? s.slice(slash + 1) : s;
}

/** The "@" that starts the version; a scoped npm name has one of its own. */
function purlVersionAt(body: string): number {
  const last = body.lastIndexOf('/');
  const at = body.indexOf('@', last + 1);
  return at;
}

/** Mirrors model.PURL.Name(). */
export function purlName(purl: PURL): string {
  const body = purlBody(purl);
  const at = purlVersionAt(body);
  return at >= 0 ? body.slice(0, at) : body;
}

/** Mirrors model.PURL.Version(). */
export function purlVersion(purl: PURL): string {
  const body = purlBody(purl);
  const at = purlVersionAt(body);
  return at >= 0 ? body.slice(at + 1) : '';
}

/** Mirrors model.PackageURLFor(). */
export function packageURL(name: string, version: string, ecosystem = 'pypi'): PURL {
  let s = `pkg:${ecosystem}/${name.toLowerCase()}`;
  if (version) s += `@${version}`;
  return s;
}

/** Mirrors model.MaxSeverity(). */
export function maxSeverity(a: Severity, b: Severity): Severity {
  return SEVERITY_RANK[b] > SEVERITY_RANK[a] ? b : a;
}

/** The response of PUT /api/audits/{id}/file. */
export interface SaveFileResponse {
  saved: boolean;
  /** False when the text was identical to what was on disk. */
  changed: boolean;
  error?: string;
  pythonSyntaxMinimum?: string;
}

/** Code the user selected in the editor, for the chat and the edit requests. */
export interface CodeSelection {
  file: string;
  startLine: number;
  endLine: number;
  text: string;
}

/** The response of POST /api/terminals. */
export interface TerminalOpenResponse {
  id: string;
  cwd: string;
}

/** What a pasted link refers to (GET /api/packages/link). */
export interface LinkInfo {
  kind: 'package' | 'repo';
  ecosystem?: Ecosystem;
  name?: string;
  version?: string;
  repoUrl?: string;
  display?: string;
  ref?: string;
}
