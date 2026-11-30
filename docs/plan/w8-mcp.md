# W8 — MCP

**Goal:** expose AISAI's audit to external agents (server) and consume findings from external MCP
servers (client).

**Status:** ✅ Verified. The desktop API imported and deduplicated findings from a local stdio MCP process.
**Depends on:** W2, W4
**Blocks:** —

## Tasks

### Server
- [x] `cmd/aisai-mcp/main.go` — stdio transport
- [x] `internal/mcp/server.go` — tool registry and dispatch
- [x] Expose authenticated loopback Streamable HTTP for non-stdio clients
- [x] Evaluate the current Go MCP SDK (`github.com/modelcontextprotocol/go-sdk`); if immature,
      implement the JSON-RPC stdio transport directly
- [x] Tool surface
  - [x] `scan_package(package, version?)`
  - [x] `get_dependency_graph(auditId)`
  - [x] `list_files(auditId, path?)`
  - [x] `get_source(auditId, path)`
  - [x] `get_ast(auditId, path)`
  - [x] `run_sast(auditId)`
  - [x] `run_llm_scan(auditId, path?)`
  - [x] `list_findings(auditId, filters)`
  - [x] `get_finding(auditId, findingId)`
  - [x] `propose_fix(auditId, findingId)`
  - [x] `apply_patch(auditId, path, patch)`
  - [x] `export_report(auditId, format)`
  - [x] `search_code(auditId, query)`
  - [x] `ask_codebase(auditId, question)` — the chat, exposed as a tool
- [x] Structured tool descriptions (the description is what the calling model reads)
- [x] Tool results are truncated to a bounded size so a response cannot blow up the caller's
      context

### Client
- [x] `internal/mcp/client.go` — connect to external MCP servers (stdio)
- [x] Merge external findings into the canonical `model.Finding` model
- [x] Deduplicate by `(file, start_line, CWE)` against local findings
- [x] Record the contributing tool so the UI can show provenance
- [x] Disabled by default, with explicit opt-in for each audit import

### Security
- [x] **F§5** — MCP servers execute tools, and the input is attacker-controlled source
- [x] The audit workspace is the only reachable path from any tool
- [x] Each dispatched tool call logs declared argument metadata and result size. Argument values stay out of logs.
- [x] `apply_patch` writes only inside the workspace copy
- [x] No tool reaches the network or the user's real filesystem
- [x] Validate imported MCP findings as untrusted data

### Docs
- [x] `docs/MCP.md` — tool reference, configuration, example client session
- [x] Document support for Claude Code, Codex and Cursor in the root README

## Acceptance criteria

- [x] An external MCP client can list the tools and call `scan_package`
- [x] `ask_codebase` returns a cited answer through MCP
- [x] A local MCP server merges findings correctly through the audit API
- [x] A tool result larger than the cap is truncated, not fatal
- [x] Inbound tool calls are visible in the UI activity log under Settings → MCP

## Notes

- Semgrep ships an MCP server exposing findings, triage, fixes, scans, rules, policies, and
  reports. That is the reference pattern for tool surface design.
- No competitor in the "local Python package auditor" space exposes MCP. Combined with the
  local-Ollama posture, this is a natural differentiator for agent-driven use.
- The MCP server must be runnable **headless** — which is why the Go backend is a library first
  and a server second.

### Verified in this pass (2026-11-21)

**Ticked on the strength of:** `cmd/aisai-mcp/main.go`, `internal/mcp/server.go`,
`internal/mcp/tools.go` (+ `server_test.go`, `tools_test.go`), `docs/MCP.md`.

All fourteen tools are registered in `internal/mcp/tools.go` with structured descriptions, and
the JSON-RPC 2.0 stdio transport is implemented directly in `internal/mcp/server.go`
(`initialize`, `notifications/initialized`, `ping`, `tools/list`, `tools/call`; protocol
`2024-11-05`). `internal/mcp/server_test.go` covers the tool listing, in-band tool errors and the
output truncation; `internal/mcp/tools_test.go` covers the workspace confinement of `apply_patch`
and the severity filter.

**Live check:** `scripts/smoke.sh` drives the server over stdio — `initialize` returns protocol
`2024-11-05` and 14 tools are registered.


### Updated verification (2026-11-28)

The stdio client imports findings through a configured local adapter. It
validates output size, paths and finding fields, strips self-reported trust
claims, deduplicates against local findings, and rejects callbacks. The
operator configures the executable once, and each audit requires an explicit
import action. A fixture subprocess, a server route test, and the cited
`ask_codebase` test passed.

The findings rail shows the latest external scanner import. Separate MCP activity in
Settings shows the latest 100 redacted tool completions shared by the desktop and MCP
processes in the same workspace. Tests cover both inbound transports, retention with
concurrent writers, access from a private native transport, and renderer refresh.
On 2026-11-29, `TestScannerImportMergesLocalMCPFindingsThroughAPI` launched a local MCP
fixture process, imported its findings through the audit API, and verified that a repeated
import kept exactly the existing and newly merged findings. Semgrep and OSV adapters were
unavailable for an additional vendor-specific run.
