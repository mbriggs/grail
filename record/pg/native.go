// Package pg adapts pgx pools and transactions for record.
package pg

import (
	"context"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/mbriggs/grail/arel"
)

// DB accepts a pgx pool, connection or transaction. Begin on a transaction
// opens a savepoint. Use Transaction for managed commit and rollback hooks.
type DB interface {
	Execer
	Query(context.Context, string, ...any) (pgx.Rows, error)
	QueryRow(context.Context, string, ...any) pgx.Row
	Begin(context.Context) (pgx.Tx, error)
}

// Execer is the subset of pgx used for statements without result rows.
type Execer interface {
	Exec(context.Context, string, ...any) (pgconn.CommandTag, error)
}

// Exec validates and executes a statement without collecting rows.
func Exec(ctx context.Context, db Execer, statement arel.Statement) (pgconn.CommandTag, error) {
	text, args, err := statement.Build()
	if err != nil {
		return pgconn.CommandTag{}, err
	}
	return db.Exec(ctx, text, args...)
}

// Scan decodes a custom projection or a mutation with RETURNING into R.
// Use aliases matching the fields or db tags on R.
func Scan[R any](ctx context.Context, db DB, statement arel.Statement) ([]R, error) {
	text, args, err := statement.Build()
	if err != nil {
		return nil, err
	}
	rows, err := db.Query(ctx, text, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByName[R])
}
