package record

import (
	"context"
	"errors"
	"slices"

	"github.com/mbriggs/grail/arel"
)

// ChildWrites supplies single-record writes on a generated direct association.
// The owner scope is captured before any further query composition.
type ChildWrites[T, D any] struct {
	store *StoreFor[T, D]
	scope arel.Select[*T]
	plan  func(T, bool) ([]any, Row[T], error)
}

// ForOwner connects a generated revision reader to a direct foreign-key scope.
func (s *StoreFor[T, D]) ForOwner(scope arel.Select[*T], plan func(T, bool) ([]any, Row[T], error)) ChildWrites[T, D] {
	return ChildWrites[T, D]{s, scope, plan}
}

// Create takes the foreign key from the owner. Supplying it again is an error.
func (w ChildWrites[T, D]) Create(ctx context.Context, db D, fields ...Assignment[T]) (T, error) {
	return w.write(ctx, db, nil, fields, false)
}

// Update applies explicit assignments using the loaded key and version.
func (w ChildWrites[T, D]) Update(ctx context.Context, db D, current T, fields ...Assignment[T]) (T, error) {
	var zero T
	if w.plan == nil {
		return zero, errors.New("record: missing child write policy")
	}
	keys, _, err := w.plan(current, false)
	if err != nil {
		return zero, err
	}
	if keys == nil {
		return zero, errors.New("record: association update requires a persisted record")
	}
	return w.write(ctx, db, keys, fields, false)
}

// Save inserts drafts using this owner's key in place of any draft foreign
// key. For persisted records it rejects edits to the owner key.
func (w ChildWrites[T, D]) Save(ctx context.Context, db D, row T) (T, error) {
	var zero T
	if w.plan == nil {
		return zero, errors.New("record: missing child write policy")
	}
	keys, fields, err := w.plan(row, true)
	if err != nil {
		return zero, err
	}
	return w.write(ctx, db, keys, fields, true)
}

func (w ChildWrites[T, D]) write(ctx context.Context, db D, keys []any, fields Row[T], draftFields bool) (T, error) {
	var zero T
	s := w.store
	if s == nil {
		return zero, errors.New("record: missing association scope")
	}
	q := w.scope.Project()
	owner, err := q.LookupFields(s.schema, s.table)
	if err != nil {
		return zero, err
	}
	for _, col := range owner {
		if keys == nil && draftFields {
			// A draft can contain a required zero or default foreign key.
			fields = slices.DeleteFunc(fields, func(f Assignment[T]) bool { return f.Name() == col.Name() })
		} else if slices.ContainsFunc(fields, func(f Assignment[T]) bool { return f.Name() == col.Name() }) {
			return zero, errors.New("record: association write cannot reassign the owner")
		}
	}
	if keys == nil {
		return s.Create(ctx, db, slices.Concat(owner, fields)...)
	}
	return s.update(ctx, db, q, keys, fields)
}
