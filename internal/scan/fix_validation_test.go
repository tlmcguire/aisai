package scan

import (
	"context"
	"strings"
	"testing"

	"github.com/tlmcguire/aisai/internal/llm"
	"github.com/tlmcguire/aisai/internal/model"
	"github.com/tlmcguire/aisai/internal/patch"
)

func TestProposeFixRetriesInvalidSyntaxOnce(t *testing.T) {
	const path, original = "pkg/file.py", "total = 1\n"
	damaged := patch.UnifiedDiff(path, original, "total = (\n")
	valid := patch.UnifiedDiff(path, original, "total = 2\n")
	provider := &fakeProvider{completions: []*llm.Completion{
		{JSON: map[string]any{"patch_unified": damaged}},
		{JSON: map[string]any{"patch_unified": valid}},
	}}
	fix, err := ProposeFix(context.Background(), provider, "test", 8192, model.Finding{File: path}, original)
	if err != nil || fix == nil || fix.Unified != valid || len(provider.requests) != 2 {
		t.Fatalf("fix = %+v, %v, requests = %d", fix, err, len(provider.requests))
	}
	if !strings.Contains(provider.requests[1].User, "previous proposal failed validation") {
		t.Fatal("second request did not ask for a repair")
	}
}
