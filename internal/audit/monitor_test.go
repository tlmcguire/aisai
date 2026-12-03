package audit

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tlmcguire/aisai/internal/advisory"
	"github.com/tlmcguire/aisai/internal/config"
	"github.com/tlmcguire/aisai/internal/model"
	"github.com/tlmcguire/aisai/internal/registry"
)

// fakeOSV is a stub OSV API whose answers can be changed between checks. It
// counts the requests it receives, so a test can prove that nothing was sent.
type fakeOSV struct {
	srv  *httptest.Server
	mu   sync.Mutex
	vuln map[string][]map[string]any
	fail map[string]bool
	hits int
}

func newFakeOSV(t *testing.T) *fakeOSV {
	t.Helper()
	f := &fakeOSV{vuln: map[string][]map[string]any{}, fail: map[string]bool{}}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// This fake answers one package per request. The client probes the
		// batch endpoint first and falls back on a 404; the probe is not a
		// lookup, so it is not counted.
		if r.URL.Path == "/v1/querybatch" {
			http.NotFound(w, r)
			return
		}
		var req struct {
			Package struct {
				Name string `json:"name"`
			} `json:"package"`
			Version string `json:"version"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		f.mu.Lock()
		defer f.mu.Unlock()
		f.hits++
		if f.fail[req.Package.Name] {
			http.Error(w, "unavailable", http.StatusServiceUnavailable)
			return
		}
		// An answer keyed "name@version" wins over the one keyed by name.
		vulns, ok := f.vuln[req.Package.Name+"@"+req.Version]
		if !ok {
			vulns = f.vuln[req.Package.Name]
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"vulns": vulns})
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeOSV) set(name string, vulns ...map[string]any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.vuln[name] = vulns
	f.fail[name] = false
}

func (f *fakeOSV) setFailing(name string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.fail[name] = true
}

func (f *fakeOSV) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.hits
}

// osvVulnWith builds an OSV record with a severity label.
func osvVulnWith(id, severity string) map[string]any {
	return map[string]any{
		"id":                id,
		"summary":           "fixture " + id,
		"database_specific": map[string]any{"severity": severity},
	}
}

// fakeClock is a clock the test moves by hand.
type fakeClock struct{ t time.Time }

func (c *fakeClock) now() time.Time { return c.t }

func flaskPackage() model.Package {
	return model.Package{PURL: "pkg:pypi/flask@2.0.0", Name: "flask", Version: "2.0.0", Ecosystem: "PyPI", Direct: true}
}

func jinjaPackage() model.Package {
	return model.Package{PURL: "pkg:pypi/jinja2@3.1.6", Name: "jinja2", Version: "3.1.6", Ecosystem: "PyPI"}
}

// newStoredAudit builds a manager holding one audit that has a dependency list
// but no advisory check yet. Its root is a temporary folder, so a download
// would show up there.
func newStoredAudit(t *testing.T, adv *advisory.Client, policy RecheckPolicy, id string, pkgs ...model.Package) (*Manager, string, string) {
	t.Helper()
	m := NewManager(Deps{
		Config:   &config.Config{Workspace: t.TempDir()},
		Advisory: adv,
		Recheck:  policy,
	})
	root := t.TempDir()
	m.audits[id] = &Audit{
		ID:       id,
		Package:  pkgs[0].Name,
		Version:  pkgs[0].Version,
		Root:     root,
		status:   model.AuditReady,
		packages: pkgs,
	}
	return m, id, root
}

// offlineDatabase writes an offline OSV database holding one flask advisory
// that affects 2.0.0.
func offlineDatabase(t *testing.T) string {
	t.Helper()
	root := filepath.Join(t.TempDir(), "osv")
	if err := os.MkdirAll(filepath.Join(root, "PyPI"), 0o755); err != nil {
		t.Fatal(err)
	}
	record := `{"vulns":[{"id":"GHSA-offline-0001","summary":"offline fixture",
		"database_specific":{"severity":"HIGH"},
		"affected":[{"package":{"name":"flask","ecosystem":"PyPI"},
			"ranges":[{"type":"ECOSYSTEM","events":[{"introduced":"0"},{"fixed":"2.2.5"}]}]}]}]}`
	if err := os.WriteFile(filepath.Join(root, "PyPI", "flask.json"), []byte(record), 0o600); err != nil {
		t.Fatal(err)
	}
	return root
}

func TestRecheckReRunsMatchingOnTheStoredListAndReportsNewAdvisories(t *testing.T) {
	osv := newFakeOSV(t)
	osv.set("flask", osvVulnWith("GHSA-1111-aaaa-bbbb", "HIGH"))
	adv := advisory.New(advisory.Options{BaseURL: osv.srv.URL})
	m, id, root := newStoredAudit(t, adv, RecheckPolicy{}, "stored", flaskPackage(), jinjaPackage())
	ctx := context.Background()

	// The first lookup is the baseline: nothing is "new" yet.
	if _, err := m.FetchAdvisories(ctx, id, false); err != nil {
		t.Fatalf("first lookup: %v", err)
	}
	snap, _ := m.Snapshot(id)
	if snap.AdvisoryCheckedAt == nil || snap.AdvisoryDataVersion == "" || snap.AdvisoryMode != "online" {
		t.Fatalf("snapshot lacks the check record: %+v", snap)
	}
	if n := len(m.Notifications()); n != 0 {
		t.Fatalf("first lookup notified %d times, want 0", n)
	}
	pkgs, _ := m.Packages(ctx, id)
	if pkgs[0].Version != "2.0.0" || pkgs[1].Version != "3.1.6" {
		t.Fatalf("stored versions changed: %+v", pkgs)
	}

	// A new advisory is published for flask.
	osv.set("flask", osvVulnWith("GHSA-1111-aaaa-bbbb", "HIGH"), osvVulnWith("GHSA-2222-cccc-dddd", "MEDIUM"))
	before := osv.count()
	res, err := m.Recheck(ctx, id)
	if err != nil {
		t.Fatalf("Recheck: %v", err)
	}
	if got := osv.count() - before; got != 2 {
		t.Errorf("re-check sent %d requests, want one per stored package (2)", got)
	}
	if _, err := os.Stat(filepath.Join(root, "pkgs")); !os.IsNotExist(err) {
		t.Errorf("re-check touched the downloads folder: %v", err)
	}
	if res.First || len(res.Diff.Added) != 1 {
		t.Fatalf("diff = %+v, first=%v; want one added advisory", res.Diff, res.First)
	}
	added := res.Diff.Added[0]
	if added.ID != "GHSA-2222-cccc-dddd" || added.NewSince.IsZero() || !added.NewSince.Equal(res.Check.At) {
		t.Errorf("added advisory = %+v, want it marked new since the check at %v", added, res.Check.At)
	}
	for _, adv := range mustAdvisories(t, m, id) {
		if adv.ID == "GHSA-1111-aaaa-bbbb" && !adv.NewSince.IsZero() {
			t.Errorf("an advisory from the first check is marked new: %+v", adv)
		}
	}

	notes := m.Notifications()
	if len(notes) != 1 {
		t.Fatalf("notifications = %+v, want one", notes)
	}
	n := notes[0]
	if n.AuditID != id || n.AuditName != "flask" || n.AdvisoryID != "GHSA-2222-cccc-dddd" ||
		n.Severity != model.SeverityMedium || !n.Date.Equal(res.Check.At) || n.Read {
		t.Errorf("notification = %+v", n)
	}
	m.MarkNotificationsRead()
	if !m.Notifications()[0].Read {
		t.Errorf("MarkNotificationsRead did not mark the notice")
	}
}

func mustAdvisories(t *testing.T, m *Manager, id string) []model.Advisory {
	t.Helper()
	list, err := m.Advisories(id)
	if err != nil {
		t.Fatalf("Advisories: %v", err)
	}
	return list
}

func TestDiffAndExportShowAddedWithdrawnAndChangedAdvisories(t *testing.T) {
	osv := newFakeOSV(t)
	osv.set("flask", osvVulnWith("GHSA-A", "HIGH"), osvVulnWith("GHSA-B", "MEDIUM"))
	osv.set("jinja2", osvVulnWith("GHSA-J", "LOW"))
	adv := advisory.New(advisory.Options{BaseURL: osv.srv.URL})
	m, id, _ := newStoredAudit(t, adv, RecheckPolicy{}, "diff", flaskPackage(), jinjaPackage())
	ctx := context.Background()
	if _, err := m.FetchAdvisories(ctx, id, false); err != nil {
		t.Fatal(err)
	}

	// GHSA-A changes severity, GHSA-B is withdrawn, GHSA-C is added, and the
	// jinja2 lookup fails: GHSA-J must not be reported as withdrawn.
	osv.set("flask", osvVulnWith("GHSA-A", "CRITICAL"), osvVulnWith("GHSA-C", "LOW"))
	osv.setFailing("jinja2")
	if _, err := m.Recheck(ctx, id); err != nil {
		t.Fatalf("Recheck: %v", err)
	}

	checks, err := m.Checks(id)
	if err != nil || len(checks) != 2 {
		t.Fatalf("checks = %d, err %v; want two dated records", len(checks), err)
	}
	if checks[1].Failed == nil || len(checks[1].Failed) != 1 || checks[1].Failed[0] != "pkg:pypi/jinja2@3.1.6" {
		t.Errorf("second check failed = %v, want the jinja2 lookup", checks[1].Failed)
	}

	raw, err := m.ExportDiff(id, 0, 1)
	if err != nil {
		t.Fatalf("ExportDiff: %v", err)
	}
	var d AdvisoryDiff
	if err := json.Unmarshal(raw, &d); err != nil {
		t.Fatalf("export is not JSON: %v\n%s", err, raw)
	}
	if len(d.Added) != 1 || d.Added[0].ID != "GHSA-C" {
		t.Errorf("added = %+v, want GHSA-C", d.Added)
	}
	if len(d.Withdrawn) != 1 || d.Withdrawn[0].ID != "GHSA-B" {
		t.Errorf("withdrawn = %+v, want GHSA-B only", d.Withdrawn)
	}
	if len(d.Changed) != 1 || d.Changed[0].Before.Severity != model.SeverityHigh || d.Changed[0].After.Severity != model.SeverityCritical {
		t.Errorf("changed = %+v, want GHSA-A from high to critical", d.Changed)
	}
	if d.FromVersion == "" || d.ToVersion == "" || d.From.IsZero() || !d.To.After(d.From) {
		t.Errorf("export lacks the dates or data versions: %+v", d)
	}

	if _, err := m.ExportDiff(id, 0, 5); err == nil {
		t.Errorf("ExportDiff accepted an index out of range")
	}
}

func TestOfflineRecheckReadsTheDatabaseAndSendsNoRequest(t *testing.T) {
	var transport blockedAdvisoryTransport
	adv := advisory.New(advisory.Options{Transport: &transport, OfflineDBPath: offlineDatabase(t)})
	m, id, _ := newStoredAudit(t, adv, RecheckPolicy{MinGap: time.Hour}, "offline", flaskPackage())

	res, err := m.Recheck(context.Background(), id)
	if err != nil {
		t.Fatalf("offline Recheck: %v", err)
	}
	if sent := transport.requests.Load(); sent != 0 {
		t.Fatalf("offline re-check sent %d requests, want 0", sent)
	}
	if res.Check.Mode != "offline" || !strings.HasPrefix(res.Check.DataVersion, "offline:") {
		t.Errorf("check = mode %q version %q; want offline and the database version", res.Check.Mode, res.Check.DataVersion)
	}
	if len(res.Check.Advisories) != 1 || res.Check.Advisories[0].ID != "GHSA-offline-0001" {
		t.Errorf("offline advisories = %+v", res.Check.Advisories)
	}
	if m.AdvisoryMode() != "offline" || m.AdvisoryStatus().Mode != "offline" {
		t.Errorf("status does not say offline: %q", m.AdvisoryMode())
	}
	snap, _ := m.Snapshot(id)
	if snap.AdvisoryMode != "offline" {
		t.Errorf("snapshot advisory mode = %q, want offline", snap.AdvisoryMode)
	}
}

func TestOfflineRecheckWithAMissingDatabaseRefusesWithoutSending(t *testing.T) {
	var transport blockedAdvisoryTransport
	missing := filepath.Join(t.TempDir(), "not-there")
	adv := advisory.New(advisory.Options{Transport: &transport, OfflineDBPath: missing})
	m, id, _ := newStoredAudit(t, adv, RecheckPolicy{}, "missing", flaskPackage())

	_, err := m.Recheck(context.Background(), id)
	if err == nil || !strings.Contains(err.Error(), "offline advisory database") {
		t.Fatalf("Recheck err = %v, want the missing database reported", err)
	}
	if sent := transport.requests.Load(); sent != 0 {
		t.Errorf("sent %d requests while offline", sent)
	}
	checks, _ := m.Checks(id)
	if len(checks) != 0 {
		t.Errorf("a refused re-check left %d records", len(checks))
	}
}

func TestRecheckIsRateLimitedOnTheOnlineSource(t *testing.T) {
	osv := newFakeOSV(t)
	adv := advisory.New(advisory.Options{BaseURL: osv.srv.URL})
	m, id, _ := newStoredAudit(t, adv, RecheckPolicy{MinGap: time.Hour}, "limited", flaskPackage())
	clock := &fakeClock{t: time.Date(2026, 11, 24, 9, 0, 0, 0, time.UTC)}
	m.now = clock.now
	ctx := context.Background()

	if _, err := m.Recheck(ctx, id); err != nil {
		t.Fatalf("first Recheck: %v", err)
	}
	hits := osv.count()
	if _, err := m.Recheck(ctx, id); !errors.Is(err, ErrRateLimited) {
		t.Fatalf("second Recheck err = %v, want ErrRateLimited", err)
	}
	if osv.count() != hits {
		t.Errorf("a refused re-check still sent requests")
	}
	clock.t = clock.t.Add(61 * time.Minute)
	if _, err := m.Recheck(ctx, id); err != nil {
		t.Fatalf("Recheck after the gap: %v", err)
	}
}

func TestScheduledRecheckIsOptInAndRateLimited(t *testing.T) {
	ctx := context.Background()

	// Off by default: a pass sends nothing.
	osv := newFakeOSV(t)
	adv := advisory.New(advisory.Options{BaseURL: osv.srv.URL})
	off, _, _ := newStoredAudit(t, adv, RecheckPolicy{}, "a1", flaskPackage())
	if checked, deferred := off.RunScheduledRechecks(ctx); checked != 0 || deferred != 0 || osv.count() != 0 {
		t.Fatalf("disabled schedule ran: checked %d deferred %d requests %d", checked, deferred, osv.count())
	}

	// Enabled with a gap: one audit per gap, the other is deferred.
	on, _, _ := newStoredAudit(t, adv, RecheckPolicy{Enabled: true, Interval: time.Hour, MinGap: time.Hour}, "a1", flaskPackage())
	on.audits["a2"] = &Audit{ID: "a2", Package: "flask", Root: t.TempDir(), status: model.AuditReady, packages: []model.Package{flaskPackage()}}
	clock := &fakeClock{t: time.Date(2026, 11, 24, 9, 0, 0, 0, time.UTC)}
	on.now = clock.now

	checked, deferred := on.RunScheduledRechecks(ctx)
	if checked != 1 || deferred != 1 {
		t.Fatalf("first pass checked %d deferred %d, want 1 and 1", checked, deferred)
	}
	// The next pass runs after the gap. It goes to the audit that has never
	// been checked, and the other one waits: the rate limit spreads the checks.
	clock.t = clock.t.Add(time.Hour + time.Minute)
	checked, deferred = on.RunScheduledRechecks(ctx)
	if checked != 1 || deferred != 1 {
		t.Fatalf("second pass checked %d deferred %d, want 1 and 1", checked, deferred)
	}
	if c, _ := on.Checks("a2"); len(c) != 1 {
		t.Errorf("second pass did not check the never-checked audit a2")
	}
	clock.t = clock.t.Add(time.Hour + time.Minute)
	// Still one audit per gap: the third pass returns to a1, the least recently
	// checked, and a2 waits again.
	if checked, deferred = on.RunScheduledRechecks(ctx); checked != 1 || deferred != 1 {
		t.Fatalf("third pass checked %d deferred %d, want 1 and 1", checked, deferred)
	}
	if c, _ := on.Checks("a1"); len(c) != 2 {
		t.Errorf("a1 has %d records, want 2 after the third pass", len(c))
	}
}

func TestRecheckPolicyIsOffUnlessConfigured(t *testing.T) {
	if p := RecheckPolicyFor(""); p.Enabled || p.MinGap != DefaultRecheckMinGap {
		t.Errorf("empty interval = %+v, want off with the default gap", p)
	}
	if p := RecheckPolicyFor("not-a-duration"); p.Enabled {
		t.Errorf("invalid interval enabled the schedule: %+v", p)
	}
	if p := RecheckPolicyFor("24h"); !p.Enabled || p.Interval != 24*time.Hour {
		t.Errorf("24h = %+v, want enabled every 24h", p)
	}
	if config.Default().AutoCheckLocal || config.Default().RecheckEvery != "" {
		t.Errorf("defaults turn on a network check")
	}
}

// localProject is a folder whose poetry.lock pins a known-vulnerable flask.
func localProject(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "app.py"), []byte("print('hi')\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	lock := "[[package]]\nname = \"flask\"\nversion = \"2.0.0\"\n\n[metadata]\nlock-version = \"2.0\"\n"
	if err := os.WriteFile(filepath.Join(dir, "poetry.lock"), []byte(lock), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

// openLocal creates and runs a local audit the way opening a project does.
func openLocal(t *testing.T, m *Manager, dir string) string {
	t.Helper()
	snap, err := m.CreateLocal(context.Background(), dir)
	if err != nil {
		t.Fatalf("CreateLocal: %v", err)
	}
	if err := m.Run(context.Background(), snap.ID); err != nil {
		t.Fatalf("Run: %v", err)
	}
	return snap.ID
}

// waitForAdvisories waits for the background check of an audit to land.
func waitForAdvisories(t *testing.T, m *Manager, id string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if fetched, _, _ := m.AdvisoryState(id); fetched {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("the automatic check of %s never ran", id)
}

func TestLocalProjectIsCheckedOnOpenWhenTheSettingIsOn(t *testing.T) {
	osv := newFakeOSV(t)
	osv.set("flask", osvVulnWith("GHSA-local-0001", "HIGH"))
	adv := advisory.New(advisory.Options{BaseURL: osv.srv.URL})
	m := NewManager(Deps{
		Config:         &config.Config{Workspace: t.TempDir()},
		Advisory:       adv,
		AutoCheckLocal: true,
	})

	id := openLocal(t, m, localProject(t))
	waitForAdvisories(t, m, id)

	list := mustAdvisories(t, m, id)
	if len(list) != 1 || list[0].ID != "GHSA-local-0001" {
		t.Fatalf("advisories after opening = %+v, want the flask advisory with no button press", list)
	}
	snap, _ := m.Snapshot(id)
	if snap.AdvisoryCheckedAt == nil || snap.AdvisoryDataVersion == "" {
		t.Errorf("the chip has no check time or data version: %+v", snap)
	}
}

func TestLocalProjectIsNotCheckedOnOpenByDefault(t *testing.T) {
	osv := newFakeOSV(t)
	osv.set("flask", osvVulnWith("GHSA-local-0001", "HIGH"))
	adv := advisory.New(advisory.Options{BaseURL: osv.srv.URL})
	m := NewManager(Deps{Config: &config.Config{Workspace: t.TempDir()}, Advisory: adv})

	id := openLocal(t, m, localProject(t))
	if osv.count() != 0 {
		t.Fatalf("opening a project sent %d requests with the setting off", osv.count())
	}
	if fetched, _, _ := m.AdvisoryState(id); fetched {
		t.Fatalf("the advisories were fetched with the setting off")
	}
}

func TestLocalAutoCheckInOfflineModeSendsNothing(t *testing.T) {
	var transport blockedAdvisoryTransport
	adv := advisory.New(advisory.Options{Transport: &transport, OfflineDBPath: offlineDatabase(t)})
	m := NewManager(Deps{
		Config:         &config.Config{Workspace: t.TempDir()},
		Advisory:       adv,
		AutoCheckLocal: true,
	})

	id := openLocal(t, m, localProject(t))
	waitForAdvisories(t, m, id)
	if sent := transport.requests.Load(); sent != 0 {
		t.Fatalf("offline auto-check attempted %d requests", sent)
	}
	if list := mustAdvisories(t, m, id); len(list) != 1 || list[0].ID != "GHSA-offline-0001" {
		t.Fatalf("offline auto-check returned %+v, want the local Flask advisory", list)
	}
	snap, _ := m.Snapshot(id)
	if snap.AdvisoryMode != "offline" {
		t.Errorf("chip mode = %q, want offline", snap.AdvisoryMode)
	}
}

type blockedAdvisoryTransport struct{ requests atomic.Int32 }

func (t *blockedAdvisoryTransport) RoundTrip(*http.Request) (*http.Response, error) {
	t.requests.Add(1)
	return nil, errors.New("offline advisory check attempted an HTTP request")
}

// The historical tree and the current tree of one audit are checked apart:
// each check is labelled with its tree, a diff never crosses trees, and a check
// of the tree that is not on leaves the audit's own advisory list alone.
func TestRecheckOfTheHistoricalTreeIsLabelledAndKeptApart(t *testing.T) {
	osv := newFakeOSV(t)
	osv.set("left-pad@1.0.0", osvVulnWith("GHSA-old-0001", "HIGH"))
	osv.set("left-pad@1.1.0", osvVulnWith("GHSA-new-0001", "LOW"))
	adv := advisory.New(advisory.Options{BaseURL: osv.srv.URL})
	npm := registry.NewNPM(registry.NPMOptions{BaseURL: npmHistoryServer(t, false).URL})
	m := NewManager(Deps{
		Config:     &config.Config{Workspace: t.TempDir()},
		Registries: registry.NewSet(npm),
		Advisory:   adv,
	})
	id := "historical"
	m.audits[id] = &Audit{
		ID: id, Package: "app", Version: "1.0.0", source: "npm", ecosystem: "npm",
		status: model.AuditReady, Root: t.TempDir(),
		packages: []model.Package{
			{PURL: "pkg:npm/app@1.0.0", Name: "app", Version: "1.0.0", Ecosystem: "npm", Direct: true},
			{PURL: "pkg:npm/left-pad@1.1.0", Name: "left-pad", Version: "1.1.0", Ecosystem: "npm"},
		},
	}
	ctx := context.Background()

	if _, err := m.FetchAdvisories(ctx, id, false); err != nil {
		t.Fatalf("current lookup: %v", err)
	}
	if _, err := m.ResolveHistorical(ctx, id, time.Date(2021, 1, 1, 0, 0, 0, 0, time.UTC)); err != nil {
		t.Fatalf("ResolveHistorical: %v", err)
	}

	// The historical tree is the one on: its check is the baseline of its own
	// tree, labelled as the audited version, and the audit's list follows it.
	hist, err := m.RecheckTree(ctx, id, "historical")
	if err != nil {
		t.Fatalf("historical RecheckTree: %v", err)
	}
	if !hist.First || !strings.HasPrefix(hist.Check.Tree, "historical:") {
		t.Fatalf("historical check = tree %q first=%v; want a first historical record", hist.Check.Tree, hist.First)
	}
	if len(hist.Check.Advisories) != 1 || hist.Check.Advisories[0].ID != "GHSA-old-0001" ||
		hist.Check.Advisories[0].Label != "applies to the audited version" {
		t.Errorf("historical advisories = %+v", hist.Check.Advisories)
	}
	if got := mustAdvisories(t, m, id); len(got) != 1 || got[0].ID != "GHSA-old-0001" {
		t.Errorf("the audit's list = %+v, want the historical advisory", got)
	}

	// The current tree is checked from its stored packages without touching
	// the list the audit shows, and its findings carry the current label.
	cur, err := m.RecheckTree(ctx, id, "current")
	if err != nil {
		t.Fatalf("current RecheckTree: %v", err)
	}
	if cur.Check.Tree != treeCurrent || cur.First || len(cur.Diff.Added) != 0 {
		t.Errorf("current check = tree %q first=%v added=%d; want a comparison with the earlier current record",
			cur.Check.Tree, cur.First, len(cur.Diff.Added))
	}
	if cur.Check.Advisories[0].Label != "applies to the current version of this package" {
		t.Errorf("current label = %q", cur.Check.Advisories[0].Label)
	}
	if got := mustAdvisories(t, m, id); len(got) != 1 || got[0].ID != "GHSA-old-0001" {
		t.Errorf("checking the current tree changed the audit's list: %+v", got)
	}

	// A new current advisory is compared with the earlier current record only,
	// and is notified once: the historical record never counts as a baseline.
	osv.set("left-pad@1.1.0", osvVulnWith("GHSA-new-0001", "LOW"), osvVulnWith("GHSA-new-0002", "HIGH"))
	cur2, err := m.RecheckTree(ctx, id, "current")
	if err != nil {
		t.Fatalf("second current RecheckTree: %v", err)
	}
	if len(cur2.Diff.Added) != 1 || cur2.Diff.Added[0].ID != "GHSA-new-0002" {
		t.Errorf("current diff added = %+v, want GHSA-new-0002", cur2.Diff.Added)
	}
	if notes := m.Notifications(); len(notes) != 1 || notes[0].AdvisoryID != "GHSA-new-0002" {
		t.Errorf("notifications = %+v, want one for GHSA-new-0002", notes)
	}

	// Two checks of different trees cannot be exported as a diff.
	checks, _ := m.Checks(id)
	if _, err := m.ExportDiff(id, 0, 1); err == nil {
		t.Errorf("ExportDiff compared a current check with a historical one")
	}
	if len(checks) < 3 {
		t.Fatalf("got %d records, want at least three", len(checks))
	}
	if _, err := m.ExportDiff(id, 0, len(checks)-1); err != nil {
		t.Errorf("ExportDiff of two current checks: %v", err)
	}

	// With the historical tree cleared, asking for it is refused.
	if err := m.ClearHistorical(id); err != nil {
		t.Fatal(err)
	}
	if _, err := m.RecheckTree(ctx, id, "historical"); !errors.Is(err, ErrNoHistoricalTree) {
		t.Errorf("RecheckTree(historical) after clearing = %v, want ErrNoHistoricalTree", err)
	}
}

func TestOfflineChecksUseConfiguredRiskSnapshots(t *testing.T) {
	const cve = "CVE-2026-1234"
	source := t.TempDir()
	writeFile(t, source, "requirements.txt", "Flask==2.0.0\n")
	root := offlineDatabase(t)
	record := `{"vulns":[{"id":"GHSA-offline-0001","aliases":["CVE-2026-1234"],
		"affected":[{"package":{"name":"flask","ecosystem":"PyPI"},"versions":["2.0.0"]}]}]}`
	writeFile(t, root, "PyPI/flask.json", record)
	snapshots := t.TempDir()
	writeFile(t, snapshots, "epss.json", `{"data":[{"cve":"CVE-2026-1234","epss":"0.872","percentile":"0.991","date":"2026-11-20"}]}`)
	writeFile(t, snapshots, "kev.json", `{"dateReleased":"2026-11-21","vulnerabilities":[{"cveID":"CVE-2026-1234","dateAdded":"2026-10-05"}]}`)
	cfg := &config.Config{
		Workspace:    t.TempDir(),
		EPSSSnapshot: filepath.Join(snapshots, "epss.json"),
		KEVSnapshot:  filepath.Join(snapshots, "kev.json"),
	}
	m := NewManager(Deps{Config: cfg, Advisory: advisory.New(advisory.Options{OfflineDBPath: root})})
	ctx := context.Background()
	a, err := m.CreateLocal(ctx, source)
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Run(ctx, a.ID); err != nil {
		t.Fatal(err)
	}
	recheck, err := m.Recheck(ctx, a.ID)
	if err != nil {
		t.Fatal(err)
	}
	got := recheck.Check.Advisories
	if recheck.Check.Mode != "offline" || len(got) != 1 || got[0].ID != cve {
		t.Fatalf("expected offline advisory %s, got %+v", cve, recheck.Check)
	}
	if got[0].EPSS == nil || got[0].EPSS.Score != 0.872 || got[0].EPSS.Date != "2026-11-20" {
		t.Errorf("EPSS = %+v", got[0].EPSS)
	}
	if got[0].KEV == nil || got[0].KEV.ListedOn != "2026-10-05" {
		t.Errorf("KEV = %+v", got[0].KEV)
	}
}
