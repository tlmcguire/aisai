package audit

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/tlmcguire/aisai/internal/model"
)

func mustReadFixture(t *testing.T, parts ...string) string {
	t.Helper()
	p := filepath.Join(append([]string{"testdata", "lockfiles"}, parts...)...)
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("read %s: %v", p, err)
	}
	return string(b)
}

func sortedKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func TestLockfileFixturesYarnClassic(t *testing.T) {
	lockText := mustReadFixture(t, "yarn1", "yarn.lock")
	pkgJSON := mustReadFixture(t, "yarn1", "package.json")
	listJSON := mustReadFixture(t, "yarn1", "list.json")

	declared := parsePackageJSON(pkgJSON)
	got := parseYarnLock(lockText, declared)

	// Parse yarn list --json output to extract every resolved node name@version.
	var list struct {
		Data struct {
			Trees []struct {
				Name     string `json:"name"`
				Children []struct {
					Name   string `json:"name"`
					Shadow bool   `json:"shadow"`
				} `json:"children"`
			} `json:"trees"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(listJSON), &list); err != nil {
		t.Fatalf("parse yarn1 list.json: %v", err)
	}

	wantNodes := map[string]bool{}
	for _, tr := range list.Data.Trees {
		wantNodes[tr.Name] = true
		for _, ch := range tr.Children {
			if !ch.Shadow {
				wantNodes[ch.Name] = true
			}
		}
	}

	gotNodes := map[string]bool{}
	gotEdges := map[string]bool{}
	for _, p := range got {
		gotNodes[p.Name+"@"+p.Version] = true
		for _, d := range p.Deps {
			gotEdges[lockKey("npm", p.Name, p.Version)+"->"+d] = true
		}
	}

	if len(gotNodes) != len(wantNodes) {
		t.Fatalf("yarn1 node count = %d, want %d\ngot:  %v\nwant: %v",
			len(gotNodes), len(wantNodes), sortedKeys(gotNodes), sortedKeys(wantNodes))
	}
	for k := range wantNodes {
		if !gotNodes[k] {
			t.Errorf("yarn1 missing node %s", k)
		}
	}

	// Verify two versions of ms appear as two distinct nodes in the graph.
	root := model.Package{PURL: "pkg:generic/demo", Name: "demo", Ecosystem: "local", Direct: true}
	pkgs, edges, ok := lockedGraph(root, got, "yarn.lock", "package.json")
	if !ok {
		t.Fatal("lockedGraph returned ok=false")
	}
	msVersions := map[string]bool{}
	for _, p := range pkgs {
		if p.Name == "ms" {
			msVersions[p.Version] = true
		}
	}
	if !msVersions["2.0.0"] || !msVersions["2.1.3"] {
		t.Errorf("yarn1 ms versions = %v, want both 2.0.0 and 2.1.3", msVersions)
	}
	// Verify debug@2.6.9 -> ms@2.0.0 edge exists.
	debugPURL := model.PackageURLFor("npm", "debug", "2.6.9")
	ms200PURL := model.PackageURLFor("npm", "ms", "2.0.0")
	hasDebugToMs := false
	for _, e := range edges {
		if e.Source == debugPURL && e.Target == ms200PURL {
			hasDebugToMs = true
		}
	}
	if !hasDebugToMs {
		t.Error("yarn1 missing debug@2.6.9 -> ms@2.0.0 edge")
	}
	_ = gotEdges
}

func TestLockfileFixturesYarnBerry(t *testing.T) {
	lockText := mustReadFixture(t, "yarn-berry", "yarn.lock")
	infoText := mustReadFixture(t, "yarn-berry", "info.jsonl")

	got := parseYarnLock(lockText, nil)

	wantNodes := map[string]bool{}
	wantEdges := map[string]bool{}
	for _, line := range strings.Split(strings.TrimSpace(infoText), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var rec struct {
			Value    string `json:"value"`
			Children struct {
				Version      string `json:"Version"`
				Dependencies []struct {
					Locator string `json:"locator"`
				} `json:"Dependencies"`
			} `json:"children"`
		}
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatalf("parse info.jsonl line: %v", err)
		}
		name, ref := berrySplit(rec.Value)
		if strings.HasPrefix(ref, "workspace:") {
			continue
		}
		ver := rec.Children.Version
		wantNodes[name+"@"+ver] = true
		for _, dep := range rec.Children.Dependencies {
			dn, dref := berrySplit(dep.Locator)
			if i := strings.Index(dref, "#npm:"); i >= 0 {
				dref = dref[i+len("#npm:"):]
			} else {
				dref = strings.TrimPrefix(dref, "npm:")
			}
			wantEdges[name+"@"+ver+"->"+dn+"@"+dref] = true
		}
	}

	gotNodes := map[string]bool{}
	gotEdges := map[string]bool{}
	byKey := map[string]lockPkg{}
	for _, p := range got {
		k := lockKey("npm", p.Name, p.Version)
		byKey[k] = p
		gotNodes[p.Name+"@"+p.Version] = true
	}
	for _, p := range got {
		for _, d := range p.Deps {
			if target, ok := byKey[d]; ok {
				gotEdges[p.Name+"@"+p.Version+"->"+target.Name+"@"+target.Version] = true
			}
		}
	}

	if len(gotNodes) != len(wantNodes) {
		t.Fatalf("yarn-berry node count = %d, want %d\ngot:  %v\nwant: %v",
			len(gotNodes), len(wantNodes), sortedKeys(gotNodes), sortedKeys(wantNodes))
	}
	for k := range wantNodes {
		if !gotNodes[k] {
			t.Errorf("yarn-berry missing node %s", k)
		}
	}
	for e := range wantEdges {
		if !gotEdges[e] {
			t.Errorf("yarn-berry missing edge %s", e)
		}
	}
	if !gotNodes["ms@2.0.0"] || !gotNodes["ms@2.1.3"] {
		t.Error("yarn-berry must keep both ms@2.0.0 and ms@2.1.3")
	}
}

func TestLockfileFixturesPnpm(t *testing.T) {
	type pnpmNode struct {
		Version      string              `json:"version"`
		Dependencies map[string]pnpmNode `json:"dependencies"`
		DevDeps      map[string]pnpmNode `json:"devDependencies"`
	}

	for _, dir := range []string{"pnpm8", "pnpm9"} {
		t.Run(dir, func(t *testing.T) {
			lockText := mustReadFixture(t, dir, "pnpm-lock.yaml")
			lsText := mustReadFixture(t, dir, "ls.json")

			got := parsePnpmLock(lockText)

			var roots []pnpmNode
			if err := json.Unmarshal([]byte(lsText), &roots); err != nil {
				t.Fatalf("parse %s/ls.json: %v", dir, err)
			}

			wantNodes := map[string]bool{}
			wantEdges := map[string]bool{}
			var walk func(parent string, deps map[string]pnpmNode)
			walk = func(parent string, deps map[string]pnpmNode) {
				for name, n := range deps {
					id := name + "@" + n.Version
					wantNodes[id] = true
					if parent != "" {
						wantEdges[parent+"->"+id] = true
					}
					walk(id, n.Dependencies)
				}
			}
			for _, r := range roots {
				walk("", r.Dependencies)
				walk("", r.DevDeps)
			}

			gotNodes := map[string]bool{}
			gotEdges := map[string]bool{}
			byKey := map[string]lockPkg{}
			for _, p := range got {
				byKey[lockKey("npm", p.Name, p.Version)] = p
				gotNodes[p.Name+"@"+p.Version] = true
			}
			for _, p := range got {
				for _, d := range p.Deps {
					if target, ok := byKey[d]; ok {
						gotEdges[p.Name+"@"+p.Version+"->"+target.Name+"@"+target.Version] = true
					}
				}
			}

			if len(gotNodes) != len(wantNodes) {
				t.Fatalf("%s node count = %d, want %d\ngot:  %v\nwant: %v",
					dir, len(gotNodes), len(wantNodes), sortedKeys(gotNodes), sortedKeys(wantNodes))
			}
			for k := range wantNodes {
				if !gotNodes[k] {
					t.Errorf("%s missing node %s", dir, k)
				}
			}
			for e := range wantEdges {
				if !gotEdges[e] {
					t.Errorf("%s missing edge %s", dir, e)
				}
			}
			if !gotNodes["ms@2.0.0"] || !gotNodes["ms@2.1.3"] {
				t.Errorf("%s must keep both ms@2.0.0 and ms@2.1.3", dir)
			}
		})
	}
}

func TestLockfileFixturesUv(t *testing.T) {
	lockText := mustReadFixture(t, "uv", "uv.lock")
	treeText := mustReadFixture(t, "uv", "tree.txt")

	got := parseUvLock(lockText)

	// Parse uv tree output into nodes and parent->child edges.
	wantNodes := map[string]bool{}
	wantEdges := map[string]bool{}
	type stackEntry struct {
		depth int
		id    string
	}
	var stack []stackEntry
	for i, raw := range strings.Split(strings.TrimSpace(treeText), "\n") {
		if i == 0 {
			// Root package line: "demo v0.1.0"
			continue
		}
		// Count tree indentation prefix before the package name.
		trimmed := strings.TrimLeft(raw, "│├└─ ")
		depth := len(raw) - len(trimmed)
		fields := strings.Fields(trimmed)
		if len(fields) < 2 {
			continue
		}
		name := fields[0]
		ver := strings.TrimPrefix(fields[1], "v")
		id := name + "@" + ver
		wantNodes[id] = true
		for len(stack) > 0 && stack[len(stack)-1].depth >= depth {
			stack = stack[:len(stack)-1]
		}
		if len(stack) > 0 {
			wantEdges[stack[len(stack)-1].id+"->"+id] = true
		}
		stack = append(stack, stackEntry{depth: depth, id: id})
	}

	gotNodes := map[string]bool{}
	gotEdges := map[string]bool{}
	byKey := map[string]lockPkg{}
	for _, p := range got {
		byKey[lockKey("pypi", p.Name, p.Version)] = p
		gotNodes[pyName(p.Name)+"@"+p.Version] = true
	}
	for _, p := range got {
		for _, d := range p.Deps {
			if target, ok := byKey[d]; ok {
				gotEdges[pyName(p.Name)+"@"+p.Version+"->"+pyName(target.Name)+"@"+target.Version] = true
			}
		}
	}

	// uv.lock is universal (cross-platform and multi-Python-version), so it
	// contains every package/version from tree.txt plus platform/version-marker
	// entries (e.g. colorama on Windows, tomli/exceptiongroup on Python <3.11,
	// and alternate urllib3/pluggy/iniconfig versions).
	if len(gotNodes) < len(wantNodes) {
		t.Fatalf("uv node count = %d, want at least %d\ngot:  %v\nwant: %v",
			len(gotNodes), len(wantNodes), sortedKeys(gotNodes), sortedKeys(wantNodes))
	}
	for k := range wantNodes {
		if !gotNodes[k] {
			t.Errorf("uv missing node %s", k)
		}
	}
	for e := range wantEdges {
		if !gotEdges[e] {
			t.Errorf("uv missing edge %s", e)
		}
	}
	// Verify cross-platform marker package and multi-version nodes are kept.
	if !gotNodes["colorama@0.4.6"] {
		t.Error("uv missing platform-marker package colorama@0.4.6")
	}
	if !gotNodes["urllib3@2.6.3"] || !gotNodes["urllib3@2.8.0"] {
		t.Error("uv must keep both urllib3@2.6.3 and urllib3@2.8.0")
	}
}
