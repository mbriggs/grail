package record

import (
	"context"

	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/internal/sqlcore"
)

func (q Relation[T]) Preload(associations ...Preloader[T]) Relation[T] {
	q.loading = q.loading.With(associations...)
	return q
}

func (q Relation[T]) fetchBatch(ctx context.Context, db DB, query arel.Select[*T], source string, columns []string, batch [][]arel.Argument, emit func(int, T)) error {
	if db != nil && db.Dialect() != q.dialect {
		return ErrDialectMismatch
	}
	text, args, err := sqlcore.MatchKeysFor(query, q.dialect, source, columns, batch)
	if err != nil {
		return err
	}
	return q.scanIndexed(ctx, db, text, args, emit)
}

func (q Relation[T]) scanIndexed(ctx context.Context, db DB, text string, args []any, emit func(int, T)) error {
	return VisitRows(ctx, db, text, args, func(rows Scanner) error {
		var index int
		var row T
		if err := rows.Scan(append([]any{&index}, q.dest(&row)...)...); err != nil {
			return err
		}
		emit(index, row)
		return nil
	})
}

// NewLinks binds through-association changes to the join table.
func NewLinks[T, M, R any](path Through[T, M, R], store StoreFor[M], targetKey func(*R) []arel.Argument) Links[T, M, R] {
	return newLinks(path, targetKey, store.Create, func(ctx context.Context, db DB, filters []arel.Predicate[*M]) (_ int64, failure error) {
		if db.Dialect() != store.dialect {
			return 0, ErrDialectMismatch
		}
		matches := store.Table().Where(filters...)
		if db.Dialect() == arel.PostgreSQL {
			single := arel.Scalar[*M](arel.Bind[*M](int32(1)).SelectFrom(matches))
			stmt, err := sqlcore.FilteredDelete(matches.Where(single.IsNotNull()))
			if err != nil {
				return 0, err
			}
			return Exec(ctx, db, stmt)
		}
		if _, ok := db.(Tx); ok {
			return deleteLink(ctx, db, matches)
		}
		return Transaction(ctx, db, func(tx Tx) (int64, error) { return deleteLink(ctx, tx, matches) })
	})
}

func deleteLink[M any](ctx context.Context, tx DB, matches arel.Select[*M]) (int64, error) {
	// Write first so SQLite holds the writer lock through the ambiguity
	// check. The guard protects duplicate rows even with stale metadata.
	count := arel.Scalar[*M](arel.Count[*M]().SelectFrom(matches))
	stmt, err := sqlcore.FilteredDelete(matches.Where(count.Eq(1)))
	if err != nil {
		return 0, err
	}
	n, err := Exec(ctx, tx, stmt)
	if err != nil || n != 0 {
		return n, err
	}
	query, args, err := matches.Limit(2).BuildCountFor(arel.SQLite)
	if err != nil {
		return 0, err
	}
	var found int
	if err := ScanRow(ctx, tx, query, args, &found); err != nil {
		return 0, err
	}
	if found > 1 {
		return 0, ErrTooManyRows
	}
	return 0, nil
}

// Excluding omits records by primary key. An empty slice leaves the scope intact.
func (q Relation[T]) Excluding(rows ...T) Relation[T] {
	if len(rows) == 0 {
		return q
	}
	return q.Where(excludeRecords(q.batches, rows))
}

// ExcludingQuery excludes the keys of a scope in the same SQL statement.
func (q Relation[T]) ExcludingQuery(src arel.Scope[*T]) Relation[T] {
	return q.Where(excludeScope(q.batches, src))
}
