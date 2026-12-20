package sqlite

import (
	"context"
	"database/sql"

	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/internal/errtree"
	"github.com/mbriggs/grail/internal/sqlrow"
	"github.com/mbriggs/grail/record/core"
	"github.com/mbriggs/grail/record/internal/assoc"
	"github.com/mbriggs/grail/record/internal/identity"
)

type Preloader[T any] = assoc.Preloader[T, DB]
type Association[T, R any] = assoc.Association[T, R, DB, Relation[R]]
type Through[T, M, R any] = assoc.Through[T, M, R, DB, Relation[R]]
type Links[T, M, R any] = assoc.Links[T, M, R, DB, Relation[R], LinkWriter]

type Execer interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}

// LinkWriter can check for duplicate links after a guarded delete.
// Pool and connection wrappers must expose BeginTx. Other handles must
// already be in a transaction, like *sql.Tx and *Tx.
type LinkWriter interface {
	DB
	Execer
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
		Schema: target.batches, Query: target.query, Loading: target.loading, Dialect: arel.SQLite,
		Build: func(query arel.Select[*R], loading assoc.Loading[R, DB]) Relation[R] {
			q := target
			q.query, q.loading = query, loading
			return q
		}, Batch: target.fetchBatch,
	}, columns, key, assign)
}

func (q Relation[T]) fetchBatch(ctx context.Context, db DB, query arel.Select[*T], source string, columns []string, batch [][]arel.Argument, emit func(int, T)) error {
	text, args, err := query.MatchKeysFor(arel.SQLite, source, columns, batch)
	if err != nil {
		return err
	}
	return q.scanIndexed(ctx, db, text, args, emit)
}

func (q Relation[T]) scanIndexed(ctx context.Context, db DB, text string, args []any, emit func(int, T)) (failure error) {
	rows, err := db.QueryContext(ctx, text, args...)
	if err != nil {
		return err
	}
	defer func() { errtree.Append(&failure, rows.Close()) }()
	for rows.Next() {
		var index int
		var row T
		if err := rows.Scan(append([]any{&index}, scanDestinations(q.dest(&row))...)...); err != nil {
			return err
		}
		emit(index, row)
	}
	return rows.Err()
}

func NewThrough[T, M, R any](base Association[T, R], middle Relation[M], alias string, owner, local, remote []string) Through[T, M, R] {
	return assoc.NewThrough(base, middle.Query(), alias, owner, local, remote)
}

func NewLinks[T, M, R any](path Through[T, M, R], store core.StoreFor[M, DB], targetKey func(*R) []arel.Argument) Links[T, M, R] {
	return assoc.NewLinks(path, targetKey, store.Create, func(ctx context.Context, db LinkWriter, filters []arel.Predicate[*M]) (_ int64, failure error) {
		matches := store.Table().Where(filters...)
		conn, ok := db.(interface {
			BeginTx(context.Context, *sql.TxOptions) (*sql.Tx, error)
		})
		if !ok {
			return deleteLink(ctx, db, matches)
		}
		tx, err := conn.BeginTx(ctx, nil)
		if err != nil {
			return 0, err
		}
		defer sqlrow.Rollback(tx, &failure)
		n, err := deleteLink(ctx, tx, matches)
		if err != nil {
			return 0, err
		}
		if err := tx.Commit(); err != nil {
			return 0, err
		}
		return n, nil
	})
}

func deleteLink[M any](ctx context.Context, tx LinkWriter, matches arel.Select[*M]) (int64, error) {
	// Write first so SQLite holds the writer lock through the ambiguity
	// check. The guard protects duplicate rows even with stale metadata.
	count := arel.Scalar[*M](arel.Count[*M]().SelectFrom(matches))
	stmt, err := matches.Where(count.Eq(1)).FilteredDelete()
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
	if err := sqlrow.Scan(ctx, tx, query, args, &found); err != nil {
		return 0, err
	}
	if found > 1 {
		return 0, core.ErrTooManyRows
	}
	return 0, nil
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
