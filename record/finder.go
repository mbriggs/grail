package record

import (
	"context"

	"github.com/jackc/pgx/v5"
	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/record/internal/finder"
)

// Contains checks the record's primary key within the current page.
// Other fields and preload directives do not affect membership.
func (q Relation[T]) Contains(ctx context.Context, db DB, row T) (bool, error) {
	query, err := finder.Member(q.query, q.batches, &row)
	if err != nil {
		return false, err
	}
	q.query = query
	return q.Exists(ctx, db)
}

// Take respects the current order without adding one.
func (q Relation[T]) Take(ctx context.Context, db DB) (T, error) {
	return finder.Value(q.TakePtr(ctx, db))
}

// TakePtr selects one row without adding an implicit order.
func (q Relation[T]) TakePtr(ctx context.Context, db DB) (*T, error) {
	q.query = q.query.FirstQuery()
	rows, err := q.All(ctx, db)
	return finder.Pointer(rows, err, pgx.ErrNoRows)
}

// First defaults to primary key order when the generated relation has one.
func (q Relation[T]) First(ctx context.Context, db DB) (T, error) {
	return finder.Value(q.FirstPtr(ctx, db))
}

// FirstPtr shares the result address with preloaded inverse associations.
func (q Relation[T]) FirstPtr(ctx context.Context, db DB) (*T, error) {
	q.query = finder.Ordered(q.query, q.batches)
	return q.TakePtr(ctx, db)
}

// FirstN selects at most n records from the beginning of the current page.
func (q Relation[T]) FirstN(ctx context.Context, db DB, n int) ([]T, error) {
	return q.findRows(ctx, db, finder.Request{Count: n})
}

// LastN preserves the page's original order in the returned slice.
func (q Relation[T]) LastN(ctx context.Context, db DB, n int) ([]T, error) {
	return q.findRows(ctx, db, finder.Request{Count: n, FromEnd: true})
}

func (q Relation[T]) Last(ctx context.Context, db DB) (T, error)     { return q.Nth(ctx, db, -1) }
func (q Relation[T]) LastPtr(ctx context.Context, db DB) (*T, error) { return q.NthPtr(ctx, db, -1) }

// Nth is zero-based. Negative positions count from the end of the page.
func (q Relation[T]) Nth(ctx context.Context, db DB, index int) (T, error) {
	return finder.Value(q.NthPtr(ctx, db, index))
}

func (q Relation[T]) NthPtr(ctx context.Context, db DB, index int) (*T, error) {
	rows, err := q.findRows(ctx, db, finder.At(index))
	return finder.Pointer(rows, err, pgx.ErrNoRows)
}

// Sole checks for a second row before preloading the result.
func (q Relation[T]) Sole(ctx context.Context, db DB) (T, error) {
	return finder.Value(q.SolePtr(ctx, db))
}

func (q Relation[T]) SolePtr(ctx context.Context, db DB) (*T, error) {
	rows, err := q.findRows(ctx, db, finder.Request{Count: 2, Sole: true})
	return finder.Pointer(rows, err, pgx.ErrNoRows)
}

func (q Relation[T]) findRows(ctx context.Context, db DB, req finder.Request) ([]T, error) {
	return finder.Fetch(ctx, db, q.query, q.batches, q.loading, req, arel.PostgreSQL, func(query arel.Select[*T], emit func(T)) error {
		rows, err := queryRows(ctx, db, query.Build)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			row, err := pgx.RowToStructByName[T](rows)
			if err != nil {
				return err
			}
			emit(row)
		}
		return rows.Err()
	})
}

// Key is a typed primary key created by a generated model key function.
type Key[T any] = finder.Key[T]

// NewKey is for generated constructors that supply the declared SQL types.
func NewKey[T any](parts ...arel.Argument) Key[T] { return finder.NewKey[T](parts...) }

// FindMany loads unique keys in request order unless the query has an order.
// A missing result in the requested page returns pgx.ErrNoRows.
func (q Relation[T]) FindMany(ctx context.Context, db DB, keys ...Key[T]) ([]T, error) {
	return finder.Many(ctx, db, q.query, q.batches, q.loading, keys, arel.PostgreSQL, pgx.ErrNoRows, scanIndexed[T])
}
