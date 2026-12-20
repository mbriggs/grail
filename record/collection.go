package record

import (
	"context"

	"github.com/jackc/pgx/v5"
	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/record/internal/batch"
	"github.com/mbriggs/grail/record/internal/collection"
	"github.com/mbriggs/grail/record/internal/finder"
)

// Collection is a composable, typed scope on generated records.
type Collection[T any] = collection.Collection[T, DB, Execer]

// Definition describes a generated table and its positional scan order.
type Definition[T any] = collection.Definition[T]

// Table holds a generated collection and its typed write operations.
type Table[T any] = collection.Store[T, DB, Execer]

// NewTable binds the scan destinations and write policy emitted by recordgen.
func NewTable[T any](def Definition[T]) Table[T] {
	return collection.New(def, connectTable(collection.Erase(def)))
}

// RelationOf opens the full relation API for a generated collection. It
// preserves the current scope, schema order, revision and batch keys.
func RelationOf[T any](scope Collection[T]) Relation[T] {
	if scope == nil {
		return Relation[T]{query: arel.Query(scope)}
	}
	def := collection.Describe(scope)
	rel := Relation[T]{query: arel.Query(scope)}
	return tableRelation(rel, *def)
}

func tableRelation[T any](rel Relation[T], def Definition[T]) Relation[T] {
	rel = rel.WithBatchSchema(collection.Batches(def)).WithSnapshot(def.Snapshot)
	rel.decode = func(row pgx.CollectableRow) (T, error) {
		var dst T
		err := row.Scan(def.Dest(&dst)...)
		return dst, err
	}
	return rel
}

// AssociationStore binds typed child and link writes for generated associations.
func AssociationStore[T any](table Table[T]) *Store[T] {
	if table.Collection == nil {
		return nil
	}
	def := collection.Describe(table.Collection)
	if def.View {
		return nil
	}
	rel := RelationOf(table.Collection)
	store := storeWithDecoder(def.Schema, def.Name, def.Keys, def.Writable, def.Timestamps, rel.decode, Columns[T](def.Columns...)).WithBatchSchema(rel.batches).WithSnapshot(def.Snapshot)
	return collection.Configure(*def, store)
}

func connectTable(def Definition[any]) collection.Engine[DB, Execer] {
	columns := Columns[any](def.Columns...)
	rel := From[any](def.Schema, def.Name)
	if def.View {
		rel = FromView[any](def.Schema, def.Name)
	}
	rel = tableRelation(ProjectRecord(rel, columns), def)
	store := storeWithDecoder(def.Schema, def.Name, def.Keys, def.Writable, def.Timestamps, rel.decode, columns).WithBatchSchema(rel.batches).WithSnapshot(def.Snapshot)
	return collection.Connect(def, rel.Query(), func(q arel.Select[*any]) collection.Reader[DB, Execer] {
		r := rel
		r.query = q
		return tableReader{r}
	}, store)
}

type tableReader struct{ Relation[any] }

func (r tableReader) Scan(ctx context.Context, db DB, next func() []any) error {
	if r.query.IsNone() || r.query.LimitZero() {
		return finder.EmptyError(r.query, arel.PostgreSQL, nil)
	}
	rows, err := queryRows(ctx, db, r.query.Build)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		if err := rows.Scan(next()...); err != nil {
			return err
		}
	}
	return rows.Err()
}

func (r tableReader) Pages(ctx context.Context, db DB, opts batch.Options[any], visit func(arel.Select[*any]) error) error {
	if visit == nil {
		return r.InBatches(ctx, db, opts, nil)
	}
	return r.InBatches(ctx, db, opts, func(page Relation[any]) error { return visit(page.query) })
}
