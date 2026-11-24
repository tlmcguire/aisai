# W11 — Call-graph reachability

**Goal:** tell the user whether a vulnerable dependency is actually *called* by the audited
project, and if so, from where. Most advisories name a function or module that the project never
touches; reachability turns a flat CVE list into a triage list.

**Status:** 🔄 in progress
**Depends on:** W7 (advisory data), W14 (complete dependency tree)
**Blocks:** W7 "Filter: only reachable vulnerable dependencies"

## Current state (verified 2026-11-23)

- `internal/sast/reachability.go` labels a finding `reachable` only when request-derived data
  reaches the sink in the same function scope. It never says `unreachable`, and it builds no
  call graph.
- The root `README.md` (Known limitations) still says "No reachability analysis yet". That line
  is out of date for the scope-local check and must be corrected when this work lands.
- W7 has an older, unticked "Reachability" section that describes an import-graph approach.
  This workstream supersedes it.

## Design decision to make first

Reachability needs a rule for "vulnerable symbol". Options, in order of effort:

1. **Import-level:** the project imports the vulnerable package at all. Cheap, but almost every
   imported package is "reachable", so it tells the user little.
2. **Symbol-level:** the project references a function, class or module named in the advisory.
   Needs advisory data that names symbols (OSV `affected[].ecosystem_specific` for some
   ecosystems, GHSA sometimes, Go's vulnerability database always).
3. **Call-graph-level:** an entry point of the project reaches that symbol through its calls.
   Needs a per-language call graph of the dependency's source, which is the expensive part.

- [x] Record the decision in `docs/plan/decisions.md` (D-number, rationale, which level ships first)
      — done as **D14** (import + symbol levels now; call-graph for Go first)

## Tasks

### Vulnerable-symbol data
- [ ] Survey which advisory sources (OSV, GHSA, Go vuln DB) name affected functions or modules,
      per ecosystem, and record the coverage percentage on a sample of 200 real advisories
- [x] Add `Symbols []string` to `model.Advisory`, filled from whichever source provides them
- [x] Store the source of each symbol list (so the UI can say "from OSV" or "from GHSA")

### Reachability levels
- [x] Implement level 1 (import-level) for PyPI, npm and crates.io; classify as `imported` /
      `not-imported` / `unknown` (`internal/reach/reach.go`)
- [x] Implement level 2 (symbol-level) where symbol data exists; classify as `referenced` /
      `not-referenced` / `unknown` (`internal/reach/reach.go`)
- [x] Implement level 3 (call-graph) for at least one language first (Go via `go/ast`, plus
      Python/JS/TS call graphs in `internal/reach/reach.go`)
- [x] Never report `unreachable` unless the analysis is complete for that package. Otherwise
      report `unknown` and say why (dynamic import, reflection, unresolved package)

### Call-graph construction (level 3)
- [x] Entry points: public functions of the audited package, CLI and console-script entries,
      `main` packages, exported npm `main`/`exports`, Rust `pub` items of library crates
- [ ] Build an intra-project call graph from tree-sitter ASTs (reuse the parsers in `internal/ast`) — not done: Go uses `go/ast` and Python/JS/TS use a name-based pass over lines
- [ ] Resolve imports to dependency packages using the graph from W14
- [x] Map call sites to vulnerable symbols; record the shortest call path as a list of
      `file:line` steps
- [x] Cap work per audit (time and memory) and report partial results honestly

### Surfacing
- [x] Advisory list shows the reachability label next to each advisory (`electron/src/views/graphView.ts`)
- [x] Graph filter: "only reachable vulnerable dependencies" (`electron/src/state/advisories.ts`, `graphView.ts`)
- [ ] Finding detail shows the call path when one exists (the advisory list already shows it; the finding rail does not)
- [ ] Reports (PDF, HTML, SARIF, CycloneDX VEX) carry the label — CycloneDX VEX now does (see note below); PDF, HTML and SARIF report findings, not advisories, so they carry no advisory reachability yet
- [x] CycloneDX VEX maps `not-referenced` and `unreachable` to the right `analysis.state`, and
      `unknown` to `in_triage` (`internal/reach/reach.go` + `internal/advisory/sources.go`)

### Documentation
- [x] Update root `README.md` "Known limitations" to describe what reachability does and does not
      prove
- [x] Update `docs/plan/README.md` "three largest gaps" paragraph
- [x] Mark the superseded W7 "Reachability" section as moved to this file

## Acceptance criteria

- [ ] On a fixture project that imports a vulnerable package but calls only a safe function,
      level 2 reports `not-referenced` and level 3 reports `unreachable`, and both have tests
- [x] On a fixture where the vulnerable function is called from an entry point, the call path
      names the entry point and every intermediate call
- [x] A dynamic call (`getattr`, `eval`, reflection) into the package yields `unknown`, never
      `unreachable`
- [ ] Running the analysis on a large project finishes within the configured budget and says so
      when it stops early

## Notes

- 2026-11-24: `internal/reach/reach_test.go` added (it did not exist before, so the level-3 claims
  above were unverified). Fixed three false-`unreachable` paths in the Go call graph: method calls
  on values and function-value references were dropped, and package-level `var` initialisers were
  not treated as entry points. Blank and dot imports now yield `unknown`. Acceptance boxes 2 and 3
  are ticked. Box 1 is still open: the Go path skips level 2, so `not-referenced` is not reported
  for Go, and Python/JS/TS never report `unreachable`. Still open: tree-sitter call graph (the Go
  path uses `go/ast`), import resolution via the W14 graph, call paths in the finding detail, and
  report labels.
- 2026-11-23: decision recorded as D14. The `Symbols`/`SymbolSource` fields already exist in
  `model.Advisory`; filling them from the sources is still open. in triage quality. It is also the most expensive item in the
  plan, so the level-1 and level-2 steps should ship before level 3.
- A claim of `unreachable` is a strong claim. Treat any false `unreachable` as a bug worse than
  a missed finding, and test for it directly.
- 2026-11-24 (second pass): the Python/JS/TS pass now records every identifier, not only call sites,
  so callbacks and default arguments count; unindented JS top-level code no longer hides inside the
  preceding function; dunder methods are entries. It returns `unreachable` when no entry reaches the
  symbol and the symbol is not named in a language it does not read (otherwise `unknown`). Go does the
  same check for other languages. Tests: `internal/reach/reach_test.go`. Local audits now run the
  analysis (`internal/audit/advisory.go` `projectReach`) against the workspace copy, and registry
  audits attach nothing; tests in `internal/audit/reach_wire_test.go`. `internal/server` tests do not
  build at HEAD (they use `audit.Options`, which does not exist); this predates this change.
- 2026-11-24 (third pass): the CycloneDX VEX box was ticked before any emitter existed; it is now true.
  `internal/sbom/sbom.go` writes `analysis.state` from `reach.VEXState` for each CVE that has a
  reachability result. VEXState now maps `imported` and `referenced` to `in_triage`, not `exploitable`,
  because naming a symbol does not show the vulnerable code runs; only `reachable` (a call path) maps
  to `exploitable`. Malicious-package signals are written as `aisai:signal:<rule>` component
  properties and no longer appear as CycloneDX vulnerabilities (`internal/sbom/w12_w11_test.go`).
