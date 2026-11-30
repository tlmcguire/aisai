package llm

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

type circuitTransport func(*http.Request) (*http.Response, error)

func (f circuitTransport) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func TestEndpointCircuitAllowsOneRecoveryProbe(t *testing.T) {
	now := time.Unix(123, 0)
	circuit := &endpointCircuit{}
	for i := 0; i < circuitFailures; i++ {
		generation, probe, allowed := circuit.begin(now)
		if !allowed || probe {
			t.Fatal("circuit closed before reaching failure threshold")
		}
		circuit.finish(generation, probe, now, true, false)
	}
	if _, _, allowed := circuit.begin(now.Add(time.Second)); allowed {
		t.Fatal("allowed request during cooldown")
	}
	now = now.Add(circuitCooldown)
	generation, probe, allowed := circuit.begin(now)
	if !allowed || !probe {
		t.Fatal("recovery probe was not allowed")
	}
	if _, _, allowed := circuit.begin(now); allowed {
		t.Fatal("allowed simultaneous recovery probes")
	}
	circuit.finish(generation, probe, now, true, true)
	generation, probe, allowed = circuit.begin(now)
	if !allowed || !probe {
		t.Fatal("canceled probe did not release its slot")
	}
	circuit.finish(generation, probe, now, false, false)
	if _, probe, allowed := circuit.begin(now); !allowed || probe {
		t.Fatal("successful probe did not reset the circuit")
	}
}

func TestOpenAICircuitSkipsNetworkAfterRetryableResponses(t *testing.T) {
	provider := NewOpenAICompat(Options{URL: "https://fixture.invalid", Timeout: time.Second})
	calls := 0
	provider.client.Transport = circuitTransport(func(req *http.Request) (*http.Response, error) {
		calls++
		return &http.Response{
			StatusCode: http.StatusTooManyRequests, Status: "429 Too Many Requests",
			Body: io.NopCloser(strings.NewReader("retry later")), Request: req,
		}, nil
	})
	if _, err := provider.do(context.Background(), http.MethodGet, "/models", nil); err == nil || !strings.Contains(err.Error(), "429") {
		t.Fatalf("retriable response error = %v", err)
	}
	if _, err := provider.do(context.Background(), http.MethodGet, "/models", nil); !errors.Is(err, ErrCircuitOpen) {
		t.Fatalf("open circuit error = %v", err)
	}
	if calls != openAIMaxAttempts {
		t.Fatalf("made %d requests, want %d", calls, openAIMaxAttempts)
	}
}

func TestOllamaCircuitKeepsOtherHostsAvailable(t *testing.T) {
	provider := NewOllama(Options{URL: "https://first.invalid,https://second.invalid", Timeout: time.Second})
	for i := 0; i < circuitFailures; i++ {
		generation, probe, _ := provider.circuits[0].begin(time.Now())
		provider.circuits[0].finish(generation, probe, time.Now(), true, false)
	}
	provider.client.Transport = circuitTransport(func(req *http.Request) (*http.Response, error) {
		if req.URL.Hostname() != "second.invalid" {
			t.Fatalf("called open host: %s", req.URL.Hostname())
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("{}")), Request: req}, nil
	})
	if err := provider.Health(context.Background()); err != nil {
		t.Fatalf("healthy fallback host was unavailable: %v", err)
	}
}
