package record

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"grail/arel"
	"grail/record/internal/txhooks"
)

// Store holds the write policy derived from a single table. Generated wrappers
// supply arguments in primary key order and never expose unscoped mutations.
type Store[T any] = StoreFor[T, DB]

// StoreFor shares key, timestamp, optimistic locking and assignment policy.
// The adapter owns statement execution and result decoding.
type StoreFor[T, D any] struct {
	binarySend   map[string]string
	touchKey     func(*T) []any
	lockConflict func(D) bool
	scan         func(context.Context, D, arel.Statement) (T, error)
	touch        arel.Expr[T, time.Time]
	collect      func(context.Context, D, arel.Mutation[T]) ([]T, error)

	counters, touchable, dates             []string
	indexes                                []UniqueIndex
	versioned                              bool
	schema, table                          string
	keys, writable, timestamps, updateOnly []string
}

func NewStore[T any](schema, name string, keys, writable, timestamps []string, columns ...arel.Term[T]) Store[T] {
	columns = slices.Clone(columns)
	scan := func(ctx context.Context, db DB, stmt arel.Statement) (T, error) {
		switch s := stmt.(type) {
		case arel.Select[T]:
			stmt = s.Project(columns...)
		case arel.Mutation[T]:
			stmt = s.Returning(columns...)
		}
		return scanOne[T](ctx, db, stmt)
	}
	store := NewStoreFor(schema, name, keys, writable, timestamps, scan, arel.ClockTimestamp[T]())
	store.lockConflict = func(db DB) bool { _, ok := db.(pgx.Tx); return ok }
	return store.WithBulkScanner(func(ctx context.Context, db DB, m arel.Mutation[T]) ([]T, error) {
		return Scan[T](ctx, db, m.Returning(columns...))
	})
}

func NewStoreFor[T, D any](schema, name string, keys, writable, timestamps []string, scan func(context.Context, D, arel.Statement) (T, error), touch arel.Expr[T, time.Time]) StoreFor[T, D] {
	return StoreFor[T, D]{scan: scan, touch: touch, schema: schema, table: name, keys: slices.Clone(keys), writable: slices.Clone(writable), timestamps: slices.Clone(timestamps)}
}

// Table returns the unfiltered table for building explicit association writes.
func (s StoreFor[T, D]) Table() arel.Select[T] { return arel.From[T](s.schema, s.table) }

// WithUpdateTimestamps leaves insert defaults to the database.
func (s StoreFor[T, D]) WithUpdateTimestamps(names ...string) StoreFor[T, D] {
	s.updateOnly = slices.Clone(names)
	return s
}

// WithLockVersion requires the expected version after the primary key on writes.
func (s StoreFor[T, D]) WithLockVersion() StoreFor[T, D] {
	s.versioned = true
	return s
}

func (s StoreFor[T, D]) writeKey(keys []any) ([]Predicate[T], error) {
	if !s.versioned {
		return s.key(keys)
	}
	if len(keys) != len(s.keys)+1 {
		return nil, fmt.Errorf("%s: expected primary key and lock_version", s.table)
	}
	filters, err := s.key(keys[:len(s.keys)])
	if err != nil {
		return nil, err
	}
	return append(filters, arel.Column[T, any]("lock_version").Eq(keys[len(s.keys)])), nil
}

func (s StoreFor[T, D]) result(row T, err error) (T, error) {
	if s.versioned && errors.Is(err, sql.ErrNoRows) {
		return row, ErrStale
	}
	return row, err
}

func (s StoreFor[T, D]) key(values []any) ([]Predicate[T], error) {
	if len(s.keys) == 0 || len(values) != len(s.keys) {
		return nil, fmt.Errorf("%s: expected a complete primary key", s.table)
	}
	filters := make([]Predicate[T], len(values))
	for i, v := range values {
		filters[i] = arel.Column[T, any](s.keys[i]).Eq(v)
	}
	return filters, nil
}

func (s StoreFor[T, D]) Find(ctx context.Context, db D, keys ...any) (T, error) {
	filter, err := s.key(keys)
	if err != nil {
		var zero T
		return zero, err
	}
	return s.scan(ctx, db, arel.From[T](s.schema, s.table).Where(filter...))
}

func (s StoreFor[T, D]) prepareFields(fields []Assignment[T], update bool) ([]Assignment[T], map[string]bool, error) {
	seen := map[string]bool{}
	for _, f := range fields {
		name := f.Name()
		if seen[name] || (s.versioned && name == "lock_version") || !slices.Contains(s.writable, name) || update && slices.Contains(s.keys, name) {
			return nil, nil, fmt.Errorf("%s: duplicate or unwritable column %q", s.table, name)
		}
		seen[name] = true
	}
	fields = slices.Clip(fields)
	if s.versioned {
		v := arel.Column[T, int64]("lock_version")
		if update {
			fields = append(fields, v.SetExpr(v.Expr().Add(1)))
		} else {
			fields = append(fields, v.Set(0))
		}
	}
	return fields, seen, nil
}

func (s StoreFor[T, D]) changes(fields []Assignment[T], update bool) ([]Assignment[T], error) {
	fields, seen, err := s.prepareFields(fields, update)
	if err != nil {
		return nil, err
	}
	stamps := s.timestamps
	if update && len(s.updateOnly) > 0 {
		stamps = slices.Concat(stamps, s.updateOnly)
	}
	for _, name := range stamps {
		if seen[name] || update && (creationStamp(name) || slices.Contains(s.keys, name)) {
			continue
		}
		fields = append(fields, arel.Column[T, time.Time](name).SetExpr(s.clock(name, arel.CurrentTimestamp[T, time.Time]())))
	}
	return fields, nil
}

func (s StoreFor[T, D]) Create(ctx context.Context, db D, fields ...Assignment[T]) (T, error) {
	fields, err := s.changes(fields, false)
	if err != nil {
		var zero T
		return zero, err
	}
	m := arel.Insert[T](s.schema, s.table)
	if len(fields) == 0 {
		m = m.DefaultValues()
	} else {
		m = m.Values(fields...)
	}
	return s.scan(ctx, db, m.Returning())
}

func (s StoreFor[T, D]) Update(ctx context.Context, db D, keys []any, fields ...Assignment[T]) (T, error) {
	var zero T
	filter, err := s.writeKey(keys)
	if err != nil {
		return zero, err
	}
	if len(fields) == 0 {
		return s.result(s.scan(ctx, db, arel.From[T](s.schema, s.table).Where(filter...)))
	}
	fields, err = s.changes(fields, true)
	if err != nil {
		return zero, err
	}
	row, err := s.result(s.scan(ctx, db, arel.Update[T](s.schema, s.table).Set(fields...).Where(filter...).Returning()))
	if err == nil {
		err = s.advanceTouch(db, keys)
	}
	return row, err
}

func (s StoreFor[T, D]) Destroy(ctx context.Context, db D, keys ...any) (T, error) {
	filter, err := s.writeKey(keys)
	if err != nil {
		var zero T
		return zero, err
	}
	row, err := s.result(s.scan(ctx, db, arel.Delete[T](s.schema, s.table).Where(filter...).Returning()))
	if err == nil {
		if scope, key, old := s.pendingTouch(db, keys); old != nil {
			err = txhooks.Set(scope, key, nil)
		}
	}
	return row, err
}

// Validate the table and scope even when no rows can match.
func (s StoreFor[T, D]) updateWhere(ctx context.Context, db D, query arel.Select[T], fields []Assignment[T]) ([]T, error) {
	m, err := query.Project().FilteredUpdateFor(s.schema, s.table, fields...)
	if err != nil {
		return nil, err
	}
	if query.IsNone() {
		return []T{}, nil
	}
	return s.collectVersioned(ctx, db, m)
}
