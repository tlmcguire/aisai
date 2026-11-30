package registry

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

type gemTestTransport func(*http.Request) (*http.Response, error)

func (f gemTestTransport) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func TestGemPortableLookupAndVerifiedDownload(t *testing.T) {
	const archive = "verified fixture bytes"
	checksum := fmt.Sprintf("%x", sha256.Sum256([]byte(archive)))
	newClient := func(digest, body string) *GemRegistry {
		t.Helper()
		r, err := NewGem(GemOptions{Transport: gemTestTransport(func(req *http.Request) (*http.Response, error) {
			if req.URL.Host != "rubygems.org" {
				t.Errorf("unexpected host %q", req.URL.Host)
			}
			var data string
			switch req.URL.Path {
			case "/api/v1/versions/demo.json":
				data = `[
					{"number":"1.9","platform":"ruby"},
					{"number":"1.10","platform":"ruby","summary":"Latest stable"},
					{"number":"1.10","platform":"ruby","ruby_abi":"3.4"},
					{"number":"2.0.rc.10","platform":"ruby","prerelease":true},
					{"number":"3.0","platform":"ruby","yanked":true},
					{"number":"4.0","platform":"x86_64-linux"}
				]`
			case "/api/v2/rubygems/demo/versions/1.10.json":
				if req.URL.Query().Get("platform") != "ruby" {
					t.Error("exact release did not select the ruby platform")
				}
				data = fmt.Sprintf(`{"name":"demo","version":"1.10","platform":"ruby","sha":%q,"gem_uri":"http://local.invalid/ignored.gem"}`, digest)
			case "/gems/demo-1.10.gem":
				data = body
			default:
				t.Errorf("unexpected request %s", req.URL)
				return nil, errors.New("unexpected request")
			}
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(data))}, nil
		})})
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	client := newClient(checksum, archive)
	info, err := client.Lookup(context.Background(), "demo")
	if err != nil || info.Latest != "1.10" || info.Summary != "Latest stable" || !slices.Equal(info.Versions, []string{"1.9", "1.10", "2.0.rc.10"}) {
		t.Fatalf("lookup = %+v, %v", info, err)
	}
	dir := t.TempDir()
	path, version, err := client.Download(context.Background(), "demo", "", dir)
	if err != nil || version != info.Latest || path != filepath.Join(dir, "demo-1.10.gem") {
		t.Fatalf("download = %s %s %v", path, version, err)
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != archive {
		t.Fatalf("downloaded bytes = %q, %v", data, err)
	}
	for _, bad := range []*GemRegistry{newClient("", archive), newClient("invalid", archive), newClient(checksum, "tampered")} {
		dir := t.TempDir()
		if _, _, err := bad.Download(context.Background(), "demo", "1.10", dir); !errors.Is(err, ErrChecksum) {
			t.Fatalf("unverifiable download was not rejected: %v", err)
		}
		if files, err := os.ReadDir(dir); err != nil || len(files) != 0 {
			t.Fatalf("unverifiable archive left files: %v, %v", files, err)
		}
	}
}

func TestGemRequirementSelection(t *testing.T) {
	candidates := []string{"0.7.9", "0.8.0", "0.9.0", "1.0", "1.5", "2.0.pre.2", "2.0.pre.10", "2.0"}
	for _, test := range []struct{ requirement, selected string }{
		{"~> 0.7", "0.9.0"}, {"~> 0.7.0", "0.7.9"}, {"~> 0.7, != 0.9, >= 0.8", "0.8.0"},
		{"= 1.0.0", "1.0"}, {"1.5", "1.5"}, {"< 2.0", "1.5"},
		{"~> 2.0.pre, < 2.0", "2.0.pre.10"}, {"> 9, < 10", ""},
	} {
		if got, err := SelectGemVersion(candidates, test.requirement); err != nil || got != test.selected {
			t.Errorf("%q = %q, %v; want %q", test.requirement, got, err, test.selected)
		}
	}
	if _, err := SelectGemVersion(candidates, "1 || 2"); err == nil {
		t.Fatal("accepted a non-RubyGems range")
	}
}
