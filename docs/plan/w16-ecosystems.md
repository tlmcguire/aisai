# W16 — More ecosystems

**Goal:** accept packages and projects from registries beyond PyPI, npm and crates.io, with the
same pipeline: index, safe acquisition, dependency tree, advisories and static rules.

**Status:** 🟡 in progress. Go modules are built and tested except for the live-network checks;
Maven, RubyGems, Packagist, NuGet and Hex/Pub are not started. See "Go modules" below.
**Depends on:** W1, W14, W15
**Blocks:** —

## Current state (verified 2026-11-23)

- Three package sources: PyPI, npm and crates.io (root README, "Package managers").
- Lockfile reading covers Cargo, npm, Poetry, Pipfile and Go's `go.mod` (the last only for the
  tree, see W14).
- No Maven, Gradle, RubyGems, Packagist, NuGet, Hex, Pub or Go-modules-as-a-source.

## Priority order

Rank by how often a user would audit that ecosystem, then by how cheap the registry is to read.
Starting list, to confirm with the user:

1. [ ] Go modules: module proxy (`proxy.golang.org`), `go.sum`, Go vulnerability database.
       Highest fit, because the app is written in Go and W11 call-graph work starts there.
       Built (registry client, audit wiring, OSV and PURL mapping, tests). Left open until the
       live run below is done.
2. [ ] Maven: Maven Central, `pom.xml` and the Gradle lockfile format
3. [ ] RubyGems: `Gemfile.lock`
4. [ ] Packagist (PHP): `composer.lock`
5. [ ] NuGet: `packages.lock.json`
6. [ ] Hex (Elixir) and Pub (Dart) — only if there is demand

## Tasks (repeat for each ecosystem)

### Source and index
- [x] Registry client with the same safety rules as the existing sources: HTTPS only, size and
      time limits, no code execution during acquisition
      (`TestGoRefusesPlainHTTP`, `TestGoRedirectToPlainHTTPIsRefused`; the archive size limit is
      the shared `maxArchiveBytes`; nothing runs the `go` command during an audit)
- [x] Verify the artifact against the registry's published checksum or integrity value before
      extraction (`TestGoDownloadVerifiesTheChecksum`, `TestGoDownloadRefusesATamperedArchive`,
      `TestGoModuleHashMatchesTheGoTool`; see D19)
- [x] Safe extraction with the same path and symlink checks used for the other ecosystems
      (`TestGoArchiveExtractionIsSafe`: traversal and absolute entries refused, symlinks written as
      plain files)

### Dependency tree
- [x] Lockfile parser (W14 pattern), or manifest resolution when no lockfile exists
      (`go.mod` require lines via the W14 parser, `TestParsePoetryPipfileGoAndPinned`; for a
      published module, the tree comes from deps.dev, `TestGoAuditRunsEndToEndOnAFakeIndex`)
- [x] Historical resolution where the registry has timestamps (W13 pattern). Go implements
      `Historian` (`Timeline`, `Requirements`) and `ResolveAt` dispatches to minimal version
      selection (D20): `TestGoHistoricalTreeUsesMinimalVersionSelection`,
      `TestGoHistoricalTreeNamesWhatCannotHaveBeenFetched`, `TestGoTimelineDatesEveryVersion`.
      Each go.mod is checked against the sum database (`TestGoHistoricalTreeRefusesATamperedGoMod`),
      and the go.mod hash matches the go tool (`TestGoModFileHashMatchesTheGoTool`). The audit
      calls the same path through `historicalTree`; that call is not separately tested for Go.

### Advisories
- [ ] Map the ecosystem to its OSV name and check that OSV covers it; if not, use the ecosystem's
      own feed (Go vuln DB, GHSA). The mapping to `Go` is tested (`TestGoAdvisoriesUseTheOSVGoEcosystem`).
      Whether OSV's Go records cover the modules needs a live query, so this stays open.
- [x] PURL type for the ecosystem (`pkg:golang/`, `pkg:maven/`, `pkg:gem/`, `pkg:composer/`,
      `pkg:nuget/`) with tests that the join key round-trips (`TestGoPURLRoundTrips`,
      `TestGoPURLSurvivesCycloneDXExport`; Go keeps the case of the module path)

### Static analysis
- [x] Decide which rule families apply (taint for dynamic languages first, pattern rules for the
      rest), and record that choice per ecosystem in `docs/plan/decisions.md` (D18; confirmed by
      `TestGoModuleRulesFire`)
- [ ] Install-time hooks for the ecosystem, where it has them (W12): `gem` extensions, Maven
      plugins, NuGet `install.ps1`. Go has no install-time hooks, so there is nothing to model;
      this box is left open only so the ecosystem's other hooks are not forgotten.

### Packaging for the app
- [ ] Index search and "why is this here" parsing for the ecosystem's requirement syntax. Not
      started for Go: the module proxy has no search endpoint.
- [ ] Fixtures for a real package from each ecosystem, kept small, with licence noted. Go has a
      small synthetic fixture (`internal/audit/testdata/golang/`, MIT, noted in its README). A real
      public module still needs fetching, which needs network.

## Acceptance criteria (per ecosystem)

- [ ] A real package pulls, scans and shows its tree, with its advisories, end to end. The fake
      index test covers the path; the real-network run is open.
- [x] A tampered artifact (wrong checksum) is refused with a clear error
      (`TestGoAuditRefusesATamperedArchive`: the audit fails with "failed its checksum check",
      and nothing is extracted)
- [x] Its PURL round-trips through the SBOM export (`TestGoPURLSurvivesCycloneDXExport`)

## Go modules: what was built

- `internal/registry/golang.go`: module proxy and sum database client. Module paths are escaped
  the way the proxy requires (`!` before upper-case letters). Names and versions are validated
  before they reach a URL or file name.
- Checksum: the archive's h1 hash, the same value `go.sum` records, is computed by `GoModuleHash`
  and compared with the sum database before the archive is extracted. A mismatch is
  `registry.ErrChecksum`; the audit stops with it rather than skipping the package (the other
  download failures still skip).
- Redirects to plain HTTP are refused for every registry (`checkRedirect` in `registry.go`).
- PURLs: `pkg:golang/<module>@<version>`, case kept. The lockfile parser for `go.mod` now uses the
  `golang` ecosystem id (it used `go`, which produced `pkg:go/` PURLs).
- `go.mod` and `go.sum` are kept when an archive is extracted, so they are scanned as manifests.
- Server: the Go index is registered in `cmd/aisai-server/main.go`.
- Historical resolution: `internal/registry/golang_history.go` (W13, merged from `improvements`).
- Not done: the signed tree note from sum.golang.org is not verified (D19); `deps` still dedupes Go packages by a PyPI-style normalized name
  (`purl.NormalizeName`), so two module paths that differ only in case or in `_`/`.` would be
  treated as one package in the graph's conflict count. Dedupe for Go should use the raw path.

## Notes

- Each ecosystem is a separate, sizeable job. Ship them one at a time, Go first.
- The scope warning in the root plan (scope creep) applies here: do not add an ecosystem until
  W11 and W12 have landed for the existing three.
