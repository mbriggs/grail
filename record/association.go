package record

import (
	"context"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/record/internal/assoc"
	"github.com/mbriggs/grail/record/internal/identity"
)

type Preloader[T any] = assoc.Preloader[T, DB]
type Association[T, R any] = assoc.Association[T, R, DB, Relation[R]]

func Preload[T any](ctx context.Context, db DB, rows []T, associations ...Preloader[T]) error {
	return assoc.Preload(ctx, db, rows, associations...)
}
func (q Relation[T]) Preload(associations ...Preloader[T]) Relation[T] {
	q.loading = q.loading.With(associations...)
	return q
}

func NewAssociation[T, R any](name string, target Relation[R], columns []string, key func(*T) []arel.Argument, assign func(*T, []R)) Association[T, R] {
	return assoc.NewAssociation(name, assoc.Target[R, DB, Relation[R]]{
		Schema: target.batches, Query: target.query, Loading: target.loading, Dialect: arel.PostgreSQL,
		Build: func(query arel.Select[*R], loading assoc.Loading[R, DB]) Relation[R] {
			q := target
			q.query, q.loading = query, loading
			return q
		}, Batch: target.fetchBatch,
	}, columns, key, assign)
}

func (target Relation[R]) fetchBatch(ctx context.Context, db DB, q arel.Select[*R], source string, columns []string, batch [][]arel.Argument, emit func(int, R)) error {
	text, args, err := q.MatchKeysFor(arel.PostgreSQL, source, columns, batch)
	if err != nil {
		return err
	}
	return target.scanIndexed(ctx, db, text, args, emit)
}

func (target Relation[R]) scanIndexed(ctx context.Context, db DB, text string, args []any, emit func(int, R)) error {
	rows, err := db.Query(ctx, text, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	decode := target.decoder()
	for rows.Next() {
		row := indexedRow{CollectableRow: rows}
		v, err := decode(&row)
		if err != nil {
			return err
		}
		emit(row.index, v)
	}
	return rows.Err()
}

// indexedRow consumes the leading position separately so the relation's
// decoder sees exactly its usual model projection.
type indexedRow struct {
	pgx.CollectableRow
	index int
}

func (r *indexedRow) FieldDescriptions() []pgconn.FieldDescription {
	return r.CollectableRow.FieldDescriptions()[1:]
}
func (r *indexedRow) Scan(dest ...any) error {
	return r.CollectableRow.Scan(append([]any{&r.index}, dest...)...)
}

// Excluding omits records by primary key. An empty slice leaves the scope intact.
func (q Relation[T]) Excluding(rows ...T) Relation[T] {
	if len(rows) == 0 {
		return q
	}
	return q.Where(identity.Rows(q.batches, rows))
}

// ExcludingQuery excludes the keys of a scope in the same SQL statement.
func (q Relation[T]) ExcludingQuery(src arel.Source[*T]) Relation[T] {
	return q.Where(identity.Query(q.batches, src))
}
