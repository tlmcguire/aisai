package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/tlmcguire/aisai/internal/gitsrc"
	"github.com/tlmcguire/aisai/internal/malicious"
)

func TestCompareTaggedArtifactUsesReleaseAndReturnsEvidence(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is required for the tagged-source fixture")
	}
	source, artifact := t.TempDir(), t.TempDir()
	write := func(dir, name, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", source, "-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid"}, args...)...)
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, output)
		}
	}
	run("init", "-q")
	write(source, "module.py", "VERSION = 1\n")
	run("add", "module.py")
	run("commit", "-qm", "release")
	run("tag", "v1.0.0")
	write(source, "module.py", "VERSION = 2\n")
	run("commit", "-qam", "next version")
	write(artifact, "module.py", "VERSION = 1\n")
	write(artifact, "extra.py", "VALUE = 2\n")
	if err := os.Symlink(filepath.Join(source, "module.py"), filepath.Join(artifact, "linked.py")); err != nil && runtime.GOOS != "windows" {
		t.Fatal(err)
	}
	path := filepath.ToSlash(source)
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	cloneURL := (&url.URL{Scheme: "file", Path: path}).String()
	var output bytes.Buffer
	if err := compareTaggedArtifact(context.Background(), &output, artifact,
		gitsrc.Repo{CloneURL: cloneURL, Name: "demo", Ref: "v1.0.0"}, gitsrc.Options{Protocols: "file"}); err != nil {
		t.Fatal(err)
	}
	var report struct {
		Tag     string
		Diff    malicious.DiffReport
		Signals []malicious.Signal
	}
	if err := json.Unmarshal(output.Bytes(), &report); err != nil {
		t.Fatal(err)
	}
	if report.Tag != "v1.0.0" || !slices.Equal(report.Diff.ArtifactOnly, []string{"extra.py"}) ||
		len(report.Diff.Modified) != 0 || len(report.Signals) != 1 || len(report.Signals[0].Evidence) != 1 ||
		report.Signals[0].Evidence[0].File != "extra.py" {
		t.Fatalf("unexpected tagged-source report: %+v", report)
	}
}
