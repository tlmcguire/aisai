package scan

import (
	"container/list"
	"crypto/sha256"
	"encoding/json"
	"sync"

	"github.com/tlmcguire/aisai/internal/llm"
)

const (
	maxCachedCompletions = 256
	maxCompletionBytes   = 64 << 10
)

type cachedCompletion struct {
	key   [32]byte
	value []byte
}

type completionCache struct {
	mu    sync.Mutex
	order list.List
	items map[[32]byte]*list.Element
}

func (c *completionCache) get(key [32]byte) map[string]any {
	c.mu.Lock()
	entry := c.items[key]
	var data []byte
	if entry != nil {
		c.order.MoveToFront(entry)
		data = entry.Value.(cachedCompletion).value
	}
	c.mu.Unlock()

	var result map[string]any
	if data != nil {
		_ = json.Unmarshal(data, &result)
	}
	return result
}

func (c *completionCache) store(key [32]byte, value map[string]any) {
	data, err := json.Marshal(value)
	if err != nil || len(data) > maxCompletionBytes {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if entry := c.items[key]; entry != nil {
		entry.Value = cachedCompletion{key: key, value: data}
		c.order.MoveToFront(entry)
		return
	}
	if c.items == nil {
		c.items = make(map[[32]byte]*list.Element)
	}
	c.items[key] = c.order.PushFront(cachedCompletion{key: key, value: data})
	if c.order.Len() > maxCachedCompletions {
		oldest := c.order.Back()
		delete(c.items, oldest.Value.(cachedCompletion).key)
		c.order.Remove(oldest)
	}
}

func completionKey(req llm.CompletionRequest, revision uint64) [32]byte {
	data, _ := json.Marshal(struct {
		Request  llm.CompletionRequest
		Revision uint64
		Prompt   string
	}{req, revision, PromptVersion})
	return sha256.Sum256(data)
}
