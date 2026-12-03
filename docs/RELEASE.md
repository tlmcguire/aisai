# Releasing AISAI

This document describes how a release is built, what it needs from the
machine or from the repository settings, and what is *not* done yet. Every
statement here was checked against the code in this repository; the parts
that could not be checked locally are marked as such.

## Signed Tauri candidates

The **Tauri desktop** workflow accepts a manual **signed** run. It builds
native candidates and uploads them as CI artifacts for review. It is the only
signed path: the **Release** workflow (section 7) publishes unsigned bundles.

Run `make package-signed` on a target host with the Tauri CLI and the normal
packaging dependencies. The app version in `src-tauri/tauri.conf.json` also
stamps the Go sidecar. The signed target checks the required settings before
compilation and generates signed updater artifacts alongside the installers.

| Scope | Settings |
|---|---|
| All platforms | Set the `AISAI_TAURI_UPDATE_PUBLIC_KEY` repository variable. Supply `TAURI_SIGNING_PRIVATE_KEY` and, if the key uses one, `TAURI_SIGNING_PRIVATE_KEY_PASSWORD` as secrets. For a local `make package-signed` build, also set `AISAI_UPDATE_FEED_URL`. |
| macOS | Supply `APPLE_CERTIFICATE`, `APPLE_CERTIFICATE_PASSWORD`, `APPLE_ID`, and the app-specific `APPLE_PASSWORD` as secrets. Set `APPLE_SIGNING_IDENTITY` to the Developer ID Application identity and `APPLE_TEAM_ID` to the signing team. |
| Windows | CI imports a base64 PFX from `AISAI_WINDOWS_CERTIFICATE` using `AISAI_WINDOWS_CERTIFICATE_PASSWORD`. A local build uses `AISAI_WINDOWS_CERT_THUMBPRINT` for a certificate already installed in the current user's personal store. |

The workflow embeds `https://github.com/tlmcguire/aisai/releases/download/tauri-staging/latest.json`
in signed candidates. CI checks updater signature files and verifies the native
macOS and Windows signatures before upload. The feed job packages the manifest
with its macOS archives, Linux AppImages, and Windows MSI and NSIS installers.
The desktop artifacts also contain macOS DMGs and Linux DEB and RPM installers.

### Run a signed candidate

Run these commands from a trusted checkout containing the **Tauri desktop**
workflow. The workflow must also exist on GitHub's default branch before it
can receive manual dispatches. Use an existing updater key if one is already
embedded in a candidate you want to upgrade. Keep the private key and its
password in your release secret store. Create a new key with the interactive
`cargo tauri signer generate --write-keys` command for a fresh feed.

```sh
repo=tlmcguire/aisai
ref=main                     # Set to the reviewed branch or tag.
updater_key=/path/to/updater.key
mac_certificate=/path/to/developer-id.p12
windows_certificate=/path/to/windows-signing.pfx
```

```sh
gh auth status
gh variable set AISAI_TAURI_UPDATE_PUBLIC_KEY -R "$repo" --body "$(cat "$updater_key.pub")"
gh secret set TAURI_SIGNING_PRIVATE_KEY -R "$repo" < "$updater_key"
gh secret set TAURI_SIGNING_PRIVATE_KEY_PASSWORD -R "$repo"   # If the key has a password.

openssl base64 -A -in "$mac_certificate" | gh secret set APPLE_CERTIFICATE -R "$repo"
gh secret set APPLE_CERTIFICATE_PASSWORD -R "$repo"
gh secret set APPLE_ID -R "$repo"
gh secret set APPLE_PASSWORD -R "$repo"                     # Apple app-specific password.
gh variable set APPLE_SIGNING_IDENTITY -R "$repo"           # Developer ID Application identity.
gh variable set APPLE_TEAM_ID -R "$repo"

openssl base64 -A -in "$windows_certificate" | gh secret set AISAI_WINDOWS_CERTIFICATE -R "$repo"
gh secret set AISAI_WINDOWS_CERTIFICATE_PASSWORD -R "$repo"

gh workflow run tauri.yml -R "$repo" --ref "$ref" -F signed=true
```

Take the numeric run ID from the URL printed by GitHub to watch or download
the review build.

```sh
run_id=123456789
gh run watch "$run_id" -R "$repo" --exit-status
download=$(mktemp -d)
gh run download "$run_id" -R "$repo" --pattern 'tauri-*' --dir "$download"
```

To build and publish a candidate to the public staging prerelease, opt in
when dispatching the workflow. The prerelease must allow asset changes so
the workflow can replace `latest.json` after uploading the new payloads.

```sh
gh workflow run tauri.yml -R "$repo" --ref "$ref" -F signed=true -F publish_staging=true
```

Install an earlier signed build configured with the same feed and updater key.
Publish a candidate with a higher version in `src-tauri/tauri.conf.json`,
then choose **Settings → About → Check for updates** and install it. Verify
the installed version after restart and record the run URL and platform results in W10.

### Electron cutover (done)

The Electron host was removed once Tauri was the only desktop host. The
renderer moved from `electron/` to `ui/`; `src-tauri` serves its build.
The record of the cutover and its evidence is in
[`docs/plan/w10-hardening-release.md`](plan/w10-hardening-release.md).

Platform signing and notarisation stay deferred. The updater is set up
(see "The auto updater" below). With no updater public key the Tauri
configuration has an empty `plugins.updater.pubkey` and
`requireSignedVersion: true`, so such a build cannot be updated in place.

### The auto updater

The updater key is separate from the Apple and Windows certificates. It
proves that an update came from this project; the certificates only decide
whether the operating system warns about the installer. The release builds
with `make package-updater`: bundles carry the updater public key and are
signed with the updater private key, and nothing is signed for the platform.

One-time setup, run by a maintainer (the private key never goes through CI
logs or an assistant):

```bash
npx tauri signer generate -w ~/aisai-updater.key
```

Choose a password. Then store `~/aisai-updater.key` **and** the password
outside GitHub (a password manager). Losing the private key means installed
apps can never be updated again, because they trust only the old public key.

```bash
repo=tlmcguire/aisai
gh variable set AISAI_TAURI_UPDATE_PUBLIC_KEY -R "$repo" --body "$(cat ~/aisai-updater.key.pub)"
gh secret set TAURI_SIGNING_PRIVATE_KEY -R "$repo" < ~/aisai-updater.key
gh secret set TAURI_SIGNING_PRIVATE_KEY_PASSWORD -R "$repo"
```

Each Release run then publishes the update payloads (`AISAI-*.app.tar.gz`,
`.AppImage`, `.msi`, `-setup.exe`) and `latest.json` on the release. A stable
release is Latest, so the default feed
`releases/latest/download/latest.json` serves it. A candidate (a version with
a `-` label) is a prerelease and is not served there; its `latest.json` is
also uploaded to the `tauri-staging` prerelease, so a candidate build can be
pointed at it with `AISAI_UPDATE_FEED_URL` to test an update from one
candidate to the next.

---

## 1. The pieces of a release

| Piece | Where it lives | What it does |
|---|---|---|
| Version stamping | `internal/version/version.go` | The version of the build, overridable with `-ldflags`. |
| The SBOM of the build | `cmd/aisai-sbom`, `internal/sbom/appsbom.go` | CycloneDX 1.5 and SPDX 2.3 documents of the AISAI dependency tree. |
| The desktop packaging | `src-tauri/`, `src-tauri/tauri.bundle.json`, `make package` | The Tauri bundles, with the Go sidecar as an external binary. |
| The release pipeline | `.github/workflows/release.yml` | Builds the Tauri bundles on every platform and publishes them. |
| The nightly benchmark | `.github/workflows/bench-nightly.yml` | Re-runs the static benchmark and compares it with the baseline. |
| The CI gate | `.github/workflows/ci.yml` | Build matrix, lint, tests, SBOM, renderer checks. |

---

## 2. Version stamping

`internal/version/version.go` holds three variables that `-ldflags` can
overwrite:

```
github.com/tlmcguire/aisai/internal/version.Version
github.com/tlmcguire/aisai/internal/version.Commit
github.com/tlmcguire/aisai/internal/version.Date
```

The exact string the Makefile has to pass:

```make
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo 0.8.0-dev)
COMMIT  ?= $(shell git rev-parse --short HEAD 2>/dev/null || echo unknown)
DATE    ?= $(shell date -u +%Y-%m-%dT%H:%M:%SZ)

LDFLAGS ?= -X github.com/tlmcguire/aisai/internal/version.Version=$(VERSION) \
           -X github.com/tlmcguire/aisai/internal/version.Commit=$(COMMIT) \
           -X github.com/tlmcguire/aisai/internal/version.Date=$(DATE)
```

The current Makefile passes an empty `LDFLAGS`, so a plain `make build`
produces `0.8.0-dev`. **The Makefile is not part of this change**; the three
targets above have to be wired by whoever owns it.

### What happens without `-ldflags`

The package resolves the missing values at init time from the build
information the Go toolchain embeds in every binary
(`runtime/debug.ReadBuildInfo`):

* `Version` — the version of the module the binary was built from, when it
  is a real version (`go install example.com/mod@v1.2.3`). A binary built
  from a checkout reports `(devel)`, which is *not* a version, so the
  placeholder `0.8.0-dev` survives.
* `Commit` — the `vcs.revision` build setting, with a `-dirty` suffix when
  `vcs.modified` is `true`.
* `Date` — the `vcs.time` build setting.

A field that was stamped explicitly always wins: `applyBuildInfo` only fills
in a field that still holds its placeholder.

### Showing the version to a user

`internal/version` exports the plumbing:

```go
version.Flag(flag.CommandLine)      // registers -version
if version.HandleVersion(flag.CommandLine) {
    return
}
```

`cmd/aisai-sbom` already does this. **`cmd/aisai-server` does not** — it is
owned by another workstream. The three lines above are the change it needs;
without them the server still reports its version in the JSON line it
prints on startup (`{"type":"listening",...,"version":"..."}`), which the
desktop host reads, but a user has no `--version` flag.

### Keeping the Go version and the app version in sync

`src-tauri/tauri.conf.json`, `src-tauri/Cargo.toml` and `ui/package.json`
carry the app version, and the Go build is stamped from the release tag
(`make package VERSION=...`). The **Release** workflow's first desktop step
fails the build when `src-tauri/tauri.conf.json` does not declare the version
being released, so bump all three before tagging. WiX rejects pre-release
labels such as `rc.1`, which is why `bundle.windows.wix.version` carries the
numeric part only (`0.9.0`).

---

## 3. The SBOM of the AISAI build

`internal/sbom` has two emitters. `sbom.go` describes the supply chain of an
*audited package* (a PyPI package and its dependencies) and takes
`model.Package` values, so its PURLs are PyPI PURLs. It cannot express a Go
module tree.

`internal/sbom/appsbom.go` was therefore **added** for the application
direction. It reuses the document structures, the SPDX identifier helper and
the property helper that `sbom.go` already declares — it does not duplicate
the emitters — and adds the application metadata block, the `pkg:golang`
PURLs and the dependency graph.

```
go run ./cmd/aisai-sbom --format cyclonedx --out aisai.cdx.json
go run ./cmd/aisai-sbom --format spdx --out aisai.spdx.json
go run ./cmd/aisai-sbom --both --out-dir ./sbom
```

* `--both` writes `aisai.cyclonedx.json` and `aisai.spdx.json` into
  `--out-dir`. `--out` and `--both` are mutually exclusive.
* `--binary PATH` reads the build information of another binary, which is
  how the SBOM of the whole application is produced: `aisai-sbom` itself
  links almost nothing. The CI job uses
  `--binary bin/aisai-server`.
* The module list comes from the build information of that binary. When the
  Go toolchain is available, `go list -m -json all` completes the list with
  the modules of the module graph and marks the direct requirements. The
  toolchain is optional: without it the document lists the linked modules
  only, and says so on stderr.

The SBOM is built and uploaded as an artifact on every push (the `sbom` job
in `ci.yml`) and is attached to every release. The release pipeline
writes one per platform, from the binary that platform ships, and
publishes them all; the file names carry the platform, because the
release holds more than one of them (see section 7).

---

## 4. The lint gate

`.golangci.yml` at the repository root configures `golangci-lint`, pinned to
**v2.15.0** in `ci.yml` so that a new release cannot turn a green branch
red without a commit. The enabled linters are:

```
bodyclose, copyloopvar, errcheck, errorlint, govet, ineffassign,
misspell, nilerr, noctx, staticcheck, unconvert, unused
```

plus `gofmt` as a formatter. `go vet` and a `gofmt -l` check stay gated as
separate steps in the `go` and `lint` jobs, so switching a lint rule off
cannot take the formatting gate with it.

### Lint findings that are currently suppressed

No `//nolint` comment was added and no linter was switched off wholesale.
The following findings exist today in files owned by other workstreams and
are excluded by an explicit, path-scoped rule in `.golangci.yml`. Each one
is a real finding that the owning workstream should fix; the rule can then
be deleted.

| File | Linter | Finding |
|---|---|---|
| `internal/index/index.go`, `internal/index/search.go` | `noctx` | the non-context `database/sql` calls (19 + 2) |
| `cmd/aisai-server/main.go` | `noctx` | `net.Listen` instead of `(*net.ListenConfig).Listen` (2) |
| `internal/server/server_test.go` | `noctx` | `httptest.NewRequest` without a context |
| `internal/llm/ollama.go`, `internal/llm/openai.go` | `bodyclose` | a response body that is not closed (3) |
| `internal/llm/ollama_test.go` | `errcheck` | `io.WriteString` (3) |
| `internal/deps/depsdev.go`, `internal/deps/fallback.go` | `errorlint`, `unconvert` | `%v` instead of `%w`, and a conversion that changes nothing (4) |
| `internal/audit/llm_scan.go` | `unused` | `describePackage` is dead code |
| `internal/audit/advisory_test.go` | `errorlint` | an error compared with `!=` |
| `internal/audit/workspace.go` | `nilerr` | a swallowed error |
| `internal/scan/detect.go` | `unused` | three unused tool-name constants |
| `internal/scan/prompts.go` | `nilerr` | a swallowed error |
| `internal/advisory/status.go` | `nilerr` | three swallowed errors |
| `internal/pypi/extract.go` | `nilerr` | two swallowed errors |
| `internal/server/server.go` | `errcheck` | `w.Write` after the response began (3) |
| `internal/findings/store.go` | `errcheck` | the rollback error of a failed transaction |
| `internal/ast/parse.go` | `staticcheck` | `Parser.ParseCtx` is deprecated (SA1019) |
| `internal/sast/fuzz_test.go` | `ineffassign`, `staticcheck` | the parse error is assigned and never read (2) |
| `internal/patch/patch_test.go` | `errcheck` | `os.MkdirAll`, `os.WriteFile` (2) |
| `internal/ast/bench_test.go`, `internal/sast/perf_test.go` | `nilerr` | a swallowed error in a test (2) |
| `cmd/aisai-mcp/main.go` | `errcheck` | an unchecked error |
| `cmd/aisai-bench/main.go`, `cmd/aisai-bench/main_test.go` | `errcheck`, `ineffassign`, `staticcheck` | unchecked errors, an ineffectual assignment, an unused value |

The `QF1008`, `QF1011` and `QF1012` staticcheck rules are switched off on
purpose: they are style suggestions ("use `fmt.Fprintf` instead of
`WriteString(fmt.Sprintf(...))`), and formatting is enforced by `gofmt`.

---

## 5. The cross-platform build matrix

The `build-matrix` job in `ci.yml` builds and tests on:

| Runner | Architecture |
|---|---|
| `macos-latest` | arm64 |
| `macos-13` | x64 |
| `ubuntu-latest` | amd64 |
| `ubuntu-24.04-arm` | arm64 |
| `windows-latest` | amd64 |

Every leg builds **natively**, so cgo always finds a C compiler for the
target architecture; nothing is cross-compiled. The tree-sitter grammar
bindings are C, so `CGO_ENABLED=1` is set explicitly on every leg and the
toolchain is installed and verified per platform:

* **Linux** — `apt-get install build-essential` (gcc).
* **macOS** — the Xcode command line tools, which the runner image already
  has; the step checks `xcode-select -p` and fails loudly when they are
  missing.
* **Windows** — MinGW-w64 through `choco install mingw`, with
  `C:\mingw64\bin` added to `GITHUB_PATH` and `CC=gcc` set.

Each leg runs `go build ./...`, `go vet ./...` and `go test ./...`, and
builds the four binaries.

**Not verified locally:** only the macOS/arm64 leg could be run on this
machine. The other three legs run on the CI runners, where the Windows leg
is the one that exercises the `syscall` and `os.Getuid` calls in
`cmd/aisai-server` against a Windows compiler.

### The sidecar of a release build

The release pipeline does not reuse the binaries of the CI matrix. Every
release job builds the sidecar for its own platform, because the
tree-sitter grammars are C and the backend is built with cgo: a binary
built on one platform does not run on another.

| Platform | The sidecar |
|---|---|
| macOS | both architectures are built and joined into one universal binary with `lipo`, because the app bundle carries a single sidecar |
| Linux | built natively on the runner of the same architecture |
| Windows | built natively with MinGW-w64, and named `aisai-server.exe` |

The macOS job builds the x86_64 slice on the arm64 runner. A cgo build
cannot be cross-compiled from a Linux runner, but it can be cross-compiled
between the two macOS architectures: the Go toolchain drives the Xcode
compiler with the right `-arch` flag. This was checked on this machine,
and the universal binary that comes out of `lipo` is accepted by the SBOM
tool.

---

## 6. The nightly benchmark

`.github/workflows/bench-nightly.yml` runs every night at 03:17 UTC.

It runs the **static engine only** over the committed corpus
(`bench/data1551redacted.csv`): no network, no model, no randomness, so the
same commit always produces the same numbers. The metrics are computed by
`.github/workflows/bench-metrics.py` from the result CSV and compared with
the committed baseline `bench/baseline_metrics.json`.

* The job **reports** the delta in the job summary and uploads the run as
  an artifact.
* The job **fails** only when the accuracy regressed by more than
  **2 percentage points** (`--max-regression 0.02`). The threshold can be
  changed per run with the `max-regression` input of `workflow_dispatch`.
* The baseline in `bench/baseline_metrics.json` was produced by a
  real local run of the same command, not written by hand:

  ```
  accuracy 51.42%   (1595 of 3102 decided samples)
  precision 100.00%
  vulnerable snippets 10.06%, fixed snippets 92.78%
  ```

  The file lives in `bench/` and not in `bench/results/`, because
  `bench/results/` is in `.gitignore` and a baseline there would never be
  committed. The CSV files in `bench/results/` were not touched.

**The LLM leg is not part of the nightly job.** It needs a model server,
which a GitHub-hosted runner does not have. To run it, add a self-hosted
runner with Ollama, point a second job at it with
`--engine both --model <model>` and give it the same comparison. The
static leg is the one that is deterministic, so it is the one that gates.

---

## 7. The desktop release

`.github/workflows/release.yml` runs on a `v*` tag, or by hand with a
version. It has three stages:

1. **backend** builds `aisai-server`, `aisai-mcp`, `aisai-bench` and
   `aisai-sbom` for Linux and reads the version from the tag.
2. **desktop** runs on `macos-latest` (arm64), `macos-15-intel` (x64),
   `ubuntu-24.04`, `ubuntu-24.04-arm` and `windows-latest` — the runners the
   **Tauri desktop** workflow verifies on every pull request. Each one checks
   the Tauri version against the release, runs `make package` (which builds
   the stamped, cgo sidecar into `src-tauri/binaries/aisai-server-<triple>`,
   builds the renderer and bundles it), writes the SBOMs and uploads the
   installers.
3. **publish** downloads everything, checks it, writes `SHA256SUMS.txt` over
   every file and the release notes, and publishes the release with
   `softprops/action-gh-release`.

The bundles are `.dmg` (macOS), `.deb`, `.rpm` and `.AppImage` (Linux), and
`.msi` and the NSIS `.exe` (Windows). Their names carry the version and
architecture, so the platforms do not overwrite each other.

### What the release attaches

Only these, and nothing else:

* the installers above, matched by the `AISAI` name prefix. The Tauri
  AppImage step downloads build tools (`linuxdeploy-*.AppImage` and its
  plugin) into the bundle directory, and a broad `*.AppImage` match would
  publish them (`v0.9.0-rc.2` did, about 55 MB). The installer names and the
  per-platform installer set are checked in the desktop job;
* four SBOM files per platform, `<platform>-aisai.cyclonedx.json` and
  `<platform>-aisai.spdx.json` (the Go sidecar, from `cmd/aisai-sbom`),
  `<platform>-aisai-rust.cdx.json` (`cargo cyclonedx` over `src-tauri`) and
  `<platform>-aisai-ui.cdx.json` (`@cyclonedx/cyclonedx-npm` over the
  production dependencies of `ui/`). The platforms are `macos-arm64`,
  `macos-x64`, `linux-amd64`, `linux-arm64` and `windows-amd64`;
* `SHA256SUMS.txt`, over all of the above.

The publish job's "Check the assets" step fails the run if any installer or
SBOM is missing or if any other file is present, and the publish step lists
each platform's files explicitly with `fail_on_unmatched_files`, so a missing
one stops the release. The standalone server binaries (`aisai-server`,
`aisai-mcp`, ...) are built by the backend job but are not attached.

This publish path only runs on a `v*` tag (or a manual dispatch), so it is
proven only by publishing a prerelease tag such as `v0.9.0-rc.3`.

A version with a label after a dash (`0.9.0-rc.1`) is published as a
prerelease and is not made the latest release; any other version is made the
latest release.

### Unsigned by default

The release is **unsigned**: macOS and Windows ask before they run it.
Platform signing and notarisation are deferred. The updater is signed with its
own key (see "The auto updater" above). Until the updater variable and secrets
are set, the release workflow fails at the build step; once they are, a
stable release serves updates to installed apps through `latest.json`.

### The icons

The icons are built from the files in `ui/resources` (`icon.png`, `icon.icns`,
`icon.ico`, `icons/`). The vector sources are in `ui/resources/brand/`:
`icon.svg` (the app icon tile) and `logo-mark.svg`; the in-app mark is drawn
by `ui/src/lib/logo.ts`. `src-tauri/tauri.conf.json` lists the three icon
files.

### The sidecar, and where the app looks for it

`make package` names the sidecar for the Rust target triple, as Tauri's
`externalBin` requires, and Tauri places it next to the app executable.
`src-tauri/src/sidecar.rs` holds the order in which the host looks for it.
`scripts/smoke-tauri.mjs` runs the packaged app on Linux with the sidecar
that was bundled and with the network off.

---

## 8. Tests that gate a release

* `go build ./... && go test ./...` and the lint gate (`ci.yml`).
* The renderer's typecheck, lint, unit tests, build and `npm audit` (`ui/`,
  the `renderer` job in `ci.yml`).
* `make test-tauri`, the packaged build and, on Ubuntu, the packaged-window
  offline smoke test and the development launcher check (`tauri.yml`).

The Playwright end-to-end suite that drove the Electron window was removed
with Electron. The packaged-window smoke test is the end-to-end check that
replaces it; the audit-flow and diagnostics scenarios are not yet ported to
it (see "What is not done").

The T8 security posture (window and navigation rules, the narrow IPC bridge,
keys in the OS keychain) now lives in `src-tauri/tauri.conf.json` (CSP),
`src-tauri/capabilities/` and the Rust host, and is tested by
`make test-tauri`.

---

## 9. What is not done

* **Platform signing and notarisation** are deferred (see above). The updater key is set up separately.
* **The Electron-era audit-flow and live-diagnostics UI scenarios** were not
  ported to the Tauri smoke test.
* **Hex and Pub support** is conditional on demand and not part of the release.

---

## 10. The Makefile targets

| Target | What it does |
|---|---|
| `make package` | Builds the sidecar and the Tauri bundles for the host platform. |
| `make package-signed` | The same, with updater signatures and platform signing; needs the secrets above. |
| `make package-updater` | The same, with updater signatures only (no Apple or Windows signing); the release uses this. |
| `make test-tauri` | The Rust host tests. |
| `make test-ui`, `make lint-ui`, `make typecheck` | The renderer checks. |
