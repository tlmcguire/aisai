package llm

import (
	"errors"
	"net/http"
	"sync"
	"time"
)

// ErrCircuitOpen is returned when repeated transport failures have paused
// requests to a provider endpoint.
var ErrCircuitOpen = errors.New("llm: provider temporarily unavailable after repeated failures")

const (
	circuitFailures = 3
	circuitCooldown = 15 * time.Second
)

type endpointCircuit struct {
	mu         sync.Mutex
	failures   int
	retryAt    time.Time
	generation uint64
	probing    bool
}

func (c *endpointCircuit) begin(now time.Time) (generation uint64, probe, allowed bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.retryAt.IsZero() {
		return c.generation, false, true
	}
	if now.Before(c.retryAt) || c.probing {
		return 0, false, false
	}
	c.probing = true
	return c.generation, true, true
}

func (c *endpointCircuit) finish(generation uint64, probe bool, now time.Time, failed, canceled bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if generation != c.generation {
		return
	}
	if probe {
		c.probing = false
	}
	if canceled {
		return
	}
	if !failed {
		c.failures = 0
		c.retryAt = time.Time{}
		return
	}
	c.failures++
	if probe || c.failures >= circuitFailures {
		c.retryAt = now.Add(circuitCooldown)
		c.generation++
	}
}

func retryableStatus(status int) bool {
	return status == http.StatusRequestTimeout || status == http.StatusTooManyRequests || status >= 500
}
