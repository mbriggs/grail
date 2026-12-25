package record

import (
	"context"
	"errors"
	"slices"

	"github.com/mbriggs/grail/arel"
)

// Definition supplies the column order and policy derived by recordgen.
type Definition[T any] struct {
	Schema, Name                  string
	Columns, Keys, Writable       []string
	Timestamps, UpdateOnly, Dates []string
	Counters, Touchable           []string
	Zoneless                      []string // PostgreSQL timestamp columns without a time zone.

	Dest            func(*T) []any
	Snapshot        func(*T)
	BatchKeys       []BatchKey
	Cursors         map[string]func(*T) any
	IdentityColumns map[string]func(*T) any
	BinaryEquality  map[string]string
	Indexes         []UniqueIndex
	Versioned, View bool
	Dialect         arel.Dialect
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

func batchSchema[T any](d Definition[T]) *BatchSchema[T] {
	return &BatchSchema[T]{Keys: d.BatchKeys, Columns: d.Cursors, IdentityColumns: d.IdentityColumns}
}

// eraseDefinition keeps the concrete row type at the scan and snapshot boundary.
// Both adapters build their stores once for any, independent of the model.
func eraseDefinition[T any](d Definition[T]) Definition[any] {
	out := Definition[any]{
		Dialect: d.Dialect, Schema: d.Schema, Name: d.Name, Columns: d.Columns, Keys: d.Keys,
		Writable: d.Writable, Timestamps: d.Timestamps, UpdateOnly: d.UpdateOnly,
		Dates: d.Dates, Zoneless: d.Zoneless, Versioned: d.Versioned, View: d.View,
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

// Table binds a generated collection to its write operations.
type Table[T any] struct {
	Collection[T]
	store *StoreFor[any]
}

// configureStore applies the same policy to erased collections and typed association writes.
func configureStore[T any](def Definition[T], store StoreFor[T]) *StoreFor[T] {
	store = store.WithUpdateTimestamps(def.UpdateOnly...).WithDateColumns(def.Dates...).WithZonelessColumns(def.Zoneless...)
	store = store.WithCounterColumns(def.Counters...).WithTouchColumns(def.Touchable...)
	store = store.WithUniqueIndexes(def.Indexes...).WithPostgresBinaryEquality(def.BinaryEquality)
	if def.Versioned {
		store = store.WithLockVersion()
	}
	return &store
}

func (s Table[T]) Create(ctx context.Context, db DB, fields ...arel.Assignment[*T]) (T, error) {
	if s.store == nil {
		var zero T
		return zero, errReadOnly
	}
	return value[T](s.store.Create(ctx, db, assignments(fields)...))
}
func (s Table[T]) Update(ctx context.Context, db DB, keys []any, fields ...arel.Assignment[*T]) (T, error) {
	if s.store == nil {
		var zero T
		return zero, errReadOnly
	}
	return value[T](s.store.Update(ctx, db, keys, assignments(fields)...))
}
func (s Table[T]) Find(ctx context.Context, db DB, keys ...any) (T, error) {
	if s.store == nil {
		var zero T
		return zero, errReadOnly
	}
	return value[T](s.store.Find(ctx, db, keys...))
}
func (s Table[T]) Destroy(ctx context.Context, db DB, keys ...any) (T, error) {
	if s.store == nil {
		var zero T
		return zero, errReadOnly
	}
	return value[T](s.store.Destroy(ctx, db, keys...))
}

// DestroyWhere deletes one row by key, but only if it is in scope.
func (s Table[T]) DestroyWhere(ctx context.Context, db DB, scope arel.Scope[*T], keys ...any) (T, error) {
	if s.store == nil {
		var zero T
		return zero, errReadOnly
	}
	return value[T](s.store.DestroyWhere(ctx, db, source(scope), keys...))
}

func (s Table[T]) FindOrCreate(ctx context.Context, db DB, lookup Lookup[T]) (T, bool, error) {
	if s.store == nil {
		var zero T
		return zero, false, errReadOnly
	}
	return found[T](s.store.FindOrCreate(ctx, db, match(lookup)))
}

func (s Table[T]) CreateOrFind(ctx context.Context, db DB, lookup Lookup[T]) (T, bool, error) {
	if s.store == nil {
		var zero T
		return zero, false, errReadOnly
	}
	return found[T](s.store.CreateOrFind(ctx, db, match(lookup)))
}

func match[T any](lookup Lookup[T]) Lookup[any] {
	return Lookup[any]{Match: source(lookup.Match), UniqueIndex: lookup.UniqueIndex}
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
