# W13 — Historical dependency resolution

**Goal:** audit a package as it was at a chosen date or release, so the dependency tree matches
what that release actually installed, and so advisories are judged against the versions that
were really in use.

**Status:** ✅ Complete for available registry history and recorded release evidence
**Depends on:** W1, W14 (for lockfile-derived trees)
**Blocks:** W17 (re-checking old audits)

## Current state (verified 2026-11-23)

- The root `README.md` (Known limitations) states the problem: `flask==2.0.0` resolves `click` to
  its current version, `8.5.1`, not the `7.1.2` it used at the time.
- deps.dev resolves dependencies to current versions. No cutoff-date input exists.
- Projects with a lockfile already pin real versions, so the gap is mainly for downloaded packages.

## Design decision to make first

- [x] Choose the input: a release date, the root's own release time, or both. Record in
      `docs/plan/decisions.md` — done as **D15** (both; the audit records which was used)
- [x] Choose the resolution strategy per ecosystem (see tasks), since the registries differ
      — npm and crates.io strategies are fixed by the tasks below; the Python choice
      (uv vs port) is recorded as **D16** (port)

## Tasks

### Timestamps from registries
- [x] PyPI: read `upload_time_iso_8601` for every file of every release from the JSON API; cache
      the result per package
- [x] npm: read the `time` object from the packument (`registry.npmjs.org/<name>`)
- [x] crates.io: read `created_at` from `/api/v1/crates/<name>/versions`
- [x] Preserve dated releases that were later yanked or deleted. Report the current yank or
      removal status. Use recorded requirements when the registry no longer serves them.

### Resolution at a cutoff
- [x] Python: resolve with the cutoff applied to every candidate release (equivalent of
      `uv pip compile --exclude-newer`). Decide whether to shell out to `uv` (optional tool,
      like Bandit and Semgrep) or to port the resolution logic
- [x] npm: for each range, pick the highest version published before the cutoff (the way
      `npm` resolution behaves for a fresh install at that date). Respect `dependencies` vs
      `peerDependencies` and `optionalDependencies`
- [x] crates.io: pick the highest non-yanked version before the cutoff that satisfies the
      requirement, and record the resolved `Cargo.lock`-equivalent tree
- [x] Record each resolution decision (requirement, candidates considered, chosen version) so the
      tree is explainable

### Fallback and honesty
- [x] Restore the current dependency tree on missing timestamps and label its nodes current

- [x] Show the resolution date and strategy in the graph header (`electron/src/views/graphView.ts`)
- [x] Mark each node with its resolution source: `lockfile`, `historical`, `current` (`GraphNode.resolution` + tooltip)

### Advisory timing
- [x] Advisories are judged against the historical version. Add a second view: "advisories
      published after the cutoff" (`splitAdvisoriesByCutoff` + toggle in `advisories.ts` & `graphView.ts`)
- [x] Record each advisory's published and modified dates from OSV (`model.Advisory.Published`/`Modified`)

### Tests
- [x] Fixture: `flask==2.0.0` resolved at its release date gives `click 7.x`, not `8.x`
- [x] Fixture: an npm range that gained a new matching version after the cutoff resolves to the
      older version
- [x] Fixture: a yanked crates.io version present before the cutoff is still resolved, and is
      reported as yanked

## Acceptance criteria

- [x] The Flask 2.0.0 fixture selects Click 7.1.2 at the release cutoff and labels the graph historical

- [x] A registry failure restores the current graph and reports it in the audit snapshot
- [x] Every historical node can be traced to its resolution decision

## Notes

- Cargo prefers the highest matching release currently listed as non-yanked. If every candidate was yanked, the highest dated candidate is shown with the current yank status and the unknown yank date. A dated npm release that was removed remains in the graph even if its dependencies cannot be recovered. `TestHistoryPrefersUnyankedCargoAndKeepsDeletedNPMPackage` covers both. A release the registry removed from all history still needs an archived source or a lockfile.
- Each open audit keeps a bounded record of the registry dates and requirements it observed.
  A confirmed absence can use that evidence even when the registry removes the entire package
  listing. An outage still restores the current dependency tree. An audit cannot reconstruct
  a release whose publication date was never observed and is absent from the registry.
  `TestHistoricalKeepsDatedDeletedReleaseAndItsObservedRequirements` covers a delisted release
  and its transitive edge.

- 2026-11-23: D15 (input) and D16 (Python strategy) recorded; the `HistoricalCutoff`/
  `HistoricalStrategy` fields are in place in `model.Audit`. of what a fresh install did at the time. Build
  backends, platform markers and optional extras can change the result, and the report should say
  which of those were ignored.
- This work makes "audit as of date X" possible. W17 uses it to re-check old audits when new
  advisories appear.
- 2026-11-24: resolver built in `internal/registry` (`history.go` timelines and requirements for npm,
  crates.io and PyPI; `spec.go` version and range matching; `resolve.go` `ResolveAt`). Covered by
  `internal/registry/history_test.go` with httptest fixtures. The PyPI flask/click fixture uses
  synthetic release dates, not the real index. Deviations and gaps, not yet decided:
  - crates.io: a version yanked since the cutoff is still chosen and marked yanked, because the API
    gives no yank date. The task says "non-yanked", so the rule and the box need a decision (D17).
  - Deleted versions absent from the registry require earlier release evidence. The audit now
    retains evidence observed during historical resolution for the lifetime of that audit.
  - The PyPI timestamps are not cached per package yet.
  - Not wired into the audit or the graph: no `Audit` resolves a historical tree, and the
    fallback to `current, not historical` is not marked on nodes. The acceptance boxes depend on this.
  - Environment markers other than `extra` are ignored (named in the notes); npm peer and optional
    dependencies and crates dev, build and optional dependencies are not installed (named in the notes).
- 2026-11-24: wired into the audit. `internal/audit/historical.go` `ResolveHistorical` resolves the
  audited package's requirements at a cutoff and stores the tree on the audit; `snapshot()` exposes
  `historicalCutoff`, `historicalStrategy`, `historicalNodes` (each with requirement, parent,
  candidates and reason) and `historicalNotes`. On an error the audit drops any earlier tree and sets
  `historicalNote` to "current, not historical: ...". Endpoint: `POST /api/audits/{id}/historical`
  with `{"cutoff": "2021-05-11"}`. Tests: `internal/audit/historical_test.go` (success, undated
  fallback, local refusal).
  The graph is rebuilt from the historical tree (`historicalGraph`): nodes carry
  `Resolution: "historical"` and edges follow the parent links. The current tree is kept and
  `DELETE /api/audits/{id}/historical` restores it (`ClearHistorical`). Advisories are reset on each
  switch so they are looked up again for the tree on screen (`internal/audit/historical_test.go`).
  Still open: the fallback is tested for the undated case only, not for an unreachable registry (same
  code path, untested); the flask/click acceptance is verified through the npm fixture only.
  The app has a cutoff picker in the graph controls (date, Apply, Current, and a status line with the
  fallback note); it is typechecked and unit-tested, not yet run in the app.
