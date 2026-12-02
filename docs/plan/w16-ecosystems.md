# W16 — More ecosystems

**Goal:** accept packages and projects from registries beyond PyPI, npm and crates.io, with the
same pipeline: index, safe acquisition, dependency tree, advisories and static rules.

**Status:** 🔄 In progress. Five additional ecosystems passed live desktop audits.
RubyGems, Packagist and NuGet support local lockfiles and registry acquisition. Maven checkout
audits combine project dependencies, parent POMs, BOMs and checked-in profile selections.
Hex and Pub remain conditional on demand.
**Depends on:** W1, W14, W15
**Blocks:** —

## Current state (verified 2026-11-28)

- Registry acquisition supports PyPI, npm, crates.io, Go modules, Maven Central source JARs,
  RubyGems, Packagist and NuGet.
- Local inventories include Maven POM, Gradle lock, Bundler, Composer and NuGet parsers.
  See `TestBuildProjectGraphReadsBundlerGradleAndMaven` and
  `TestComposerAndNuGetLocksEnumerateNestedDependencies`.

## Priority order

Rank by how often a user would audit that ecosystem, then by how cheap the registry is to read.
Starting list, to confirm with the user:

1. [x] Go modules: module proxy (`proxy.golang.org`), `go.sum`, Go vulnerability database.
       Highest fit, because the app is written in Go and W11 call-graph work starts there.
       Live desktop verification downloaded `golang.org/x/text@v0.3.7`, verified its
       `go.mod`, and showed the pinned `golang.org/x/tools` dependency and live OSV advisories.
2. [x] Maven: Maven Central source acquisition, Gradle lockfiles, parent POMs and BOMs
       are implemented and the live registry verification passed. Profiles selected by
       `.mvn/maven.config` are included. The audit documents the limits of runtime profile activation.
3. [x] RubyGems: `Gemfile.lock` and checksummed `.gem` acquisition.
4. [x] Packagist (PHP): `composer.lock` and verified release acquisition.
5. [x] NuGet: `packages.lock.json` and checksummed `.nupkg` acquisition.
6. [ ] Hex (Elixir) and Pub (Dart) — only if there is demand

## Tasks (repeat for each ecosystem)

### Source and index
- [x] Registry client with the same safety rules as the existing sources: HTTPS only, size and
      time limits, no code execution during acquisition
      (`TestGoRefusesPlainHTTP`, `TestGoRedirectToPlainHTTPIsRefused`,
      `TestMavenRejectsUnsafeCoordinatesBeforeNetwork`; the archive size limit is the shared
      `maxArchiveBytes`)
- [x] Verify the artifact against the registry's published checksum or integrity value before
      extraction (`TestGoDownloadVerifiesTheChecksum`, `TestGoDownloadRefusesATamperedArchive`,
      `TestGoModuleHashMatchesTheGoTool`; see D19)
- [x] Safe extraction with the same path and symlink checks used for the other ecosystems
      (`TestGoArchiveExtractionIsSafe`: traversal and absolute entries refused, symlinks written as
      plain files)

### Dependency tree
- [x] Lockfile parser (W14 pattern), or manifest resolution when no lockfile exists
      (`go.mod` require lines via the W14 parser, `TestParsePoetryPipfileGoAndPinned`; for a
      published module, a root-only response is augmented from the checksum-verified
      `go.mod`, preserving declared versions and marking indirect relationships inferred.
      `TestGoRootOnlyFallbackUsesVerifiedManifest` covers fallback and tamper handling.)
- [x] Historical resolution where the registry has timestamps (W13 pattern). Go implements
      `Historian` (`Timeline`, `Requirements`) and `ResolveAt` dispatches to minimal version
      selection (D20): `TestGoHistoricalTreeUsesMinimalVersionSelection`,
      `TestGoHistoricalTreeNamesWhatCannotHaveBeenFetched`, `TestGoTimelineDatesEveryVersion`.
      Each go.mod is checked against the sum database (`TestGoHistoricalTreeRefusesATamperedGoMod`),
      and the go.mod hash matches the go tool (`TestGoModFileHashMatchesTheGoTool`). The audit
      calls the same path through `historicalTree`; that call is not separately tested for Go.

### Advisories
- [x] Go maps to OSV Go. `TestGoAuditWithPublishedModuleFixture` checks that a version listed
      without a `v` prefix in offline OSV resolves to the corresponding Go archive version.
- [x] PURL type for the ecosystem (`pkg:golang/`, `pkg:maven/`, `pkg:gem/`, `pkg:composer/`,
      `pkg:nuget/`) with tests that the join key round-trips (`TestGoPURLRoundTrips`,
      `TestGoPURLSurvivesCycloneDXExport`; Go keeps the case of the module path)

### Static analysis
- [x] Decide which rule families apply (taint for dynamic languages first, pattern rules for the
      rest), and record that choice per ecosystem in `docs/plan/decisions.md` (D18; confirmed by
      `TestGoModuleRulesFire`)
- [x] Statically identify RubyGems extension declarations, explicit Maven install-lifecycle
      bindings, legacy NuGet `tools/install.ps1` files and Composer plugin declarations in
      acquired package sources. `TestRegistryInstallHooksIdentifyDeclarations` checks the
      evidence and false-positive notes. Evaluation of Maven parent POMs and profiles remains open.

### Packaging for the app
- [x] Index search and "why is this here" parsing for the ecosystem's requirement syntax.
      **Search registry** queries Go Packages, Maven Central, RubyGems, Packagist or NuGet when
      pressed. Go search results are deduplicated by module. The graph accepts common requirement
      forms and namespaced PURLs. Replay tests cover all five providers, the offline gate, and
      selecting a result with the keyboard. Live endpoint verification is tracked below.
      [Go Packages](https://pkg.go.dev/v1/api) · [Maven Central](https://central.sonatype.org/search/rest-api-guide/) · [RubyGems](https://guides.rubygems.org/rubygems-org-api/) · [Packagist](https://packagist.org/apidoc) · [NuGet](https://learn.microsoft.com/en-us/nuget/api/search-query-service-resource)
- [x] Fixtures for a real package from each ecosystem, kept small, with licence noted.
      Go has the published MIT-licensed `github.com/mitchellh/go-homedir@v1.1.0` ZIP and a
      synthetic module for graph edges and checksum rejection. RubyGems has the published
      `power_assert@1.1.3` archive with BSD-2-Clause and Ruby licenses. Maven, Packagist and
      NuGet use the published [SLF4J, PSR Log and Humanizer archives](../../internal/audit/testdata/registries/README.md).
      `TestPublishedRegistryFixturesExtract` checks the archive hashes and known entries.

## Acceptance criteria (per ecosystem)

- [x] A real package pulls, scans and shows its tree, with its advisories, end to end against
      the public endpoints. `TestGoAuditWithPublishedModuleFixture` acquires the authentic ZIP,
      verifies it against the published h1 checksum and joins an offline test advisory to the
      package in the graph. The test replays the proxy, checksum and dependency HTTP endpoints.
      `TestRubyGemsAuditWithPublishedReleaseFixture` verifies the published archive digest,
      scans the extracted files and joins an offline advisory using replayed registry responses.
      The Go run completed source acquisition, dependency display and OSV lookup in the native
      desktop on 2026-11-30, with 1,014 files, one declared dependency, and CVE-2022-32149
      among the advisories. Full transitive topology for current Go registry audits remains
      unavailable when only the root module's manifest was resolved.

- [x] A tampered artifact (wrong checksum) is refused with a clear error
      (`TestGoAuditRefusesATamperedArchive`: the audit fails with "failed its checksum check",
      and nothing is extracted. `TestMavenRequiresAValidPublishedSourceChecksum` covers
      tampering, malformed or missing sidecars and legacy SHA-1 verification.)
- [x] Its PURL round-trips through the SBOM export (`TestGoPURLSurvivesCycloneDXExport`)

## Live desktop verification

Native desktop checks on 2026-11-30 pulled and scanned each release below and completed a
live OSV check. The four graphs with no resolved dependency edges each showed the audited package.

| Registry | Release | Files |
|---|---|---:|
| Go module proxy | `golang.org/x/text@v0.3.7` and its pinned `golang.org/x/tools` requirement | 1,014 |
| Maven Central | `org.slf4j:slf4j-api@2.0.16` | 47 |
| RubyGems | `power_assert@1.1.3` | 9 |
| Packagist | `psr/log@3.0.2` | 8 |
| NuGet | `IsExternalInit@1.0.3` | 10 |

The NuGet run used the release that includes C# sources. `Humanizer.Core@2.14.1` also
passed live checksum verification and advisory lookup, with its package manifest visible
and a root-only dependency result.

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
- The signed tree note from sum.golang.org remains unverified (D19). The dependency resolver
  now preserves the exact Go module path for node and conflict identities.

## Maven Central

- The desktop accepts `group:artifact` coordinates, package-page links and Maven PURLs. Version
  lookup reads bounded Maven Central artifact metadata. The desktop and MCP use the same
  built-in registry set, so MCP can audit the package links the desktop accepts.
- Published `-sources.jar` artifacts use the shared safe ZIP extractor. The downloader checks the
  SHA-256 sidecar first and uses a published SHA-1 sidecar when Central omits SHA-256. Missing
  source JARs are reported in acquisition progress, while resolved graph nodes remain visible.
- deps.dev resolves published Maven dependency graphs. Its coordinates are preserved for the
  registry and OSV; PURLs retain the Maven group as the namespace.
- A checkout audit reads matching local parent POMs and BOMs first. When online dependency
  resolution is enabled it can read missing pinned descriptors from Maven Central, verifies
  their published checksums and ignores repositories declared by the POM. Replay tests cover
  both offline behavior and resolving a dependency through a remote parent and BOM.
  [Maven model reference](https://maven.apache.org/ref/current/maven-model/maven.html)
- `TestMavenAuditAcquiresSourceAndJoinsAdvisories` covers version lookup, a three-package graph,
  checksummed Java extraction and scanning, and OSV attribution against replayed responses.
  The desktop also passed a live Maven Central run on SLF4J 2.0.16.

## Notes

- Each ecosystem is a separate, sizeable job. Ship them one at a time, Go first.
- The scope warning in the root plan (scope creep) applies here: do not add an ecosystem until
  W11 and W12 have landed for the existing three.

- 2026-11-26: The desktop package picker accepts Go module paths, pkg.go.dev links and
  `pkg:golang/` PURLs. Local and cloned Go projects use the same `golang` ecosystem
  identifier for graph nodes and `go mod graph` edges.

- Composer and NuGet lockfiles are recognized in project folders, including nested components.
  The Packagist client accepts a checksummed distribution or archives a commit named by release
  metadata. NuGet verifies each package against its catalog digest. Replay tests passed for
  checksum acceptance and rejection for both clients on 2026-11-29.
- The desktop accepts Packagist `vendor/name` coordinates, package links and Composer PURLs.
  The desktop and MCP use the same backend link parser.
- Bundler inventories registry, Git and local-path gems and links dependencies when the lockfile
  identifies a unique release. Equivalent platform builds share a release identity. Modern and
  legacy Gradle locks give exact Maven coordinates by configuration. The lockfiles provide a
  flat inventory, so their root edges are marked inferred. Maven POMs inherit dependency
  declarations, properties and managed versions from matching parent POMs in the inspected
  checkout. `TestLocalMavenGraphUsesParentPropertiesAndManagement` and
  `TestLocalMavenParentMustMatchAndStayInCheckout` cover the offline graph, coordinate checks
  and checkout boundary. An imported BOM is resolved by exact coordinates inside the checkout.
  Explicit dependency management takes precedence. When multiple BOMs supply a version, the
  first import wins. `TestLocalMavenGraphImportsBOMsInOrder` covers these rules, nested imports
  and a cycle. Explicitly enabled online resolution can also fetch pinned Maven Central
  descriptors. For the dependency graph, AISAI merges `activeByDefault` profiles when the
  POM has no runtime activation conditions. Later default profiles can override earlier ones,
  and defaults in a parent POM are evaluated independently of its children. Explicit profile
  activation and deactivation in the checkout's `.mvn/maven.config` are also respected.
  The audit does not read user Maven settings or infer JVM, OS, property, or file conditions.
  [Maven build profiles](https://maven.apache.org/guides/introduction/introduction-to-profiles.html)
  [Maven dependency management](https://maven.apache.org/guides/introduction/introduction-to-dependency-mechanism.html)
  RubyGems and Maven
  use their own OSV ecosystems and support offline snapshots. The RubyGems client accepted valid
  archives and rejected invalid checksums in replay tests on 2026-11-29.
