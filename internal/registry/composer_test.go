package registry

import (
	"context"
	"crypto/sha1"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
)

func TestComposerDownloadVerifiesPublishedDistribution(t *testing.T) {
	const archive = "fixture archive"
	const distribution = "https://codeload.github.com/example/library/zip/release"
	checksum := sha1.Sum([]byte(archive))
	metadata := fmt.Sprintf(`{"package":{"name":"example/library","versions":{
		"v1.2.0":{"version":"v1.2.0","require":{"example/dependency":"^2.0"},
		"dist":{"type":"zip","url":%q,"shasum":"%x"}}}}}`, distribution, checksum)

	for _, test := range []struct {
		name string
		body string
		want error
	}{
		{"verified", archive, nil},
		{"tampered", archive + " changed", ErrChecksum},
	} {
		t.Run(test.name, func(t *testing.T) {
			client, err := NewComposer(ComposerOptions{Transport: mavenTransport(func(r *http.Request) (*http.Response, error) {
				var body string
				switch r.URL.String() {
				case DefaultComposerURL + "/packages/example/library.json":
					body = metadata
				case distribution:
					body = test.body
				default:
					t.Fatalf("unexpected request %s", r.URL)
				}
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}, nil
			})})
			if err != nil {
				t.Fatal(err)
			}
			dest := t.TempDir()
			path, version, err := client.Download(context.Background(), "Example/Library", "1.2.0", dest)
			if !errors.Is(err, test.want) {
				t.Fatalf("download error = %v, want %v", err, test.want)
			}
			if test.want != nil {
				entries, err := os.ReadDir(dest)
				if err != nil || len(entries) != 0 || path != "" {
					t.Fatalf("rejected download left files: %q, %v, %v", path, entries, err)
				}
				return
			}
			data, err := os.ReadFile(path)
			if err != nil || string(data) != archive || version != "v1.2.0" {
				t.Fatalf("got archive %q, version %q, error %v", data, version, err)
			}
		})
	}
}
