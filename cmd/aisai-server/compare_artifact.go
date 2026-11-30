package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"

	"github.com/tlmcguire/aisai/internal/gitsrc"
	"github.com/tlmcguire/aisai/internal/malicious"
)

func compareArtifact(ctx context.Context, output io.Writer, artifact, source, tag string) error {
	if artifact == "" || source == "" || tag == "" {
		return errors.New("--compare-artifact, --source-repo and --source-tag must be supplied together")
	}
	if info, err := os.Lstat(artifact); err != nil || !info.IsDir() {
		return errors.New("the extracted artifact must be an existing directory")
	}
	repo, err := gitsrc.ParseRepo(source)
	if err != nil {
		return err
	}
	if repo.Ref != "" && repo.Ref != tag {
		return errors.New("the repository link and --source-tag name different releases")
	}
	repo.Ref = tag
	return compareTaggedArtifact(ctx, output, artifact, repo, gitsrc.Options{})
}

func compareTaggedArtifact(ctx context.Context, output io.Writer, artifact string, repo gitsrc.Repo, opts gitsrc.Options) error {
	scratch, err := os.MkdirTemp("", "aisai-tagged-source-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(scratch)
	dest := filepath.Join(scratch, "source")
	opts.RequireTag = true
	if err := gitsrc.Clone(ctx, repo, dest, opts); err != nil {
		return err
	}
	diff, signals, err := malicious.CompareArtifactToSource(artifact, dest)
	if err != nil {
		return err
	}
	report := struct {
		Repository string                `json:"repository"`
		Tag        string                `json:"tag"`
		Diff       *malicious.DiffReport `json:"diff"`
		Signals    []malicious.Signal    `json:"signals,omitempty"`
	}{repo.CloneURL, repo.Ref, diff, signals}
	encoder := json.NewEncoder(output)
	encoder.SetIndent("", "  ")
	return encoder.Encode(report)
}
