package audit

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"
)

const (
	archiveWorkerArg = "--archive-worker"
	archiveDiskFull  = 3
	archiveTimeout   = time.Minute
)

var errArchiveDiskFull = errors.New("archive extraction ran out of disk space")

// RunArchiveWorker handles the private invocation used by the server and MCP
// entry points. It runs before either command loads its configuration.
func RunArchiveWorker(args []string) (handled bool, exitCode int) {
	if len(args) == 0 || args[0] != archiveWorkerArg {
		return false, 0
	}
	if len(args) != 3 {
		fmt.Fprintln(os.Stderr, "archive worker requires an archive and destination")
		return true, 2
	}
	if err := extractTarball(args[1], args[2]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		if isNoSpace(err) {
			return true, archiveDiskFull
		}
		return true, 1
	}
	return true, 0
}

// ExtractArchiveInWorker extracts an archive in a bounded child process.
// The child receives file paths and no application configuration or secrets.
func ExtractArchiveInWorker(ctx context.Context, archive, destination string) error {
	executable, err := os.Executable()
	if err != nil {
		return fmt.Errorf("locate archive worker: %w", err)
	}
	ctx, cancel := context.WithTimeout(ctx, archiveTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, executable, archiveWorkerArg, archive, destination)
	cmd.Env = []string{}
	// Discard stdout. Output captures and bounds stderr for a failed command.
	_, err = cmd.Output()
	if err == nil {
		return nil
	}
	if ctx.Err() != nil {
		return fmt.Errorf("archive worker: %w", ctx.Err())
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		if exit.ExitCode() == archiveDiskFull {
			return errArchiveDiskFull
		}
		return fmt.Errorf("archive worker: %s (%w)", strings.TrimSpace(string(exit.Stderr)), err)
	}
	return fmt.Errorf("start archive worker: %w", err)
}
