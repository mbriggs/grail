package sqlrow

import (
	"database/sql"

	"github.com/mbriggs/grail/internal/errtree"
)

// Rollback is deferred as soon as a transaction begins. A completed
// transaction needs no cleanup. A failed rollback takes precedence over
// operation errors that callers may otherwise retry or handle.
func Rollback(tx *sql.Tx, result *error) {
	if err := tx.Rollback(); err != nil && !errtree.Exact(err, sql.ErrTxDone) {
		*result = &errtree.RollbackError{OpErr: *result, RollbackErr: err}
	}
}
