package audit

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"io"
	"os"
	"path"
	"strings"
)

const (
	maxMetadataProbeBytes   = 16 << 20
	maxMetadataProbeEntries = 1024
)

// pythonMetadataOnly identifies archives we can retain as graph nodes without
// writing a source tree. Unknown files, native extensions and executable
// packaging inputs follow the normal safe extraction path.
func pythonMetadataOnly(archive string) bool {
	file, err := os.Open(archive)
	if err != nil {
		return false
	}
	defer file.Close()

	lower := strings.ToLower(archive)
	switch {
	case strings.HasSuffix(lower, ".zip"), strings.HasSuffix(lower, ".whl"):
		info, err := file.Stat()
		if err != nil {
			return false
		}
		zipped, err := zip.NewReader(file, info.Size())
		return err == nil && zipContainsOnlyMetadata(zipped)
	case strings.HasSuffix(lower, ".tgz"), strings.HasSuffix(lower, ".tar.gz"):
		zipped, err := gzip.NewReader(file)
		if err != nil {
			return false
		}
		defer zipped.Close()
		return tarContainsOnlyMetadata(zipped)
	case strings.HasSuffix(lower, ".tar"):
		return tarContainsOnlyMetadata(file)
	default:
		return false
	}
}

func zipContainsOnlyMetadata(archive *zip.Reader) bool {
	if len(archive.File) > maxMetadataProbeEntries {
		return false
	}
	foundMetadata := false
	remaining := uint64(maxMetadataProbeBytes)
	for _, entry := range archive.File {
		if !portableArchivePath(entry.Name) {
			return false
		}
		info := entry.FileInfo()
		if info.IsDir() {
			continue
		}
		if !info.Mode().IsRegular() || !isDistributionMetadata(entry.Name) || entry.UncompressedSize64 > remaining {
			return false
		}
		content, err := entry.Open()
		if err != nil {
			return false
		}
		size, err := io.Copy(io.Discard, io.LimitReader(content, int64(remaining)+1))
		content.Close()
		if err != nil || uint64(size) != entry.UncompressedSize64 {
			return false
		}
		remaining -= uint64(size)
		foundMetadata = true
	}
	return foundMetadata
}

func tarContainsOnlyMetadata(stream io.Reader) bool {
	limited := &io.LimitedReader{R: stream, N: maxMetadataProbeBytes}
	archive := tar.NewReader(limited)
	foundMetadata := false
	for entries := 0; entries <= maxMetadataProbeEntries; entries++ {
		entry, err := archive.Next()
		if err == io.EOF {
			// Read through the compression trailer as well.
			_, err = io.Copy(io.Discard, limited)
			return err == nil && limited.N > 0 && foundMetadata
		}
		if err != nil || !portableArchivePath(entry.Name) {
			return false
		}
		switch entry.Typeflag {
		case tar.TypeDir:
		case tar.TypeReg, tar.TypeRegA:
			if !isDistributionMetadata(entry.Name) {
				return false
			}
			foundMetadata = true
		default:
			return false
		}
	}
	return false
}

func portableArchivePath(name string) bool {
	if name == "" || path.IsAbs(name) || strings.ContainsAny(name, "\\:") {
		return false
	}
	for part := range strings.SplitSeq(name, "/") {
		if part == ".." {
			return false
		}
	}
	return true
}

func isDistributionMetadata(name string) bool {
	base := strings.ToLower(path.Base(name))
	switch base {
	case "pkg-info":
		return true
	case "metadata", "wheel", "record", "top_level.txt", "dependency_links.txt", "requires.txt", "sources.txt":
		dir := strings.ToLower(path.Base(path.Dir(name)))
		return strings.HasSuffix(dir, ".dist-info") || strings.HasSuffix(dir, ".egg-info")
	}
	switch strings.TrimSuffix(base, path.Ext(base)) {
	case "readme", "license", "copying", "notice", "authors", "changelog":
		switch path.Ext(base) {
		case "", ".txt", ".md", ".rst":
			return true
		}
	}
	return false
}
