package mcp

import (
	"context"
	"database/sql"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

const activityLimit = 100

// ToolActivity is the redacted result of an inbound MCP tool invocation.
type ToolActivity struct {
	At          time.Time `json:"at"`
	Tool        string    `json:"tool"`
	OK          bool      `json:"ok"`
	ResultBytes int       `json:"resultBytes"`
}

// ActivityLog stores the latest completed invocations in the shared workspace.
// SQLite serializes writes from concurrent MCP processes and keeps the insert
// and retention step atomic.
type ActivityLog struct {
	db *sql.DB
}

func activityDatabase(workspace string) (string, error) {
	if workspace == "" {
		return "", errors.New("MCP activity requires a workspace")
	}
	return filepath.Abs(filepath.Join(workspace, "mcp-activity.sqlite"))
}

func activityDSN(path, mode string) string {
	values := url.Values{"mode": {mode}, "_pragma": {"busy_timeout(1000)"}}
	path = "/" + strings.TrimPrefix(filepath.ToSlash(path), "/")
	return (&url.URL{Scheme: "file", Path: path, RawQuery: values.Encode()}).String()
}

// OpenActivityLog opens the writer and creates the workspace log with owner-only permissions.
func OpenActivityLog(workspace string) (*ActivityLog, error) {
	path, err := activityDatabase(workspace)
	if err != nil {
		return nil, err
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err == nil {
		if err := file.Close(); err != nil {
			return nil, err
		}
	} else if !errors.Is(err, os.ErrExist) {
		return nil, err
	}
	if err := checkActivityFile(path); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", activityDSN(path, "rw"))
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	const schema = `CREATE TABLE IF NOT EXISTS tool_calls (
		id INTEGER PRIMARY KEY,
		at INTEGER NOT NULL,
		tool TEXT NOT NULL,
		ok INTEGER NOT NULL,
		result_bytes INTEGER NOT NULL
	)`
	if _, err := db.Exec(schema); err != nil {
		db.Close()
		return nil, err
	}
	return &ActivityLog{db: db}, nil
}

// Close releases the MCP activity writer.
func (l *ActivityLog) Close() error { return l.db.Close() }

func (l *ActivityLog) record(ctx context.Context, entry ToolActivity) error {
	tx, err := l.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `INSERT INTO tool_calls(at, tool, ok, result_bytes) VALUES (?, ?, ?, ?)`,
		entry.At.UnixMilli(), entry.Tool, entry.OK, entry.ResultBytes); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM tool_calls WHERE id <= (
		SELECT id FROM tool_calls ORDER BY id DESC LIMIT 1 OFFSET ?
	)`, activityLimit); err != nil {
		return err
	}
	return tx.Commit()
}

// RecentToolActivity reads the most recent inbound calls, newest first. A
// workspace that has never run the MCP server returns an empty list.
func RecentToolActivity(ctx context.Context, workspace string) ([]ToolActivity, error) {
	path, err := activityDatabase(workspace)
	if err != nil {
		return nil, err
	}
	entries := []ToolActivity{}
	if err := checkActivityFile(path); errors.Is(err, os.ErrNotExist) {
		return entries, nil
	} else if err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", activityDSN(path, "ro"))
	if err != nil {
		return nil, err
	}
	defer db.Close()
	rows, err := db.QueryContext(ctx, `SELECT at, tool, ok, result_bytes FROM tool_calls ORDER BY id DESC LIMIT ?`, activityLimit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var at int64
		var entry ToolActivity
		if err := rows.Scan(&at, &entry.Tool, &entry.OK, &entry.ResultBytes); err != nil {
			return nil, err
		}
		entry.At = time.UnixMilli(at).UTC()
		entries = append(entries, entry)
	}
	return entries, rows.Err()
}

func checkActivityFile(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return errors.New("MCP activity must be a regular file")
	}
	return nil
}
