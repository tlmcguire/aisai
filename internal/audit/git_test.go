package audit

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/tlmcguire/aisai/internal/config"
	"github.com/tlmcguire/aisai/internal/gitsrc"
	"github.com/tlmcguire/aisai/internal/model"
)

func TestGitAuditClonesParsesAndStaysInert(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	src := t.TempDir()
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", src, "-c", "user.name=t", "-c", "user.email=t@t"}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	git("init", "-q")
	writeFile(t, src, "app.py", "import os\nos.system(cmd)\n")
	writeFile(t, src, "node_modules/dep/index.js", "x\n")
	// A hook the clone must not run.
	writeFile(t, src, ".githooks/post-checkout", "#!/bin/sh\ntouch /tmp/aisai-hook-ran\n")
	git("add", "-A")
	git("commit", "-q", "-m", "init")

	m := NewManager(Deps{Config: &config.Config{Workspace: t.TempDir()}, GitProtocols: "file"})
	snap, err := m.CreateRepo(context.Background(), gitsrc.Repo{CloneURL: "file://" + src, Owner: "o", Name: "demo"})
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Run(context.Background(), snap.ID); err != nil {
		t.Fatalf("run: %v", err)
	}
	got, _ := m.Snapshot(snap.ID)
	if got.Status != model.AuditReady || got.Source != "git" {
		t.Fatalf("audit = %+v", got)
	}
	root, _ := m.WorkspaceRoot(snap.ID)
	if _, err := os.Stat(filepath.Join(root, "pkgs", "demo", "app.py")); err != nil {
		t.Errorf("the source file is missing: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "pkgs", "demo", "node_modules")); err == nil {
		t.Error("dependency folders must not be copied")
	}
	if _, err := os.Stat(filepath.Join(root, "pkgs", "demo", ".git")); err == nil {
		t.Error(".git must not be copied")
	}
	if _, err := os.Stat("/tmp/aisai-hook-ran"); err == nil {
		t.Error("a repository hook ran")
	}
}

func TestGitAuditEnumeratesDependenciesLikeLocal(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	src := t.TempDir()
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", src, "-c", "user.name=t", "-c", "user.email=t@t"}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	git("init", "-q")
	writeFile(t, src, "app.py", "import django\n")
	writeFile(t, src, "requirements.txt", "Django==4.2.11\nrequests==2.31.0\n")
	writeFile(t, src, "services/frontend/package.json", `{"name":"ui","dependencies":{"lodash":"4.17.21"}}`)
	writeFile(t, src, "services/frontend/package-lock.json", `{
  "lockfileVersion": 3,
  "packages": {
    "": {"name": "ui", "dependencies": {"lodash": "4.17.21"}},
    "node_modules/lodash": {"version": "4.17.21"}
  }
}`)
	writeFile(t, src, "services/worker/pyproject.toml", "[project]\ndependencies = [\"httpx>=0.27\"]\n")
	writeFile(t, src, "services/frontend/pyproject.toml", "[project]\ndependencies = [\"jinja2>=3\"]\n")
	writeFile(t, src, "services/worker/node_modules/ignored/package.json", `{"dependencies":{"ignored":"1.0.0"}}`)
	git("add", "-A")
	git("commit", "-q", "-m", "init")

	m := NewManager(Deps{Config: &config.Config{Workspace: t.TempDir()}, GitProtocols: "file"})

	gitSnap, err := m.CreateRepo(context.Background(), gitsrc.Repo{CloneURL: "file://" + src, Owner: "o", Name: "defectdojo"})
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Run(context.Background(), gitSnap.ID); err != nil {
		t.Fatalf("git run: %v", err)
	}

	localSnap, err := m.CreateLocal(context.Background(), src)
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Run(context.Background(), localSnap.ID); err != nil {
		t.Fatalf("local run: %v", err)
	}

	gitPkgs, err := m.Packages(context.Background(), gitSnap.ID)
	if err != nil {
		t.Fatal(err)
	}
	localPkgs, err := m.Packages(context.Background(), localSnap.ID)
	if err != nil {
		t.Fatal(err)
	}

	// Exclude the root node (index 0) and compare the enumerated dependencies.
	collectDeps := func(pkgs []model.Package) map[string]bool {
		out := map[string]bool{}
		for _, p := range pkgs[1:] {
			out[string(p.PURL)] = true
		}
		return out
	}
	gotGit := collectDeps(gitPkgs)
	gotLocal := collectDeps(localPkgs)
	want := []string{"pkg:pypi/django@4.2.11", "pkg:pypi/requests@2.31.0", "pkg:npm/lodash@4.17.21", string(model.PackageURLFor("pypi", "httpx", ">=0.27")), string(model.PackageURLFor("pypi", "jinja2", ">=3"))}
	if len(gotGit) != len(want) {
		t.Fatalf("git deps = %v, want %v", gotGit, want)
	}
	for _, id := range want {
		if !gotGit[id] {
			t.Errorf("git audit missing %s", id)
		}
	}
	if len(gotGit) != len(gotLocal) {
		t.Fatalf("git deps (%v) != local deps (%v)", gotGit, gotLocal)
	}
	for purl := range gotLocal {
		if !gotGit[purl] {
			t.Errorf("git audit missing dependency %s found by local audit", purl)
		}
	}
}
