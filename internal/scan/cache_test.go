package scan

import (
	"context"
	"strings"
	"testing"

	"github.com/tlmcguire/aisai/internal/llm"
	"github.com/tlmcguire/aisai/internal/model"
)

func TestDetectionCacheUsesPromptAndProviderRevision(t *testing.T) {
	a := &fakeProvider{completions: []*llm.Completion{{JSON: map[string]any{"abstained": true}}}}
	b := &fakeProvider{completions: []*llm.Completion{{JSON: map[string]any{"abstained": true}}}}
	provider := llm.NewSwitchable(a, "test", "")
	d := NewDetectorWithModels(provider, llm.NewModels("", "test", "", 8192, ""), 8192)
	try := func(chunk model.Chunk) {
		t.Helper()
		if _, err := d.DetectAndVerify(context.Background(), chunk); err != nil {
			t.Fatal(err)
		}
	}
	chunk := sampleChunk()
	try(chunk)
	try(chunk)
	if len(a.requests) != 1 || !strings.Contains(a.requests[0].System, PromptVersion) {
		t.Fatalf("should have used one versioned request, got %d", len(a.requests))
	}
	provider.Set(b, "test", "")
	try(chunk)
	chunk.Content += "\n# The source changed"
	try(chunk)
	if len(b.requests) != 2 {
		t.Fatalf("should have made two new requests, got %d", len(b.requests))
	}
}
