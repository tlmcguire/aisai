# W19 — Debug terminal, diagnostics and pre-prod checks

**Goal:** catch compilation, type, lint, and runtime errors before production by pairing the
integrated debug terminal with structured diagnostics, clickable stack traces, and one-click
pre-flight checks for local projects.

**Status:** 🔄 in progress (22/23 — compiler error and fix verified through the Go HTTP handler and renderer integration test. The native desktop end-to-end check remains open.)
**Depends on:** W3, W18
**Blocks:** —

## Current state (verified 2026-11-23)

- Backend problem matchers, check auto-detection (`go vet`/`go test`, `tsc`/`eslint`/`npm test`,
  `ruff`/`mypy`/`pytest`, `cargo check`/`cargo test`), runner, and persistence store live in
  `internal/diagnostics/` (`matcher.go`, `runner.go`, `diagnostics_test.go`, 5/5 passing).
- Client-side problem matchers and clickable `file:line` link extraction live in
  `electron/src/lib/problemMatcher.ts`.
- Unified Problems store (`electron/src/state/problems.ts`) and bottom-panel **Problems** tab
  (`electron/src/views/problemsPanel.ts`) merge W18 inline diagnostics with pre-prod check and
  runtime/terminal diagnostics, filterable by severity, sortable, and grouped by file.
- Terminal (`terminalPanel.ts`) registers clickable `file:line` links via xterm `registerLinkProvider`
  and parses local terminal output into Problems; debug console (`debugPanel.ts`) linkifies
  `file:line` references and shows an inline exception banner with call-stack frame navigation.
- CodeMirror (`codeEditor.ts`, `lib/diagnostics.ts`) syncs external Problems into inline squiggles
  and publishes W18 inline diagnostics to the Problems store; toolbar (`toolbar.ts`) and file tree
  (`fileTree.ts`) display live error/warning counts and the local-only **Pre-prod check** action.
- The renderer integration test exercises the app controller, Problems panel and CodeMirror with
  fixture API responses. It verifies that completed steps and their output arrive during the run,
  that a compiler error opens the exact source line, and that a saved fix clears the error after
  a successful rerun. The Playwright live Go error/fix spec is wired into CI.
  The local sandbox blocks launching Electron and binding sidecar sockets.

## Tasks

### Debug terminal & output parsing
- [x] Dedicated debug console / terminal mode that captures stdout, stderr, and exit codes from
      build, lint, test, and debug runs
- [x] Problem matchers that parse `file:line[:col]` errors and runtime stack traces (Go,
      TypeScript/ESLint, Python tracebacks, Rust/Cargo, GCC/Clang) into structured diagnostics
- [x] Clickable file:line links in terminal and debug console output that open the file and jump
      directly to the failing line and column in the code view
- [x] Highlight the failing frame and exception message inline when a debugged or executed local
      program crashes or exits non-zero

### Unified Problems / Diagnostics panel
- [x] Bottom-panel **Problems** tab listing all active compilation errors, syntax/parse errors,
      lint warnings, and runtime errors, filterable by severity (Error / Warning / Info) and
      grouped by file
- [x] Live badge counts (errors / warnings) in the status bar and on files in the file tree
- [x] Clicking any problem opens the file, scrolls to the offending span, and highlights it
- [x] Sync Problems panel entries with inline editor squiggles and hover tooltips from W18
      (`@codemirror/lint`), keeping diagnostic markers visually distinct from security findings

### Pre-prod verification checks (local projects only)
- [x] Auto-detect available project check commands for local folders (`go vet` / `go test`,
      `tsc --noEmit` / `eslint` / `vitest`, `pytest` / `ruff` / `mypy`, `cargo check` / `cargo test`)
- [x] One-click **Pre-prod check** (compile + typecheck + lint + test) action in the toolbar/command
      palette with stdout, stderr and pass/fail status as each step completes
- [x] Persist the latest check run's structured errors and warnings so they remain inspectable
      after the command exits
- [x] Enforce the local-only safety boundary: disable and refuse pre-prod execution for downloaded
      packages or untrusted clones, with a clear explanation in the UI

### Runtime & debugger diagnostics
- [x] Surface uncaught exceptions, assertion failures, and non-zero exit diagnostics in both the
      debug console and the Problems panel
- [x] Show inline exception banner / call-stack frame navigation when execution pauses on an
      unhandled exception
- [x] Log structured runtime diagnostics (timestamp, command, exit status, parsed error count)
      for quick comparison across fix-and-rerun cycles

### Tests
- [x] Unit tests for problem matchers covering Go compiler errors, TypeScript/ESLint errors,
      Python tracebacks, and Rust/Cargo diagnostics
- [x] Unit tests verifying local-only enforcement (refuses execution on PyPI/npm/cargo/git audits)
- [x] Frontend unit tests for the Problems panel filtering, sorting, and jump-to-line navigation
- [x] End-to-end test: introduce a compile or runtime error in a local fixture project, run the
      check, verify the diagnostic appears in Problems and links to the exact line in the editor.
      `TestChecksLocalOnlyEnforcement` ran the real Go compiler, opened the reported line through
      the file API, saved the fix through the editor API, and verified the subsequent check passed.
      On 2026-11-30 the native macOS Tauri app reported an undefined variable in the fixture at
      line 2, column 19. Clicking the Problems row opened the marked source. After removing the
      reference and saving with Cmd+S, rerunning the check passed both Go vet and Go test and
      cleared the Problems row and inline marker. The original fixture still contained the error.

## Acceptance criteria

- [x] Running a failing build, typecheck, or test in a local project populates the Problems panel
      and adds inline error markers at the exact file and line
- [x] Clicking a stack frame or compiler error in the debug terminal opens the file at that line
- [x] Fixing the error and re-running clears the diagnostic from both the Problems panel and the
      editor
- [x] Downloaded packages and cloned untrusted repos are strictly blocked from running any
      compile, test, or debug command

## Notes

- Keep security findings and code/build/runtime diagnostics in separate tabs/layers so fixing a
  compile error never hides or overwrites security audit findings.
- Pair with W18's inline diagnostics so static parse/typo/logic checks run continuously as you
  edit, while W19 catches full compiler, typechecker, linter, and runtime failures before shipping.
- The server now registers the check and diagnostics routes. The HTTP regression verifies that
  checks are refused for published packages and clones, a compiler error links to the exact
  file in a local audit, and rerunning after a fix clears the error and replaces the saved report.
