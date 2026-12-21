// Package core implements driver-independent record writes and cursor metadata.
package core

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/internal/assert"
	"github.com/mbriggs/grail/internal/errtree"
)

// StoreFor shares key, timestamp, optimistic locking and assignment policy.
// The adapter owns statement execution and result decoding.
type StoreFor[T, D any] struct {
	batches                                *BatchSchema[T]
	binarySend                             map[string]string
	lockConflict                           func(D) bool
	snapshot                               func(*T)
	decode                                 func(context.Context, D, arel.Statement) (T, error)
	touch                                  arel.Expr[*T, time.Time]
	collect                                func(context.Context, D, arel.Mutation[*T]) ([]T, error)
	schema, table                          string
	counters, touchable, dates             []string
	indexes                                []UniqueIndex
	keys, writable, timestamps, updateOnly []string

	dialect   arel.Dialect
	versioned bool
}

func NewStoreFor[T, D any](schema, name string, keys, writable, timestamps []string, scan func(context.Context, D, arel.Statement) (T, error), touch arel.Expr[*T, time.Time]) StoreFor[T, D] {
	return StoreFor[T, D]{decode: scan, touch: touch, schema: schema, table: name, keys: slices.Clone(keys), writable: slices.Clone(writable), timestamps: slices.Clone(timestamps)}
}

// WithConflictLock lets an adapter lock the row read after an insert conflict.
func (s StoreFor[T, D]) WithConflictLock(lock func(D) bool) StoreFor[T, D] {
	s.lockConflict = lock
	return s
}

// WithDialect selects the compiler for writes validated without calling
// the adapter's scanner. The default is PostgreSQL.
func (s StoreFor[T, D]) WithDialect(d arel.Dialect) StoreFor[T, D] {
	s.dialect = d
	return s
}

// WithBatchSchema shares the relation's primary key metadata for grouped
// writes. Never substitute an alternate unique key for the store's identity.
func (s StoreFor[T, D]) WithBatchSchema(schema *BatchSchema[T]) StoreFor[T, D] {
	s.batches = schema
	return s
}

// WithSnapshot installs revision capture on single and bulk store results.
func (s StoreFor[T, D]) WithSnapshot(capture func(*T)) StoreFor[T, D] {
	s.snapshot = capture
	return s
}

func (s StoreFor[T, D]) scan(ctx context.Context, db D, stmt arel.Statement) (T, error) {
	row, err := s.decode(ctx, db, stmt)
	if err == nil && s.snapshot != nil {
		s.snapshot(&row)
	}
	return row, err
}

// Table returns the unfiltered table for building explicit association writes.
func (s StoreFor[T, D]) Table() arel.Select[*T] { return arel.From[*T](s.schema, s.table) }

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
	return append(filters, arel.ColumnEqual[*T]("lock_version", keys[len(s.keys)])), nil
}

func (s StoreFor[T, D]) result(row T, err error) (T, error) {
	if s.versioned {
		return staleIfMissing(row, err)
	}
	return row, err
}

func staleIfMissing[T any](row T, err error) (T, error) {
	if err != nil && errtree.Single(err, nil) && errors.Is(err, sql.ErrNoRows) {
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
		filters[i] = arel.ColumnEqual[*T](s.keys[i], v)
	}

	return filters, nil
}

func (s StoreFor[T, D]) Find(ctx context.Context, db D, keys ...any) (T, error) {
	filter, err := s.key(keys)
	if err != nil {
		var zero T
		return zero, err
	}
	return s.scan(ctx, db, arel.From[*T](s.schema, s.table).Where(filter...))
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
	s.checkPrepared(fields, seen)
	fields = slices.Clip(fields)
	if s.versioned {
		if update {
			fields = append(fields, arel.ColumnIncrement[*T]("lock_version", 1))
		} else {
			fields = append(fields, arel.ColumnSet[*T]("lock_version", int64(0)))
		}
	}
	return fields, seen, nil
}

func (s StoreFor[T, D]) checkPrepared(fields []Assignment[T], seen map[string]bool) {
	assert.Equal(len(seen), len(fields), "record: dirty field count")
	for _, f := range fields {
		name := f.Name()
		writable := slices.Contains(s.writable, name)
		assert.That(seen[name] && writable, "record: dirty field outside writable columns")
	}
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
		fields = append(fields, arel.ColumnSetTerm[*T](name, s.clock(name, arel.CurrentTimestamp[*T, time.Time]())))
	}
	return fields, nil
}

func (s StoreFor[T, D]) Create(ctx context.Context, db D, fields ...Assignment[T]) (T, error) {
	fields, err := s.changes(fields, false)
	if err != nil {
		var zero T
		return zero, err
	}
	m := arel.Insert[*T](s.schema, s.table)
	if len(fields) == 0 {
		m = m.DefaultValues()
	} else {
		m = m.Values(fields...)
	}
	return s.scan(ctx, db, m.Returning())
}

func (s StoreFor[T, D]) Update(ctx context.Context, db D, keys []any, fields ...Assignment[T]) (T, error) {
	return s.update(ctx, db, s.Table(), keys, fields)
}

func (s StoreFor[T, D]) update(ctx context.Context, db D, q arel.Select[*T], keys []any, fields []Assignment[T]) (T, error) {
	var zero T
	filter, err := s.writeKey(keys)
	if err != nil {
		return zero, err
	}
	q = q.Where(filter...)
	if len(fields) == 0 {
		return s.result(s.scan(ctx, db, q))
	}
	fields, err = s.changes(fields, true)
	if err != nil {
		return zero, err
	}
	stmt, err := q.FilteredUpdateFor(s.schema, s.table, fields...)
	if err != nil {
		return zero, err
	}
	return s.result(s.scan(ctx, db, stmt.Returning()))
}

func (s StoreFor[T, D]) Destroy(ctx context.Context, db D, keys ...any) (T, error) {
	filter, err := s.writeKey(keys)
	if err != nil {
		var zero T
		return zero, err
	}
	return s.result(s.scan(ctx, db, arel.Delete[*T](s.schema, s.table).Where(filter...).Returning()))
}

// Validate the table and scope even when no rows can match.
func (s StoreFor[T, D]) updateWhere(ctx context.Context, db D, query arel.Select[*T], fields []Assignment[T]) ([]T, error) {
	if query.Grouped() && !slices.Equal(s.keys, s.batches.Primary().Columns) {
		return nil, fmt.Errorf("%s: grouped write requires the store primary key", s.table)
	}
	scope, err := s.batches.WriteScope(query)
	if err != nil {
		return nil, err
	}
	m, err := scope.FilteredUpdateFor(s.schema, s.table, fields...)
	if err != nil {
		return nil, err
	}
	if query.IsNone() || query.LimitZero() {
		_, _, err := m.BuildFor(s.dialect)
		return []T{}, err
	}
	return s.collectBulk(ctx, db, m.Returning())
}
