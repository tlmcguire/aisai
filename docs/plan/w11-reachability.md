# W11 — Call-graph reachability

**Goal:** tell the user whether a vulnerable dependency is actually *called* by the audited
project, and if so, from where. Most advisories name a function or module that the project never
touches; reachability turns a flat CVE list into a triage list.

**Status:** ✅ complete. The 200-advisory symbol coverage survey was recorded on 2026-11-30.
**Depends on:** W7 (advisory data), W14 (complete dependency tree)
**Blocks:** W7 "Filter: only reachable vulnerable dependencies"

## Current state (verified 2026-11-28)

- `internal/sast/reachability.go` labels a finding `reachable` only when request-derived data
  reaches the sink in the same function scope. It never says `unreachable`, and it builds no
  call graph.
- The dependency analysis uses Go's AST and Tree-sitter for Python, JavaScript and TypeScript.
  It approximates call paths from references and keeps uncertainty visible when source coverage
  is incomplete or the package identity is ambiguous. The findings panel shows available advisory
  paths under the affected dependency version.
- W7 has an older, unticked "Reachability" section that describes an import-graph approach.
  This workstream supersedes it.

## Design decision to make first

Reachability needs a rule for "vulnerable symbol". Options, in order of effort:

1. **Import-level:** the project imports the vulnerable package at all. Cheap, but almost every
   imported package is "reachable", so it tells the user little.
2. **Symbol-level:** the project references a function, class or module named in the advisory.
   Needs advisory data that names symbols (OSV `affected[].ecosystem_specific` for some
   ecosystems, including some records from Go's vulnerability database).
3. **Call-graph-level:** an entry point of the project reaches that symbol through its calls.
   Needs a per-language call graph of the dependency's source, which is the expensive part.

- [x] Record the decision in `docs/plan/decisions.md` (D-number, rationale, which level ships first)
      — done as **D14** (import + symbol levels now; call-graph for Go first)

## Tasks

### Vulnerable-symbol data
- [x] Survey which advisory sources (OSV, GHSA, Go vuln DB) name affected functions or modules,
      per ecosystem, and record the coverage percentage on a sample of 200 real advisories.
      The [manual verification workflow](../../.github/workflows/verify-open-work.yml) runs the
      survey against published OSV archives and saves the sample IDs, counts, and archive digests.
      The [2026-11-30 survey](w11-advisory-symbol-coverage-2026-11-30.json) records those inputs
      and results for a deterministic sample of 50 unique advisories per ecosystem.

| Ecosystem | Advisories sampled | With structured symbols or modules |
|---|---:|---:|
| Go | 50 | 6 (12%) |
| npm | 50 | 0 (0%) |
| PyPI | 50 | 0 (0%) |
| crates.io | 50 | 0 (0%) |

All six matching advisories had both modules and symbols and came from the Go vulnerability
database (6 of its 24 sampled records). The 130 sampled GHSA records and 46 records from
other sources had no structured names in the fields inspected. These percentages describe
the sample and exclude names found only in advisory prose.

[OSV data sources and archive format](https://google.github.io/osv.dev/data/)

### Advisory integration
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
- [x] Build an intra-project call graph from tree-sitter ASTs using `internal/ast` for Python,
      JavaScript and TypeScript. Go uses `go/ast`.
- [x] Resolve imports to dependency packages using the graph from W14. Match the advisory's
      package identity, treat multiple candidate versions as unknown, and require a direct edge
      for negative classifications (covered by `TestProjectReachUsesLocalCopy`).
- [x] Map call sites to vulnerable symbols; record the shortest call path as a list of
      `file:line` steps
- [x] Cap work per audit (time and memory) and report partial results honestly

### Surfacing
- [x] Advisory list shows the reachability label next to each advisory (`electron/src/views/graphView.ts`)
- [x] Graph filter: "only reachable vulnerable dependencies" (`electron/src/state/advisories.ts`, `graphView.ts`)
- [x] Selected finding cards show call paths for active advisories on the same dependency version.
      Each path is labeled with its advisory ID.
- [x] Carry advisory reachability into PDF/HTML, SARIF and CycloneDX VEX reports
- [x] CycloneDX VEX maps `not-referenced` and `unreachable` to the right `analysis.state`, and
      `unknown` to `in_triage` (`internal/reach/reach.go` + `internal/advisory/sources.go`)

### Documentation
- [x] Update root `README.md` "Known limitations" to describe what reachability does and does not
      prove
- [x] Update `docs/plan/README.md` "three largest gaps" paragraph
- [x] Mark the superseded W7 "Reachability" section as moved to this file

## Acceptance criteria

- [x] On equivalent fixtures that import the affected package and call only a safe function,
      Python level 2 reports `not-referenced` and Go level 3 reports `unreachable`.
      See `TestPythonImportedNotReferenced` and `TestGoImportedButSafeFunctionIsUnreachable`.
- [x] On a fixture where the vulnerable function is called from an entry point, the call path
      names the entry point and every intermediate call
- [x] A dynamic call (`getattr`, `eval`, reflection) into the package yields `unknown`, never
      `unreachable`
- [x] Running the analysis on a 300-file fixture stops at the configured file limit within the
      allotted time and reports incomplete coverage. A separate expired-budget case reports a
      time-budget reason.

## Notes

- The Go fixtures cover method calls on values, function-value references, package-level
  initializers, reflection and blank imports. The script fixtures cover callbacks, dynamic
  calls, top-level JavaScript and names in unsupported languages. Both analyses use conservative
  name matching and treat references as possible calls, so a path is a triage lead.
- Project reachability analyzes the root source copy. A negative result requires complete source
  coverage and a direct dependency. The tests cover ambiguous versions, transitive dependencies,
  the source cap and a shared time budget across multiple advisories.
- CycloneDX VEX uses `in_triage` for import-level and symbol-level positive results. It maps
  `reachable` to `exploitable`. Malicious-package signals appear as component properties.
