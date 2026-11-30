package findings

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"github.com/tlmcguire/aisai/internal/model"
)

// ErrInventoryChanged means another process saved a newer audit inventory.
var ErrInventoryChanged = errors.New("audit inventory changed in another process")

// Inventory is one atomically saved dependency graph and advisory view.
// Metadata is versioned by the audit manager. FindingCount is read from the
// findings table so updates from scans and imports are reflected on restart.
type Inventory struct {
	Metadata     json.RawMessage
	Packages     []model.Package
	Advisories   []model.Advisory
	Revision     int64
	FindingCount int
}

// SaveInventory replaces the inventory if its last observed revision matches.
func (s *Store) SaveInventory(ctx context.Context, id string, inv Inventory) (int64, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()

	next := inv.Revision + 1
	var result sql.Result
	if inv.Revision == 0 {
		result, err = tx.ExecContext(ctx, `INSERT INTO meta (audit_id, revision, payload)
VALUES (?, ?, ?) ON CONFLICT (audit_id) DO NOTHING`, id, next, []byte(inv.Metadata))
	} else {
		result, err = tx.ExecContext(ctx, `UPDATE meta SET revision = ?, payload = ?
WHERE audit_id = ? AND revision = ?`, next, []byte(inv.Metadata), id, inv.Revision)
	}
	if err != nil {
		return 0, err
	}
	changed, err := result.RowsAffected()
	if err != nil {
		return 0, err
	}
	if changed == 0 {
		return 0, ErrInventoryChanged
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM packages WHERE audit_id = ?`, id); err != nil {
		return 0, err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM advisories WHERE audit_id = ?`, id); err != nil {
		return 0, err
	}
	if err := insertInventoryRows(ctx, tx, `INSERT INTO packages VALUES (?, ?, ?)`, id, inv.Packages); err != nil {
		return 0, err
	}
	if err := insertInventoryRows(ctx, tx, `INSERT INTO advisories VALUES (?, ?, ?)`, id, inv.Advisories); err != nil {
		return 0, err
	}
	return next, tx.Commit()
}

func insertInventoryRows[T any](ctx context.Context, tx *sql.Tx, query, id string, records []T) error {
	stmt, err := tx.PrepareContext(ctx, query)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for position, record := range records {
		body, err := json.Marshal(record)
		if err != nil {
			return err
		}
		if _, err := stmt.ExecContext(ctx, id, position, body); err != nil {
			return err
		}
	}
	return nil
}

// InventoryIDs lists audit IDs that have a saved inventory.
func (s *Store) InventoryIDs(ctx context.Context) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT audit_id FROM meta ORDER BY audit_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// LoadInventory reads metadata, packages and advisories from one SQLite snapshot.
func (s *Store) LoadInventory(ctx context.Context, id string) (Inventory, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return Inventory{}, err
	}
	defer tx.Rollback()
	var inv Inventory
	var metadata []byte
	err = tx.QueryRowContext(ctx, `SELECT revision, payload,
    (SELECT COUNT(*) FROM findings WHERE audit_id = meta.audit_id)
FROM meta WHERE audit_id = ?`, id).Scan(&inv.Revision, &metadata, &inv.FindingCount)
	if err != nil {
		return Inventory{}, err
	}
	inv.Metadata = metadata
	inv.Packages, err = readInventoryRows[model.Package](ctx, tx, `SELECT payload FROM packages WHERE audit_id = ? ORDER BY position`, id)
	if err != nil {
		return Inventory{}, err
	}
	inv.Advisories, err = readInventoryRows[model.Advisory](ctx, tx, `SELECT payload FROM advisories WHERE audit_id = ? ORDER BY position`, id)
	if err != nil {
		return Inventory{}, err
	}
	return inv, tx.Commit()
}

func readInventoryRows[T any](ctx context.Context, tx *sql.Tx, query, id string) ([]T, error) {
	rows, err := tx.QueryContext(ctx, query, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var records []T
	for rows.Next() {
		var body []byte
		var record T
		if err := rows.Scan(&body); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(body, &record); err != nil {
			return nil, err
		}
		records = append(records, record)
	}
	return records, rows.Err()
}
