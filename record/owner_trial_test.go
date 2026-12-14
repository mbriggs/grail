package record

import (
	"context"
	"errors"
	"slices"

	"grail/arel"
)

// Test-only adapter for a direct association's For result. The caller
// supplies the original owner scope, before any further query composition.
type OwnerTrial[T, D any] struct {
	Store StoreFor[T, D]
	Scope arel.Source[T]
}

func (o OwnerTrial[T, D]) Create(ctx context.Context, db D, fields ...Assignment[T]) (T, error) {
	s := o.Store
	owner, err := o.Scope.Query().LookupFields(s.schema, s.table)
	if err != nil {
		var zero T
		return zero, err
	}
	// Duplicate owner assignments fail in the store before execution.
	return s.Create(ctx, db, slices.Concat(owner, fields)...)
}

func (o OwnerTrial[T, D]) Update(ctx context.Context, db D, keys []any, fields ...Assignment[T]) (T, error) {
	var zero T
	s := o.Store
	q := o.Scope.Query().Project()
	owner, err := q.LookupFields(s.schema, s.table)
	if err != nil {
		return zero, err
	}
	for _, f := range fields {
		for _, col := range owner {
			if f.Name() == col.Name() {
				return zero, errors.New("association update cannot reassign the owner")
			}
		}
	}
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
	row, err := s.result(s.scan(ctx, db, stmt.Returning()))
	if err == nil {
		err = s.advanceTouch(db, keys)
	}
	return row, err
}
