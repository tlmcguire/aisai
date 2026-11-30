package mcp

import (
	"context"
	"errors"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestToolActivityRecordsRedactedCallsFromBothTransports(t *testing.T) {
	ctx := context.Background()
	workspace := filepath.Join(t.TempDir(), "activity # data")
	if err := os.Mkdir(workspace, 0o700); err != nil {
		t.Fatal(err)
	}
	if entries, err := RecentToolActivity(ctx, workspace); err != nil || len(entries) != 0 {
		t.Fatalf("empty workspace: entries=%+v err=%v", entries, err)
	}
	log, err := OpenActivityLog(workspace)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = log.Close() })
	s := NewServer()
	s.SetActivityLog(log)
	s.Register(Tool{Name: "read", Handler: func(_ context.Context, args map[string]any) (string, error) {
		if ArgString(args, "query") == "private-input" {
			return "private-output", nil
		}
		return "", errors.New("private-error")
	}})
	response := serve(t, s, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"read","arguments":{"query":"private-input"}}}`)
	if got := toolResultText(t, response[0]); got != "private-output" {
		t.Fatalf("tool result = %q", got)
	}
	const token = "test-activity-token-000000000000000"
	handler, err := s.HTTPHandler(token)
	if err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest("POST", "http://localhost/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"read"}}`))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, request)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"isError":true`) {
		t.Fatalf("MCP HTTP response %d %s", w.Code, w.Body.String())
	}
	entries, err := RecentToolActivity(ctx, workspace)
	if err != nil || len(entries) != 2 {
		t.Fatalf("expected two invocations: entries=%+v err=%v", entries, err)
	}
	for i, want := range []ToolActivity{
		{Tool: "read", OK: false, ResultBytes: len("private-error")},
		{Tool: "read", OK: true, ResultBytes: len("private-output")},
	} {
		if entries[i].At.IsZero() || entries[i].Tool != want.Tool || entries[i].OK != want.OK || entries[i].ResultBytes != want.ResultBytes {
			t.Fatalf("entry %d = %+v, want %+v", i, entries[i], want)
		}
	}
	contents, err := os.ReadFile(filepath.Join(workspace, "mcp-activity.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(contents), "private-") {
		t.Fatal("activity database contains raw tool data")
	}
}

func TestToolActivityRetentionAcrossWriters(t *testing.T) {
	ctx := context.Background()
	workspace := t.TempDir()
	writers := make([]*ActivityLog, 2)
	for i := range writers {
		log, err := OpenActivityLog(workspace)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = log.Close() })
		writers[i] = log
	}
	var group sync.WaitGroup
	for _, log := range writers {
		group.Go(func() {
			for range activityLimit {
				if err := log.record(ctx, ToolActivity{At: time.Now(), Tool: "read", OK: true}); err != nil {
					t.Errorf("record: %v", err)
					return
				}
			}
		})
	}
	group.Wait()
	if err := writers[0].record(ctx, ToolActivity{At: time.Now(), Tool: "last", OK: true}); err != nil {
		t.Fatal(err)
	}
	entries, err := RecentToolActivity(ctx, workspace)
	if err != nil || len(entries) != activityLimit || entries[0].Tool != "last" {
		t.Fatalf("latest %d entries = %d, err=%v", activityLimit, len(entries), err)
	}
	var count int
	if err := writers[0].db.QueryRow(`SELECT COUNT(*) FROM tool_calls`).Scan(&count); err != nil || count != activityLimit {
		t.Fatalf("retained %d rows, err=%v", count, err)
	}
}
