package collection

import (
	"context"
	"errors"
	"slices"

	"github.com/mbriggs/grail/arel"

	"github.com/mbriggs/grail/record/core"
	"github.com/mbriggs/grail/record/internal/batch"
)

// Definition supplies the column order and policy derived by recordgen.
type Definition[T any] struct {
	Schema, Name                  string
	Columns, Keys, Writable       []string
	Timestamps, UpdateOnly, Dates []string
	Counters, Touchable           []string

	Dest            func(*T) []any
	Snapshot        func(*T)
	BatchKeys       []batch.Key
	Cursors         map[string]func(*T) any
	IdentityColumns map[string]func(*T) any
	BinaryEquality  map[string]string
	Indexes         []core.UniqueIndex
	Versioned, View bool
}

var ErrDefinition = errors.New("record: invalid table definition")

// Check validates hand-written metadata before constructing a table.
// Dest is evaluated once on a fresh row.
func (d Definition[T]) Check() error {
	if !d.validColumns() || len(d.Dest(new(T))) != len(d.Columns) {
		return ErrDefinition
	}
	return nil
}

func (d Definition[T]) validColumns() bool {
	if d.Name == "" || d.Dest == nil || len(d.Columns) == 0 {
		return false
	}
	for _, key := range d.Keys {
		if !slices.Contains(d.Columns, key) {
			return false
		}
	}
	return true
}

func Batches[T any](d Definition[T]) *batch.Schema[T] {
	return &batch.Schema[T]{Keys: d.BatchKeys, Columns: d.Cursors, IdentityColumns: d.IdentityColumns}
}

// Erase keeps the concrete row type at the scan and snapshot boundary.
// Both adapters build their stores once for any, independent of the model.
func Erase[T any](d Definition[T]) Definition[any] {
	out := Definition[any]{
		Schema: d.Schema, Name: d.Name, Columns: d.Columns, Keys: d.Keys,
		Writable: d.Writable, Timestamps: d.Timestamps, UpdateOnly: d.UpdateOnly,
		Dates: d.Dates, Versioned: d.Versioned, View: d.View,
		Counters: d.Counters, Touchable: d.Touchable,
		Dest: d.destinations, Snapshot: d.capture,
		Indexes: d.Indexes, BinaryEquality: d.BinaryEquality,
		BatchKeys: d.BatchKeys, Cursors: readers(d.Cursors), IdentityColumns: readers(d.IdentityColumns),
	}

	return out
}

func readers[T any](cols map[string]func(*T) any) map[string]func(*any) any {
	if len(cols) == 0 {
		return nil
	}
	out := make(map[string]func(*any) any, len(cols))
	for name, read := range cols {
		out[name] = func(v *any) any { return read((*v).(*T)) }
	}
	return out
}

func (d Definition[T]) destinations(v *any) []any {
	row := new(T)
	*v = row
	return d.Dest(row)
}

func (d Definition[T]) capture(v *any) {
	if d.Snapshot != nil {
		d.Snapshot((*v).(*T))
	}
}

var errReadOnly = errors.New("record: views support collection reads only")

type Store[T, D, E any] struct {
	Collection Collection[T, D, E]
	store      *core.StoreFor[any, D]
}

type Engine[D, E any] struct {
	reader func(arel.Select[*any]) Reader[D, E]
	store  *core.StoreFor[any, D]
	stmt   arel.Select[*any]
}

func New[T, D, E any](def Definition[T], engine Engine[D, E]) Store[T, D, E] {
	q := query[T, D, E]{reader: engine.reader, def: &def, stmt: engine.stmt}
	return Store[T, D, E]{Collection: q, store: engine.store}
}

func Connect[D, E any](def Definition[any], stmt arel.Select[*any], reader func(arel.Select[*any]) Reader[D, E], store core.StoreFor[any, D]) Engine[D, E] {
	if def.View {
		return Engine[D, E]{stmt: stmt, reader: reader}
	}
	return Engine[D, E]{reader: reader, store: Configure(def, store), stmt: stmt}
}

// Configure applies the same policy to erased collections and typed association writes.
func Configure[T, D any](def Definition[T], store core.StoreFor[T, D]) *core.StoreFor[T, D] {
	store = store.WithUpdateTimestamps(def.UpdateOnly...).WithDateColumns(def.Dates...)
	store = store.WithCounterColumns(def.Counters...).WithTouchColumns(def.Touchable...)
	store = store.WithUniqueIndexes(def.Indexes...).WithPostgresBinaryEquality(def.BinaryEquality)
	if def.Versioned {
		store = store.WithLockVersion()
	}
	return &store
}

func (s Store[T, D, E]) Create(ctx context.Context, db D, fields ...arel.Assignment[*T]) (T, error) {
	if s.store == nil {
		var zero T
		return zero, errReadOnly
	}
	return value[T](s.store.Create(ctx, db, assignments(fields)...))
}
func (s Store[T, D, E]) Update(ctx context.Context, db D, keys []any, fields ...arel.Assignment[*T]) (T, error) {
	if s.store == nil {
		var zero T
		return zero, errReadOnly
	}
	return value[T](s.store.Update(ctx, db, keys, assignments(fields)...))
}
func (s Store[T, D, E]) Find(ctx context.Context, db D, keys ...any) (T, error) {
	if s.store == nil {
		var zero T
		return zero, errReadOnly
	}
	return value[T](s.store.Find(ctx, db, keys...))
}
func (s Store[T, D, E]) Destroy(ctx context.Context, db D, keys ...any) (T, error) {
	if s.store == nil {
		var zero T
		return zero, errReadOnly
	}
	return value[T](s.store.Destroy(ctx, db, keys...))
}

func (s Store[T, D, E]) FindOrCreate(ctx context.Context, db D, lookup core.Lookup[T]) (T, bool, error) {
	if s.store == nil {
		var zero T
		return zero, false, errReadOnly
	}
	return found[T](s.store.FindOrCreate(ctx, db, match(lookup)))
}

func (s Store[T, D, E]) CreateOrFind(ctx context.Context, db D, lookup core.Lookup[T]) (T, bool, error) {
	if s.store == nil {
		var zero T
		return zero, false, errReadOnly
	}
	return found[T](s.store.CreateOrFind(ctx, db, match(lookup)))
}

func match[T any](lookup core.Lookup[T]) core.Lookup[any] {
	return core.Lookup[any]{Match: source(lookup.Match), UniqueIndex: lookup.UniqueIndex}
}

func found[T any](v any, created bool, err error) (T, bool, error) {
	row, err := value[T](v, err)
	return row, created, err
}

func value[T any](v any, err error) (T, error) {
	if err != nil {
		var zero T
		return zero, err
	}
	return *v.(*T), nil
}
