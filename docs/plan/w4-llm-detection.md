# W4 — LLM Provider & Detection Pipeline

**Goal:** a provider-agnostic LLM client (local Ollama + optional BYOK) driving a two-stage
detect → verify pipeline that produces triage-ready findings with patches.

**Status:** 🔄 in progress — live model repeatability remains to be measured.
**Depends on:** W2
**Blocks:** W5, W6, W8, W9

## Tasks

### Provider interface
- [x] `internal/llm/provider.go` — `Provider` interface
  - [x] `Chat(ctx, ChatRequest) (<-chan StreamChunk, error)`
  - [x] `Complete(ctx, CompletionRequest) (Completion, error)` — structured output
  - [x] `Embed(ctx, []string) ([][]float32, error)` — batched
  - [x] `Models(ctx) ([]Model, error)`
  - [x] `Health(ctx) error`
- [x] `internal/llm/ollama.go` — Ollama implementation
- [x] `internal/llm/openai.go` — OpenAI-compatible implementation (BYOK)
- [x] Select supported providers through config and the switchable provider registry
- [x] Per-provider timeouts, retry with backoff, and a circuit breaker
- [x] **F§3.4** — `num_ctx` set explicitly (default 8192); never rely on the Ollama default of 2048
- [x] `temperature: 0` and a fixed `seed` for reproducibility
- [x] Support the `think` toggle for reasoning-capable models (discover via `/api/show`)

### Ollama specifics (verified against docs)
- [x] `POST /api/chat` with `messages`, `stream`, `options`, `keep_alive`
- [x] `format` accepts a **JSON Schema**, not just `"json"`
- [x] `tools` array for tool calling
- [x] `POST /api/embed` with `input` as a **string or array** — batch chunks
- [x] `POST /api/show` to discover model capabilities
- [x] Health probe: `GET /api/tags`
- [x] Multi-host failover (the legacy app tried `host.containers.internal`, `127.0.0.1`, …)

### Prompting
- [x] Prompt construction in `internal/scan/prompts.go`
- [x] **F§3.1** — real system/user message roles (not `<system>` tags inside a user string)
- [x] **F§3.5** — CWE taxonomy guidance injected
- [x] Select two or three curated Python remediation pairs from `bench/train/` for desktop scans
- [x] **F§3.9** — prompt treats code as data, never instructions (injection defense)
- [x] Rank few-shot pairs by CWE match with the static analyzer's classifications
- [x] Scan prompts carry a version string recorded in finding evidence and SARIF
      (`TestOpenMigratesPromptVersionAndPreservesTriage` covers SQLite persistence).
- [x] Size model requests conservatively and split oversized chunks at line boundaries

### Detection schema
- [x] `internal/llm/schema.go` — JSON Schema for the detection response
- [x] Fields: `cwe_id`, `severity`, `confidence`, `start_line`, `end_line`, `code`,
      `message`, `evidence{source,sink,flow}`, `remediation`, `patch_unified`
- [x] `abstain: true` as a first-class outcome — **F§3.6**
- [x] Schema validated before use; malformed responses are rejected, not guessed at
- [x] Line numbers from the model are **kept** and validated against the chunk
      (the legacy app overwrote them with brittle substring matching — F§3.3)

### Two-stage pipeline
- [x] Stage 1 — **DETECT**: per chunk (not per file), returns candidate findings
- [x] Stage 2 — **VERIFY**: per candidate, "try to disprove this finding"
- [x] Findings that cannot be confirmed are **dropped**, not silently downgraded
- [x] Verification result stored as `Verified` + `VerifierNote` on the finding
- [x] Confidence is recalibrated by the verification outcome
- [x] **F§4.4** — the model stays warm across chunks; no per-file process spawn
- [x] Concurrency-limited worker pool (respect the provider's capacity)
- [x] Cache unchanged desktop scan requests by prompt content, model, settings, and provider revision

- [x] Cancellation propagates to in-flight requests

### Prompt variants
- [x] Separate "is this vulnerable?" and "is this patched?" prompts — they are different
      difficulty tasks (arXiv:2503.17885)
- [x] A whole-file prompt variant kept as a fallback / A-B baseline

### API
- [x] `POST /api/audits/{id}/llm` → run LLM detection over the audit (or one file)
- [x] `GET /api/providers` → list providers and their models
- [x] `POST /api/providers/test` → probe a provider configuration
- [x] Progress streamed as `scan.progress` events (per file)

## Acceptance criteria

- [x] A scan produces findings with CWE, severity, and confidence populated
- [x] A finding's proposed patch is a syntactically valid unified diff (where the model produces one)
- [x] The same package + model + prompt version produces identical findings across runs
      Verified 2026-12-02 on `qwen38-27b-std-q4km-32k` (Rio's llama.cpp server): two uncached runs matched on both live scan
      fixtures. `qwen3-coder-next-80b-a3b` (no-think) did not match across runs, so repeatability is model-specific.
- [x] Oversized chunks split without dropping lines. An indivisible prompt that cannot fit returns a budget error.
- [x] Disabling the provider yields a clear, actionable error, not a crash
- [x] The legacy app's `DISABLE_LLM` behavior is preserved as a first-class config option

## Notes

- **Model choice is a first-class concern.** CASTLE (arXiv:2503.09433) scores Gemma-2-9B at 436
  vs GPT-4o at 954, and notes reasoning models produce far fewer false positives. The default
  local model in the legacy app was `gemma3n:e4b` — a ~4B model. Ship a "recommended models" list
  and show the active model prominently.
- **The verification stage is the highest-value single change.** It is what DeepAudit does with
  PoC execution (minus the sandbox), and it directly targets the >50% false-positive rate on safe
  snippets reported across models in the ICPEC 2025 study.
- The legacy app spawned `llmScan.py` as a subprocess **per file**, each time re-running the
  health check, a ping invoke, and up to 3 retries with 5-second sleeps. For a 300-file package
  that was 300 model initializations. The rewrite keeps one warm client.

### Verified in this pass (2026-11-21)

**Ticked on the strength of:** `internal/llm/provider.go`, `internal/llm/ollama.go`,
`internal/llm/openai.go`, `internal/scan/detect.go`, `internal/scan/prompts.go`,
`internal/audit/llm_scan.go`, `internal/server/server.go`.

The provider interface, the Ollama client (`/api/chat`, `/api/embed`, `/api/show`, `/api/tags`,
multi-host failover, JSON-Schema `format`, `tools`), the OpenAI-compatible BYOK client and the
two-stage detect→verify pipeline are all present and unit-tested
(`internal/llm/ollama_test.go`, `internal/llm/openai_test.go`, `internal/scan/detect_test.go`).
`internal/scan/detect.go` contains `DetectionSchema` and `VerificationSchema`; `abstain` is a
first-class outcome (`"abstained": true`); the model's line numbers are kept and clamped into the
chunk.

**Name changes:** the prompts landed in `internal/scan/prompts.go` and the schemas in
`internal/scan/detect.go`, not in `internal/llm/prompts.go` and `internal/llm/schema.go`.


### Updated verification (2026-11-28)

Ollama and the OpenAI-compatible provider use request timeouts, retry with
backoff, and isolate failing endpoints with circuit breakers. The post-patch
rescan uses a review prompt about the current revision, and the scan API has an
explicit whole-file baseline. Detection drops malformed or incorrectly scoped
unified diffs. Fix proposals retry malformed output once before reporting an error.
The circuit, prompt-variant and patch-validation tests passed.

The detection prompt now distinguishes CWE classes with similar symptoms.
Desktop Python scans select curated remediation excerpts from `bench/train/`.
The static analyzer's CWE matches take priority, then corpus order breaks ties
and supplies defaults. Examples are omitted when they would put the request over
its context budget. Benchmark detectors omit the training examples so the model
is never given excerpts from the benchmark corpus as prompt examples.
`TestDesktopDetectionRanksTrainingExamplesAndKeepsBenchmarksUnprimed` and the
updated prompt golden tests passed. Identical results across independent live
model runs still need measurement.

**What the provider actually does:** `internal/llm/ollama.go` sends `options.num_ctx`,
`options.temperature` and `options.seed` on every request (`TestOllamaSendsExplicitNumCtxAndSeed`),
defaults the seed to `llm.DefaultSeed` (42), and passes the detection schema as `format`.
