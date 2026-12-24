package record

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
	"github.com/mbriggs/grail/internal/sqlcore"
)

// StoreFor shares key, timestamp, optimistic locking and assignment policy.
// AssociationStore binds it to the metadata of a generated table.
type StoreFor[T any] struct {
	batches                                *BatchSchema[T]
	binarySend                             map[string]string
	scan                                   func(context.Context, DB, arel.Statement) (T, error)
	touch                                  arel.Expr[*T, time.Time]
	collect                                func(context.Context, DB, arel.Mutation[*T]) ([]T, error)
	schema, table                          string
	counters, touchable, dates             []string
	indexes                                []UniqueIndex
	keys, writable, timestamps, updateOnly []string

	dialect   arel.Dialect
	versioned bool
}

func newStoreFor[T any](schema, name string, keys, writable, timestamps []string, scan func(context.Context, DB, arel.Statement) (T, error), touch arel.Expr[*T, time.Time]) StoreFor[T] {
	return StoreFor[T]{scan: scan, touch: touch, schema: schema, table: name, keys: slices.Clone(keys), writable: slices.Clone(writable), timestamps: slices.Clone(timestamps)}
}

// WithBatchSchema shares the relation's primary key metadata for grouped
// writes. Never substitute an alternate unique key for the store's identity.
func (s StoreFor[T]) WithBatchSchema(schema *BatchSchema[T]) StoreFor[T] {
	s.batches = schema
	return s
}

// Table returns the unfiltered table for building explicit association writes.
func (s StoreFor[T]) Table() arel.Select[*T] { return arel.From[*T](s.schema, s.table) }

// WithUpdateTimestamps leaves insert defaults to the database.
func (s StoreFor[T]) WithUpdateTimestamps(names ...string) StoreFor[T] {
	s.updateOnly = slices.Clone(names)
	return s
}

// WithLockVersion requires the expected version after the primary key on writes.
func (s StoreFor[T]) WithLockVersion() StoreFor[T] {
	s.versioned = true
	return s
}

func (s StoreFor[T]) writeKey(keys []any) ([]Predicate[T], error) {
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
	return append(filters, arel.Column[*T, any]("lock_version").Eq(keys[len(s.keys)])), nil
}

func (s StoreFor[T]) result(row T, err error) (T, error) {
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

func (s StoreFor[T]) key(values []any) ([]Predicate[T], error) {
	if len(s.keys) == 0 || len(values) != len(s.keys) {
		return nil, fmt.Errorf("%s: expected a complete primary key", s.table)
	}
	filters := make([]Predicate[T], len(values))
	for i, v := range values {
		filters[i] = arel.Column[*T, any](s.keys[i]).Eq(v)
	}

	return filters, nil
}

func (s StoreFor[T]) Find(ctx context.Context, db DB, keys ...any) (T, error) {
	filter, err := s.key(keys)
	if err != nil {
		var zero T
		return zero, err
	}
	return s.scan(ctx, db, arel.From[*T](s.schema, s.table).Where(filter...))
}

func (s StoreFor[T]) prepareFields(fields []Assignment[T], update bool) ([]Assignment[T], map[string]bool, error) {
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
			fields = append(fields, advanceVersion[T]())
		} else {
			fields = append(fields, arel.Column[*T, int64]("lock_version").Set(0))
		}
	}
	return fields, seen, nil
}

func (s StoreFor[T]) checkPrepared(fields []Assignment[T], seen map[string]bool) {
	assert.Equal(len(seen), len(fields), "record: dirty field count")
	for _, f := range fields {
		name := f.Name()
		writable := slices.Contains(s.writable, name)
		assert.That(seen[name] && writable, "record: dirty field outside writable columns")
	}
}

func (s StoreFor[T]) changes(fields []Assignment[T], update bool) ([]Assignment[T], error) {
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
		fields = append(fields, arel.Column[*T, time.Time](name).SetExpr(s.clock(name, sqlcore.CurrentTimestamp[*T, time.Time]())))
	}
	return fields, nil
}

func (s StoreFor[T]) Create(ctx context.Context, db DB, fields ...Assignment[T]) (T, error) {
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

func (s StoreFor[T]) Update(ctx context.Context, db DB, keys []any, fields ...Assignment[T]) (T, error) {
	return s.update(ctx, db, s.Table(), keys, fields)
}

func (s StoreFor[T]) update(ctx context.Context, db DB, q arel.Select[*T], keys []any, fields []Assignment[T]) (T, error) {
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
	stmt, err := sqlcore.FilteredUpdateFor(q, s.schema, s.table, fields...)
	if err != nil {
		return zero, err
	}
	return s.result(s.scan(ctx, db, stmt.Returning()))
}

func (s StoreFor[T]) Destroy(ctx context.Context, db DB, keys ...any) (T, error) {
	filter, err := s.writeKey(keys)
	if err != nil {
		var zero T
		return zero, err
	}
	return s.result(s.scan(ctx, db, arel.Delete[*T](s.schema, s.table).Where(filter...).Returning()))
}

// DestroyWhere deletes one row by key, but only if it is still in scope, such as
// the records of one parent. The check is part of the DELETE, so a row that moved
// to another parent stays. The scope needs a Where filter and nothing else. A row
// outside it returns the same error as a missing one.
func (s StoreFor[T]) DestroyWhere(ctx context.Context, db DB, scope arel.Scope[*T], keys ...any) (T, error) {
	var zero T
	if scope == nil {
		return zero, fmt.Errorf("%s: missing delete scope", s.table)
	}
	if db != nil && db.Dialect() != s.dialect {
		return zero, ErrDialectMismatch
	}
	filter, err := s.writeKey(keys)
	if err != nil {
		return zero, err
	}
	query := arel.Query(scope).Project() // A record's own columns are not a filter.
	// Check the scope alone first. The key would hide a forgotten filter.
	stmt, err := sqlcore.FilteredDeleteFor(query, s.schema, s.table)
	if err != nil {
		return zero, err
	}
	stmt = stmt.Where(filter...)
	if sqlcore.IsNone(query) {
		if _, _, err := stmt.BuildFor(s.dialect); err != nil {
			return zero, err
		}
		return s.result(zero, sql.ErrNoRows)
	}
	return s.result(s.scan(ctx, db, stmt.Returning()))
}

// Validate the table and scope even when no rows can match.
func (s StoreFor[T]) updateWhere(ctx context.Context, db DB, query arel.Select[*T], fields []Assignment[T]) ([]T, error) {
	if sqlcore.Grouped(query) && !slices.Equal(s.keys, s.batches.Primary().Columns) {
		return nil, fmt.Errorf("%s: grouped write requires the store primary key", s.table)
	}
	scope, err := s.batches.WriteScope(query)
	if err != nil {
		return nil, err
	}
	m, err := sqlcore.FilteredUpdateFor(scope, s.schema, s.table, fields...)
	if err != nil {
		return nil, err
	}
	if sqlcore.IsNone(query) || sqlcore.LimitZero(query) {
		_, _, err := m.BuildFor(s.dialect)
		return []T{}, err
	}
	return s.collectBulk(ctx, db, m.Returning())
}

func advanceVersion[T any]() Assignment[T] {
	version := arel.Column[*T, int64]("lock_version")
	return version.SetExpr(version.Expr().Add(1))
}
