package registry

import (
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
)

type mavenTransport func(*http.Request) (*http.Response, error)

func (f mavenTransport) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func TestMavenRequiresAValidPublishedSourceChecksum(t *testing.T) {
	const artifact = "fixture source archive"
	for _, tc := range []struct {
		name, sha256, sha1 string
		err                error
	}{
		{"sha256", fmt.Sprintf("%x", sha256.Sum256([]byte(artifact))), "", nil},
		{"legacy sha1", "", fmt.Sprintf("%x", sha1.Sum([]byte(artifact))), nil},
		{"no published checksum", "", "", ErrNotFound},
		{"mismatched sha256", fmt.Sprintf("%x", sha256.Sum256([]byte("different"))), "", ErrChecksum},
		{"malformed sha256 never falls back", "nondigest", fmt.Sprintf("%x", sha1.Sum([]byte(artifact))), ErrChecksum},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var downloaded bool
			var fallback bool
			transport := mavenTransport(func(req *http.Request) (*http.Response, error) {
				var body string
				const stem = "/maven2/org/example/library/1.0.0/library-1.0.0-sources.jar"
				switch req.URL.Path {
				case stem:
					downloaded, body = true, artifact
				case stem + ".sha256":
					body = tc.sha256
				case stem + ".sha1":
					fallback, body = true, tc.sha1
				default:
					return nil, fmt.Errorf("unexpected request %s", req.URL)
				}
				status := http.StatusOK
				if body == "" {
					status = http.StatusNotFound
				}
				return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body))}, nil
			})
			registry, err := NewMaven(MavenOptions{Transport: transport})
			if err != nil {
				t.Fatal(err)
			}
			dir := t.TempDir()
			path, version, err := registry.Download(context.Background(), "org.example:library", "1.0.0", dir)
			if !errors.Is(err, tc.err) || fallback != (tc.sha256 == "") {
				t.Fatalf("download returned %v, fallback=%t", err, fallback)
			}
			if tc.err == nil {
				data, err := os.ReadFile(path)
				if err != nil || string(data) != artifact || version != "1.0.0" || !downloaded {
					t.Fatalf("verified archive %q, version %q, error %v", data, version, err)
				}
				return
			}
			entries, err := os.ReadDir(dir)
			if err != nil || len(entries) != 0 {
				t.Fatalf("unexpected files after rejection: %v, %v", entries, err)
			}
		})
	}
}

func TestMavenRejectsUnsafeCoordinatesBeforeNetwork(t *testing.T) {
	if _, err := NewMaven(MavenOptions{BaseURL: "http://repo.example.test"}); err == nil {
		t.Fatal("accepted an insecure repository")
	}
	reg, err := NewMaven(MavenOptions{Transport: mavenTransport(func(req *http.Request) (*http.Response, error) {
		t.Fatalf("unexpected request %s", req.URL)
		return nil, nil
	})})
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"../example:library", "org..example:library", "org.example:x%2fy", "org.example:library/other", "org.example"} {
		if _, err := reg.Lookup(context.Background(), name); err == nil {
			t.Errorf("accepted unsafe coordinate %q", name)
		}
	}
	for _, version := range []string{"../1.0", "1.0/other", "1.0-SNAPSHOT"} {
		if _, _, err := reg.Download(context.Background(), "org.example:library", version, t.TempDir()); err == nil {
			t.Errorf("accepted unsafe or mutable version %q", version)
		}
	}
}

func TestMavenPOMRejectsTamperingAndOversizeContent(t *testing.T) {
	for _, tc := range []struct {
		name string
		body string
		want string
	}{
		{"tampered", "<project/>", "checksum"},
		{"oversize", strings.Repeat(" ", maxMavenPOMBytes+1), "exceeds"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reg, err := NewMaven(MavenOptions{Transport: mavenTransport(func(req *http.Request) (*http.Response, error) {
				body := tc.body
				if strings.HasSuffix(req.URL.Path, ".sha256") {
					body = fmt.Sprintf("%x", sha256.Sum256([]byte("original")))
				}
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}, nil
			})})
			if err != nil {
				t.Fatal(err)
			}
			got, err := reg.(interface {
				POM(context.Context, string, string) (string, error)
			}).POM(context.Background(), "org.example:library", "1.0")
			if got != "" || err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("expected %s error with no POM, got %v, %d bytes", tc.want, err, len(got))
			}
		})
	}
}
