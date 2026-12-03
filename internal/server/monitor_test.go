package server

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tlmcguire/aisai/internal/advisory"
	"github.com/tlmcguire/aisai/internal/audit"
	"github.com/tlmcguire/aisai/internal/config"
	"github.com/tlmcguire/aisai/internal/model"
)

type monitorTransport func(*http.Request) (*http.Response, error)

func (f monitorTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestOfflineRecheckRoutesKeepHistoryAndNotifyInApp(t *testing.T) {
	var externalRequests atomic.Int32
	transport := monitorTransport(func(r *http.Request) (*http.Response, error) {
		externalRequests.Add(1)
		return nil, fmt.Errorf("unexpected external request to %s", r.URL.Host)
	})
	db := t.TempDir()
	if err := os.Mkdir(filepath.Join(db, "PyPI"), 0o700); err != nil {
		t.Fatal(err)
	}
	writeOSV := func(records string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(db, "PyPI", "flask.json"), []byte(`{"vulns":[`+records+`]}`), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	vuln := func(id string) string {
		return fmt.Sprintf(`{"id":%q,"affected":[{"package":{"name":"flask","ecosystem":"PyPI"},"versions":["2.0.0"]}]}`, id)
	}
	const first, second = "CVE-2026-10101", "CVE-2026-10102"
	writeOSV(vuln(first))

	project := t.TempDir()
	if err := os.WriteFile(filepath.Join(project, "requirements.txt"), []byte("Flask==2.0.0\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{Workspace: t.TempDir()}
	srv := New(Options{Config: cfg})
	mgr := audit.NewManager(audit.Deps{
		Config:   cfg,
		Advisory: advisory.New(advisory.Options{OfflineDBPath: db, Transport: transport}),
		Emit:     srv.Hub().Broadcast,
	})
	srv.SetManager(mgr)
	ctx := context.Background()
	a, err := mgr.CreateLocal(ctx, project)
	if err != nil {
		t.Fatal(err)
	}
	if err := mgr.Run(ctx, a.ID); err != nil {
		t.Fatal(err)
	}

	events := make(chan model.Event, 2)
	srv.Hub().SetDesktopOutput(func(event model.Event) {
		if event.Type == model.EventAdvisories {
			events <- event
		}
	})
	h := srv.Handler()
	base := "/api/audits/" + a.ID + "/advisories"
	recheck := func() {
		t.Helper()
		response, _ := do(t, h, http.MethodPost, base+"/recheck", "")
		if response.Code != http.StatusAccepted {
			t.Fatalf("recheck status %d: %s", response.Code, response.Body.String())
		}
		select {
		case ev := <-events:
			if ev.Error != "" || ev.AuditID != a.ID {
				t.Fatalf("unexpected recheck result: %+v", ev)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("did not receive the advisory completion event")
		}
	}

	recheck()
	writeOSV(vuln(first) + "," + vuln(second))
	recheck()
	history, _ := do(t, h, http.MethodGet, base+"/checks", "")
	if history.Code != http.StatusOK || strings.Count(history.Body.String(), `"mode":"offline"`) != 2 {
		t.Fatalf("expected two offline checks: %s", history.Body.String())
	}
	diff, _ := do(t, h, http.MethodGet, base+"/diff?from=0&to=1", "")
	if diff.Code != http.StatusOK || !strings.Contains(diff.Body.String(), second) {
		t.Fatalf("expected an added advisory: %s", diff.Body.String())
	}
	notes, _ := do(t, h, http.MethodGet, "/api/advisories/notifications", "")
	if notes.Code != http.StatusOK || !strings.Contains(notes.Body.String(), second) || strings.Contains(notes.Body.String(), `"read":true`) {
		t.Fatalf("expected an unread in-app notice: %s", notes.Body.String())
	}
	marked, _ := do(t, h, http.MethodPost, "/api/advisories/notifications/read", "")
	notes, _ = do(t, h, http.MethodGet, "/api/advisories/notifications", "")
	if marked.Code != http.StatusNoContent || !strings.Contains(notes.Body.String(), `"read":true`) {
		t.Fatalf("expected a read in-app notice: %s", notes.Body.String())
	}
	if n := externalRequests.Load(); n != 0 {
		t.Fatalf("offline checks or notices dispatched %d HTTP requests", n)
	}
}

// A lookup that cannot reach its source must not read as a clean result.
func TestAdvisoriesResponseNamesFailedLookups(t *testing.T) {
	transport := monitorTransport(func(r *http.Request) (*http.Response, error) {
		return nil, fmt.Errorf("network unreachable")
	})
	project := t.TempDir()
	if err := os.WriteFile(filepath.Join(project, "requirements.txt"), []byte("Flask==2.0.0\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{Workspace: t.TempDir()}
	srv := New(Options{Config: cfg})
	mgr := audit.NewManager(audit.Deps{
		Config:   cfg,
		Advisory: advisory.New(advisory.Options{Transport: transport, Timeout: time.Second}),
		Emit:     srv.Hub().Broadcast,
	})
	srv.SetManager(mgr)
	ctx := context.Background()
	a, err := mgr.CreateLocal(ctx, project)
	if err != nil {
		t.Fatal(err)
	}
	if err := mgr.Run(ctx, a.ID); err != nil {
		t.Fatal(err)
	}
	response, body := do(t, srv.Handler(), http.MethodPost, "/api/audits/"+a.ID+"/advisories", "")
	if response.Code != http.StatusOK {
		t.Fatalf("status %d: %s", response.Code, body)
	}
	payload := body
	failed, _ := payload["failed"].([]any)
	if payload["complete"] != false || len(failed) != 1 || failed[0] != "pkg:pypi/flask@2.0.0" {
		t.Fatalf("expected the failed lookup to be reported: %v", payload)
	}
}
