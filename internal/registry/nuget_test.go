package registry

import (
	"context"
	"crypto/sha512"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
)

func TestNuGetDownloadRequiresMatchingCatalogDigest(t *testing.T) {
	const pkg = "fixture.library"
	const data = "fixture archive bytes"
	validDigest := sha512.Sum512([]byte(data))
	for _, test := range []struct {
		label   string
		hash    string
		name    string
		body    string
		fetched bool
		refused bool
	}{
		{"verified", base64.StdEncoding.EncodeToString(validDigest[:]), pkg, data, true, false},
		{"tampered", base64.StdEncoding.EncodeToString(validDigest[:]), pkg, data + " changed", true, true},
		{"wrong package", base64.StdEncoding.EncodeToString(validDigest[:]), "other", data, false, true},
		{"missing hash", "", pkg, data, false, true},
	} {
		t.Run(test.label, func(t *testing.T) {
			fetched := false
			transport := mavenTransport(func(req *http.Request) (*http.Response, error) {
				var body string
				switch req.URL.String() {
				case DefaultNuGetURL:
					body = `{"resources":[{"@id":"https://api.nuget.org/flat/","@type":"PackageBaseAddress/3.0.0"},{"@id":"https://api.nuget.org/reg/","@type":"RegistrationsBaseUrl/3.6.0"}]}`
				case "https://api.nuget.org/reg/fixture.library/index.json":
					body = `{"items":[{"lower":"1.2.0","upper":"1.2.0","@id":"https://api.nuget.org/reg/page.json"}]}`
				case "https://api.nuget.org/reg/page.json":
					body = `{"items":[{"catalogEntry":{"id":"Fixture.Library","version":"1.2.0+build","@id":"https://api.nuget.org/catalog/fixture.json"}}]}`
				case "https://api.nuget.org/catalog/fixture.json":
					body = fmt.Sprintf(`{"id":%q,"version":"1.2.0+build","packageHashAlgorithm":"SHA512","packageHash":%q}`, test.name, test.hash)
				case "https://api.nuget.org/flat/fixture.library/1.2.0/fixture.library.1.2.0.nupkg":
					fetched = true
					body = test.body
				default:
					t.Fatalf("unexpected request %s", req.URL)
				}
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}, nil
			})
			client, err := NewNuGet(NuGetOptions{Transport: transport})
			if err != nil {
				t.Fatal(err)
			}
			dest := t.TempDir()
			path, version, err := client.Download(context.Background(), "Fixture.Library", "01.02+local", dest)
			if fetched != test.fetched {
				t.Fatalf("archive downloaded = %v, want %v", fetched, test.fetched)
			}
			if test.refused {
				if !errors.Is(err, ErrChecksum) || path != "" {
					t.Fatalf("got %q, %v, want a checksum refusal", path, err)
				}
				if files, readErr := os.ReadDir(dest); readErr != nil || len(files) != 0 {
					t.Fatalf("failed download left files: %v, %v", files, readErr)
				}
				return
			}
			if err != nil || version != "1.2.0" {
				t.Fatalf("got version %q, %v", version, err)
			}
			if buf, readErr := os.ReadFile(path); readErr != nil || string(buf) != data {
				t.Fatalf("download contains %q, %v", buf, readErr)
			}
		})
	}
}

func TestNuGetRefusesOffOriginDiscovery(t *testing.T) {
	client, err := NewNuGet(NuGetOptions{Transport: mavenTransport(func(req *http.Request) (*http.Response, error) {
		if req.URL.String() != DefaultNuGetURL {
			t.Fatalf("unexpected request %s", req.URL)
		}
		body := `{"resources":[{"@id":"https://api.nuget.org/flat/","@type":"PackageBaseAddress/3.0.0"},{"@id":"https://other.example/registry/","@type":"RegistrationsBaseUrl/3.6.0"}]}`
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}, nil
	})})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := client.Lookup(context.Background(), "valid"); err == nil {
		t.Fatal("off-origin NuGet resource was accepted")
	}
}
