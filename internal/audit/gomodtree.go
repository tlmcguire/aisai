package audit

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/tlmcguire/aisai/internal/model"
)

// goModGraphTimeout bounds the `go mod graph` call. The first run of a
// module can download module metadata from the proxy, so it is allowed a
// full minute.
const goModGraphTimeout = 60 * time.Second

// goModTree runs `go mod graph` in dir and parses its "parent version child
// version" lines into edges of the module graph. It is best-effort: every
// failure — no go on the path, a broken module, the proxy unreachable —
// returns ok=false and the caller keeps the synthesized graph.
//
// The command reads the module cache outside the project and is told to use
// the public module proxy, so the graph never queries anything other than
// the module proxy, and it never writes into the project.
//
// The returned edges carry the provenance of a go.mod tree: every one is
// recorded in the manifest, so Kind is "manifest" and From is "go.mod".
// parent is the module path of the project itself, and rootPURL is the PURL
// of the project's root node in the audit's graph: the project's own module
// is reduced to that node, not to a package of its own.
func goModTree(ctx context.Context, dir, parent string, rootPURL model.PURL) (edges []model.GraphEdge, ok bool) {
	goBin, err := exec.LookPath("go")
	if err != nil {
		return nil, false
	}
	cctx, cancel := context.WithTimeout(ctx, goModGraphTimeout)
	defer cancel()
	cmd := exec.CommandContext(cctx, goBin, "mod", "graph")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GOFLAGS=-mod=mod",
		"GOPROXY=https://proxy.golang.org,direct",
		"GOSUMDB=off",
	)
	out, err := cmd.Output()
	if err != nil {
		return nil, false
	}
	return parseGoModGraph(string(out), parent, rootPURL), true
}

// parseGoModGraph turns the lines of `go mod graph` into graph edges. A line
// is "parent@version child@version"; a reference without a version is a
// module requirement that `go mod graph` left unexpanded, and it is kept as
// the name only. Edges that repeat are collapsed.
func parseGoModGraph(out, parent string, rootPURL model.PURL) []model.GraphEdge {
	var edges []model.GraphEdge
	seen := map[string]bool{}
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		from := modRef(fields[0], parent, rootPURL)
		to := modRef(fields[1], parent, rootPURL)
		if from == "" || to == "" {
			continue
		}
		key := string(from) + "->" + string(to)
		if seen[key] {
			continue
		}
		seen[key] = true
		edges = append(edges, model.GraphEdge{Source: from, Target: to, Kind: "manifest", From: "go.mod"})
	}
	return edges
}

// modRef reduces a `go mod graph` module reference ("path@v1.2.3" or the
// bare "path") to a PURL. The project's own module is the audit's root node.
func modRef(ref, parent string, rootPURL model.PURL) model.PURL {
	path, version, _ := strings.Cut(ref, "@")
	if path == parent {
		return rootPURL
	}
	return model.PackageURLFor("go", path, version)
}

// goModGraph builds the graph of a project whose only lockfile is a go.mod:
// every required module is a node with its pinned version, an edge from the
// project to each direct requirement (recorded in the manifest), and — for
// every indirect requirement — a synthesized edge from the project, because
// go.mod records no tree at all.
//
// When `go mod graph` succeeds the caller replaces the synthesized root
// edges with the real parent→child edges of the module graph; the direct
// edges stay, and the indirect ones are dropped in favor of their real
// parents.
func goModGraph(root model.Package, locked []lockPkg) ([]model.Package, []model.GraphEdge) {
	pkgs := []model.Package{root}
	var edges []model.GraphEdge
	seen := map[model.PURL]bool{root.PURL: true}
	for _, l := range locked {
		p := model.PackageURLFor(l.Ecosystem, l.Name, l.Version)
		if seen[p] {
			continue
		}
		seen[p] = true
		pkgs = append(pkgs, model.Package{
			PURL:       p,
			Name:       l.Name,
			Version:    l.Version,
			Ecosystem:  l.Ecosystem,
			Direct:     l.Direct,
			Source:     l.Source,
			Resolution: "lockfile",
		})
		if l.Direct {
			edges = append(edges, model.GraphEdge{Source: root.PURL, Target: p, Kind: "manifest", From: "go.mod"})
		} else {
			// go.mod records no tree: the project is what pulls the
			// indirect requirement in, until the module graph says
			// otherwise.
			edges = append(edges, model.GraphEdge{Source: root.PURL, Target: p, Kind: "inferred", From: "go.mod"})
		}
	}
	return pkgs, edges
}

// replaceSynthesizedRootEdges replaces the synthesized root→dependency
// edges of a go.mod-only graph with the real edges of the module graph.
// Every synthesized edge (Kind "inferred" from the root) is dropped; the
// real edges are appended. A package that the module graph places below
// another module no longer hangs off the root.
func replaceSynthesizedRootEdges(synthesized, real []model.GraphEdge) []model.GraphEdge {
	var out []model.GraphEdge
	for _, e := range synthesized {
		if e.Kind == "inferred" {
			continue
		}
		out = append(out, e)
	}
	out = append(out, real...)
	return out
}

// goModulePath reads the module path from the go.mod in dir.
func goModulePath(dir string) string {
	data, err := os.ReadFile(dir + "/go.mod")
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "module ") {
			return strings.TrimSpace(line[len("module "):])
		}
	}
	return ""
}

// lockfileProvenance names the lockfile the locked packages came from. The
// first lockfile read wins: a project with several lockfiles reports the
// one its graph is mostly built from, which is the first one the reader
// found.
func lockfileProvenance(locked []lockPkg) string {
	for _, p := range locked {
		switch p.Ecosystem {
		case "cargo":
			return "Cargo.lock"
		case "npm":
			return "package-lock.json"
		case "pypi":
			return "poetry.lock"
		}
	}
	return ""
}

// hasPipfileLock reports whether any locked package came from a Pipfile.lock.
// Pipfile.lock packages are pypi but carry no tree, so the graph needs the
// deps.dev enrichment pass to connect them.
func hasPipfileLock(locked []lockPkg) bool {
	for _, p := range locked {
		if p.Ecosystem == "pypi" && p.Source == "" && !p.Direct {
			return true
		}
	}
	return false
}

// hasGoModLock reports whether any locked package came from a go.mod.
func hasGoModLock(locked []lockPkg) bool {
	for _, p := range locked {
		if p.Ecosystem == "go" {
			return true
		}
	}
	return false
}

// hasRealLockfile reports whether any locked package came from a lockfile
// that records a tree — anything other than a go.mod pin.
func hasRealLockfile(locked []lockPkg) bool {
	for _, p := range locked {
		if p.Ecosystem != "go" {
			return true
		}
	}
	return false
}

// manifestForManifests names the first manifest found, or "" when none was.
func manifestForManifests(manifests []string) string {
	if len(manifests) == 0 {
		return ""
	}
	return manifests[0]
}
