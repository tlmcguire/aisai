package audit

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/tlmcguire/aisai/internal/config"
	"github.com/tlmcguire/aisai/internal/model"
)

// A local audit's reachability comes from the copy of the project in the
// workspace: the vulnerable symbol is called from an entry point in one
// advisory's case and only from dead code in another.
func TestProjectReachUsesLocalCopy(t *testing.T) {
	ws := t.TempDir()
	m := NewManager(Deps{Config: &config.Config{Workspace: ws}})
	a := &Audit{ID: "a1", Package: "proj", Root: filepath.Join(ws, "a1")}

	dir := filepath.Join(sandboxDir(a.Root), safeDirName(a.Package, ""))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	src := "import vulnpkg\n\ndef main():\n    vulnpkg.Dangerous()\n\ndef _dead():\n    vulnpkg.Other()\n"
	if err := os.WriteFile(filepath.Join(dir, "app.py"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}

	vuln := model.Package{PURL: "pkg:pypi/vulnpkg@1.0", Name: "vulnpkg", Ecosystem: "PyPI", Version: "1.0"}
	live := model.Advisory{ID: "CVE-LIVE", Package: vuln.PURL, Symbols: []string{"Dangerous"}}
	dead := model.Advisory{ID: "CVE-DEAD", Package: vuln.PURL, Symbols: []string{"Other"}}
	mal := model.Advisory{ID: "MAL-1", Package: vuln.PURL, Kind: "malicious", Symbols: []string{"Dangerous"}}

	got := m.projectReach(a, []model.Package{vuln}, []model.Advisory{live, dead, mal})
	if r := got[reachKey(live)]; r == nil || r.Status != "reachable" {
		t.Errorf("live advisory: got %+v, want reachable", r)
	}
	if r := got[reachKey(dead)]; r == nil || r.Status != "unreachable" {
		t.Errorf("dead advisory: got %+v, want unreachable", r)
	}
	if _, ok := got[reachKey(mal)]; ok {
		t.Errorf("malicious signal must not get a symbol reachability")
	}
}

// Without a copy of the project, no reachability is attached at all.
func TestProjectReachMissingCopyAttachesNothing(t *testing.T) {
	m := NewManager(Deps{Config: &config.Config{Workspace: t.TempDir()}})
	a := &Audit{ID: "a2", Package: "gone", Root: t.TempDir()}
	vuln := model.Package{PURL: "pkg:pypi/x@1", Name: "x", Ecosystem: "PyPI"}
	adv := model.Advisory{ID: "CVE-1", Package: vuln.PURL, Symbols: []string{"f"}}
	if got := m.projectReach(a, []model.Package{vuln}, []model.Advisory{adv}); len(got) != 0 {
		t.Fatalf("want no reach, got %v", got)
	}
}
