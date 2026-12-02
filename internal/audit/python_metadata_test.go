package audit

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/tlmcguire/aisai/internal/model"
	"github.com/tlmcguire/aisai/internal/registry"
)

type pypiArtifact struct {
	registry.Registry
	file string
}

func (r pypiArtifact) ID() string { return registry.PyPI }

func (r pypiArtifact) Download(_ context.Context, _, version, _ string) (string, string, error) {
	return r.file, version, nil
}

func TestMetadataOnlyPyPIArchiveLeavesNoSourceTree(t *testing.T) {
	for _, format := range []string{"whl", "tar.gz"} {
		t.Run(format, func(t *testing.T) {
			archive := writePythonArchive(t, format, "demo-1.dist-info/METADATA")
			audit := &Audit{Root: t.TempDir(), ecosystem: registry.PyPI}
			manager := NewManager(Deps{Registries: registry.NewSet(pypiArtifact{file: archive})})
			files, size, err := manager.fetchPackage(context.Background(), audit, model.Package{Name: "demo", Version: "1"}, "demo-1")
			if err != nil || len(files) != 0 || size == 0 {
				t.Fatalf("files=%v, size=%d, err=%v", files, size, err)
			}
			if _, err := os.Stat(filepath.Join(sandboxDir(audit.Root), "demo-1")); !os.IsNotExist(err) {
				t.Fatalf("metadata-only package created a source directory: %v", err)
			}
		})
	}
}

func TestPyPIArchiveProbeDefersUnknownEntriesToSafeExtraction(t *testing.T) {
	for _, name := range []string{"demo/__init__.py", "demo/extension.so", "pyproject.toml", "../METADATA"} {
		for _, format := range []string{"whl", "tar.gz"} {
			archive := writePythonArchive(t, format, "demo-1.dist-info/METADATA", name)
			if pythonMetadataOnly(archive) {
				t.Errorf("%s treated %q as metadata-only", format, name)
			}
		}
	}
}

func writePythonArchive(t *testing.T, format string, names ...string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "demo."+format)
	out, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	const data = "metadata"
	if format == "whl" {
		writer := zip.NewWriter(out)
		for _, name := range names {
			file, err := writer.Create(name)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := file.Write([]byte(data)); err != nil {
				t.Fatal(err)
			}
		}
		if err := writer.Close(); err != nil {
			t.Fatal(err)
		}
	} else {
		compressed := gzip.NewWriter(out)
		writer := tar.NewWriter(compressed)
		for _, name := range names {
			if err := writer.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(data))}); err != nil {
				t.Fatal(err)
			}
			if _, err := writer.Write([]byte(data)); err != nil {
				t.Fatal(err)
			}
		}
		if err := writer.Close(); err != nil {
			t.Fatal(err)
		}
		if err := compressed.Close(); err != nil {
			t.Fatal(err)
		}
	}
	if err := out.Close(); err != nil {
		t.Fatal(err)
	}
	return path
}
