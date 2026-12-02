# W12 — Malicious-package signals

**Goal:** flag packages that are malicious or suspicious, not only packages with known bugs.
OSV covers some known-malicious packages (`MAL-` IDs), but nothing here looks at install-time
behaviour, publishing history or whether a published artifact matches its source.

**Status:** ✅ complete (26/26; tagged-source comparison is available through the CLI)
**Depends on:** W1 (acquisition), W7 (advisory layer)
**Blocks:** —

## Current state

- Audit advisories include local install-hook and name-similarity signals for dependencies.
- Executable Python `.pth` lines are reported at the line that starts with `import`.
- Python installer credential and network patterns report both locations. Without taint evidence,
  the report identifies the potential relationship as unverified.

## Tasks

### Install-time code execution
- [x] PyPI: flag `setup.py` that runs code at build time, `pyproject.toml` build backends that
      are not standard, and `.pth` files in the wheel or sdist (`internal/malicious/malicious.go`)
- [x] npm: flag `preinstall`, `install`, `postinstall` and `prepare` scripts in `package.json`,
      and `bin` entries that download or execute remote content (`internal/malicious/malicious.go`)
- [x] Cargo: flag `build.rs` and proc-macro crates, and report what they execute or fetch
- [x] Each flag records the exact file and line, and is reported as a finding on the package, not
      as a vulnerability
- [x] Tests with fixtures for each ecosystem, including a benign build script (`internal/malicious/malicious_test.go`)

### Obfuscation and exfiltration patterns
- [x] Add rules for base64 or hex blobs passed to `exec`/`eval`/`Function`, and for `curl | sh`
      style downloads inside install scripts
- [x] Add rules for reading environment variables or credential files and sending them to a
      network call inside an install hook
- [x] Reuse the JavaScript taint engine on in-package Node scripts directly invoked by npm
      lifecycle hooks. Evidence records source and request locations. Cross-file flows, shell
      chains, wrapper commands and other languages still use the available pattern checks.
      `TestNodeLifecycleFlowsTrackEnvironmentDataAndStayInPackage` checks propagation,
      reassignment and path containment.

### Publishing and provenance
- [x] Record the first-release date and the latest-release date; flag a package whose first
      release is very recent and that already has a large dependent set (possible name takeover)
- [x] Record maintainer and publisher identities from registry metadata; flag a change of
      publisher between the previous and the audited version
- [x] Record whether the release has a PyPI attestation or an npm provenance statement; report
      "absent" as information only
- [x] Record the yanked status of the audited version and of the version the lockfile pins; flag
      an installed yanked version

### Source-to-artifact comparison
- [x] Fetch the exact release tag through the restricted `internal/gitsrc` clone. The CLI uses
      the repository URL from package metadata and the tag supplied by the auditor. A branch
      with the same name fails the tag check.
- [x] Diff the published artifact against the tagged source; report files present only in the
      artifact, and changed files that are not in the source (`CompareArtifactToSource`)
- [x] Ignore expected build outputs (`*.egg-info`, generated `*_pb2.py`, minified bundles) using a
      named allowlist, and record the allowlist in the report

### Typosquatting and name checks
- [x] Compare the audited name against the top N packages in each registry (keep the list in the
      repo with its date and source), and flag near-matches by edit distance and by normalized
      name (`-`, `_`, case)
- [x] Report a near-match as a signal to check, never as a confirmed attack

### Scorecard and deps.dev signals
- [x] Read the OpenSSF Scorecard from deps.dev when present (`ParseDepsDevScorecard`)
- [x] Do not turn a low Scorecard into a finding by itself

### Presentation
- [x] `MAL-` advisories appear at the top of the advisory list with their own label (`electron/src/state/advisories.ts`, `graphView.ts`)
- [x] The UI separates three kinds of risk: known CVE, malicious-package signal, and code finding.
      They must not be merged into one severity
- [x] Keep package signals and known advisories distinct in reports and in SARIF rule IDs

## Acceptance criteria

- [x] An npm fixture with a `postinstall` that fetches and runs remote code is flagged with the
      file and line
- [x] A PyPI fixture whose sdist contains a file missing from its tagged source is reported by the
      source-to-artifact comparison
- [x] A benign fixture with a build script produces a note, not a malicious finding
- [x] Every signal states its evidence and what would make it a false positive. The package-signal
      integration test checks the evidence and caution are preserved in advisory output.

## Notes

- Run the comparison on the extracted package's root directory, with the repository link from
  its metadata and the exact Git tag corresponding to the audited version.

  ```sh
  aisai-server --compare-artifact /path/to/extracted/package \
    --source-repo https://github.com/owner/repository \
    --source-tag v1.2.3
  ```

  The JSON report contains artifact-only and modified paths, the ignored build outputs, and the
  evidence for any signal. `TestCompareTaggedArtifactUsesReleaseAndReturnsEvidence` verifies the
  tag is compared even when the default branch has a newer version.

- The highest-value items are install-time execution and artifact-versus-source comparison. They
  catch the attacks that CVE data misses, such as the xz-style tampering.
- Keep the wording of these signals cautious. A typosquat or a new publisher is a reason to look,
  and the app should say so.

- 2026-11-24: acceptance boxes 1-3 are ticked on the library tests in `internal/malicious/malicious_test.go`
  (npm `postinstall` with `curl | sh` flagged at package.json:4; sdist-only file flagged by
  `CompareArtifactToSource`; benign `prepare` and `build.rs` give info notes).
- 2026-11-24: signals are wired into the audit. `internal/audit/signals.go` runs `ScanInstallHooks`
  on each fetched dependency (its extraction root and immediate subfolders) and `CheckTyposquat` on
  every registry dependency. `FetchAdvisories` appends them to the advisory list with `Kind:
  "malicious"`; they are not in the per-package vulnerability counts (`internal/audit/signals_test.go`).
  Limits: the signals are produced only when an advisory source is configured, because
  `FetchAdvisories` returns early without one; and `CompareArtifactToSource`, `CheckReleaseMetadata`
  and the Scorecard are not yet called from the audit, so the publishing and artifact-versus-source
  checks are still open.
