# W10 — Hardening & Release

**Goal:** make the rewrite safe to ship and safe to point at untrusted code.

**Status:** 🔄 Unsigned desktop verification can continue. Release signing, notarization, and
the signed staging upgrade are deferred. They remain prerequisites for the public Tauri cutover.
**Depends on:** all
**Blocks:** —

## Tasks

### Threat model
- [x] `docs/THREAT_MODEL.md` — enumerate threats and mitigations
- [x] Threat classes:
  - [x] Malicious sdist (tar slip, zip bomb, symlink escape)
  - [x] Malicious `setup.py` (never executed)
  - [x] Prompt injection via package source
  - [x] LLM tool abuse / exfiltration
  - [x] MCP server compromise
  - [x] Path traversal via the file API
  - [x] Secrets in the audited package entering the index
  - [x] Local privilege escalation via the desktop app
- [x] Each threat mapped to a specific mitigation and a test

### Sandbox
- [x] Audit workspace confined to a dedicated directory
- [x] All file APIs resolve and validate against the workspace root
- [x] Symlinks inside the workspace are resolved before validation (no symlink escape)
- [x] The app never writes outside the workspace except to its own data dir
- [x] Run archive extraction in a short-lived subprocess with a deadline and no inherited
      application credentials. The worker keeps the user's OS privileges (gap G1).

### Hardening
- [x] No debug server reachable from the network
- [x] The socket is a Unix socket / named pipe, not a TCP port
- [x] If a TCP fallback is used, bind to loopback only and use an ephemeral port
- [x] API keys never leave the Go process; never logged; never sent to the renderer
- [x] Errors surfaced to the UI are sanitized (no stack traces, no key fragments)
- [x] The HTTP layer sets a restrictive CSP and disables remote content
- [x] Electron: `contextIsolation: true`, `nodeIntegration: false`, `sandbox: true`
- [x] Electron: navigation and window-open blocked except to approved URLs
- [x] Electron: auto-update from a signed release only
- [x] Dependency audit (`govulncheck`, `npm audit`) in CI

### Testing
- [x] Go unit tests for every package
- [x] `safeExtract` fuzz target
- [x] SARIF and unified-diff parser fuzz targets
- [x] Golden SARIF snapshots for 3–5 known packages
- [x] **Parity gate:** the rewrite reproduces the legacy app's findings, including the
      MEDIUM-severity findings omitted by its HIGH-only Bandit filter (F§1.4).
      `AISAI_VERIFY_LEGACY_PARITY=1 go test ./internal/audit -run '^TestLegacyBanditParity$' -count=1`
      compares source locations for the vendored Python fixtures. It requires Bandit on `PATH`.
      On 2026-11-30 Bandit 1.7.5 on Python 3.12 passed against the five Python fixtures using
      both severity thresholds. CI pins Python 3.12 because the legacy scanner errors on
      Python 3.14 AST nodes.
      The [manual verification workflow](../../.github/workflows/verify-open-work.yml) installs
      Bandit 1.7.5 and runs both legacy severity thresholds.
- [x] Playwright E2E: audit → scan → open finding → apply patch → re-scan
- [x] Prompt regression: fixed prompt + seeded corpus → snapshot findings; changing the prompt
      requires a deliberate golden update
- [x] Injection corpus test (see W5) is a **release blocker**

### Release
- [x] Cross-platform builds: macOS (arm64 + x64), Linux (amd64 + arm64), Windows (amd64)
- [x] cgo build matrix handled for tree-sitter
- [ ] Code signing (macOS notarization, Windows). **Deferred by the owner** until signing credentials are
      available. The signed candidate workflow verifies native signatures.
- [ ] Auto-updater with staged rollouts. **Deferred by the owner**: signed upgrade verification waits
      for release signing.
- [x] SBOM published for the app itself
- [x] Version string stamped at build time
- [x] Switch release publishing to Tauri and remove the Electron host, dependencies, and packaging
      (2026-12-03; see "Electron cutover" below).

### Documentation
- [x] Root `README.md` rewritten for the new architecture
- [x] `docs/ARCHITECTURE.md` — package map and data flow
- [x] `docs/API.md` — HTTP + WebSocket contract
- [x] `docs/MCP.md` — MCP tool reference
- [x] `docs/THREAT_MODEL.md`
- [x] `docs/BENCHMARKING.md` — how to reproduce the numbers
- [x] `docs/RELEASE.md` — the release pipeline, the secrets it needs, and what is not done
- [x] Keep `legacy/README.md` for anyone who wants the old app

### CI
- [x] Build + test on macOS, Linux, Windows
- [x] `go vet`, `gofmt`, `golangci-lint`
- [x] Frontend typecheck + lint + Playwright
- [x] `govulncheck` and `npm audit` gates
- [x] A manually triggered workflow re-runs the static benchmark and posts the delta

## Acceptance criteria

- [x] The app runs with **no network egress** (offline OSV DB, local Ollama).
      The `AISAI_OFFLINE=1` profile passed the local static audit and snapshot advisory flow
      with zero outbound requests. `AISAI_OFFLINE_OLLAMA=1` explicitly permits a loopback-only
      provider. The tests cover endpoint validation, refusal of redirects and proxies, and the
      offline route allowlist. On 2026-12-03 the published `v0.9.0-rc.2` macOS arm64 bundle ran
      under a macOS sandbox that denies all non-loopback network access (see "2026-12-03 packaged
      no-egress run" below). Scope: one platform, a short run, and no model turn.
- [ ] No known-vulnerable dependency in the shipped build — `govulncheck` and `npm audit` gate
      every commit, but no audit result is recorded for a *shipped* artifact, because no
      artifact has been signed and published.
- [x] The injection corpus produces zero instruction-following failures
- [ ] A clean checkout builds a signed artifact on all three platforms. **Deferred by the owner** with
      release signing. The unsigned matrix builds natively on all five legs.
- [x] The threat model document has no unmapped threat
- [x] `make bench` reproduces the published numbers

## Notes

### Verification on 2026-11-28

- The archive worker, injection corpus, golden findings, and SARIF regression tests passed.
  The SARIF snapshot now includes the evidence note emitted by the report writer.
- `TestLocalAutoCheckInOfflineModeSendsNothing` opened a local project, loaded its Flask advisory
  from the on-disk OSV fixture, and recorded zero HTTP transport calls.
- The Electron release preflight rejected missing credentials for macOS and Windows and a missing
  update feed for Linux. The production dependency audit could not query the npm registry from
  this environment. Signed artifacts and staged update delivery still require release credentials
  and a deployed feed.

### Original release notes

- The original project was built around an air-gap posture. **Losing that would be a regression**,
  so offline operation is an acceptance criterion, not a nice-to-have. It is also the property
  that most distinguishes AISAI from the cloud-first competitors.
- The legacy app shipped `app.run(host='0.0.0.0', debug=True)` — a Werkzeug RCE console on an
  exposed port. The rewrite has no equivalent failure mode by construction.

### Verified in this pass (2026-11-21)

**Ticked on the strength of:** `docs/THREAT_MODEL.md`, `docs/API.md`, `docs/MCP.md`,
`docs/ARCHITECTURE.md`, `docs/BENCHMARKING.md`, `docs/BENCHMARKING-EXTERNAL.md`,
`docs/RELEASE.md`, `.github/workflows/{ci,bench-nightly,release}.yml`, `scripts/smoke.sh`,
the root `README.md`, `legacy/README-python.md`, `internal/pypi/fuzz_test.go`,
`internal/patch/fuzz_test.go`, `internal/sast/fuzz_test.go`, `internal/injection/corpus_test.go`,
`internal/audit/golden_test.go`, `internal/scan/prompt_golden_test.go`,
`internal/audit/manager.go` (`ResolvePath`), `internal/patch/*`, `internal/config/config.go`
(`Redacted`), `internal/llm/provider.go` (`redact`), `electron/main.ts`,
`electron/preload.ts`, `electron/test/security.test.ts`, `electron/e2e/audit-flow.spec.ts`.

**The threat model has no unmapped threat.** `docs/THREAT_MODEL.md` enumerates all eight
threat classes (T1–T8) and maps each one to a mitigation **and a test**, including T8, which
used to have none.

**Six of the ten documented gaps were closed in this pass, and the document records how:**

| Gap | What closed it |
|---|---|
| **G2** — the detection pipeline had no injection quarantine | the detectors moved to `internal/injection`, the scan path withholds a quarantined chunk, and `internal/injection/corpus_test.go` (102 cases: 72 hostile, 30 benign, 28 traps) is a release blocker. The twelve false negatives the corpus recorded were closed: role markers inside comments, instructions in variable names, base64-encoded payloads, fake tool-call and JSON-RPC envelopes, credential exfiltration, non-English instructions, auditor impersonation and "do not report this" directives. Two false positives remain and are recorded in the corpus. |
| **G5** — the desktop app's security posture was untested | `electron/test/security.test.ts` (17 assertions) evaluates the real literals of `main.ts` and `preload.ts`. Verified negatively: five weakenings each made it fail. |
| **G6** — the IPC HTTP proxy had no allowlist | `ALLOWED_API_PREFIXES` and `isAllowedApiPath` in `electron/main.ts`, asserted by the same test. |
| **G7** — the socket's permissions were umask-dependent, the WebSocket accepted every origin | the socket is created `0600`; `internal/server/ws.go` no longer sets `OriginPatterns: ["*"]`, and `TestWebSocketRejectsAForeignOrigin` pins the policy. |
| **G8** — the MCP output cap split a multi-byte rune | `truncateUTF8` backs off to the nearest rune boundary. |
| **G9** — the output cap dropped information silently | the marker states how many bytes were dropped, and `get_source` takes `start_line`/`end_line` and always reports the total line count. |

**Two real defects were found and fixed in this pass, both by the new tests:**

1. **A panic in the patch applier** (`internal/patch/patch.go`). The applier took the number
   of source lines a hunk consumes from the *header* rather than from the body of the hunk,
   so a patch whose header declared more lines than the file had made it slice past the end
   of the source and panic. A second variant panicked when the header pointed past the end of
   the file and the hunk held only additions. **This is reachable from untrusted input**: the
   model proposes the patch. Fixed by deriving the count from the body and refusing a header
   that points past the end of the file; pinned by
   `TestApplyToContentSurvivesAWrongLineCount`. The fuzz target no longer exempts any panic.

2. **A wrong precision in the nightly comparison script**
   (`.github/workflows/bench-metrics.py`). It computed the precision from the "before" column
   only, whose ground truth is always "vulnerable" in a paired corpus, so it reported a
   precision of **1.0**. The false positives are in the "after" column — the patched snippets.
   The script now counts them there, and the committed baseline was regenerated: precision
   58.21%, recall 10.06%, FPR 7.22%, which agrees with the Go metrics exactly.

**What is still open, and why:**

- *End-to-end offline mode remains open.* Local projects can use local advisory data. Published
  package and remote repository acquisition still require access to their sources.
- *Nothing is signed.* The release configuration is in place —
  `electron/.github/electron-builder.release.json` sets `forceCodeSigning: true`, the
  notarization block is configured, and `electron/.github/verify-release-env.mjs` is the
  `beforeBuild` hook that stops a build whose credentials are missing. But there is no signing
  identity here, so the pipeline has never produced a signed artifact.
- *The auto-updater is wired but not exercised.* `electron/main.ts` calls
  `configureAutoUpdate()`, which does nothing unless the app is packaged and
  `AISAI_UPDATE_FEED_URL` is set. The feed only ever contains signed artifacts, and the
  updater verifies the signature of the downloaded app on macOS and the publisher name of
  the installer on Windows. The staged rollout is a property of the feed, which does not
  exist yet.
- *Legacy parity still needs an actual Bandit run.* `TestLegacyBanditParity` checks fixture
  source locations and severity thresholds. `TestSeverityPolicyCountsLowFindings` separately
  pins the rewrite's severity policy.
- *G1 — the extraction worker retains the user's OS privileges.* It runs in a separate child
  process with a deadline and no inherited application credentials. The worker uses the same
  archive path and entry checks as the backend.
- *G3 — the secret-file list is an exact-match allowlist.* `.env.development`, `.envrc`,
  `.pypirc` and similar are not on it.
- *G4 — excluded secrets are still on disk and still readable.* They are excluded from the
  index, not deleted.
- *G10 — the API error envelope carries internal error text.* No stack traces and no key
  fragments, but not a curated message either.
- *The matrix legs have not all run.* Only macOS/arm64 executed here; Windows and
  Linux/arm64 have never run. The CI workflow builds **natively** per leg, so cgo always
  finds a native compiler: Linux installs `build-essential`, macOS verifies
  `xcode-select -p`, Windows installs MinGW-w64 and sets `CC=gcc`.
- *The nightly benchmark runs the static engine only.* The LLM leg needs a self-hosted
  Ollama runner. The static leg needs no network and no model, and is deterministic: the
  delta against the committed baseline is `+0.00` percentage points.
- *The Electron E2E uses a stub backend.* The real Go backend is not exercised by it, because
  creating an audit downloads from PyPI and `internal/pypi` has no local-index option. The
  stub serves a **vendored** fixture package, and the test asserts that the app is running
  against the stub and not against the in-renderer mock.
- *The lint gate suppresses findings in other workstreams' files.* `.golangci.yml` excludes
  them by path, with the list enumerated in `docs/RELEASE.md`. No `//nolint` was added and no
  linter was disabled wholesale.

### 2026-12-02 unsigned Tauri desktop check (macOS arm64, Apple M2)

Build: `make package` produced `AISAI.app` 0.8.0 (68.9 MiB) and `AISAI_0.8.0_aarch64.dmg` (22.9 MiB), unsigned. `cargo test --locked`
in `src-tauri` passed 2 of 2. Driven through the real app window:

- **Folder selection:** the native Open panel selected a local folder; both files were copied into the workspace and the file tree showed them.
- **Static scan:** one High finding, CWE-95 (`eval` on a non-literal argument), 90% confidence, at `app.py:17`, shown with the rule id.
- **PDF export:** the report rendered and the native print/save-as-PDF panel opened with a one-page preview. The PDF file itself was not saved: the print panel's PDF menu could not be driven, so saving stays unchecked.
- **Clean shutdown:** quitting from the app menu stopped both `aisai-desktop` and the `aisai-server` sidecar; no process or socket remained.
- **Reopening existing audits:** after a restart the audit, its file tree and its finding were restored.

Not done: patch review and re-scan and the desktop model turn (the model server was offline, and a model API key must be entered by the user),
the Linux, Windows and macOS x64 installs, Electron-era audit import, and signed updates. The Electron cutover stays open.

### Electron cutover (2026-12-03)

The user approved the cutover after the unsigned `v0.9.0-rc.1` prerelease was published, accepting that
the remaining parity checks above (Linux, Windows and macOS x64 installs, Electron-era audit import,
signed updates) are not blockers. They remain unverified and are tracked as follow-ups.

What changed:

- The renderer moved from `electron/` to `ui/` (`git mv`, so history follows). `src-tauri` reads
  `../ui/dist/renderer` and `../ui/resources/icon.*`.
- Removed: `main.ts`, `preload.ts`, `src/main-process/`, the electron-builder configuration and
  signing scripts (`electron/.github/`), the Playwright end-to-end suite and its fixtures, the
  Electron-only unit tests (`security`, `sidecar-paths`, `mac-update`, `folders`), the `electron`,
  `electron-builder`, `electron-updater`, `playwright`, `concurrently` and `esbuild` dependencies and
  the regenerated `ui/package-lock.json`, and the `dev-electron`, `package-electron` and `test-e2e`
  Make targets. `ci.yml` lost the `electron-e2e` job; the `electron` job became `renderer`.
- `release.yml` now builds the Tauri bundles on the five runners that `tauri.yml` verifies
  (`make package`), publishes `.dmg`, `.deb`, `.rpm`, `.AppImage`, `.msi` and the NSIS `.exe`, and
  keeps the prerelease and `make_latest` rules, `SHA256SUMS.txt` and the per-platform SBOM. It no
  longer uploads `latest*.yml`, and it fails when `tauri.conf.json` does not declare the release
  version. It stays unsigned; the signed path is the manual run of `tauri.yml`.

Not carried over: the Playwright audit-flow and live-diagnostics scenarios. The packaged-window smoke
(`scripts/smoke-tauri.mjs`) is the remaining end-to-end check.

### 2026-12-03 packaged no-egress run (`v0.9.0-rc.2`, macOS arm64)

Downloaded `AISAI_0.9.0-rc.2_aarch64.dmg` from the prerelease; its SHA-256 matched `SHA256SUMS.txt`.
The app is ad-hoc signed. A `sandbox-exec` profile denied all non-loopback outbound network access
(`deny network-outbound (remote ip)` and `(remote tcp)`); a `curl` to `api.osv.dev` under the same
profile failed with exit 7 while the same request outside it succeeded.

- The bundled sidecar (`aisai-server`, reports `0.9.0-rc.2`, commit `2007abd`) started with
  `AISAI_OFFLINE` unset, answered `/api/health`, and finished a local-folder audit from the lockfile.
- A refresh of advisories could not reach OSV. It returned `complete: false` with all three packages
  in `failed` (the response fields added in PR 22), not a clean empty list.
- The whole app (`aisai-desktop`) launched under the same profile, loaded its window, spawned the
  sidecar and made its API calls (`/api/audits`, `/api/providers`, `/api/config`). After it was
  quit, neither the app nor the sidecar was left running.

Not covered: Linux and Windows; a run longer than about ten seconds or any click-through of the UI;
a model turn; and what the app attempted to send, since the sandbox blocks it rather than recording it.

`govulncheck -mode=binary` on the shipped sidecar of `v0.9.0-rc.2` found no vulnerabilities (go1.26.11).
`npm audit` on production dependencies of the renderer found none. `cargo audit` on
`src-tauri/Cargo.lock` (546 crates, RustSec database of 2026-12-03) found 0 vulnerabilities and 7
warnings: `chrono`, `proc-macro-error`, `zbus_names`, `zvariant` and `zvariant_derive` are unmaintained,
`glib` 0.18.5 is unsound (RUSTSEC-2024-0429, the same finding as Dependabot alert 59, Linux only) and
`pin-project-lite` 0.2.18 was yanked (moved to 0.2.19 in a separate change). None of the others has a
fix available from this repo, because the Tauri and GTK3 bindings pin them. The "no known-vulnerable
dependency in the shipped build" item stays open, **blocked upstream**, for the `glib` finding, and because the scans ran on
the source tree and the Go binary, not on a Rust binary audit of the shipped app.

`v0.9.0-rc.3` is the first release with the installer allow-list and the per-platform SBOMs (Go
sidecar, Rust shell and renderer): 31 assets, published as a prerelease with v0.8.0 still the latest.
