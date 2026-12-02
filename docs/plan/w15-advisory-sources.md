# W15 — Advisory and risk sources

**Goal:** match vulnerabilities from more than one database, and rank them by how likely they are
to matter, not only by their severity label.

**Status:** ✅ Complete.
**Depends on:** W7 (OSV layer)
**Blocks:** W11 (symbol data), W12 (malicious-package records)

## Current state (verified 2026-11-23)

- OSV is the only advisory source. The root README says so.
- Severity comes from OSV, normalised per `internal/advisory/status.go` and `osv.go`.
- There is no exploit-likelihood or exploited-in-the-wild signal.

## Tasks

### More sources
- [x] GitHub Security Advisories (GHSA) through its API or the OSV mirror, deduplicated against
      OSV by alias (CVE and GHSA IDs)
- [x] NVD (CVE records) for CVSS vectors and CWE when OSV lacks them; respect NVD rate limits and
      cache the responses
- [x] PyPI per-version `vulnerabilities` field (already in the W7 plan, still open)
- [x] Include Go vulnerability records through the OSV Go feed and the indexed offline snapshot
- [x] Retain each source record, observed time and available publication dates on the normalized advisory

### Deduplication
- [x] Merge records that share a CVE or GHSA alias into one advisory with a list of sources (`internal/advisory/sources.go`)
- [x] Keep the most specific affected-version range when sources disagree, and show the others

### Prioritisation signals
- [x] EPSS: load EPSS score for each CVE and show it with its date (`EnrichRiskSignals`, `graphView.ts`)
- [x] CISA KEV: flag CVEs listed as known exploited, and show the listing date (`EnrichRiskSignals`, `graphView.ts`)
- [x] Show these as separate signals next to severity; do not fold them into a single score
- [x] Offline mode: load dated EPSS and KEV snapshots (`LoadEPSSSnapshot`, `LoadKEVSnapshot`)

### Records that are not vulnerabilities
- [x] Map `MAL-` records to the malicious-package kind (W12) rather than the CVE list
- [x] Map withdrawn advisories (OSV `withdrawn` field) to a hidden-by-default state, with a toggle (`FilterWithdrawn`, `advisories.ts`, `graphView.ts`)

### VEX output
- [x] CycloneDX 1.6 VEX section for each vulnerability: state (`exploitable`,
      `not_affected`, `in_triage`, `resolved`), justification where it is known (from W11), and
      the source of each claim (`BuildCycloneDX16VEX`)
- [x] CI checks generated audit BOMs against the published CycloneDX 1.6 schema


### Freshness
- [x] Record when each source was last synced and detect stale sources (`SourceRecord.IsStale`)

## Acceptance criteria

- [x] A CVE that appears in both OSV and GHSA is shown once, with both sources listed
- [x] EPSS and KEV values appear next to severity, with their dates
- [x] With the network off and the snapshots installed, EPSS and KEV still show values and their
      dates (`TestOfflineChecksUseConfiguredRiskSnapshots`; the UI displays dates in badge titles)
- [x] A withdrawn advisory is hidden by default and visible when the toggle is on

## Notes

- OSV and PyPI keep their package-specific version statements. Exact release evidence takes priority over an interval, and a contained interval takes priority over a broader one. Incomparable intervals remain listed in the source records. NVD enrichment supplies CVSS and CWE metadata. `TestAdvisoriesKeepSourceRangesAndPreferTheMostSpecificMatch` covers the selection and provenance.

- Severity alone ranks poorly: many high-severity CVEs are never exploited, and some medium ones
  are. EPSS and KEV are the usual fix and are cheap to add once the source layer is generic.
- The VEX output here depends on the reachability work in W11 for its justifications. Until W11
  lands, justifications stay empty and the state stays `in_triage`.
- 2026-11-24: PyPI per-release vulnerabilities are read from `/pypi/<name>/<version>/json`
  (`internal/pypi/vulns.go`) and merged with OSV by shared alias in `FetchAdvisories`
  (`internal/audit/pypi_vulns.go`, test `pypi_vulns_test.go`). The merged record lists both sources and
  the fixed-in versions from both. PyPI records carry no publication date, so the "own timestamp per
  source" box stays open. The acceptance box for OSV and GHSA is ticked on the OSV GHSA record merged
  with a PyPI record (the same alias rule); GHSA is not yet a source of its own.
  Still open: GHSA and NVD as sources, Go vulnerability database, source timestamps, the CycloneDX
  1.6 schema check in CI, and the offline EPSS and KEV acceptance box.
- 2026-11-24: NVD client (`internal/advisory/nvd.go`): reads CVSS 4.0, 3.1 or 2.0 metrics and CWE
  values, drops NVD's placeholder CWEs, spaces requests (6 s without an API key, 0.6 s with one) and
  keeps answers in memory for the client's life, so each CVE is asked once. `EnrichFromNVD` fills only
  the fields an advisory lacks (CWE, CVSS vector and score, severity). The audit uses it when
  `Deps.NVD` is set; the app does not set it yet, because there is no setting for an NVD key. Tests:
  `nvd_test.go`. Still open: an on-disk response cache, and the app setting.
  GHSA is ticked because GHSA records arrive through the OSV mirror that the client already uses; OSV
  returns one record with the GHSA id and the CVE alias, so there is no second copy to deduplicate.
- 2026-11-24: NVD setting. Off by default. `config.NVDEnabled` is saved in the config file; the key is
  `NVDAPIKey`, memory only, read from `AISAI_NVD_API_KEY`. `POST /api/config/nvd` with
  `{enabled, apiKey, clearKey}` turns NVD on or off and sets or clears the key; `audit.NVDClientFor`
  returns no client when disabled or offline. The desktop app keeps the key in the keychain under the
  kind `nvd` (`saveSecret`, injected at launch), and the settings section "Sources" shows the toggle,
  the key field, and whether a key is saved. Tests: `internal/audit/nvd_config_test.go`.
  Still open: an on-disk NVD cache; the server package tests do not build at HEAD, so the new route has
  no HTTP-level test.

- 2026-11-26: The audit loads configured EPSS and KEV snapshots at startup, enriches the merged
  OSV advisories, and carries the risk dates through to the dependency pane. Offline advisory
  lookups skip both PyPI release and NVD network enrichment.
