package sqlite

import (
	"context"
	"database/sql"

	"grail/arel"
	"grail/record"
	"grail/record/internal/assoc"
	"grail/record/internal/identity"
)

type Preloader[T any] = assoc.Preloader[T, DB]
type Association[T, R any] = assoc.Association[T, R, DB, Relation[R]]
type Through[T, M, R any] = assoc.Through[T, M, R, DB, Relation[R]]
type Links[T, M, R any] = assoc.Links[T, M, R, DB, Relation[R], Execer]

type Execer interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}

func Preload[T any](ctx context.Context, db DB, rows []T, associations ...Preloader[T]) error {
	return assoc.Preload(ctx, db, rows, associations...)
}
func (q Relation[T]) Preload(associations ...Preloader[T]) Relation[T] {
	q.loading = q.loading.With(associations...)
	return q
}

func NewAssociation[T, R any](name string, target Relation[R], columns []string, key func(*T) []arel.Argument, assign func(*T, []R)) Association[T, R] {
	return assoc.NewAssociation(name, assoc.Target[R, DB, Relation[R]]{
		Schema: target.batches, Query: target.query, Loading: target.loading, BindBudget: 900,
		Build: func(query arel.Select[R], loading assoc.Loading[R, DB]) Relation[R] {
			q := target
			q.query, q.loading = query, loading
			return q
		}, Batch: target.fetchBatch,
	}, columns, key, assign)
}

func (q Relation[T]) fetchBatch(ctx context.Context, db DB, query arel.Select[T], source string, columns []string, batch [][]arel.Argument, emit func(int, T)) error {
	text, args, err := query.MatchKeysFor(arel.SQLite, source, columns, batch)
	if err != nil {
		return err
	}
	return q.scanIndexed(ctx, db, text, args, emit)
}

func (q Relation[T]) scanIndexed(ctx context.Context, db DB, text string, args []any, emit func(int, T)) error {
	rows, err := db.QueryContext(ctx, text, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var index int
		var row T
		if err := rows.Scan(append([]any{&index}, q.dest(&row)...)...); err != nil {
			return err
		}
		emit(index, row)
	}
	return rows.Err()
}

func NewThrough[T, M, R any](base Association[T, R], middle Relation[M], alias string, owner, local, remote []string) Through[T, M, R] {
	return assoc.NewThrough(base, middle.Query(), alias, owner, local, remote)
}

func NewLinks[T, M, R any](path Through[T, M, R], store record.StoreFor[M, DB], targetKey func(*R) []arel.Argument) Links[T, M, R] {
	return assoc.NewLinks(path, targetKey, store.Create, func(ctx context.Context, db Execer, filters []arel.Predicate[M]) (int64, error) {
		// A SQLite scalar subquery silently takes the first row. Count the pair
		// in the same statement so stale metadata cannot cause a multi-row delete.
		matches := store.Table().Where(filters...)
		count := arel.Scalar[M](arel.Count[M]().SelectFrom(matches))
		stmt, err := matches.Where(count.Eq(1)).FilteredDelete()
		if err != nil {
			return 0, err
		}
		return Exec(ctx, db, stmt)
	})
}

// Excluding omits records by primary key. An empty slice leaves the scope intact.
func (q Relation[T]) Excluding(rows ...T) Relation[T] {
	if len(rows) == 0 {
		return q
	}
	return q.Where(identity.Rows(q.batches, rows))
}

// ExcludingQuery excludes the keys of a scope in the same SQL statement.
func (q Relation[T]) ExcludingQuery(src arel.Source[T]) Relation[T] {
	return q.Where(identity.Query(q.batches, src))
}
