package record

import (
	"context"

	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/internal/sqlcore"
	engine "github.com/mbriggs/grail/record/internal/core"
)

// Collection is a composable, typed scope on generated records.
type Collection[T any] = engine.Collection[T, DB, DB]

// Definition describes a generated table and its positional scan order.
type Definition[T any] = engine.Definition[T]

// Table holds a generated collection and its typed write operations.
type Table[T any] = engine.Store[T, DB, DB]

// NewTable binds the scan destinations and write policy emitted by recordgen.
func NewTable[T any](def Definition[T]) Table[T] {
	return engine.New(def, connectTable(engine.Erase(def)))
}

// RelationOf opens the full relation API for a generated collection. It
// preserves the current scope, schema order, revision and batch keys.
func RelationOf[T any](scope Collection[T]) Relation[T] {
	if scope == nil {
		return Relation[T]{query: arel.Query(scope)}
	}
	def := engine.Describe(scope)
	rel := projected(def.Dialect, arel.Query(scope), def.Columns, def.Dest)
	return rel.WithBatchSchema(engine.Batches(*def)).WithSnapshot(def.Snapshot)
}

// AssociationStore binds typed child and link writes for generated associations.
func AssociationStore[T any](table Table[T]) *StoreFor[T, DB] {
	if table.Collection == nil {
		return nil
	}
	def := engine.Describe(table.Collection)
	if def.View {
		return nil
	}
	rel := RelationOf(table.Collection)
	store := newStore(def.Schema, def.Name, def.Keys, def.Writable, def.Timestamps, rel)
	return engine.Configure(*def, store)
}

func connectTable(def Definition[any]) engine.Engine[DB, DB] {
	stmt := arel.From[*any](def.Schema, def.Name)
	if def.View {
		stmt = arel.FromView[*any](def.Schema, def.Name)
	}
	rel := projected(def.Dialect, stmt, def.Columns, def.Dest)
	rel = rel.WithBatchSchema(engine.Batches(def)).WithSnapshot(def.Snapshot)
	store := newStore(def.Schema, def.Name, def.Keys, def.Writable, def.Timestamps, rel)
	return engine.Connect(def, rel.Query(), func(q arel.Select[*any]) engine.Reader[DB, DB] {
		r := rel
		r.query = q
		return tableReader{r}
	}, store)
}

type tableReader struct{ Relation[any] }

func (r tableReader) Scan(ctx context.Context, db DB, next func() []any) error {
	if db != nil && db.Dialect() != r.dialect {
		return ErrDialectMismatch
	}
	if sqlcore.IsNone(r.query) || sqlcore.LimitZero(r.query) {
		return engine.EmptyError(r.query, r.dialect, nil)
	}
	return scanRows(ctx, db, r.query, func(rows Scanner) error {
		return rows.Scan(next()...)
	})
}

func (r tableReader) Pages(ctx context.Context, db DB, opts engine.BatchOptions[any], visit func(arel.Select[*any]) error) error {
	if visit == nil {
		return r.InBatches(ctx, db, opts, nil)
	}
	return r.InBatches(ctx, db, opts, func(page Relation[any]) error { return visit(page.query) })
}

// Function binds a set-returning function to its generated table's column order.
func Function[T any](table Table[T], schema, name string, args ...arel.Argument) Relation[T] {
	def := engine.Describe(table.Collection)
	rel := projected(def.Dialect, arel.Function[*T](schema, name, args...), def.Columns, def.Dest)
	return rel.WithBatchSchema(engine.Batches(*def)).WithSnapshot(def.Snapshot)
}
