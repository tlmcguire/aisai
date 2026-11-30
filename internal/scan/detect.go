// Package scan implements the LLM-backed vulnerability detection pipeline.
//
// The pipeline is deliberately two-stage:
//
//	Stage 1 — DETECT:  read a chunk and propose candidate findings.
//	Stage 2 — VERIFY:  try to disprove each candidate.
//
// A candidate that cannot be verified is dropped rather than downgraded.
// This is the single highest-value design decision in the scanner: the
// published research consistently finds that LLM scanners produce far more
// false positives than true positives on safe code, and that "try to
// disprove it" is the mechanism that separates the two.
package scan

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/tlmcguire/aisai/internal/injection"
	"github.com/tlmcguire/aisai/internal/llm"
	"github.com/tlmcguire/aisai/internal/model"
	"github.com/tlmcguire/aisai/internal/patch"
)

// ErrQuarantined is returned when a chunk was withheld from the model
// because its content looks like an attempt to steer the model.
//
// Use errors.Is to detect it.
var ErrQuarantined = errors.New("scan: chunk quarantined")

// QuarantineError reports that a chunk was withheld from the model.
//
// The audited package is attacker-controlled, so a chunk whose content tries
// to steer the model is never sent to it. This is the same quarantine the
// chat path applies: the detection prompt already tells the model to treat
// code as data, but a prompt instruction is a soft defence and a withheld
// chunk is a hard one.
type QuarantineError struct {
	// Chunk is the chunk that was withheld.
	Chunk model.Chunk
	// Pattern is the name of the detector that matched.
	Pattern string
}

// Error implements the error interface.
func (e *QuarantineError) Error() string {
	return fmt.Sprintf("scan: %s withheld from the model (%s)", e.Chunk.File, e.Pattern)
}

// Unwrap makes errors.Is(err, ErrQuarantined) work.
func (e *QuarantineError) Unwrap() error { return ErrQuarantined }

// quarantineChunk reports whether a chunk must be withheld from the model.
func quarantineChunk(chunk model.Chunk) (string, bool) {
	return injection.Detect(chunk.Content + "\n" + chunk.Docstring)
}

// PromptVersion identifies the prompt set. It is recorded on every finding,
// so a change in prompting is visible in the results and a re-scan can be
// compared against an older one.
const PromptVersion = "2026.11.4"

const promptVersionSuffix = "\n\nAISAI prompt version " + PromptVersion + "."

// Tool names used for the detection and verification prompts.
const (
	toolNameDetect  = "report_findings"
	toolNameVerify  = "verify_finding"
	toolNameAbstain = "abstain"
)

// DetectionSchema is the JSON schema the detection model must conform to.
//
// Every field here exists because the product needs it: CWE makes findings
// joinable, severity and confidence make them triageable, and the patch
// makes them actionable.
var DetectionSchema = map[string]any{
	"type": "object",
	"properties": map[string]any{
		"abstained": map[string]any{
			"type":        "boolean",
			"description": "True when the code contains no genuine vulnerability worth reporting.",
		},
		"findings": map[string]any{
			"type": "array",
			"items": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"cwe_id": map[string]any{
						"type":        "string",
						"description": "The CWE identifier, e.g. CWE-798. Use the most specific CWE that applies.",
					},
					"severity": map[string]any{
						"type":        "string",
						"enum":        []string{"critical", "high", "medium", "low"},
						"description": "How serious the issue is if exploited.",
					},
					"confidence": map[string]any{
						"type":        "number",
						"minimum":     0,
						"maximum":     1,
						"description": "Your confidence that this is a real, exploitable issue. Use a low value if you are unsure.",
					},
					"start_line": map[string]any{
						"type":        "integer",
						"description": "1-based line where the problem starts.",
					},
					"end_line": map[string]any{
						"type":        "integer",
						"description": "1-based line where the problem ends.",
					},
					"code_snippet": map[string]any{
						"type":        "string",
						"description": "The offending source lines, verbatim.",
					},
					"message": map[string]any{
						"type":        "string",
						"description": "One sentence describing the vulnerability.",
					},
					"evidence": map[string]any{
						"type": "object",
						"properties": map[string]any{
							"source": map[string]any{"type": "string", "description": "Where untrusted data enters."},
							"sink":   map[string]any{"type": "string", "description": "Where untrusted data is used dangerously."},
							"flow":   map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
						},
					},
					"remediation": map[string]any{
						"type":        "string",
						"description": "How to fix it, in one or two sentences.",
					},
					"patch_unified": map[string]any{
						"type":        "string",
						"description": "A unified diff that fixes the issue. Empty string if you cannot produce a safe patch.",
					},
				},
				"required": []string{
					"cwe_id", "severity", "confidence", "start_line", "end_line",
					"code_snippet", "message", "evidence", "remediation", "patch_unified",
				},
				"additionalProperties": false,
			},
		},
	},
	"required":             []string{"abstained", "findings"},
	"additionalProperties": false,
}

// VerificationSchema is the JSON schema the verification model must conform to.
var VerificationSchema = map[string]any{
	"type": "object",
	"properties": map[string]any{
		"verdict": map[string]any{
			"type":        "string",
			"enum":        []string{"confirmed", "plausible", "false_positive"},
			"description": "confirmed: you can show the flaw is real. plausible: it may be real but you cannot prove it here. false_positive: the claim is wrong.",
		},
		"reason": map[string]any{
			"type":        "string",
			"description": "Why you reached this verdict, referring to specific lines.",
		},
		"confidence": map[string]any{
			"type":    "number",
			"minimum": 0,
			"maximum": 1,
		},
	},
	"required":             []string{"verdict", "reason", "confidence"},
	"additionalProperties": false,
}

// Detector runs detection and verification against an LLM.
type Detector struct {
	provider llm.Provider
	// model resolves the model name on every request, so the model picker
	// can switch models while the server is running.
	model  func() string
	numCtx func() int
	think  bool
	cache  *completionCache
	// FewShot holds optional example pairs used to prime the model.
	FewShot             []Example
	useTrainingExamples bool
	// VerifyFindings enables the second stage. It should be on except in
	// benchmarks that specifically measure a single-pass detector.
	VerifyFindings bool
}

// Example is a labelled code sample used for few-shot prompting.
type Example struct {
	// CWE is the classification of the example.
	CWE string
	// Vulnerable is the vulnerable variant.
	Vulnerable string
	// Patched is the fixed variant.
	Patched string
}

// NewDetector creates a detector that always uses the given model.
func NewDetector(provider llm.Provider, model string, numCtx int) *Detector {
	return newDetector(provider, func() string { return model }, numCtx)
}

// NewDetectorWithModels creates a detector that resolves its model from the
// model set on every request.
//
// The model set is shared with the rest of the server, so picking a
// different detection model in the desktop app takes effect on the next
// chunk without a restart.
func NewDetectorWithModels(provider llm.Provider, models *llm.Models, numCtx int) *Detector {
	if models == nil {
		return newDetector(provider, func() string { return "" }, numCtx)
	}
	detector := newDetector(provider, models.Scan, numCtx)
	detector.cache = &completionCache{}
	detector.numCtx = models.NumCtx
	detector.useTrainingExamples = true
	return detector
}

// newDetector builds a detector around a model resolver.
func newDetector(provider llm.Provider, model func() string, numCtx int) *Detector {
	if numCtx <= 0 {
		numCtx = llm.DefaultNumCtx
	}
	return &Detector{
		provider:       provider,
		model:          model,
		numCtx:         func() int { return numCtx },
		VerifyFindings: true,
	}
}

// modelName returns the model the detector uses right now.
func (d *Detector) modelName() string {
	if d.model == nil {
		return ""
	}
	return d.model()
}

// WithFewShot attaches few-shot examples.
func (d *Detector) WithFewShot(examples []Example) *Detector {
	d.FewShot = examples
	return d
}

// Detect analyses one chunk and returns candidate findings.
//
// It returns an empty slice when the model abstains, when the chunk is
// empty, or when the model returns something that does not conform to the
// schema.
func (d *Detector) Detect(ctx context.Context, chunk model.Chunk) ([]model.Finding, error) {
	return d.detect(ctx, chunk, false)
}

func (d *Detector) detect(ctx context.Context, chunk model.Chunk, patched bool) ([]model.Finding, error) {
	if d.provider == nil {
		return nil, fmt.Errorf("scan: no LLM provider configured")
	}
	if strings.TrimSpace(chunk.Content) == "" {
		return nil, nil
	}

	// A chunk that tries to steer the model never reaches it. The detection
	// prompt tells the model to treat code as data, but withholding the
	// chunk is a guarantee the prompt cannot give.
	if pattern, hit := quarantineChunk(chunk); hit {
		return nil, &QuarantineError{Chunk: chunk, Pattern: pattern}
	}

	numCtx := d.numCtx()
	examples := d.FewShot
	useTrainingExamples := examples == nil && d.useTrainingExamples && len(chunk.Content) < numCtx
	if useTrainingExamples {
		examples = selectTrainingExamples(chunk)
	}
	req := llm.CompletionRequest{
		Model:       d.modelName(),
		System:      detectionSystem(chunk.Language, patched, examples),
		User:        d.detectUserPrompt(chunk),
		Schema:      DetectionSchema,
		NumCtx:      numCtx,
		Temperature: 0,
		Seed:        llm.DefaultSeed,
		Think:       d.think,
	}
	if useTrainingExamples && len(examples) > 0 {
		budgetRequest := req
		budgetRequest.System += promptVersionSuffix
		if errors.Is(checkContextBudget(budgetRequest), ErrContextBudget) {
			req.System = detectionSystem(chunk.Language, patched, nil)
		}
	}

	raw, err := d.complete(ctx, req, "detection")
	if err != nil {
		return nil, err
	}

	findings, err := parseDetection(raw, chunk)
	if err != nil {
		return nil, err
	}
	return findings, nil
}

// Verify checks a candidate finding.
//
// The model is asked to try to disprove it. A finding that is judged a false
// positive is dropped; a finding that cannot be disproved is kept, but its
// confidence is reduced and it is marked as unverified.
func (d *Detector) Verify(ctx context.Context, chunk model.Chunk, f model.Finding) (model.Finding, bool, error) {
	if d.provider == nil {
		return f, false, fmt.Errorf("scan: no LLM provider configured")
	}

	// The verification stage also sends the chunk, so it needs the same
	// quarantine the detection stage has.
	if pattern, hit := quarantineChunk(chunk); hit {
		return f, false, &QuarantineError{Chunk: chunk, Pattern: pattern}
	}

	req := llm.CompletionRequest{
		Model:       d.modelName(),
		System:      d.verifySystemPrompt(),
		User:        d.verifyUserPrompt(chunk, f),
		Schema:      VerificationSchema,
		NumCtx:      d.numCtx(),
		Temperature: 0,
		Seed:        llm.DefaultSeed,
		Think:       d.think,
	}

	raw, err := d.complete(ctx, req, "verification")
	if err != nil {
		return f, false, err
	}

	verdict, _ := raw["verdict"].(string)
	reason, _ := raw["reason"].(string)
	conf, _ := raw["confidence"].(float64)

	switch strings.ToLower(verdict) {
	case "false_positive":
		f.VerifierNote = reason
		f.Verified = false
		return f, false, nil
	case "confirmed":
		f.Verified = true
		f.VerifierNote = reason
		if conf > f.Confidence {
			f.Confidence = conf
		}
		return f, true, nil
	default:
		// "plausible" — keep it, but lower the confidence to reflect that it
		// could not be proven.
		f.Verified = false
		f.VerifierNote = reason
		f.Confidence = f.Confidence * 0.6
		return f, true, nil
	}
}

// complete shares request handling across stages. The cache key includes all
// prompt text and request parameters, as well as the current provider revision.
func (d *Detector) complete(ctx context.Context, req llm.CompletionRequest, stage string) (map[string]any, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	req.System += promptVersionSuffix
	if err := checkContextBudget(req); err != nil {
		return nil, err
	}
	var revision uint64
	switchable, isSwitchable := d.provider.(*llm.Switchable)
	if isSwitchable {
		revision = switchable.Revision()
	}
	var key [32]byte
	if d.cache != nil {
		key = completionKey(req, revision)
		if cached := d.cache.get(key); cached != nil && (!isSwitchable || switchable.Revision() == revision) {
			return cached, nil
		}
	}
	completion, err := d.provider.Complete(ctx, req)
	if err != nil {
		return nil, fmt.Errorf("scan: %s failed: %w", stage, err)
	}
	if completion == nil {
		return nil, fmt.Errorf("scan: %s returned nothing", stage)
	}
	raw := completion.JSON
	if raw == nil {
		if err := json.Unmarshal([]byte(completion.Text), &raw); err != nil {
			return nil, fmt.Errorf("scan: could not parse the %s response: %w", stage, err)
		}
	}
	var cacheable bool
	if stage == "detection" {
		_, hasFindings := raw["findings"].([]any)
		abstained, _ := raw["abstained"].(bool)
		cacheable = hasFindings || abstained
	} else {
		switch raw["verdict"] {
		case "confirmed", "plausible", "false_positive":
			cacheable = true
		}
	}
	if cacheable && d.cache != nil && ctx.Err() == nil && (!isSwitchable || switchable.Revision() == revision) {
		d.cache.store(key, raw)
	}
	return raw, nil
}

// DetectAndVerify runs the full two-stage pipeline over one chunk.
func (d *Detector) DetectAndVerify(ctx context.Context, chunk model.Chunk) ([]model.Finding, error) {
	return d.detectAndVerify(ctx, chunk, false)
}

// DetectAndVerifyPatched reviews the current source after a fix. It asks
// specifically about remaining findings and still requires source evidence.
func (d *Detector) DetectAndVerifyPatched(ctx context.Context, chunk model.Chunk) ([]model.Finding, error) {
	return d.detectAndVerify(ctx, chunk, true)
}

func (d *Detector) detectAndVerify(ctx context.Context, chunk model.Chunk, patched bool) ([]model.Finding, error) {
	candidates, err := d.detect(ctx, chunk, patched)
	if errors.Is(err, ErrContextBudget) {
		minimum := chunk
		minimum.Content = ""
		base := llm.CompletionRequest{
			System: detectionSystem(chunk.Language, patched, d.FewShot) + promptVersionSuffix,
			User:   d.detectUserPrompt(minimum), Schema: DetectionSchema, NumCtx: d.numCtx(),
		}
		if checkContextBudget(base) != nil {
			return nil, err
		}
		if first, second, ok := splitChunk(chunk); ok {
			left, leftErr := d.detectAndVerify(ctx, first, patched)
			right, rightErr := d.detectAndVerify(ctx, second, patched)
			return append(left, right...), errors.Join(leftErr, rightErr)
		}
	}
	if err != nil {
		return nil, err
	}
	if len(candidates) == 0 || !d.VerifyFindings {
		return candidates, nil
	}

	out := make([]model.Finding, 0, len(candidates))
	for _, c := range candidates {
		verified, keep, err := d.Verify(ctx, chunk, c)
		if err != nil {
			// A verification failure must not silently drop the finding;
			// keep it, unverified, so the user can still see it.
			verified.Verified = false
			verified.VerifierNote = "verification failed: " + err.Error()
			out = append(out, verified)
			continue
		}
		if !keep {
			continue
		}
		out = append(out, verified)
	}
	return out, nil
}

// parseDetection converts the model's JSON into findings.
func parseDetection(raw map[string]any, chunk model.Chunk) ([]model.Finding, error) {
	if abstained, ok := raw["abstained"].(bool); ok && abstained {
		return nil, nil
	}
	list, _ := raw["findings"].([]any)
	out := make([]model.Finding, 0, len(list))

	for _, item := range list {
		obj, ok := item.(map[string]any)
		if !ok {
			continue
		}

		cwe, _ := obj["cwe_id"].(string)
		severity, _ := obj["severity"].(string)
		confidence, _ := obj["confidence"].(float64)
		startLine := intFrom(obj["start_line"])
		endLine := intFrom(obj["end_line"])
		snippet, _ := obj["code_snippet"].(string)
		message, _ := obj["message"].(string)
		remediation, _ := obj["remediation"].(string)
		unified, _ := obj["patch_unified"].(string)
		if !validSuggestedDiff(chunk.File, unified) {
			unified = ""
		}

		if strings.TrimSpace(message) == "" {
			continue
		}
		if severity == "" || !model.Severity(severity).Valid() {
			severity = string(model.SeverityMedium)
		}
		if confidence <= 0 || confidence > 1 {
			confidence = 0.5
		}
		if endLine < startLine {
			endLine = startLine
		}

		startLine, endLine = anchorLines(chunk, startLine, endLine, snippet)

		evidence := model.Evidence{PromptVersion: PromptVersion}
		if ev, ok := obj["evidence"].(map[string]any); ok {
			evidence.Source, _ = ev["source"].(string)
			evidence.Sink, _ = ev["sink"].(string)
			if flow, ok := ev["flow"].([]any); ok {
				for _, f := range flow {
					if s, ok := f.(string); ok {
						evidence.Flow = append(evidence.Flow, s)
					}
				}
			}
		}

		f := model.Finding{
			Rule:        "llm:" + strings.ToLower(cwe),
			Tool:        "llm",
			CWE:         strings.ToUpper(cwe),
			Severity:    model.Severity(severity),
			Confidence:  confidence,
			File:        chunk.File,
			StartLine:   startLine,
			EndLine:     endLine,
			Code:        snippet,
			Message:     message,
			Evidence:    evidence,
			Remediation: remediation,
			Patch:       unified,
			State:       model.StateOpen,
		}
		f.ID = model.FindingID(f.File, f.StartLine, f.CWE, f.Rule)
		out = append(out, f)
	}
	return out, nil
}

// validSuggestedDiff checks wire syntax before retaining a suggestion. Audit
// scans also check applicability against the complete source file.
func validSuggestedDiff(file, unified string) bool {
	if strings.TrimSpace(unified) == "" {
		return false
	}
	diffs, err := patch.Parse(unified)
	path := model.RelPath(file)
	if err != nil || len(diffs) != 1 || path == "" ||
		model.RelPath(diffs[0].OldPath) != path || model.RelPath(diffs[0].NewPath) != path {
		return false
	}
	for _, hunk := range diffs[0].Hunks {
		var removed, added, context int
		for _, line := range hunk.Lines {
			switch line[0] {
			case '-':
				removed++
			case '+':
				added++
			case ' ':
				context++
			}
		}
		if added+removed == 0 || hunk.OldLines != removed+context || hunk.NewLines != added+context {
			return false
		}
	}
	return true
}

func intFrom(v any) int {
	switch n := v.(type) {
	case float64:
		return int(n)
	case int:
		return n
	case json.Number:
		i, _ := n.Int64()
		return int(i)
	default:
		return 0
	}
}

// Timeout returns a sensible per-request timeout for a scan step.
func Timeout() time.Duration { return 180 * time.Second }

// anchorLines turns the line numbers a model reported into real file lines.
//
// Models get line numbers wrong in two ways: they count from the top of the
// snippet instead of the file, and they drift by a few lines. The quoted code
// is the reliable anchor, so it is searched for in the chunk first; a number
// that already points at that code is kept. Without a usable quote, a number
// that fits inside the chunk is taken as a snippet-relative one when it lies
// before the chunk, and everything is clamped into the chunk so that a
// hallucinated line never points outside it.
func anchorLines(chunk model.Chunk, start, end int, snippet string) (int, int) {
	if chunk.EndLine <= 0 {
		return start, end
	}
	lines := strings.Split(chunk.Content, "\n")
	lineAt := func(abs int) string {
		i := abs - chunk.StartLine
		if i < 0 || i >= len(lines) {
			return ""
		}
		return strings.TrimSpace(lines[i])
	}

	quote := ""
	quoteLines := 0
	for _, l := range strings.Split(snippet, "\n") {
		if t := strings.TrimSpace(l); t != "" {
			if quote == "" {
				quote = t
			}
			quoteLines++
		}
	}
	if quote != "" {
		if start > 0 && strings.Contains(lineAt(start), quote) {
			// The reported line already shows the quoted code.
		} else {
			found, best := -1, -1
			for i, l := range lines {
				if !strings.Contains(strings.TrimSpace(l), quote) {
					continue
				}
				// Several matches: take the one closest to the reported line.
				dist := abs(chunk.StartLine + i - start)
				if found < 0 || dist < best {
					found, best = i, dist
				}
			}
			if found >= 0 {
				span := end - start
				if span < 0 || span > quoteLines+2 {
					span = quoteLines - 1
				}
				start = chunk.StartLine + found
				end = start + span
			}
		}
	}

	if start > 0 && start < chunk.StartLine && start <= len(lines) {
		// Counted from the top of the snippet.
		shift := chunk.StartLine - 1
		start += shift
		if end > 0 && end < chunk.StartLine {
			end += shift
		}
	}
	if start <= 0 {
		return start, end
	}
	if start < chunk.StartLine {
		start = chunk.StartLine
	}
	if start > chunk.EndLine {
		start = chunk.EndLine
	}
	if end > chunk.EndLine {
		end = chunk.EndLine
	}
	if end < start {
		end = start
	}
	return start, end
}

func abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}
