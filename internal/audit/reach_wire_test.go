package audit

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tlmcguire/aisai/internal/advisory"
	"github.com/tlmcguire/aisai/internal/config"
	"github.com/tlmcguire/aisai/internal/model"
	"github.com/tlmcguire/aisai/internal/reach"
)

func TestAdvisoryCheckLabelsAllDependenciesEvenWithoutAdvisories(t *testing.T) {
	ws := t.TempDir()
	m := NewManager(Deps{Config: &config.Config{Workspace: ws},
		Advisory: advisory.New(advisory.Options{OfflineDBPath: t.TempDir()}),
	})
	root := model.Package{PURL: "pkg:generic/project", Name: "project", Ecosystem: "local"}
	used := model.Package{PURL: "pkg:npm/aisai-fixture-observed@1.0.0", Name: "aisai-fixture-observed", Version: "1.0.0", Ecosystem: "npm"}
	unused := model.Package{PURL: "pkg:npm/aisai-fixture-unobserved@1.0.0", Name: "aisai-fixture-unobserved", Version: "1.0.0", Ecosystem: "npm"}
	a := &Audit{ID: "imports", Package: "project", Root: filepath.Join(ws, "imports"), source: sourceLocal,
		packages: []model.Package{root, used, unused},
		edges: []model.GraphEdge{
			{Source: root.PURL, Target: used.PURL},
			{Source: root.PURL, Target: unused.PURL},
		},
	}
	m.audits[a.ID] = a
	dir := filepath.Join(sandboxDir(a.Root), safeDirName(a.Package, ""))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "main.js"), []byte("import 'aisai-fixture-observed';\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if all, err := m.FetchAdvisories(ctx, a.ID, false); err != nil || len(all) != 0 {
		t.Fatalf("empty advisory snapshot: %v, %v", all, err)
	}
	graph, err := m.Graph(ctx, a.ID)
	if err != nil {
		t.Fatal(err)
	}
	want := map[model.PURL]string{used.PURL: "imported", unused.PURL: "not-imported"}
	for _, node := range graph.Nodes {
		if node.ID == root.PURL {
			if node.SourceImport != nil {
				t.Errorf("unexpected label on the audited root: %+v", node.SourceImport)
			}
			continue
		}
		if node.SourceImport == nil || node.SourceImport.Status != want[node.ID] {
			t.Errorf("%s: got %+v, want %s", node.ID, node.SourceImport, want[node.ID])
		}
	}
}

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
	root := model.Package{PURL: "pkg:generic/proj", Name: "proj", Ecosystem: "local"}
	live := model.Advisory{ID: "CVE-LIVE", Package: vuln.PURL, Symbols: []string{"Dangerous"}}
	dead := model.Advisory{ID: "CVE-DEAD", Package: vuln.PURL, Symbols: []string{"Other"}}
	mal := model.Advisory{ID: "MAL-1", Package: vuln.PURL, Kind: "malicious", Symbols: []string{"Dangerous"}}

	pkgs := []model.Package{root, vuln}
	edges := []model.GraphEdge{{Source: root.PURL, Target: vuln.PURL}}
	got, _ := m.projectReach(context.Background(), a, pkgs, edges, root.PURL, true, []model.Advisory{live, dead, mal}, reach.Options{})
	if r := got[reachKey(live)]; r == nil || r.Status != "reachable" {
		t.Errorf("live advisory: got %+v, want reachable", r)
	}
	if r := got[reachKey(dead)]; r == nil || r.Status != "unreachable" {
		t.Errorf("dead advisory: got %+v, want unreachable", r)
	}
	if _, ok := got[reachKey(mal)]; ok {
		t.Errorf("malicious signal must not get a symbol reachability")
	}

	got, _ = m.projectReach(context.Background(), a, pkgs, nil, root.PURL, true, []model.Advisory{dead}, reach.Options{})
	if r := got[reachKey(dead)]; r == nil || r.Status != "unknown" {
		t.Errorf("transitive advisory: got %+v, want unknown", r)
	}

	another := vuln
	another.PURL, another.Version = "pkg:pypi/vulnpkg@2.0", "2.0"
	got, _ = m.projectReach(context.Background(), a, append(pkgs, another), edges, root.PURL, true, []model.Advisory{live}, reach.Options{})
	if r := got[reachKey(live)]; r == nil || r.Status != "unknown" {
		t.Errorf("ambiguous import: got %+v, want unknown", r)
	}

	got, _ = m.projectReach(context.Background(), a, pkgs, edges, root.PURL, true, []model.Advisory{live, dead}, reach.Options{MaxDuration: time.Nanosecond})
	for _, advisory := range []model.Advisory{live, dead} {
		if r := got[reachKey(advisory)]; r == nil || r.Status != "unknown" || r.Reason != "analysis time budget exceeded" {
			t.Errorf("budget-exhausted advisory %s: got %+v", advisory.ID, r)
		}
	}

	// An uninspected file could reach a symbol absent from the files read.
	if err := os.WriteFile(filepath.Join(dir, "second.py"), []byte("print('another file')\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	got, _ = m.projectReach(context.Background(), a, pkgs, edges, root.PURL, true, []model.Advisory{dead}, reach.Options{MaxFiles: 1})
	if r := got[reachKey(dead)]; r == nil || r.Status != "unknown" {
		t.Errorf("partial project: got %+v, want unknown", r)
	}
}

func TestProjectReachMissingCopyIsUnknown(t *testing.T) {
	m := NewManager(Deps{Config: &config.Config{Workspace: t.TempDir()}})
	a := &Audit{ID: "a2", Package: "gone", Root: t.TempDir()}
	vuln := model.Package{PURL: "pkg:pypi/x@1", Name: "x", Ecosystem: "PyPI"}
	adv := model.Advisory{ID: "CVE-1", Package: vuln.PURL, Symbols: []string{"f"}}
	got, _ := m.projectReach(context.Background(), a, []model.Package{vuln}, nil, "", true, []model.Advisory{adv}, reach.Options{})
	if r := got[reachKey(adv)]; r == nil || r.Status != "unknown" {
		t.Fatalf("want unknown, got %v", got)
	}
}

func TestProjectReachReportsFileBudgetOnLargeProject(t *testing.T) {
	ws := t.TempDir()
	m := NewManager(Deps{Config: &config.Config{Workspace: ws}})
	a := &Audit{ID: "a3", Package: "large-project", Root: filepath.Join(ws, "a3")}
	dir := filepath.Join(sandboxDir(a.Root), safeDirName(a.Package, ""))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for i := range 300 {
		name := filepath.Join(dir, fmt.Sprintf("module_%03d.py", i))
		if err := os.WriteFile(name, []byte("import library\nlibrary.safe()\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	root := model.Package{PURL: "pkg:generic/large-project", Name: "large-project", Ecosystem: "local"}
	dep := model.Package{PURL: "pkg:pypi/library@1", Name: "library", Ecosystem: "PyPI"}
	adv := model.Advisory{ID: "CVE-LARGE", Package: dep.PURL, Symbols: []string{"Affected"}}
	const duration = time.Second
	started := time.Now()
	results, _ := m.projectReach(context.Background(), a, []model.Package{root, dep},
		[]model.GraphEdge{{Source: root.PURL, Target: dep.PURL}}, root.PURL, true,
		[]model.Advisory{adv}, reach.Options{MaxFiles: 25, MaxDuration: duration})
	result := results[reachKey(adv)]
	if result == nil || result.Status != "unknown" || !strings.Contains(result.Reason, "analysis limit") {
		t.Fatalf("want unknown with a source limit reason, got %+v", result)
	}
	if elapsed := time.Since(started); elapsed > duration {
		t.Fatalf("analysis took %s with a %s budget", elapsed, duration)
	}
}
