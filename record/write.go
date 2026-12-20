package record

import (
	"context"
	"slices"

	"github.com/jackc/pgx/v5"
	"github.com/mbriggs/grail/arel"
)

// Store holds the write policy derived from a single table. Generated wrappers
// supply arguments in primary key order and never expose unscoped mutations.
type Store[T any] = StoreFor[T, DB]

func NewStore[T any](schema, name string, keys, writable, timestamps []string, columns ...arel.Term[*T]) Store[T] {
	columns = slices.Clone(columns)
	scan := func(ctx context.Context, db DB, stmt arel.Statement) (T, error) {
		switch s := stmt.(type) {
		case arel.Select[*T]:
			stmt = s.Project(columns...)
		case arel.Mutation[*T]:
			stmt = s.Returning(columns...)
		}
		return scanOne[T](ctx, db, stmt)
	}
	store := NewStoreFor(schema, name, keys, writable, timestamps, scan, arel.ClockTimestamp[*T]())
	store = store.WithConflictLock(func(db DB) bool { _, ok := db.(pgx.Tx); return ok })
	return store.WithBulkScanner(func(ctx context.Context, db DB, m arel.Mutation[*T]) ([]T, error) {
		return Scan[T](ctx, db, m.Returning(columns...))
	})
}
