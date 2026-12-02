// Audit sample: user lookup helpers.
package audit

import (
	"database/sql"
	"fmt"
)

// FindUser returns the row for the given id.
func FindUser(db *sql.DB, id string) (*sql.Row, error) {
	query := fmt.Sprintf("SELECT name FROM users WHERE id = '%s'", id)
	return db.QueryRow(query), nil
}
