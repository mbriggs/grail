package sqlite

import (
	"context"
	"database/sql"

	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/record/core"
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
	rel := projected(arel.Query(scope), def.Columns, def.Dest)
	return rel.WithBatchSchema(collection.Batches(*def)).WithSnapshot(def.Snapshot)
}

// AssociationStore binds typed child and link writes for generated associations.
func AssociationStore[T any](table Table[T]) *core.StoreFor[T, DB] {
	if table.Collection == nil {
		return nil
	}
	def := collection.Describe(table.Collection)
	if def.View {
		return nil
	}
	rel := RelationOf(table.Collection)
	store := NewStore(def.Schema, def.Name, def.Keys, def.Writable, def.Timestamps, rel)
	return collection.Configure(*def, store)
}

func connectTable(def Definition[any]) collection.Engine[DB, Execer] {
	rel := From[any](def.Schema, def.Name, def.Columns, def.Dest)
	if def.View {
		rel = FromView[any](def.Schema, def.Name, def.Columns, def.Dest)
	}
	rel = rel.WithBatchSchema(collection.Batches(def)).WithSnapshot(def.Snapshot)
	store := NewStore(def.Schema, def.Name, def.Keys, def.Writable, def.Timestamps, rel)
	return collection.Connect(def, rel.Query(), func(q arel.Select[*any]) collection.Reader[DB, Execer] {
		r := rel
		r.query = q
		return tableReader{r}
	}, store)
}

type tableReader struct{ Relation[any] }

func (r tableReader) Scan(ctx context.Context, db DB, next func() []any) error {
	if r.query.IsNone() || r.query.LimitZero() {
		return finder.EmptyError(r.query, arel.SQLite, nil)
	}
	return scanRows(ctx, db, r.query, func(rows *sql.Rows) error {
		return rows.Scan(scanDestinations(next())...)
	})
}

func (r tableReader) Pages(ctx context.Context, db DB, opts batch.Options[any], visit func(arel.Select[*any]) error) error {
	if visit == nil {
		return r.InBatches(ctx, db, opts, nil)
	}
	return r.InBatches(ctx, db, opts, func(page Relation[any]) error { return visit(page.query) })
}
