package mcp

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestHTTPTransportAuthenticationAndAuditScope(t *testing.T) {
	const token = "aisai-test-http-token-00000000000000"
	s := NewServer()
	s.Register(Tool{
		Name:        "read",
		InputSchema: map[string]any{"properties": map[string]any{"audit_id": map[string]any{"type": "string"}}},
		Handler: func(_ context.Context, args map[string]any) (string, error) {
			return "audit " + ArgString(args, "audit_id"), nil
		},
	})
	handler, err := s.HTTPHandler(token)
	if err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		name, method, host, auth, origin, request, body string
		status                                          int
	}{
		{"token required", "POST", "127.0.0.1:8300", "", "", "{}", "", 401},
		{"rebound host", "POST", "unexpected.example", token, "", "{}", "", 403},
		{"browser origin", "POST", "[::1]:8300", token, "https://example.com", "{}", "", 403},
		{"no open stream", "GET", "localhost:8300", token, "", "", "", 405},
		{"initialize", "POST", "localhost:8300", token, "", `{"jsonrpc":"2.0","id":1,"method":"initialize"}`, streamableProtocolVersion, 200},
		{"notification", "POST", "localhost:8300", token, "", `{"jsonrpc":"2.0","method":"notifications/initialized"}`, "", 202},
		{"scope required", "POST", "localhost:8300", token, "", `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"read"}}`, "explicit audit_id", 200},
		{"calls tool", "POST", "localhost:8300", token, "", `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"read","arguments":{"audit_id":"audit-1"}}}`, "audit audit-1", 200},
	} {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(tt.method, "http://"+tt.host+"/mcp", strings.NewReader(tt.request))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Origin", tt.origin)
			req.Header.Set("Authorization", "Bearer "+tt.auth)
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, req)
			if w.Code != tt.status || !strings.Contains(w.Body.String(), tt.body) {
				t.Fatalf("response = %d %s, want %d %q", w.Code, w.Body.String(), tt.status, tt.body)
			}
		})
	}
}
