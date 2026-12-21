package record

import (
	"github.com/mbriggs/grail/arel"
)

// NewTable binds the generated scan order and write policy once at startup.
func NewTable[T any](def Definition[T]) Table[T] {
	d := eraseDefinition(def)
	stmt := arel.From[*any](d.Schema, d.Name)
	if d.View {
		stmt = arel.FromView[*any](d.Schema, d.Name)
	}
	rel := projected(d.Dialect, stmt, d.Columns, d.Dest).WithBatchSchema(batchSchema(d)).WithSnapshot(d.Snapshot)
	table := Table[T]{Collection: query[T]{def: &def, base: &rel, stmt: rel.query}}
	if !d.View {
		table.store = configureStore(d, newStore(d.Schema, d.Name, d.Keys, d.Writable, d.Timestamps, rel))
	}
	return table
}

// RelationOf opens the full relation API for a generated collection. It
// preserves the current scope, schema order, revision and batch keys.
func RelationOf[T any](scope Collection[T]) Relation[T] {
	if scope == nil {
		return Relation[T]{query: arel.Query(scope)}
	}
	def := scope.definition()
	rel := projected(def.Dialect, arel.Query(scope), def.Columns, def.Dest)
	return rel.WithBatchSchema(batchSchema(*def)).WithSnapshot(def.Snapshot)
}

// AssociationStore binds typed child and link writes for generated associations.
func AssociationStore[T any](table Table[T]) *StoreFor[T] {
	if table.Collection == nil {
		return nil
	}
	def := table.Collection.definition()
	if def.View {
		return nil
	}
	rel := RelationOf(table.Collection)
	store := newStore(def.Schema, def.Name, def.Keys, def.Writable, def.Timestamps, rel)
	return configureStore(*def, store)
}

// Function binds a set-returning function to its generated table's column order.
func Function[T any](table Table[T], schema, name string, args ...arel.Argument) Relation[T] {
	def := table.Collection.definition()
	rel := projected(def.Dialect, arel.Function[*T](schema, name, args...), def.Columns, def.Dest)
	return rel.WithBatchSchema(batchSchema(*def)).WithSnapshot(def.Snapshot)
}
