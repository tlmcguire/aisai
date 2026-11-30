package server

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/tlmcguire/aisai/internal/config"
	"github.com/tlmcguire/aisai/internal/mcp"
)

func TestMCPActivityRouteServesOnlyPrivateLocalTransport(t *testing.T) {
	workspace := t.TempDir()
	log, err := mcp.OpenActivityLog(workspace)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = log.Close() })
	protocol := mcp.NewServer()
	protocol.SetActivityLog(log)
	protocol.Register(mcp.Tool{Name: "read", Handler: func(context.Context, map[string]any) (string, error) {
		return "private result", nil
	}})
	input := strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"read"}}`)
	if err := protocol.Serve(context.Background(), input, io.Discard); err != nil {
		t.Fatal(err)
	}
	server := New(Options{Config: &config.Config{Workspace: workspace}})
	handler := server.Handler()
	const path = "/api/config/mcp/activity"
	rec, _ := do(t, handler, http.MethodGet, path, "")
	if rec.Code != http.StatusForbidden {
		t.Fatalf("unauthenticated transport received activity: %d %s", rec.Code, rec.Body.String())
	}
	server.EnableMCPActivity()
	for _, header := range []string{"Origin", "Sec-Fetch-Site"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set(header, "https://example.org")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("request with %s got activity: %d %s", header, rec.Code, rec.Body.String())
		}
	}
	rec, _ = do(t, handler, http.MethodGet, path, "")
	if rec.Code != http.StatusOK || rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("native response: %d %s", rec.Code, rec.Body.String())
	}
	var result struct{ Entries []mcp.ToolActivity }
	if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil || len(result.Entries) != 1 || result.Entries[0].Tool != "read" {
		t.Fatalf("native response: %s, err=%v", rec.Body.String(), err)
	}
	if strings.Contains(rec.Body.String(), "private result") {
		t.Fatal("activity API disclosed raw tool output")
	}
}
