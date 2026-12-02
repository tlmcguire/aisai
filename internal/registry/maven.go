package registry

import (
	"bytes"
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"hash"
	"io"
	"net/http"
	"os"
	"regexp"
	"strings"
	"time"
)

// DefaultMavenURL is the public Maven Central repository.
const DefaultMavenURL = "https://repo.maven.apache.org/maven2"

const maxMavenPOMBytes = 2 << 20

// MavenOptions configures the Maven Central registry client.
type MavenOptions struct {
	BaseURL   string
	Timeout   time.Duration
	UserAgent string
	Transport http.RoundTripper
}

type mavenRegistry struct {
	base string
	http *httpClient
}

// NewMaven returns a client for Maven Central's source artifacts.
func NewMaven(opts MavenOptions) (Registry, error) {
	base := strings.TrimRight(strings.TrimSpace(opts.BaseURL), "/")
	if base == "" {
		base = DefaultMavenURL
	}
	if err := RequireHTTPS(base); err != nil {
		return nil, err
	}
	client := newHTTP(opts.Timeout, opts.UserAgent)
	client.http.Transport = opts.Transport
	return &mavenRegistry{base: base, http: client}, nil
}

func (r *mavenRegistry) ID() string    { return Maven }
func (r *mavenRegistry) Label() string { return "Maven Central" }

var mavenPart = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.+-]*$`)

func mavenCoordinate(name string) (path, artifact string, err error) {
	group, artifact, _ := strings.Cut(name, ":")
	if !mavenPart.MatchString(artifact) || strings.Contains(artifact, "..") {
		return "", "", fmt.Errorf("maven: expected a group:artifact coordinate, got %q", name)
	}
	segments := strings.Split(group, ".")
	for _, segment := range segments {
		if !mavenPart.MatchString(segment) {
			return "", "", fmt.Errorf("maven: invalid group in %q", name)
		}
	}
	return strings.Join(segments, "/") + "/" + artifact, artifact, nil
}

func mavenRelease(version string) bool {
	return mavenPart.MatchString(version) && !strings.Contains(version, "..") &&
		!strings.HasSuffix(strings.ToUpper(version), "-SNAPSHOT")
}

func (r *mavenRegistry) Lookup(ctx context.Context, name string) (*Info, error) {
	name = strings.TrimSpace(name)
	path, _, err := mavenCoordinate(name)
	if err != nil {
		return nil, err
	}
	var metadata struct {
		Release  string   `xml:"versioning>release"`
		Latest   string   `xml:"versioning>latest"`
		Versions []string `xml:"versioning>versions>version"`
	}
	err = r.http.get(ctx, r.base+"/"+path+"/maven-metadata.xml", func(resp *http.Response) error {
		return xml.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(&metadata)
	})
	if err != nil {
		return nil, fmt.Errorf("maven: lookup %s: %w", name, err)
	}
	info := &Info{Name: name}
	for _, version := range metadata.Versions {
		if version = strings.TrimSpace(version); mavenRelease(version) {
			info.Versions = append(info.Versions, version)
		}
	}
	for _, version := range []string{metadata.Release, metadata.Latest} {
		if version = strings.TrimSpace(version); mavenRelease(version) {
			info.Latest = version
			break
		}
	}
	if info.Latest == "" && len(info.Versions) > 0 {
		info.Latest = info.Versions[len(info.Versions)-1]
	}
	if info.Latest == "" {
		return nil, fmt.Errorf("maven: %s has no published releases: %w", name, ErrNotFound)
	}
	return info, nil
}

func (r *mavenRegistry) Download(ctx context.Context, name, version, destDir string) (string, string, error) {
	name = strings.TrimSpace(name)
	path, artifact, err := mavenCoordinate(name)
	if err != nil {
		return "", "", err
	}
	if version == "" {
		info, err := r.Lookup(ctx, name)
		if err != nil {
			return "", "", err
		}
		version = info.Latest
	}
	if !mavenRelease(version) {
		return "", "", fmt.Errorf("maven: invalid release %q", version)
	}
	if err := ensureDir(destDir); err != nil {
		return "", "", err
	}
	filename := artifact + "-" + version + "-sources.jar"
	remote := r.base + "/" + path + "/" + version + "/" + filename
	digest, expected, err := r.publishedChecksum(ctx, remote)
	if err != nil {
		return "", "", fmt.Errorf("maven: checksum for %s@%s source JAR: %w", name, version, err)
	}
	target := join(destDir, filename)
	if err := r.http.download(ctx, remote, target, func(out io.Writer) io.Writer {
		return io.MultiWriter(out, digest)
	}); err != nil {
		return "", "", fmt.Errorf("maven: download %s@%s source JAR: %w", name, version, err)
	}
	if !bytes.Equal(digest.Sum(nil), expected) {
		_ = os.Remove(target)
		return "", "", fmt.Errorf("maven: %s@%s source JAR failed its checksum check: %w", name, version, ErrChecksum)
	}
	return target, version, nil
}

// POM reads a pinned, checksummed project descriptor from the configured registry.
func (r *mavenRegistry) POM(ctx context.Context, name, version string) (string, error) {
	path, artifact, err := mavenCoordinate(name)
	if err != nil {
		return "", err
	}
	if !mavenRelease(version) {
		return "", fmt.Errorf("maven: invalid POM release %q", version)
	}
	remote := r.base + "/" + path + "/" + version + "/" + artifact + "-" + version + ".pom"
	digest, expected, err := r.publishedChecksum(ctx, remote)
	if err != nil {
		return "", err
	}
	var data []byte
	err = r.http.get(ctx, remote, func(resp *http.Response) error {
		var readErr error
		data, readErr = io.ReadAll(io.LimitReader(resp.Body, maxMavenPOMBytes+1))
		return readErr
	})
	if err != nil {
		return "", err
	}
	if len(data) > maxMavenPOMBytes {
		return "", fmt.Errorf("maven: POM exceeds %d bytes", maxMavenPOMBytes)
	}
	_, _ = digest.Write(data)
	if !bytes.Equal(digest.Sum(nil), expected) {
		return "", fmt.Errorf("maven: %s@%s POM failed its checksum check: %w", name, version, ErrChecksum)
	}
	return string(data), nil
}

func (r *mavenRegistry) publishedChecksum(ctx context.Context, remote string) (hash.Hash, []byte, error) {
	// Central has SHA-256 sidecars for some artifacts and SHA-1 sidecars for
	// legacy ones. SHA-1 is only used for integrity against the HTTPS registry.
	for _, algorithm := range []struct {
		suffix string
		new    func() hash.Hash
	}{
		{".sha256", sha256.New}, {".sha1", sha1.New},
	} {
		h := algorithm.new()
		var expected []byte
		err := r.http.get(ctx, remote+algorithm.suffix, func(resp *http.Response) error {
			data, err := io.ReadAll(io.LimitReader(resp.Body, 4097))
			if err != nil {
				return err
			}
			parts := strings.Fields(string(data))
			if len(data) > 4096 || len(parts) == 0 {
				return fmt.Errorf("invalid %s checksum sidecar: %w", algorithm.suffix, ErrChecksum)
			}
			expected, err = hex.DecodeString(parts[0])
			if err != nil || len(expected) != h.Size() {
				return fmt.Errorf("invalid %s checksum sidecar: %w", algorithm.suffix, ErrChecksum)
			}
			return nil
		})
		if errors.Is(err, ErrNotFound) {
			continue
		}
		return h, expected, err
	}
	return nil, nil, fmt.Errorf("no published checksum: %w", ErrNotFound)
}
