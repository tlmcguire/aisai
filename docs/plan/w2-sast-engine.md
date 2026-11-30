# W2 — SAST Engine

**Goal:** a deterministic, dependency-free rule engine over the Tree-sitter AST, producing
canonical `model.Finding` records, plus a SQLite store and SARIF export.

**Status:** ✅ Verified. Audit inventories reopen with the dependency graph, advisory history
and findings. The retrieval index keeps its existing SQLite file.
**Depends on:** W0
**Blocks:** W3, W4, W8, W9

## Tasks

### Tree-sitter parsing
- [x] `internal/ast/parse.go` — Tree-sitter parser for Python
- [x] Verify the Go binding choice on this machine (`tree-sitter/go-tree-sitter` vs
      `smacker/go-tree-sitter`); both are cgo
- [x] Always `Close()` C-allocated objects (`Parser`, `Tree`, `TreeCursor`) — required by the
      upstream docs because of a `runtime.SetFinalizer`/CGO interaction
- [x] Parse errors do not abort the file; record them and continue
- [x] Report a minimum Python version from recognized syntax in the file response and code pane
- [x] Handle non-UTF-8 files (skip with a logged reason)

### Chunking
- [x] `internal/ast/chunk.go` — semantic chunker
- [x] Chunk types: `module`, `file`, `class`, `function`, `block`
- [x] Each chunk records: file, start/end line, symbol path, docstring, parent chunk, calls, imports
- [x] Symbol path format: `module.Class.method`
- [x] Small files (<400 tokens) collapse to a single `file` chunk
- [x] Empty and comment-only files produce no chunks
- [x] Chunk IDs are content-derived and stable

### Rule engine
- [x] `internal/sast/rules.go` — rule definitions
- [x] `internal/sast/engine.go` — traversal + matching
- [x] Rules operate on the AST plus local taint within a chunk
- [x] Rule set:
  - [x] `subprocess-shell-true` → CWE-78
  - [x] `eval-exec-nonliteral` → CWE-95
  - [x] `pickle-yaml-unsafe-load` → CWE-502
  - [x] `tempfile-mktemp` → CWE-377
  - [x] `weak-hash-md5-sha1` → CWE-327
  - [x] `hardcoded-secret` → CWE-798 (entropy + secret-ish identifier)
  - [x] `debug-true-enabled` → CWE-489
  - [x] `assert-used-for-validation` → CWE-617
  - [x] `tls-verify-disabled` → CWE-295
  - [x] `path-traversal` → CWE-22
- [x] Every rule declares: id, CWE, severity, confidence, message template
- [x] Rule severities are normalized through `model.Severity`
- [x] Rules are individually unit-testable against fixtures

### Optional external scanners
- [x] Detect `bandit` / `semgrep` on `PATH`
- [x] Run them per package, merge results into `model.Finding`
- [x] Normalize Bandit test IDs (`B602`) into the same CWE-bearing schema
- [x] Merge is opt-in per audit; clearly labelled in the UI by `tool` field

### Findings store
- [x] `internal/findings/store.go` — SQLite persistence
- [x] Pure-Go SQLite driver (`modernc.org/sqlite`) — verify FTS5 availability for W5
- [x] SQLite schema for `findings`, `chunks`, `packages`, `advisories` and audit `meta`.
      The findings database checkpoints the audit inventory in one transaction. The existing
      retrieval database keeps `chunks` and its FTS and embedding tables.
- [x] Finding IDs are deterministic (see `model.FindingID`) so re-scans reconcile rather than
      duplicate
- [x] Upsert semantics — a re-scan updates a finding rather than adding a second copy
- [x] **F§1.1** — a scan never clears prior results
- [x] **F§1.2** — no basename collisions; keys are `(audit_id, file, start_line, cwe, rule)`
- [x] Audit history retained across scans (compare runs)

### SARIF export
- [x] `internal/findings/sarif.go` — SARIF 2.1.0 writer
- [x] `version`, `runs[].tool.driver` (name, version, rules), `results[]`
- [x] `ruleId`, `level` (error/warning/note), `message.text`
- [x] `locations[].physicalLocation.artifactLocation.uri` + `region.startLine`
- [x] `properties` carrying `cwe`, `confidence`, `reachability`, `patch`
- [x] CI generates an audit report and validates it against the OASIS SARIF 2.1.0 schema
- [x] `GET /api/audits/{id}/export?format=sarif`

### API
- [x] `GET /api/audits/{id}/findings` with filters: `severity`, `cwe`, `tool`, `file`, `state`
- [x] `GET /api/audits/{id}/findings/{findingId}`
- [x] `POST /api/audits/{id}/scan` → start a SAST scan, return a job id
- [x] Findings streamed to the UI as `finding.created` events

## Acceptance criteria

- [x] The rule engine runs over `bench/train/vulnerable/` and flags known-vulnerable samples
- [x] It runs over `bench/train/patched/` and does not flag the corresponding fixes
- [x] Every finding carries a CWE, a severity, and a confidence
- [x] SARIF output validates against the official schema
- [x] Re-running a scan updates findings in place instead of duplicating them
- [x] A scan of a 300-file package completes in under 5 seconds (no LLM involved)

## Notes

- **F§1.4** — the legacy app ran Bandit with `-lll` (HIGH only) while the benchmark accepted
  MEDIUM **and** HIGH. The benchmark measured a tool the app never ran. In the rewrite, the app
  and the benchmark call the same `internal/sast` package, so the two cannot drift.
- **F§4.4** — the legacy app ran one Bandit process per package, serially. The Go engine parses
  each file once and evaluates all rules in a single traversal.
- Tree-sitter is cgo. If cross-compilation becomes painful, the fallback is the `purego` runtime
  grammar loading described in the upstream `go-tree-sitter` README.

### Verified in this pass (2026-11-21)

**Ticked on the strength of:** `internal/ast/parse.go`, `internal/ast/chunk.go`,
`internal/ast/node.go` (+ `chunk_test.go`), `internal/sast/rules.go`, `internal/sast/engine.go`,
`internal/sast/checks.go`, `internal/sast/scan.go` (+ `rules_test.go`, `perf_test.go`),
`internal/findings/store.go`, `internal/findings/sarif.go`, `internal/server/server.go`.

**Live checks:** all ten rules are present with their CWE, severity and confidence in
`internal/sast/rules.go`; `TestScanBenchCorpus` scanned `bench/train/vulnerable` (1 673 files,
370 findings) and `bench/train/patched` (1 379 files, 208 findings) — it did not skip;
`TestScan300Files` scanned 300 files in 85 ms, well under the 5 s criterion. `go test ./internal/sast`
passes.


### Updated verification (2026-11-28)

The scan menu offers Bandit and Semgrep as opt-in options for a full static audit.
The backend resolves their executables on the desktop PATH, rejects executables
inside audited source trees, and runs scanners against a source snapshot for each
package. Imported findings identify their scanner in the findings rail.
`TestExternalReportNormalizesKnownRulesAndScopesPaths` and
`TestExternalScannerUsesAnIsolatedSnapshotAndRejectsProjectExecutable` passed.

Opening or saving a Python source file reports the minimum version required by
recognized syntax. The code pane shows the value alongside the language for
saved source. The check covers selected syntax introduced from Python 3.6
through 3.12 and leaves the field unset when that syntax provides no bound.

`TestAuditInventorySurvivesRestartAndSourceDeletion` verified that a completed audit
reopens with the same graph, advisory check and finding triage state. A rescan uses the
stored source copy. Removing the copy keeps the report available after another restart.
`TestAuditInventoryRejectsStaleWriters` covers competing database handles and rollback
on serialization failure. Databases created before this change retain their findings
and index tables. Audit inventories are recorded when an audit completes or updates.
The CI workflow validates an export generated by the production writer. On
2026-11-29 a fresh export passed validation against a local copy of the OASIS
SARIF 2.1.0 schema.

**Also worth recording:** `internal/findings/store.go` keys findings on `(audit_id, id)` where
`id = model.FindingID(file, start_line, cwe, rule)` — a hash of exactly the tuple the plan asks
for, so the "no basename collisions" property holds even though the literal key differs.
