package record

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/internal/sqlcore"
)

// Lookup matches a nonempty set of column equalities. Use CreateWith on
// Match for insert-only defaults. UniqueIndex narrows conflict handling to
// one generated unique index. Without it any unique conflict triggers a read.
type Lookup[T any] struct {
	Match       arel.Scope[*T]
	UniqueIndex string
}

// FindOrCreate checks for an existing match before attempting the insert.
// The boolean reports whether this call inserted the row.
func (s StoreFor[T]) FindOrCreate(ctx context.Context, db DB, lookup Lookup[T]) (T, bool, error) {
	return s.lookup(ctx, db, lookup, true)
}

// CreateOrFind attempts the insert first. After a conflict, all lookup
// attributes must match the same row or the adapter returns its no-row error.
func (s StoreFor[T]) CreateOrFind(ctx context.Context, db DB, lookup Lookup[T]) (T, bool, error) {
	return s.lookup(ctx, db, lookup, false)
}

func (s StoreFor[T]) lookup(ctx context.Context, db DB, lookup Lookup[T], readFirst bool) (T, bool, error) {
	var zero T
	if lookup.Match == nil {
		return zero, false, fmt.Errorf("%s: missing lookup", s.table)
	}
	q := arel.Query(lookup.Match)
	fields, err := sqlcore.LookupFields(q, s.schema, s.table)
	if err != nil {
		return zero, false, err
	}
	insert, _, err := s.conflict(arel.Insert[*T](s.schema, s.table), lookup.UniqueIndex, nil, nil, false)
	if err != nil {
		return zero, false, err
	}
	q = sqlcore.FirstQuery(q)
	if readFirst {
		row, scanErr := s.scan(ctx, db, q)
		if !errors.Is(scanErr, sql.ErrNoRows) {
			return row, false, scanErr
		}
	}
	fields, err = s.changes(fields, false)
	if err != nil {
		return zero, false, err
	}
	row, err := s.scan(ctx, db, insert.Values(fields...).Returning())
	if err == nil {
		return row, true, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return zero, false, err
	}
	// A competing insert can be invisible to the inserting statement's
	// snapshot. Read again in a fresh statement, preserving the caller's tx.
	if _, ok := db.(Tx); ok && s.dialect == arel.PostgreSQL {
		q = q.ForUpdate()
	}
	row, err = s.scan(ctx, db, q)
	return row, false, err
}
