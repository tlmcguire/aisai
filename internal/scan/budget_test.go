package scan

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/tlmcguire/aisai/internal/llm"
)

func TestOversizedChunkSplitsWithoutDroppingLines(t *testing.T) {
	provider := &fakeProvider{completions: []*llm.Completion{{JSON: map[string]any{"abstained": true}}}}
	d := NewDetector(provider, "test", 8192)
	chunk := sampleChunk()
	chunk.Content = strings.Repeat("value = 12345\n", 850)
	chunk.EndLine = chunk.StartLine + 849
	if _, err := d.Detect(context.Background(), chunk); !errors.Is(err, ErrContextBudget) || len(provider.requests) != 0 {
		t.Fatalf("oversized request: %v, provider called %d times", err, len(provider.requests))
	}
	if _, err := d.DetectAndVerify(context.Background(), chunk); err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, req := range provider.requests {
		count += strings.Count(req.User, "value = 12345")
	}
	if count != 850 || len(provider.requests) < 2 {
		t.Fatalf("sent %d lines in %d prompts, want 850 lines", count, len(provider.requests))
	}
}
