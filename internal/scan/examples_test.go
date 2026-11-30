package scan

import (
	"context"
	"strings"
	"testing"

	"github.com/tlmcguire/aisai/internal/llm"
)

func TestDesktopDetectionRanksTrainingExamplesAndKeepsBenchmarksUnprimed(t *testing.T) {
	provider := &fakeProvider{completions: []*llm.Completion{{JSON: map[string]any{"abstained": true}}}}
	chunk := sampleChunk()
	chunk.Content = "import tempfile\nname = tempfile.mktemp()"
	ctx := context.Background()
	desktop := NewDetectorWithModels(provider, llm.NewModels("", "test", "", 8192, ""), 8192)
	if _, err := desktop.Detect(ctx, chunk); err != nil {
		t.Fatal(err)
	}
	if prompt := provider.requests[0].System; !strings.Contains(prompt, "Example 1 (CWE-377)") || strings.Count(prompt, "--- Example ") != 2 {
		t.Fatalf("expected the matched temporary-file example before the fallback, got:\n%s", prompt)
	}
	benchmark := NewDetector(provider, "test", 8192)
	if _, err := benchmark.Detect(ctx, chunk); err != nil {
		t.Fatal(err)
	}
	if prompt := provider.requests[1].System; strings.Contains(prompt, "--- Example ") || !strings.Contains(prompt, "CWE-863 incorrect authorization") {
		t.Fatalf("expected the taxonomy without training examples, got:\n%s", prompt)
	}
}

func TestDesktopDetectionDropsExamplesBeforeRunningOutOfContext(t *testing.T) {
	provider := &fakeProvider{completions: []*llm.Completion{{JSON: map[string]any{"abstained": true}}}}
	chunk := sampleChunk()
	chunk.Content = "value = 1"
	desktop := NewDetectorWithModels(provider, llm.NewModels("", "test", "", 8192, ""), 8192)
	base := llm.CompletionRequest{
		System: detectionSystem(chunk.Language, false, nil) + promptVersionSuffix,
		User:   desktop.detectUserPrompt(chunk),
		Schema: DetectionSchema,
		NumCtx: 4096,
	}
	for checkContextBudget(base) != nil && base.NumCtx < 8192 {
		base.NumCtx += 32
	}
	desktop.numCtx = func() int { return base.NumCtx }
	if _, err := desktop.Detect(context.Background(), chunk); err != nil {
		t.Fatal(err)
	}
	if len(provider.requests) != 1 || strings.Contains(provider.requests[0].System, "--- Example ") {
		t.Fatal("expected one provider request with the taxonomy and no optional examples")
	}
}
