package gitsrc

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// ErrCommitMismatch identifies a source fetch whose resulting Git object does
// not match the commit named by registry metadata.
var ErrCommitMismatch = errors.New("source commit mismatch")

// ArchiveCommit writes an archive of the exact commit selected by registry
// metadata to target. It never checks out or executes the remote repository.
func ArchiveCommit(ctx context.Context, remote, commit, target string, opts Options) error {
	u, err := url.Parse(remote)
	if opts.Protocols == "" {
		opts.Protocols = "https"
	}
	if err != nil || u.Scheme != opts.Protocols || u.User != nil ||
		u.RawQuery != "" || u.Fragment != "" || (u.Scheme == "https" && u.Hostname() == "") {
		return errors.New("invalid source repository URL")
	}
	if !detachedCommit.MatchString(commit) {
		return errors.New("source metadata must name a full Git commit")
	}
	gitPath, err := exec.LookPath("git")
	if err != nil {
		return ErrNoGit
	}
	if opts.MaxBytes <= 0 {
		opts.MaxBytes = MaxCloneBytes
	}
	if opts.Timeout <= 0 {
		opts.Timeout = CloneTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, opts.Timeout)
	defer cancel()
	scratch, err := os.MkdirTemp(filepath.Dir(target), ".git-source-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(scratch)

	command := func(args ...string) *exec.Cmd {
		settings := []string{"-c", "protocol.allow=never", "-c", "protocol." + opts.Protocols + ".allow=always",
			"-c", "core.hooksPath=" + os.DevNull, "-c", "http.followRedirects=false",
			"-c", "fetch.fsckObjects=true", "-c", "transfer.fsckObjects=true"}
		cmd := exec.CommandContext(ctx, gitPath, append(settings, args...)...)
		cmd.Dir = scratch
		cmd.Env = gitEnv()
		return cmd
	}
	objectFormat := "sha1"
	if len(commit) == 64 {
		objectFormat = "sha256"
	}
	if err := command("init", "--bare", "--template=", "--object-format="+objectFormat).Run(); err != nil {
		return fmt.Errorf("initialize source repository: %w", err)
	}
	fetch := command("fetch", "--depth=1", "--no-tags", "--no-recurse-submodules", "--", remote, commit)
	var stderr limitedBuffer
	fetch.Stderr = &stderr
	if err := fetch.Start(); err != nil {
		return err
	}
	done := make(chan struct{})
	go func() {
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-done:
				return
			case <-ticker.C:
				if dirSize(scratch) > opts.MaxBytes {
					cancel()
					return
				}
			}
		}
	}()
	err = fetch.Wait()
	close(done)
	if dirSize(scratch) > opts.MaxBytes {
		return fmt.Errorf("source repository exceeds the %d byte limit", opts.MaxBytes)
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		return fmt.Errorf("fetch source commit: %s", stderr.summary())
	}
	got, err := command("rev-parse", "--verify", "FETCH_HEAD^{commit}").Output()
	if err != nil || strings.TrimSpace(string(got)) != commit {
		return ErrCommitMismatch
	}

	archive := command("archive", "--format=zip", commit)
	stdout, err := archive.StdoutPipe()
	if err != nil {
		return err
	}
	f, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if err := archive.Start(); err != nil {
		_ = f.Close()
		_ = os.Remove(target)
		return err
	}
	n, copyErr := io.Copy(f, io.LimitReader(stdout, opts.MaxBytes+1))
	if copyErr != nil || n > opts.MaxBytes {
		_ = archive.Process.Kill()
	}
	err = errors.Join(copyErr, f.Close(), archive.Wait())
	if n > opts.MaxBytes {
		err = fmt.Errorf("source archive exceeds the %d byte limit", opts.MaxBytes)
	}
	if err != nil {
		_ = os.Remove(target)
		return err
	}
	return nil
}
