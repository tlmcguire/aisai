# W7 — Advisory Layer

**Goal:** attach real vulnerability data to dependency nodes — turning the graph from descriptive
(topology) into advisory (risk).

**Status:** ✅ Verified. The advisory export and dependency import labels passed acceptance
checks. W11 tracks the remaining symbol coverage survey.
**Depends on:** W1
**Blocks:** —

## Tasks

### OSV
- [x] `internal/advisory/osv.go` — OSV.dev API client
- [x] Query by PURL: `POST https://api.osv.dev/v1/query` with `{package:{name,ecosystem}, version}`
- [x] Batch queries where the API supports it; rate-limit politely
- [x] Download official OSV archives and index them for local queries (`TestInstallSnapshotIndexesPackageSpecificRangesOffline`)

- [x] Offline mode sends **nothing** anywhere — preserving the air-gap property
- [x] Offline DB refresh command via `aisai-server --refresh-advisories=PyPI`
- [x] Normalize OSV records into `model.Advisory` (id, summary, severity, CWE, fixed versions)

### PyPI advisories
- [x] Read PyPI release vulnerabilities in `internal/pypi/vulns.go`
- [x] Include PyPI records alongside OSV for exact PyPI releases during online checks
- [x] Deduplicate records by advisory ID and aliases

### deps.dev enrichment
- [x] Fetch the audited root's license, description, homepage and OpenSSF Scorecard for online
      deps.dev resolutions. The graph tooltip displays the available fields. The assessment does
      not affect advisory counts or severity (`TestEnrichProjectUsesScopedVersionAndAttestedSource`).
- [x] Show malicious-package warnings prominently in the dependency pane and report

### Severity mapping
- [x] Map each source's severity onto `model.Severity`
- [x] Prefer CVSS base score when available; fall back to the source's label
- [x] Preserve reported severity and score data in the advisory source records

### Reachability

Reachability implementation and classification are tracked in [W11](w11-reachability.md).

### Graph integration
- [x] Nodes carry advisory count and max severity
- [x] Show dependency advisories and static findings in their respective UI sections

- [x] Filter the advisory list to reachable dependencies

### SBOM export
- [x] CycloneDX 1.6 audit export with a VEX judgement and affected component for each advisory
- [x] SPDX 2.3 writer
- [x] `GET /api/audits/{id}/export?format=cyclonedx|spdx`

### API
- [x] `POST /api/audits/{id}/advisories` → fetch/refresh advisories for the audit
- [x] `GET /api/audits/{id}/advisories`
- [x] `GET /api/advisories/status` → OSV DB freshness, online/offline mode

## Acceptance criteria

- [x] Auditing a package with known CVEs (e.g. an old Django) shows those advisories on the
      correct nodes
- [x] Offline advisory lookup completes with the network disabled using an indexed local snapshot
- [x] CycloneDX output validates against the 1.6 schema
- [x] Node severity reflects the highest of advisory and scanner findings
- [x] Root-source import labels are computed for every dependency when advisories are checked

## Notes

- On 2026-11-29 a fresh CycloneDX VEX export passed validation against a local
  copy of the CycloneDX 1.6 schema. `TestAdvisoryCheckLabelsAllDependenciesEvenWithoutAdvisories`
  passed. Import labels are independent of advisory presence, and advisory-level
  reachability follows the W11 analysis rules.

- **This is the missing half of the product.** The tool is named for software supply chain
  vulnerability identification and currently has zero advisory data. Everything else in AISAI
  analyzes code; this work answers "is this dependency known-vulnerable?"
- The offline OSV DB is a natural fit for the original project's air-gap design — PyPI has
  **26,428** listed vulnerabilities.
- deps.dev (Google) computes dependency graphs with the same algorithms as the packaging tools,
  so it is the accurate resolution source, and it also carries licenses, OSV advisories, and
  Scorecard signals.
- **PURL is the join key.** Every advisory record must be keyed by PURL or it cannot be attached
  to a graph node or exported in an SBOM.

### Verified in this pass (2026-11-21)

**Ticked on the strength of:** `internal/advisory/osv.go` (online + offline query, CVSS v3.1 base
score, severity normalisation, version-range filtering, fixed-version extraction),
`internal/advisory/status.go`, `internal/audit/advisory.go` (+ `advisory_test.go`),
`internal/server/server.go`, `internal/sbom/sbom.go` (SPDX 2.3 writer).

**Live check:** the `flask==2.0.0` audit fetched two OSV advisories online
(`CVE-2023-30861` high, `CVE-2026-27205` low), each with CWE ids and fixed versions; the graph
node `pkg:pypi/flask@2.0.0` carried `vulnCount: 4` and `maxSeverity: "high"`; and
`GET /api/advisories/status` reported `mode: online`.


### Updated verification (2026-11-28)

`TestQueryBatchKeepsPackageOrderAndHydratesSharedRecordsOnce` and
`TestQueryBatchStopsWhenServiceThrottlesRequests` passed. OSV batches lookups,
fetches each unique advisory record once per batch operation, and stops
issuing requests when the service returns a throttling response.

Complete deps.dev metadata enrichment and reachability coverage for every
dependency remain open. CI generates a CycloneDX export and invokes the
published 1.6 schema validator. The acceptance check still needs a successful
run against that schema.

**Also worth recording:** `GET /api/audits/{id}/export?format=cyclonedx|spdx` now works — the
SBOM writer and the server wiring landed during this pass — and `scripts/smoke.sh` checks both
documents. `docs/API.md` already advertised these formats; before this pass the server answered
`"format must be sarif or json"`.
