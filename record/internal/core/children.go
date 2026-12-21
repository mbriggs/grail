package core

import (
	"context"
	"errors"
	"slices"

	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/internal/sqlcore"
)

// ChildWrites supplies single-record writes on a generated direct association.
// The owner scope is captured before any further query composition.
type ChildWrites[T, D any] struct {
	store *StoreFor[T, D]
	plan  func(T, bool) ([]any, Row[T], error)
	scope arel.Select[*T]
}

// ForOwner connects a generated revision reader to a direct foreign-key scope.
func (s *StoreFor[T, D]) ForOwner(scope arel.Select[*T], plan func(T, bool) ([]any, Row[T], error)) ChildWrites[T, D] {
	return ChildWrites[T, D]{store: s, scope: scope, plan: plan}
}

// Create takes the foreign key from the owner. Supplying it again is an error.
func (w ChildWrites[T, D]) Create(ctx context.Context, db D, fields ...Assignment[T]) (T, error) {
	return w.write(ctx, db, nil, fields, false)
}

// Update applies explicit assignments using the loaded key and version.
func (w ChildWrites[T, D]) Update(ctx context.Context, db D, current T, fields ...Assignment[T]) (T, error) {
	keys, err := w.persistedKeys(current)
	if err != nil {
		var zero T
		return zero, err
	}
	return w.write(ctx, db, keys, fields, false)
}

func (w ChildWrites[T, D]) persistedKeys(current T) ([]any, error) {
	if w.plan == nil {
		return nil, errors.New("record: missing child write policy")
	}
	keys, _, err := w.plan(current, false)
	if err != nil {
		return nil, err
	}
	if keys == nil {
		return nil, errors.New("record: association write requires a persisted record")
	}
	return keys, nil
}

// Sync applies one changed child in the caller's transaction. A nil original
// creates a child. A loaded original is updated or, when remove is true,
// deleted without applying fields. A missing or moved child returns ErrStale
// even for a table without a lock version. Omit unchanged rows.
func (w ChildWrites[T, D]) Sync(ctx context.Context, db D, original *T, remove bool, fields ...Assignment[T]) (T, error) {
	var zero T
	if original == nil {
		if remove {
			return zero, errors.New("record: cannot remove a new child")
		}
		return w.Create(ctx, db, fields...)
	}
	if !remove {
		return staleIfMissing(w.Update(ctx, db, *original, fields...))
	}
	keys, err := w.persistedKeys(*original)
	if err != nil {
		return zero, err
	}
	s := w.store
	if s == nil {
		return zero, errors.New("record: missing association scope")
	}
	q := w.scope.Project()
	if _, err = sqlcore.LookupFields(q, s.schema, s.table); err != nil {
		return zero, err
	}
	filter, err := s.writeKey(keys)
	if err != nil {
		return zero, err
	}
	stmt, err := sqlcore.FilteredDelete(q.Where(filter...))
	if err != nil {
		return zero, err
	}
	return staleIfMissing(s.scan(ctx, db, stmt.Returning()))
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
	owner, err := sqlcore.LookupFields(q, s.schema, s.table)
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
