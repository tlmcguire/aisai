package deps

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"
)

const (
	defaultCacheTTL = 24 * time.Hour
	maxCacheBytes   = 32 << 20
)

func (r *Resolver) cachePath(eco, name, version string) string {
	key := fmt.Sprintf("v1\x00%s\x00%s\x00%s\x00%s\x00%s\x00%s", r.baseURL, r.npmBaseURL, r.cratesBaseURL, eco, name, version)
	return filepath.Join(r.cacheDir, fmt.Sprintf("%x.json", sha256.Sum256([]byte(key))))
}

func (r *Resolver) cached(path string) *Resolution {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxCacheBytes ||
		time.Since(info.ModTime()) < 0 || time.Since(info.ModTime()) >= r.cacheTTL {
		return nil
	}
	var res Resolution
	dec := json.NewDecoder(io.LimitReader(f, maxCacheBytes+1))
	if dec.Decode(&res) != nil || len(res.Packages) == 0 || res.Source == "" || res.Source == SourceRootOnly {
		return nil
	}
	return &res
}

func (r *Resolver) store(path string, res *Resolution) {
	if err := os.MkdirAll(r.cacheDir, 0o700); err != nil {
		return
	}
	f, err := os.CreateTemp(r.cacheDir, ".resolution-")
	if err != nil {
		return
	}
	defer os.Remove(f.Name())
	encodeErr := json.NewEncoder(f).Encode(res)
	closeErr := f.Close()
	if encodeErr == nil && closeErr == nil {
		_ = os.Rename(f.Name(), path)
	}
}
