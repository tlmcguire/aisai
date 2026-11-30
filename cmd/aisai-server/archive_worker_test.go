package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tlmcguire/aisai/internal/audit"
)

func TestMain(m *testing.M) {
	if handled, code := audit.RunArchiveWorker(os.Args[1:]); handled {
		os.Exit(code)
	}
	os.Exit(m.Run())
}

func TestArchiveWorkerExtractsAndReportsFailures(t *testing.T) {
	root := t.TempDir()
	archive := filepath.Join(root, "example.tar.gz")
	var compressed bytes.Buffer
	gz := gzip.NewWriter(&compressed)
	tarball := tar.NewWriter(gz)
	const content = "x = 1\n"
	if err := tarball.WriteHeader(&tar.Header{Name: "module.py", Mode: 0o644, Size: int64(len(content))}); err != nil {
		t.Fatal(err)
	}
	if _, err := tarball.Write([]byte(content)); err != nil {
		t.Fatal(err)
	}
	if err := tarball.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(archive, compressed.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	out := t.TempDir()
	if err := audit.ExtractArchiveInWorker(context.Background(), archive, out); err != nil {
		t.Fatal(err)
	}
	if file, err := os.ReadFile(filepath.Join(out, "module.py")); err != nil || string(file) != content {
		t.Fatalf("extracted file: %q, %v", file, err)
	}
	if err := audit.ExtractArchiveInWorker(context.Background(), archive+".missing", out); err == nil ||
		!strings.Contains(err.Error(), "open tarball") {
		t.Fatalf("missing archive: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := audit.ExtractArchiveInWorker(ctx, archive, out); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled extraction: %v", err)
	}
}
