# AISAI Migration Plan — Electron to Tauri v2 (1-to-1 Parity)

The Tauri host, shared renderer bridge, packaged sidecar configuration and build matrix are
implemented on the improvements branch. See implementation status below for verification and
the remaining release work.

## Implementation status

- **Cutover done (2026-12-03):** the Electron host, its packaging and its end-to-end suite were
  removed, the renderer now lives in `ui/`, and `release.yml` publishes the Tauri bundles. The text
  below is the original plan and still names `electron/` paths.
- `make dev` and `make package` select Tauri.
- The Go sidecar uses its private stdout pipe for events. HTTP requests use a Unix socket or
  authenticated loopback TCP. Folder approvals for Tauri come from native picks and native
  drops, and no renderer command accepts a path to approve.
- PDF export opens the operating system's print dialog in a restricted report window. The
  operating system owns the destination and save result.
- Signed Tauri updates require a build-time `AISAI_TAURI_UPDATE_PUBLIC_KEY` and a signed feed.
  Without a configured key, the update action points to the release page.
- The Tauri workflow builds installer artifacts. The public release workflow is still on
  Electron. Native UI smoke on every platform, signing, and removal of the old host are open.
- The Linux packaging workflow drives the native WebKit window and calls the bundled Go
  sidecar through the production bridge using an isolated workspace. It runs on relevant pull
  requests and release tags. Run it locally after packaging with
  `xvfb-run --auto-servernum node scripts/smoke-tauri.mjs` and `tauri-driver` on PATH.
- Verified on macOS arm64 with a custom-protocol build, Rust IPC tests and Clippy. The local
  sandbox refused Unix and TCP socket binds, so the live sidecar smoke and desktop end-to-end
  test require an unrestricted test runner.

Date: 2026-11-24 · Reference implementation: `electron/` (`electron/main.ts`, `electron/preload.ts`,
`electron/src/main-process/*`, `electron/src/api/bridge.ts`).

---

## 0. Decisions & 1-to-1 Parity Invariants

The goal is a **1-to-1 functional and security migration** from Electron 45 to Tauri v2 while
keeping the Go backend (`cmd/aisai-server`) and the Vite + TypeScript frontend (`electron/src/`)
intact.

| Invariant | Electron Source | Tauri Requirement |
| :--- | :--- | :--- |
| **Single narrow bridge** | `electron/src/api/bridge.ts` (`window.aisai`) | Keep the exact 21-member `AisaiBridge` interface so `electron/src/` requires no business-logic rewrite. |
| **Zero secrets in renderer** | `secrets.ts`, `main.ts` | Renderer never reads API keys, socket paths, or unapproved filesystem paths. |
| **API prefix allowlist** | `ALLOWED_API_PREFIXES` (`main.ts`) | Rust HTTP proxy enforces the exact 10 `/api/*` prefixes and rejects `..` path traversals. |
| **Folder approval gate** | `FolderApprovals` (`folders.ts`) | `POST /api/audits` with `path` is refused unless the user picked or dropped that folder in-session. |
| **Navigation lockdown** | `will-navigate`, `setWindowOpenHandler` | Tauri capability/CSP + `on_navigation` blocks all external navigation and new WebViews. |
| **Sidecar lifecycle** | `sidecar.ts` + `--exit-with-parent` | Rust spawns `aisai-server`, parses `{"type":"listening",...}`, and holds stdin open so the Go server exits if the host dies. |

---

## 1. Target Repository Layout

During migration, `src-tauri/` can live alongside `electron/` and share the Vite frontend, before
retiring `electron/`:

```
aisai/
├── cmd/aisai-server/        # UNCHANGED (Unix socket / Windows loopback TCP + --exit-with-parent)
├── internal/                # UNCHANGED
├── frontend/                # Moved from electron/src/ + electron/index.html + vite.config.ts
│   ├── src/
│   │   ├── api/tauri-bridge.ts   # NEW: implements AisaiBridge over @tauri-apps/api
│   │   └── ...                   # UNCHANGED UI, CodeMirror 6, xterm.js, Zustand, i18n
├── src-tauri/               # NEW: replaces electron/main.ts, preload.ts, src/main-process/*
│   ├── Cargo.toml
│   ├── tauri.conf.json
│   ├── capabilities/default.json
│   ├── binaries/            # Go sidecar staged per target triple (aisai-server-<target-triple>)
│   └── src/
│       ├── lib.rs           # App builder, state, window setup, navigation guard
│       ├── sidecar.rs       # Spawns aisai-server, reads listening JSON, emits aisai://status
│       ├── http_proxy.rs    # ALLOWED_API_PREFIXES, FolderApprovals, secret injection, UDS/TCP client
│       ├── ws_proxy.rs      # tokio-tungstenite over UDS/TCP -> emits aisai://event
│       ├── folders.rs       # FolderApprovals state (dialog + native drag-drop)
│       ├── secrets.rs       # OS keychain via `keyring` crate + active provider metadata
│       ├── menu.rs          # Localized native menu + dynamic shortcut labels
│       ├── pdf.rs           # Report PDF export + exportedFiles allowlist
│       └── updater.rs       # tauri-plugin-updater wrapper -> emits aisai://update
└── .github/workflows/
    └── release.yml          # Updated desktop matrix using tauri-apps/tauri-action
```

---

## 2. 1-to-1 `AisaiBridge` Mapping (`window.aisai`)

Every member in `EXPECTED_BRIDGE_MEMBERS` (`electron/test/security.test.ts`) maps as follows:

| `AisaiBridge` Member | Electron IPC | Tauri v2 Implementation (`tauri-bridge.ts` -> Rust) |
| :--- | :--- | :--- |
| `getMode()` | Sync snapshot from `aisai:status:get` | Cached in `tauri-bridge.ts`; initialized via `invoke('aisai_status_get')` before `AppController` boots |
| `getStatus()` | Sync snapshot from `aisai:status:get` | Same cached `BackendStatus` snapshot, updated by `listen('aisai://status')` |
| `onBackendStatus(cb)` | `aisai:status` | Calls `cb(currentStatus)` immediately, subscribes to `aisai://status` |
| `http(method, path, body)` | `aisai:http` | `invoke('aisai_http', { method, path, body })` |
| `connectEvents(cb)` | `aisai:event` | Subscribes to `listen('aisai://event')` |
| `disconnect()` | `aisai:disconnect` | Clears listeners + `invoke('aisai_disconnect')` |
| `send(message)` | `aisai:ws:send` | `invoke('aisai_ws_send', { message })` |
| `chooseFolder()` | `aisai:folder:choose` | `invoke('aisai_folder_choose')` (uses `tauri-plugin-dialog`, records in `FolderApprovals`) |
| `folderFromDrop(file)` | `webUtils.getPathForFile` + `aisai:folder:approve` | Uses Tauri `getCurrentWebview().onDragDropEvent` (`drop` event provides real OS paths -> `invoke('aisai_folder_approve', { folder })`) |
| `providerKeyStatus(kind)` | `aisai:secret:has` | `invoke('aisai_secret_has', { kind })` |
| `forgetProviderKey(kind)` | `aisai:secret:forget` | `invoke('aisai_secret_forget', { kind })` |
| `exportPdf(html, name)` | `aisai:export-pdf` | `invoke('aisai_export_pdf', { html, name })` (see §4) |
| `showInFolder(file)` | `aisai:show-in-folder` | `invoke('aisai_show_in_folder', { file })` (only paths in `exported_files` set) |
| `openExternal(url)` | `aisai:open-external` | `invoke('aisai_open_external', { url })` (strictly `http:` / `https:` only) |
| `onMenuCommand(cb)` | `aisai:menu` | Subscribes to `listen('aisai://menu')` |
| `setMenuShortcuts(map)` | `aisai:menu-shortcuts` | `invoke('aisai_menu_shortcuts', { shortcuts })` (validates `<= 40` chars, regex `^[A-Za-z0-9+,./\`;'[\]=-]*$`) |
| `setLocale(locale)` | `aisai:locale` | `invoke('aisai_set_locale', { locale })` (rebuilds native menu labels) |
| `onUpdateStatus(cb)` | `aisai:update` | Calls `cb(updateStatus)` immediately, subscribes to `aisai://update` |
| `checkForUpdates()` | `aisai:update:check` | `invoke('aisai_update_check')` |
| `installUpdate()` | `aisai:update:install` | `invoke('aisai_update_install')` |
| `openReleasePage()` | `aisai:update:page` | `invoke('aisai_update_page')` |

### Initialization Order Note
In Electron, `preload.ts` uses `ipcRenderer.sendSync('aisai:status:get')` so `getStatus()` is
already populated when `electron/src/main.ts` executes synchronously. In Tauri, `invoke` is async,
so `frontend/src/main.ts` should `await initBridge()` before constructing `ApiClient` and
`AppController` (or Rust can inject `window.__AISAI_INITIAL_STATUS__` via `initialization_script`).

---

## 3. Rust Host Implementation (`src-tauri/src/`)

### 3.1 Sidecar Supervision (`sidecar.rs`)
Replaces `electron/src/main-process/sidecar.ts` and `paths.ts`:
- **Binary resolution:** Check `AISAI_SERVER_BIN` env override first, then `<repo>/bin/aisai-server` in dev, then Tauri's bundled sidecar (`binaries/aisai-server-<target-triple>`).
- **Launch arguments:** `--socket <tmpdir>/aisai-<uid>.sock --exit-with-parent`.
- **Environment injection:** On launch, if `activeSecret()` exists in `keyring`, set `AISAI_BYOK_API_KEY` on the child process (unless already set in env). If `nvd` secret exists, set `AISAI_NVD_API_KEY`.
- **Stdin pipe:** Keep child `stdin` open for the lifetime of the `SidecarHandle` so `aisai-server` exits immediately if the Tauri process crashes or is killed.
- **Handshake:** Read stdout line-by-line (15s timeout) for `{"type":"listening","transport":"unix"|"tcp","address":"..."}`. Store `BackendAddress::Unix(PathBuf)` or `BackendAddress::Tcp(String)` in managed Tauri state.
- **Mock fallback:** If no sidecar binary is found, set `BackendStatus { state: "mock", mode: "mock", ... }` so mock mode works identically to Electron.
- **Teardown:** Kill child on `RunEvent::Exit` / `WindowEvent::Destroyed`.

### 3.2 HTTP Proxy & Security Gates (`http_proxy.rs`, `folders.rs`)
Replaces `aisai:http` in `electron/main.ts`, `http.ts`, and `folders.ts`:
- **Allowlist (`is_allowed_api_path`):**
  - Must start with `/api/` and must NOT contain `..`.
  - Strip `?query` and `#fragment`, then match exact prefix or `<prefix>/` against:
    `/api/health`, `/api/config`, `/api/providers`, `/api/models`, `/api/packages`,
    `/api/audits`, `/api/advisories`, `/api/chat`, `/api/terminals`, `/api/debug`.
  - Return `403` (`errorCode: "forbidden"`) on mismatch.
- **Folder approval (`FolderApprovals`):**
  - On `POST /api/audits`, if JSON `body.path` is non-empty, verify `canonicalize(path)` is in `approved_folders`. Otherwise return `403` (`"Choose the folder with the folder picker, or drop it on the window."`).
- **Secret injection & persistence:**
  - `POST /api/providers` or `POST /api/providers/test`: if `body.apiKey` is empty/blank and `body.kind` is present, read key from `keyring` and inject into the outgoing JSON body.
  - On `2xx` from `POST /api/config/nvd`: if `body.apiKey` is non-empty, save under `"nvd"`.
  - On `2xx` from `POST /api/providers`: if `body.apiKey` is non-empty, save under `body.kind`, and update `active` provider in metadata.
- **Transport:** Use `hyper` + `hyperlocal` (Unix domain socket on macOS/Linux) or `hyper`/`reqwest` (loopback TCP on Windows), with a `120s` request timeout.

### 3.3 WebSocket Event Stream (`ws_proxy.rs`)
Replaces `electron/src/main-process/ws.ts`:
- Connect to `/ws` over `tokio::net::UnixStream` (or `TcpStream`) using `tokio-tungstenite::client_async`.
- Forward incoming text frames (parsed as `Event` JSON) via `app.emit("aisai://event", event)`.
- Accept `aisai_ws_send(message)` via an `mpsc::Sender<String>` to the write half of the WS stream.
- Close cleanly on `aisai_disconnect` or app exit.

### 3.4 Keychain & Secrets (`secrets.rs`)
Replaces `electron/src/main-process/secrets.ts`:
- Use the `keyring` crate (`service = "dev.aisai.app"`, `user = kind`), which maps to macOS Keychain, Windows Credential Manager, and Linux Secret Service (`libsecret`).
- Validate `kind` against `^[a-z][a-z0-9]{1,23}$`.
- Store only non-secret metadata (`active` provider kind and a `saved_kinds` set) in `<app_data_dir>/provider-secrets-meta.json` (`0o600`).
- **Lazy keychain access:** Mirror Electron's behavior—do not query the OS keychain at startup unless `meta.active` is set and marked saved, avoiding unnecessary macOS Keychain prompts.
- **Migration note:** Electron's `safeStorage` ciphertext cannot be decrypted by `keyring`; users upgrading from Electron will re-enter saved keys once.

### 3.5 Native Menu & Window Chrome (`menu.rs`, `lib.rs`, `tauri.conf.json`)
Replaces `buildMenu()` and `createWindow()` in `electron/main.ts`:
- **Window config (`tauri.conf.json`):**
  - `width: 1440`, `height: 900`, `minWidth: 960`, `minHeight: 600`, `title: "AISAI"`, `backgroundColor: "#0a1112"`.
  - macOS: `titleBarStyle: "Overlay"`, `hiddenTitle: true` (adjust traffic light inset CSS in `platform-mac` if needed to match `{ x: 16, y: 17 }`).
  - Windows/Linux: `decorations: false` + custom window control buttons in the toolbar (or `decorations: true` if native frame is preferred), and add `data-tauri-drag-region` to the toolbar drag area alongside `-webkit-app-region: drag`.
- **Menu (`menu.rs`):**
  - Build the exact menu structure: macOS `aisai` menu (`About`, `Settings`, `Services`, `Hide`, `Hide Others`, `Unhide`, `Quit`), `File` (`Open Folder`, `Save`, `Export PDF`, `Export HTML`, `Close`/`Quit`), `Edit` (`Undo`, `Redo`, `Cut`, `Copy`, `Paste`, `Paste and Match Style`, `Delete`, `Select All`), `View`, `Window`, `Help` (`Tutorials`, `Keyboard Shortcuts`, `About` on Win/Linux).
  - Embed the `menu.*` translation strings from `electron/src/locales/*.json` (via `include_str!`) so `aisai_set_locale` updates the native menu in-place.
  - Note: Tauri menu accelerators are intercepted natively; for shortcuts handled by the renderer (`app.settings`, `app.shortcuts`, `file.save`, `file.open-folder`, `file.export-pdf`, `edit.undo`, `edit.redo`), either map menu clicks to `aisai://menu` without registering conflicting global accelerators, or route those menu commands cleanly through `onMenuCommand`.

---

## 4. PDF Export Replacement (`pdf.rs`) — Critical Design Decision

Electron's `electron/src/main-process/pdf.ts` renders the report HTML in a hidden sandboxed
Chromium window (`javascript: false`) and calls `webContents.printToPDF()` with:
- `MAX_REPORT_BYTES = 25 MiB`
- `pageSizeFor(locale)` (`Letter` for `en`, `en-US`, `en-CA`, `es-MX`, `fr-CA`, `en-PH`; `A4` otherwise)
- Running header (`aisai security report` + escaped title) and footer (date + `Page X of Y`).

Tauri's OS WebViews (`WKWebView`, `WebView2`, `WebKitGTK`) do not provide a unified cross-platform
headless `printToPDF` API. Choose one of two paths before implementation:

1. **Option A (Recommended for 1-to-1 silent save UX): Move PDF rendering to `aisai-server` (Go)**
   - Add `POST /api/reports/pdf` (or generate in Go from the same report data/HTML).
   - Either use `chromedp` (auto-detecting system Chrome/Edge/Chromium if present) for pixel-identical CSS `@page` output, or a pure-Go/Typst PDF renderer for zero external browser dependency.
   - Tauri's `aisai_export_pdf` command still owns the native Save dialog (`downloads/aisai-<safe>-report.pdf`), writes the PDF bytes, and records the path in `exported_files` for `aisai_show_in_folder`.
2. **Option B (Zero new backend dependencies): Native Print Dialog**
   - Open a locked-down secondary `WebviewWindow` with the sanitized HTML and call `window.print()`.
   - Trade-off: prompts the OS print dialog instead of silently saving to the user-picked path from `showSaveDialog`, and `showInFolder` no longer applies.

---

## 5. Frontend & Security Updates (`frontend/`)

1. **Create `frontend/src/api/tauri-bridge.ts`:**
   - Implement `AisaiBridge` using `@tauri-apps/api/core` (`invoke`) and `@tauri-apps/api/event` (`listen`).
   - Attach `getCurrentWebview().onDragDropEvent` to resolve dropped folder paths cleanly without `webUtils.getPathForFile`.
   - Keep `MockApi` (`electron/src/api/mock.ts`) unchanged for offline/mock mode.
2. **CSP in `index.html` & `tauri.conf.json`:**
   - Keep `default-src 'none'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data: blob:; font-src 'self' data:`.
   - Update `connect-src` for Tauri v2 IPC (`'self' ipc: http://ipc.localhost`).
3. **Navigation & WebView hardening (`lib.rs`):**
   - Implement `on_navigation` on the `WebviewWindow` builder: allow only the app's own local origin (`tauri://localhost` / `http://tauri.localhost` / `http://localhost:5273` in dev) and deny everything else.
   - Deny `on_new_window` / `window.open`.
4. **WebKit / WebKitGTK Compatibility Audit:**
   - Verify `vite.config.ts` `build.target` (support Safari/WebKit 16+ alongside Chrome 128).
   - Test `<dialog>` modals (`settingsDialog.ts`), `:focus-visible` rings, custom scrollbars, CodeMirror 6, and xterm.js on macOS `WKWebView` and Linux `WebKitGTK`.

---

## 6. Auto-Updater, CI/CD, & Testing

### 6.1 Auto-Updater (`updater.rs`)
- Replace `electron-updater` and `electron/src/main-process/macUpdate.ts` with `tauri-plugin-updater`.
- Generate a Tauri signing keypair (`tauri signer generate`); store the private key in GitHub Actions secrets (`TAURI_SIGNING_PRIVATE_KEY`) and the public key in `tauri.conf.json`.
- Keep the 6-hour background check interval, `AISAI_UPDATE_FEED_URL` override, and `UpdateStatus` state machine (`idle`, `checking`, `available`, `downloading`, `ready`, `manual`, `error`).
- **Win over Electron:** Tauri's updater verifies its own cryptographic signature and works on macOS without requiring an Apple Developer ID / Squirrel.Mac.

### 6.2 CI & Release Pipeline (`.github/workflows/release.yml`)
- **macOS:** Keep the `lipo` universal binary build of `aisai-server`, outputting `src-tauri/binaries/aisai-server-universal-apple-darwin` (or per-arch triples `aarch64-apple-darwin` / `x86_64-apple-darwin`).
- **Linux:** Install `libwebkit2gtk-4.1-dev`, `libappindicator3-dev`, `librsvg2-dev`, `patchelf` on `ubuntu-latest` / `ubuntu-24.04-arm`.
- **Windows:** Keep MinGW-w64 for `aisai-server.exe` (`x86_64-pc-windows-msvc` sidecar triple).
- **Packaging:** Replace `run-builder.mjs` with `tauri-apps/tauri-action` to produce `.dmg`, `.AppImage`, `.deb`, `.msi`/`.exe`, and `latest.json` updater metadata, keeping the existing SBOM (`cmd/aisai-sbom`) and `SHA256SUMS.txt` steps.

### 6.3 Test Suite Migration
- **Security tests (`electron/test/security.test.ts`):** Port `ALLOWED_API_PREFIXES`, `..` traversal rejection, `FolderApprovals`, and `openExternal` scheme checks to Rust `#[cfg(test)]` unit tests, and keep a Vitest check verifying `tauri-bridge.ts` exposes the exact 21 `AisaiBridge` members.
- **Unit tests (`electron/test/*.test.ts`):** All 20 non-Electron-specific Vitest suites (highlighting, i18n, problems, shortcuts, etc.) continue running unchanged.
- **E2E tests (`electron/e2e/`):** Playwright's `_electron.launch()` cannot drive Tauri's `WKWebView` on macOS. Split into:
  1. Playwright browser-mode E2E against Vite + stub HTTP/WS bridge for UI flows across all platforms.
  2. `tauri-driver` WebDriver tests on Linux/Windows CI for full-stack native smoke verification.

---

## 7. Phased Execution Sequence

| Phase | Scope | Verification Gate |
| :--- | :--- | :--- |
| **M0 — Scaffold** | Initialize `src-tauri/`, `tauri.conf.json`, `capabilities/default.json`, `tauri-bridge.ts` | `cargo tauri dev` opens the shell in mock mode with zero console errors |
| **M1 — Sidecar & IPC** | `sidecar.rs`, `http_proxy.rs`, `ws_proxy.rs`, `folders.rs` | Live Go backend connects over UDS/TCP; folder picker & drag-drop audit a local repo |
| **M2 — Secrets & Menu** | `secrets.rs` (`keyring`), `menu.rs` (localized + shortcuts), `openExternal` | BYOK & NVD keys persist in OS keychain; menu commands & locale switching work |
| **M3 — PDF Export** | Implement chosen §4 PDF strategy + `showInFolder` allowlist | Exported PDF saves cleanly and opens in Finder/Explorer |
| **M4 — Updater & Chrome** | `updater.rs`, macOS `Overlay` titlebar, Win/Linux controls, WebKit CSS fixes | Clean visual parity across macOS, Windows, and Linux |
| **M5 — Tests & CI** | Rust security unit tests, Playwright split, `release.yml` + `Makefile` targets | All unit tests, E2E checks, and unsigned/signed release builds pass |
| **M6 — Cutover** | Remove `electron/` directory, `electron-builder`, and Node main-process deps | Single Tauri desktop build pipeline |
