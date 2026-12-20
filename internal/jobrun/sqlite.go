package jobrun

import (
	"context"
	"database/sql"
	"errors"
)

// SQLiteStartup commits static schedules and process registrations together.
func SQLiteStartup(ctx context.Context, db *sql.DB, apply func(context.Context, *sql.Tx) error) (err error) {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() {
		if rollback := tx.Rollback(); rollback != nil && !errors.Is(rollback, sql.ErrTxDone) {
			err = errors.Join(err, rollback)
		}
	}()
	if err = apply(ctx, tx); err != nil {
		return err
	}
	return tx.Commit()
}
