package record

import (
	"context"
	"database/sql"

	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/internal/sqlcore"
	engine "github.com/mbriggs/grail/record/internal/core"
)

// Contains checks the record's primary key within the current page.
// Other fields and preload directives do not affect membership.
func (q Relation[T]) Contains(ctx context.Context, db DB, row T) (bool, error) {
	query, err := engine.Member(q.query, q.batches, &row)
	if err != nil {
		return false, err
	}
	q.query = query
	return q.Exists(ctx, db)
}

// Take respects the current order without adding one.
func (q Relation[T]) Take(ctx context.Context, db DB) (*T, error) {
	q.query = sqlcore.FirstQuery(q.query)
	rows, err := q.All(ctx, db)
	return engine.Pointer(rows, err, sql.ErrNoRows)
}

// First defaults to primary key order when the generated relation has one.
// The result shares its address with preloaded inverse associations.
func (q Relation[T]) First(ctx context.Context, db DB) (*T, error) {
	q.query = engine.Ordered(q.query, q.batches)
	return q.Take(ctx, db)
}

// FirstN selects at most n records from the beginning of the current page.
func (q Relation[T]) FirstN(ctx context.Context, db DB, n int) ([]T, error) {
	return q.findRows(ctx, db, engine.Request{Count: n})
}

// LastN preserves the page's original order in the returned slice.
func (q Relation[T]) LastN(ctx context.Context, db DB, n int) ([]T, error) {
	return q.findRows(ctx, db, engine.Request{Count: n, FromEnd: true})
}

func (q Relation[T]) Last(ctx context.Context, db DB) (*T, error) { return q.Nth(ctx, db, -1) }

// Nth is zero-based. Negative positions count from the end of the page.
func (q Relation[T]) Nth(ctx context.Context, db DB, index int) (*T, error) {
	rows, err := q.findRows(ctx, db, engine.At(index))
	return engine.Pointer(rows, err, sql.ErrNoRows)
}

// Sole checks for a second row before preloading the result.
func (q Relation[T]) Sole(ctx context.Context, db DB) (*T, error) {
	rows, err := q.findRows(ctx, db, engine.Request{Count: 2, Sole: true})
	return engine.Pointer(rows, err, sql.ErrNoRows)
}

func (q Relation[T]) findRows(ctx context.Context, db DB, req engine.Request) ([]T, error) {
	if db != nil && db.Dialect() != q.dialect {
		return nil, ErrDialectMismatch
	}
	return engine.Fetch(ctx, db, q.query, q.batches, q.loading, req, q.dialect, func(query arel.Select[*T], emit func(T)) error {
		return scanEach(ctx, db, query, q.dest, nil, emit)
	})
}

// FindMany loads unique keys in request order unless the query has an order.
// A missing result in the requested page returns sql.ErrNoRows.
func (q Relation[T]) FindMany(ctx context.Context, db DB, keys ...Key[T]) ([]T, error) {
	if db != nil && db.Dialect() != q.dialect {
		return nil, ErrDialectMismatch
	}
	return engine.Many(ctx, db, q.query, q.batches, q.loading, keys, q.dialect, sql.ErrNoRows, q.scanIndexed)
}
