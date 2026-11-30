package audit

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPublishedRegistryFixturesExtract(t *testing.T) {
	for _, tc := range []struct {
		ecosystem, archive, sha256, entry, wantText string
	}{
		{"Maven", "slf4j-api-2.0.16-sources.jar", "d938ad56953d65bd0806f75d17535fa32b1fc5078051212e0b010f69ec43f8cb", "org/slf4j/Logger.java", "interface Logger"},
		{"Packagist", "psr-log-3.0.2.zip", "1e8dcf2df933fc3440b29146c5ca4e93ece51c5c7a9ac9653d926ec971c90892", "php-fig-log-f16e1d5/src/LoggerInterface.php", "interface LoggerInterface"},
		{"NuGet", "humanizer.core.2.14.1.nupkg", "117be88dd74fbbef492a0386f4d4908144df5aad51a4e630eda7710cf28327aa", "Humanizer.Core.nuspec", "<id>Humanizer.Core</id>"},
	} {
		t.Run(tc.ecosystem, func(t *testing.T) {
			archive := filepath.Join("testdata", "registries", tc.archive)
			data, err := os.ReadFile(archive)
			if err != nil {
				t.Fatal(err)
			}
			if got := fmt.Sprintf("%x", sha256.Sum256(data)); got != tc.sha256 {
				t.Fatalf("fixture SHA-256 = %s, want %s", got, tc.sha256)
			}
			dest := t.TempDir()
			if err := extractTarball(archive, dest); err != nil {
				t.Fatal(err)
			}
			body, err := os.ReadFile(filepath.Join(dest, filepath.FromSlash(tc.entry)))
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(body), tc.wantText) {
				t.Fatalf("expected %q in %s", tc.wantText, tc.entry)
			}
		})
	}
}
