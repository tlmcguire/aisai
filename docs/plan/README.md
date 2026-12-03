# AISAI Rewrite — Progress Dashboard

Tracking for the AISAI desktop app and Go backend.

- **Plan:** [`../../PLAN_rewrite_electron_go.md`](../../PLAN_rewrite_electron_go.md)
- **Findings:** [`../../NOTES_improvements.md`](../../NOTES_improvements.md)
- **Decisions & open questions:** [`decisions.md`](decisions.md)

## Legend

- `[ ]` not started, or not verified — a box is only ticked when the code, test or artifact that
  satisfies it has been confirmed to exist and to do what the box says.
- `[x]` done and verified
- Task files use GitHub-flavored checkboxes so they render as a live checklist.

## Workstream status

**13 workstream items and 3 dashboard checks remain open**. W0 closed after the Tauri
development launcher passed in CI. Unsigned desktop verification can continue.
Release signing and the signed staging upgrade are deferred. W10 tracks the
remaining checks after the Electron host was removed (2026-12-03). W16 has
published release fixtures and live audit evidence for all five new ecosystems. The Bandit
parity gate passed on both severity thresholds, and W11's survey measured structured symbol
and module coverage in 200 public advisories. The native
macOS Tauri build passed the AST layout and keyboard walkthrough and the full
diagnostic, edit, save and recheck workflow. On 2026-11-29, fresh
SARIF and CycloneDX exports validated against local copies of the published
schemas. A DefectDojo checkout audit produced the same 754 dependency identities
from the Git clone and local directory. Focused tests also verified offline static
audits and RubyGems, Packagist, and NuGet acquisition with replayed responses.
The desktop API also passed an import and deduplication test with a local MCP process.
Completed audits now reopen with their dependency graph, advisory history and findings.

| ID | Workstream | File | Status | Boxes | Blocked by |
|----|-----------|------|--------|-------|-----------|
| W0 | Foundations | [w0-foundations.md](w0-foundations.md) | ✅ done | 50/50 | — |
| W1 | Package acquisition & graph | [w1-package-graph.md](w1-package-graph.md) | ✅ done | 48/48 | — |
| W2 | SAST engine | [w2-sast-engine.md](w2-sast-engine.md) | ✅ done | 59/59 | — |
| W3 | Code / AST / Diff UI | [w3-code-diff-ui.md](w3-code-diff-ui.md) | ✅ done | 60/60 | — |
| W4 | LLM provider & detection | [w4-llm-detection.md](w4-llm-detection.md) | 🔄 in progress | 53/54 | — |
| W5 | Index & chat | [w5-index-chat.md](w5-index-chat.md) | 🔄 in progress | 55/56 | — |
| W6 | Patch loop | [w6-patch-loop.md](w6-patch-loop.md) | ✅ done | 31/31 | — |
| W7 | Advisory layer | [w7-advisory.md](w7-advisory.md) | ✅ done | 29/29 | — |
| W8 | MCP | [w8-mcp.md](w8-mcp.md) | ✅ done | 39/39 | — |
| W9 | Benchmark | [w9-benchmark.md](w9-benchmark.md) | ✅ core done | 41/45 | — |
| W10 | Hardening & release | [w10-hardening-release.md](w10-hardening-release.md) | 🔄 in progress | 54/60 | — |
| W11 | Call-graph reachability | [w11-reachability.md](w11-reachability.md) | ✅ done | 25/25 | W7, W14 |
| W12 | Malicious-package signals | [w12-malicious-signals.md](w12-malicious-signals.md) | ✅ done | 26/26 | W1, W7 |
| W13 | Historical dependency resolution | [w13-historical-resolution.md](w13-historical-resolution.md) | ✅ done | 21/21 | W1, W14 |
| W14 | Transitive coverage & lockfiles | [w14-transitive-lockfiles.md](w14-transitive-lockfiles.md) | ✅ done | 23/23 | W1 |
| W15 | Advisory & risk sources | [w15-advisory-sources.md](w15-advisory-sources.md) | ✅ done | 20/20 | W7 |
| W16 | More ecosystems | [w16-ecosystems.md](w16-ecosystems.md) | 🔄 in progress | 19/20 | W1, W14, W15 |
| W17 | Monitoring, re-checks & local projects | [w17-monitoring-local.md](w17-monitoring-local.md) | ✅ done | 17/17 | W13, W15 |
| W18 | Syntax highlighting & inline diagnostics | [w18-syntax-highlighting.md](w18-syntax-highlighting.md) | ✅ done | 30/30 | W3 |
| W19 | Debug terminal, diagnostics & pre-prod checks | [w19-debug-diagnostics.md](w19-debug-diagnostics.md) | ✅ done | 23/23 | W3, W18 |

W11–W17 were added on 2026-11-23 from the known-limitations list in the root `README.md` and a
review of the code. The suggested order is W14 first (reachability needs the complete tree), then W11 (reachability),
then W12 (malicious signals), then W15 (more sources), W13 (history), W17 (re-checks), and W16
(more ecosystems) last.

`Boxes` is *ticked / total* in the workstream file. `🔄 in progress` means the workstream's core
deliverables exist and have been verified, but some of the boxes listed in the plan are still
open. The checkboxes show the current state. Dated notes record what was verified at the time.
An unchecked box can be implementation work or verification that still needs a live runner.

W9 records the static benchmark and notebook reader results. Its full notebook runs and
post-cutoff live model measurements remain open. W10 tracks the release artifacts and
verification requiring signing identities, a deployed updater feed, and native runners.

The three largest gaps, in one place:

- **Live model performance remains unmeasured** (W4, W5, W9). The fixtures verify the pipeline,
  document the indexing overhead and leave the model's latency, repeatability, and accuracy open.
- **Reachability coverage remains limited by source availability** (W11). Go uses its AST and
  the script analysis uses Tree-sitter for Python, JavaScript, and TypeScript. Registry and local
  audits use the root source copy. Dynamic dispatch, ambiguous versions, and partial inputs can
  leave advisory results unknown. The survey found structured symbol and module names in 6 of
  200 sampled advisories, all from the Go vulnerability database.
- **Registry acquisition requires network access** (W10). Local project advisory checks can
  run against an on-disk OSV snapshot without HTTP requests.

## Recommended order

```
W0 ──┬─> W1 ──┬─> W3 ──┬─> W6
     │        │        │
     └─> W2 ──┴─> W4 ──┬─> W5
                │       ├─> W8
                │       └─> W9
                └─> W7
                            ↓
                          W10
```

W3 lands before W4 so the UI exists before the LLM starts producing findings to display.

## Cross-cutting checklists

These apply to every workstream. Check them off per workstream as you go.

The 2026-11-21 pass verified these **once for the repository as a whole**, because they are
properties of the tree rather than of a single workstream. Where a box was left unticked, the
reason is given inline.

### Code quality
- [x] `go vet ./...` clean
- [x] `gofmt -l .` empty
- [x] Go tests pass (`go test ./...`)
- [x] Frontend typecheck passes (`npm run typecheck`)
- [x] Frontend lint passes (`npm run lint`)
- [x] No `TODO` left without an owner or an issue reference
- [x] Every exported Go symbol has a doc comment

### Security
- [x] No path traversal in any file-serving endpoint
- [x] AISAI-managed network egress requires an explicit action or opt-in. Local advisory checks
      can use an offline OSV snapshot. Typing a package name, choosing a suggestion or parsing a pasted
      link stays local. **Search registry**, **Load versions** and **Pull** start registry
      requests. Automatic update checks are off by default and can be enabled in Settings →
      About. Opening a local folder uses its manifests and lockfiles by default. Settings →
      Sources can opt future folder audits into online dependency resolution. Startup model
      discovery uses direct loopback unless another provider was configured. Commands run in
      the trusted-project terminal or by external tools retain their own network behavior.
- [x] LLM prompts treat retrieved code as data, never instructions
- [x] Tool calls are allowlisted and audit-workspace-scoped
- [x] No secrets in logs, events, or error strings
- [x] BYOK keys never reach the renderer process

### Correctness
- [x] Findings IDs are stable across re-scans
- [x] Finding paths are workspace-relative and slash-separated
- [x] Every severity/CWE value is normalized on ingest
- [x] Progress events are monotonic (never go backwards)

### Findings coverage
Every item from [`../../NOTES_improvements.md`](../../NOTES_improvements.md) must map to a
specific place in the new code. Use the mapping table in §6 of the plan.

- [x] F§1.1 — results no longer wiped on each scan
- [x] F§1.2 — no basename collisions in finding storage
- [x] F§1.3 — file paths and package identities are separate namespaces
- [x] F§1.4 — app and benchmark share one scanner configuration
- [x] F§1.5 — unlimited audits per session
- [x] F§1.6 — safe tar extraction with path validation
- [x] F§1.7 — no debug server bound to a public interface
- [x] F§1.8 — target package is never installed or executed
- [x] F§1.9 — n/a (Dash removed)
- [x] F§1.10 — dependency nodes keyed by PURL, version conflicts visible
- [x] F§2.1 — AST view is readable, with a code view beside it. The W3 walkthrough verified both
      panes at default zoom in the native Tauri build.
- [x] F§2.2 — all UI text passes contrast checks
- [x] F§2.3 — single flex root, no absolute positioning
- [x] F§2.4 — no silently dropped style properties
- [x] F§2.5 — meaningful empty states
- [x] F§2.6 — streaming progress for long operations
- [x] F§2.7 — severity/confidence/CWE triage model exists
- [x] F§3.x — W4 prompt rework includes taxonomy guidance, ranked desktop examples, and
      prompt-version evidence. Model repeatability remains a separate W4 acceptance check.
- [x] F§4.1 — advisory data attached to dependency nodes
- [x] F§4.2 — SAST broader than Bandit alone
- [x] F§4.3 — reachability computed — `internal/sast/reachability.go` annotates each finding
      with `reachable` or `unknown`. It is scope-local, not call-graph based, so it never
      claims `unreachable`.
- [x] F§4.4 — concurrent, cached, chunk-scoped scanning. The cache keys on prompt content,
      model, settings, and provider revision.
- [x] F§4.5 — benchmark has trivial baselines and recall-weighted metrics — the trivial
      baselines (always-vulnerable, always-safe, keyword, TF-IDF) and the metrics (precision,
      recall, F1/F2/F3, ROC-AUC, confusion matrix, per-CWE, patched-corpus FPR) are in
      `internal/bench`.
- [x] F§5 — MCP server implemented
- [x] F§6 — diff view with proposed changes

## Milestones

- [x] **M1 — Skeleton runs.** `aisai-server` starts, Electron launches it, a health check passes.
- [x] **M2 — Audit works.** Auditing a small package produces a dependency graph and findings.
- [ ] M3 — LLM works. A scan produces LLM findings with CWE/severity/confidence and a patch.
      *The pipeline is implemented and unit-tested, but no live model was available in this
      pass, so the end-to-end claim is unverified.*
- [ ] M4 — Chat works. Chat answers a question about the audited package with citations.
      *Same reason as M3.*
- [x] **M5 — Loop closes.** A proposed fix applies and a re-scan shows the finding resolved.
- [x] M6 — Integrates. MCP exposes the audit. Fresh SARIF and CycloneDX 1.6 VEX
      exports passed validation against local copies of the published schemas on 2026-11-29.
- [ ] M7 — Publishable. *The benchmark numbers now reproduce from a clean checkout
      (`make bench`); the release does not, because nothing is signed.*

Run the live scan, fix, and chat checks with an installed local Ollama model:

```sh
AISAI_VERIFY_CHAT_MODEL=qwen3.5:4b go test ./internal/scan ./internal/chat -run '^TestLiveOllama' -count=1 -v
```

The scan makes two uncached requests and checks that the model proposes a valid
patch. The chat check requires a citation to the exact source line.

**2026-12-01 live attempt (MacBook, Apple M2, 8 GB, Ollama 0.40.16, Go 1.26.0).** Ollama
was reachable (`/api/tags`), but only `qwen3.5:0.8b` (mlx runner, mxfp8) is installed.
Both live tests ran and failed on the model, not the code: the scan test got
`501 structured output is unavailable` from `/api/chat`, and the chat test exhausted its
retries on the same error. This is not acceptance evidence. `ollama pull embeddinggemma`
and GitHub/`codeload` DNS lookups timed out, so the 300-file embedding check, the RealVuln
paper cohort and the push were not run. W4/W5/W9 live checks stay open until a
structured-output-capable chat model (e.g. `qwen3.5:4b`) and `embeddinggemma` are installed.

**2026-12-02 live results.** `embeddinggemma` (Ollama): `TestIndex300FilesWithLiveOllama`
indexed 300 files in 12.1 s (limit 60 s) on an Apple M2 with 8 GB. Ollama on that machine
could not finish the chat or scan checks: `qwen3.5:4b` (mlx runner) has no structured
output, and `qwen3:4b` and `llama3.1:8b` were too slow or got the server killed. The tests
then ran against Rio's shared llama.cpp server (OpenAI-compatible, set with
`AISAI_VERIFY_OPENAI_URL`, `AISAI_VERIFY_OPENAI_KEY` and `AISAI_VERIFY_CHAT_MODEL`):

| Model | Chat cites `check_password_hash` | Scan and fix |
|---|---|---|
| `qwen38-27b-std-q4km-32k` | pass (141 s, `pkg/auth.py:11`) | fail: two runs matched, CWE-78 high found, verifier left it unverified |
| `qwen3-coder-next-80b-a3b-std-udq4kxl-64k-x2-nothink` | pass (19 s, `pkg/auth.py:11`) | fail: two runs differed, finding unverified |

The chat acceptance check is met. The scan acceptance check is **not met**: the
detector finds the injection, but the verifier cannot confirm it on the three-line fixture
(no untrusted source is visible), so no patch is requested. W4 and W6 live checks stay open.

`TestLiveOllamaScanAndFixWithSource` is a separate test with a Flask-style handler where
`request.args["cmd"]` reaches `os.system`. On `qwen38-27b-std-q4km-32k` it passed (219 s):
two uncached runs matched, one CWE-78 critical finding (confidence 0.99) was verified, and
a patch passed validation. The strict three-line test above is unchanged and still fails;
whether this second fixture closes the W4/W6 live item is the owner's call.

## Risks

Tracked in detail in [`decisions.md`](decisions.md#risks). Highest three:

| Risk | Impact | Status |
|------|--------|--------|
| cgo (tree-sitter) complicates cross-platform release | Medium | Mitigated — the CI matrix builds **natively** per leg, so cgo always finds a native compiler. Windows and Linux/arm64 have not run yet. |
| Local 4B models score poorly on detection accuracy | High | Open — mitigated by the BYOK path in W4, but **unmeasured**: no model was reachable, so there is no LLM accuracy number at all. |
| Chat over untrusted code is a prompt-injection surface | High | Mitigated — one quarantine in `internal/injection`, used by both the chat and the scan path, enforced by a 102-case release-blocking corpus. Twelve of the corpus's recorded false negatives were closed in this pass. |
| Dependency resolution reports today's versions, not the audited release's | Medium | Open — deps.dev resolves to current versions; `flask==2.0.0` resolved click 8.5.1 / werkzeug 3.1.9 (W1) |
| The audit still needs the network | High | Open — deps.dev and PyPI are required for every audit; there is no local mirror (W10) |
| The static engine barely beats a coin flip | High | Open — 51.4% accuracy against a 50.0% null baseline, with a recall of 10.1% (W9). The benchmark is honest about it; the engine still needs more rules. |

## Session log

| Date | Workstream | Notes |
|------|-----------|-------|
| 2026-11-21 | W0 | Repo restructured: `legacy/`, `bench/`, `web/`. Toolchain verified (Go 1.25.4, Node 26.4.0). `go.mod` + `internal/model` created; `go build`/`vet`/`gofmt`/`test` all pass. |
| 2026-11-21 | — | Tracking files created for W0–W10 plus the decisions log. |
| 2026-11-21 | W0–W10 | Progress pass: every checkbox re-checked against the code — **371 ticked, 162 left unticked**, each open box with a reason in its workstream file's Notes. Verified live: `go build`/`vet`/`gofmt`/`test` clean, `npm run typecheck`/`lint`/`test` (22)/`build` clean, a real `flask==2.0.0` audit over the Unix socket (PURL-keyed graph, 368 files, 70 findings, 2 OSV advisories), the apply → re-scan → revert patch loop, the SARIF/CycloneDX/SPDX exports, and `scripts/smoke.sh` 32/32. **W9 deliberately left entirely unticked** — another agent is writing `internal/bench`/`cmd/aisai-bench` concurrently. `internal/sbom`, `docs/MCP.md`, `docs/THREAT_MODEL.md` and `.github/workflows/ci.yml` landed during the pass and are reflected in W7/W8/W10. |
| 2026-11-21 | W9 | Benchmark workstream closed out. `internal/bench/metrics.go` adds the confusion matrix, precision, recall, F1, the recall-weighted F2/F3, ROC-AUC, the per-CWE breakdown and the false-positive rate on the patched corpus; `internal/bench/tfidf.go` adds a TF-IDF + naive Bayes baseline with a leakage-controlled split; `internal/bench/external/` adds the RealVuln and OWASP BenchmarkPython adapters; `internal/bench/leakage.go` adds the post-cutoff split. **Measured:** the static engine scores 51.4% accuracy against a 50.0% null baseline (precision 58.2%, recall 10.1%, F1 17.2%, patched FPR 7.2%); the TF-IDF baseline scores 51.3% on a held-out split; RealVuln P 49.0% / R 7.7% / F1 13.4%; OWASP BenchmarkPython P 24.2% / R 8.8% / F1 13.0%. The LLM path is **unmeasured** — no model was reachable. |
| 2026-11-21 | W10 | Hardening workstream closed out. The injection corpus (102 cases) is a release blocker and the twelve false negatives it recorded were closed; the patch applier panic and the MCP rune-splitting truncation were found and fixed; the WebSocket origin policy and the socket permissions were hardened; the Electron security posture, the golden findings and SARIF snapshots, the fuzz targets, the Playwright E2E (7/7), the CI matrix, the app SBOM, the version stamping and the release configuration landed. **Six of the ten documented threat-model gaps are now closed** (G2, G5, G6, G7, G8, G9); the other four (G1, G3, G4, G10) stay open and are recorded as such. Nothing is signed — that needs credentials this machine does not have. |
| 2026-11-23 | W11–W18 | Implementation pass opened. Decisions **D14–D17** recorded (W11 reachability levels; W13 input and Python strategy; W16 Go rule families). Shared model contract added to `internal/model`: edge provenance (`Kind`/`From`), `Package.Resolution`/`Yanked`, `GraphNode.Resolution`, advisory aliases/sources/published/modified/withdrawn/symbols/kind/evidence/EPSS/KEV/`Reach` (new types `SkippedNode`, `AdvisoryReach`, `AdvisoryEvidence`, `EPSS`, `KEV`), and audit-level fields (`ResolutionSource`, `Conflicts`, `SkippedNodes`, `HistoricalCutoff`, `HistoricalStrategy`, `AdvisoryDataVersion`, `LastAdvisoryCheck`). Decision boxes checked in W11 (1/25), W13 (2/21) and W16 (1/14). |
