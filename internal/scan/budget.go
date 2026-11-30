package scan

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/tlmcguire/aisai/internal/llm"
	"github.com/tlmcguire/aisai/internal/model"
)

// ErrContextBudget reports that a prompt cannot fit in the requested context.
var ErrContextBudget = errors.New("scan: prompt exceeds the model context budget")

func checkContextBudget(req llm.CompletionRequest) error {
	window := req.NumCtx
	if window <= 0 {
		window = llm.DefaultNumCtx
	}
	schema, err := json.Marshal(req.Schema)
	if err != nil {
		return err
	}
	// Reserve capacity for the answer and template overhead. A byte budget
	// leaves room for punctuation-heavy code and multibyte source.
	reserve := max(256, min(window/5, 2048))
	input := len(req.System) + len(req.User) + len(schema) + 128
	if input > window-reserve {
		return fmt.Errorf("%w: %d bytes of input with a %d-token window", ErrContextBudget, input, window)
	}
	return nil
}

func splitChunk(chunk model.Chunk) (model.Chunk, model.Chunk, bool) {
	midpoint := len(chunk.Content) / 2
	offset := strings.LastIndexByte(chunk.Content[:midpoint], '\n')
	if next := strings.IndexByte(chunk.Content[midpoint:], '\n'); next >= 0 && (offset < 0 || next < midpoint-offset) {
		offset = midpoint + next
	}
	if offset < 0 || offset == len(chunk.Content)-1 {
		return model.Chunk{}, model.Chunk{}, false
	}
	first, second := chunk, chunk
	first.Content = chunk.Content[:offset]
	second.Content = chunk.Content[offset+1:]
	second.StartLine = chunk.StartLine + strings.Count(first.Content, "\n") + 1
	first.EndLine = second.StartLine - 1
	return first, second, true
}
