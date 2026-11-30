package advisory

import (
	"archive/zip"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/tlmcguire/aisai/internal/purl"
	_ "modernc.org/sqlite"
)

const (
	maxSnapshotArchive = 256 << 20
	maxSnapshotContent = 2 << 30
	maxSnapshotRecord  = 8 << 20
)

// RefreshOffline downloads and indexes one official OSV ecosystem archive.
// A failed download or index build leaves the previous snapshot available.
func RefreshOffline(ctx context.Context, directory, ecosystem string) error {
	switch ecosystem {
	case "PyPI", "npm", "Go", "crates.io", "Packagist", "NuGet", "Maven", "RubyGems":
	default:
		return fmt.Errorf("unsupported OSV snapshot ecosystem %q", ecosystem)
	}
	if err := os.MkdirAll(directory, 0o700); err != nil {
		return err
	}
	archive, err := os.CreateTemp(directory, ".osv-download-")
	if err != nil {
		return err
	}
	defer os.Remove(archive.Name())
	defer archive.Close()

	const origin = "https://osv-vulnerabilities.storage.googleapis.com/"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, origin+ecosystem+"/all.zip", nil)
	if err != nil {
		return err
	}
	client := &http.Client{Timeout: 5 * time.Minute, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) >= 3 || req.URL.Scheme != "https" || req.URL.Host != "osv-vulnerabilities.storage.googleapis.com" {
			return fmt.Errorf("unexpected OSV archive redirect")
		}
		return nil
	}}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("download OSV snapshot: %s", resp.Status)
	}
	written, err := io.Copy(archive, io.LimitReader(resp.Body, maxSnapshotArchive+1))
	if err != nil {
		return err
	}
	if written > maxSnapshotArchive {
		return fmt.Errorf("OSV archive exceeds %d bytes", maxSnapshotArchive)
	}
	files, err := zip.NewReader(archive, written)
	if err != nil {
		return err
	}
	return installSnapshot(ctx, directory, ecosystem, files)
}

func snapshotPath(directory, eco string) string {
	return filepath.Join(directory, eco+"-osv.sqlite")
}

func installSnapshot(ctx context.Context, dir, ecosystem string, archive *zip.Reader) error {
	if len(archive.File) > 150_000 {
		return fmt.Errorf("OSV archive has too many entries")
	}
	file, err := os.CreateTemp(dir, ".osv-index-")
	if err != nil {
		return err
	}
	path := file.Name()
	defer os.Remove(path)
	if err := file.Close(); err != nil {
		return err
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return err
	}
	defer db.Close()
	if _, err := db.ExecContext(ctx, `CREATE TABLE records (
	  package TEXT NOT NULL, id TEXT NOT NULL, data BLOB NOT NULL,
	  PRIMARY KEY (package, id)) WITHOUT ROWID`); err != nil {
		return err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	stmt, err := tx.PrepareContext(ctx, "INSERT OR REPLACE INTO records VALUES (?, ?, ?)")
	if err != nil {
		return err
	}
	defer stmt.Close()

	var total uint64
	var indexed int
	for _, entry := range archive.File {
		if err := ctx.Err(); err != nil {
			return err
		}
		if !entry.Mode().IsRegular() || !strings.HasSuffix(entry.Name, ".json") {
			continue
		}
		total += entry.UncompressedSize64
		if entry.UncompressedSize64 > maxSnapshotRecord || total > maxSnapshotContent {
			return fmt.Errorf("OSV archive exceeds the unpacked size limit")
		}
		reader, err := entry.Open()
		if err != nil {
			return err
		}
		data, readErr := io.ReadAll(io.LimitReader(reader, maxSnapshotRecord+1))
		_ = reader.Close()
		if readErr != nil {
			return readErr
		}
		if len(data) > maxSnapshotRecord {
			return fmt.Errorf("OSV record exceeds the size limit")
		}
		var vuln osvVuln
		if err := json.Unmarshal(data, &vuln); err != nil {
			return fmt.Errorf("read an OSV record: %w", err)
		}
		if vuln.ID == "" {
			continue
		}
		affected := map[string][]osvAffected{}
		for _, item := range vuln.Affected {
			if item.Package.Ecosystem == ecosystem && item.Package.Name != "" {
				name := snapshotName(ecosystem, item.Package.Name)
				affected[name] = append(affected[name], item)
			}
		}
		for name, matches := range affected {
			vuln.Affected = matches
			record, err := json.Marshal(vuln)
			if err != nil {
				return err
			}
			if _, err := stmt.ExecContext(ctx, name, vuln.ID, record); err != nil {
				return err
			}
			indexed++
		}
	}
	if indexed == 0 {
		return fmt.Errorf("OSV archive contains no records for %s", ecosystem)
	}
	if err := stmt.Close(); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if err := db.Close(); err != nil {
		return err
	}
	return os.Rename(path, snapshotPath(dir, ecosystem))
}

func snapshotName(ecosystem, name string) string {
	switch ecosystem {
	case "PyPI":
		return purl.NormalizeName(name)
	case "NuGet":
		return strings.ToLower(name)
	}
	return name
}

func openSnapshot(path string) (*sql.DB, error) {
	absolute, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	uriPath := filepath.ToSlash(absolute)
	if !strings.HasPrefix(uriPath, "/") {
		uriPath = "/" + uriPath
	}
	uri := url.URL{Scheme: "file", Path: uriPath, RawQuery: "mode=ro"}
	return sql.Open("sqlite", uri.String())
}

func snapshotRecords(ctx context.Context, directory, eco, name string) ([]osvVuln, bool, error) {
	path := snapshotPath(directory, eco)
	info, err := os.Stat(path)
	if os.IsNotExist(err) {
		return nil, false, nil
	}
	if err != nil {
		return nil, true, err
	}
	if !info.Mode().IsRegular() {
		return nil, true, fmt.Errorf("OSV snapshot is not a regular file")
	}
	db, err := openSnapshot(path)
	if err != nil {
		return nil, true, err
	}
	defer db.Close()
	rows, err := db.QueryContext(ctx, "SELECT data FROM records WHERE package = ? ORDER BY id", snapshotName(eco, name))
	if err != nil {
		return nil, true, err
	}
	defer rows.Close()
	var out []osvVuln
	for rows.Next() {
		var data []byte
		var vuln osvVuln
		if err := rows.Scan(&data); err != nil {
			return nil, true, err
		}
		if err := json.Unmarshal(data, &vuln); err != nil {
			return nil, true, err
		}
		out = append(out, vuln)
	}
	return out, true, rows.Err()
}
