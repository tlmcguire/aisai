# W17 — Monitoring, re-checking and local projects

**Goal:** keep audits current. New advisories and new malicious-package reports should reach
existing audits, and a local project should be checked without a manual click.

**Status:** ✅ Complete. The offline notification flow has fixture coverage.
**Depends on:** W13 (historical trees), W15 (advisory sources)
**Blocks:** —

## Current state (verified 2026-11-23, from the root README)

- For a downloaded package, the vulnerable-dependency check runs once after the pull.
- For a local project, the check runs only when the user presses *Check for vulnerabilities*,
  because the locked names and versions are sent to osv.dev.
- Stored audits are not re-checked when a new advisory is published.

## Tasks

### Automatic check for local projects
- [x] Settings option: run the dependency check automatically when a local project is opened *(Settings toggle, config key `autoCheckLocal`, or `AISAI_AUTO_CHECK_LOCAL`)*
- [x] Default off, because the check sends package names and versions to osv.dev; the Settings
      description names the data sent.
- [x] Offline mode (W7 offline DB) never sends anything, regardless of this setting
- [x] The project chip shows the last advisory check time, with the data version in its tooltip.

### Re-checking stored audits
- [x] A stored audit keeps its dependency list with exact versions and the advisory data version *(the check record names the data version)*
      it was checked against
- [x] A "re-check" action re-runs advisory matching on the stored list without re-downloading *(the dependency pane’s Check again action calls `Manager.RecheckTree` through the API)*
- [x] Opt-in background re-check on a schedule, with a rate limit on the advisory source *(`recheckEvery` is off by default; the server uses a one-minute gap)*
- [x] A new advisory that matches a stored package is recorded as "new since <date>" in the
      audit, and the user is notified in the app

### Using historical resolution
- [x] A re-check can run against the historical tree from W13 as well as the current one, so the
      user can see advisories that applied at the audit's date *(`Manager.RecheckTree("historical")`, test TestRecheckOfTheHistoricalTreeIsLabelledAndKeptApart)*
- [x] Label each finding in the re-check as `applies to the audited version` or
      `applies to the current version of this package`  *(each finding carries its tree label; same test)*

### Notifications
- [x] In-app notification list with the audit name, the advisory ID, the severity and the date *(Advisory notifications in the dependency pane)*
- [x] Keep notification delivery inside the app. The offline re-check regression asserts zero outbound HTTP requests and tests local event and read-state delivery.


### Export and history
- [x] Each re-check is kept as a dated record so the user can compare two checks
- [x] Export shows the difference between two checks: added, withdrawn and changed advisories *(JSON via the advisory diff API)*

## Acceptance criteria

- [x] With automatic check on, opening a local project with a known-vulnerable lockfile entry
      shows the advisory without a button press
- [x] A stored audit, re-checked after a new fixture advisory is added, reports that advisory as
      new with its date
- [x] With offline mode on, no re-check sends a request, and the status says the data is offline

## Notes

- Opt-in matters here. The app's privacy story is that code never leaves the machine. Automatic
  checks send only names and versions, and the user should be able to see and turn that off.
- The root README "Local projects" section needs a line describing the automatic setting when it
  lands.

- 2026-11-26: The API serves re-check history, diffs and notifications. The dependency pane shows
  unread notices and dates. `TestOfflineRecheckRoutesKeepHistoryAndNotifyInApp` verifies the
  history, diff, notice delivery, and mark-read flow using local OSV snapshots.
