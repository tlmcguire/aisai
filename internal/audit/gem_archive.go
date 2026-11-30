package audit

import (
	"archive/tar"
	"compress/gzip"
	"fmt"
	"io"

	"github.com/tlmcguire/aisai/internal/pypi"
)

// extractGem interprets the outer tar only as a container. Its files are
// never written, and its Ruby-serialized metadata is never loaded.
func extractGem(archive io.Reader, dst string) error {
	outer := tar.NewReader(archive)
	found := false
	for entries := 0; ; entries++ {
		header, err := outer.Next()
		if err == io.EOF {
			if found {
				return nil
			}
			return fmt.Errorf("gem archive has no source payload")
		}
		if err != nil {
			return fmt.Errorf("read gem container: %w", err)
		}
		if entries >= pypi.MaxExtractEntries || header.Size < 0 || header.Size > pypi.MaxExtractBytes {
			return fmt.Errorf("gem container exceeds the archive limit")
		}
		if header.Name != "data.tar.gz" {
			continue
		}
		if found || header.Typeflag != tar.TypeReg {
			return fmt.Errorf("gem container must have one regular source payload")
		}
		found = true
		if err := extractGemPayload(outer, dst); err != nil {
			return err
		}
	}
}

func extractGemPayload(payload io.Reader, dst string) error {
	gzipReader, err := gzip.NewReader(payload)
	if err != nil {
		return fmt.Errorf("open gem source payload: %w", err)
	}
	defer gzipReader.Close()
	// Cap the entire decompressed gzip stream including tar padding. Draining
	// it after the tar reader stops checks the gzip trailer and checksum.
	bounded := &io.LimitedReader{R: gzipReader, N: pypi.MaxExtractBytes + 1}
	if err := pypi.SafeExtract(bounded, dst); err != nil {
		return fmt.Errorf("extract gem source: %w", err)
	}
	if _, err := io.Copy(io.Discard, bounded); err != nil {
		return fmt.Errorf("verify gem gzip payload: %w", err)
	}
	if bounded.N == 0 {
		return fmt.Errorf("gem source exceeds the uncompressed archive limit")
	}
	return nil
}
