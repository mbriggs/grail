package record

import (
	"context"
	"reflect"
	"slices"
	"time"

	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/record/internal/txhooks"
)

type deferredTouch[T, D any] struct {
	store   StoreFor[T, D]
	keys    []any
	options TouchOptions[T]
}

func (p *deferredTouch[T, D]) Apply(ctx context.Context, root any) error {
	db, ok := root.(D)
	if !ok {
		return ErrUnmanagedTransaction
	}
	_, err := p.store.writeTouch(ctx, db, p.keys, []TouchOptions[T]{p.options})
	return err
}

func (s StoreFor[T, D]) pendingTouch(db D, keys []any) (TransactionCallbacks, txhooks.Key, *deferredTouch[T, D]) {
	tx, ok := any(db).(interface{ TransactionCallbacks() TransactionCallbacks })
	if !ok || len(keys) < len(s.keys) {
		return TransactionCallbacks{}, txhooks.Key{}, nil
	}
	scope := tx.TransactionCallbacks()
	key := txhooks.Key{Model: reflect.TypeFor[T](), Schema: s.schema, Table: s.table, Values: touchIdentity(keys[:len(s.keys)])}
	old, _ := txhooks.Lookup(scope, key).(*deferredTouch[T, D])
	if old != nil {
		// A savepoint may retain a cancellation until release. Keep the
		// original snapshot even if the caller reuses a binary key.
		key.Values = touchIdentity(old.keys[:len(s.keys)])
	}
	return scope, key, old
}

// mergeTouch preserves the column union. The most recent call chooses the
// timestamp. Preserving the version lasts until this touch is consumed.
func (p *deferredTouch[T, D]) mergeTouch(keys []any, options []TouchOptions[T]) ([]TouchOptions[T], error) {
	if p == nil || len(options) > 1 {
		return options, nil
	}
	// Lookup already matched the row. Compare the lock expectation separately.
	i := len(p.store.keys)
	if len(keys) != len(p.keys) || !reflect.DeepEqual(p.keys[i:], keys[i:]) {
		return nil, ErrStale
	}
	var opts TouchOptions[T]
	if len(options) == 1 {
		opts = options[0]
	}
	opts.PreserveLockVersion = opts.PreserveLockVersion || p.options.PreserveLockVersion
	opts.Columns = slices.Concat(p.options.Columns, opts.Columns)
	return []TouchOptions[T]{opts}, nil
}

// TouchLater schedules one timestamp write per persisted row before outer commit.
// It requires a managed transaction. Query and constraint failures are
// returned by the transaction, not by registration.
func (s StoreFor[T, D]) TouchLater(ctx context.Context, db D, keys []any, options ...TouchOptions[T]) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if _, err := s.writeKey(keys); err != nil {
		return err
	}
	keys = slices.Clone(keys)
	for i, k := range keys {
		if b, ok := k.([]byte); ok {
			keys[i] = slices.Clone(b)
		}
	}
	scope, key, old := s.pendingTouch(db, keys)
	options, err := old.mergeTouch(keys, options)
	if err != nil {
		return err
	}
	fields, err := s.touchFields(options)
	if err != nil {
		return err
	}
	if _, _, err := s.prepareFields(fields, true); err != nil {
		return err
	}
	now := time.Now().UTC()
	opts := TouchOptions[T]{Time: &now}
	if len(options) == 1 {
		opts.PreserveLockVersion = options[0].PreserveLockVersion
		if options[0].Time != nil {
			now = *options[0].Time
		}
	}
	// Freeze names instead of retaining the caller's column slice.
	for _, field := range fields {
		opts.Columns = append(opts.Columns, arel.Column[*T, time.Time](field.Name()))
	}
	return txhooks.Set(scope, key, &deferredTouch[T, D]{s, keys, opts})
}

// WithTouchKey supplies the primary key of a returned row in the same
// order and representation as TouchLater. Generated versioned stores use
// it to reconcile bulk writes with pending touches.
func (s StoreFor[T, D]) WithTouchKey(read func(*T) []any) StoreFor[T, D] {
	s.touchKey = read
	return s
}

// Each update increments the lock once. Use RETURNING to identify the
// actual rows, including conflicts on alternate keys. New rows cannot
// have a pending touch. SQLite can update the same row more than once.
func (s StoreFor[T, D]) collectVersioned(ctx context.Context, db D, m arel.Mutation[*T]) ([]T, error) {
	rows, err := s.collectBulk(ctx, db, m.Returning())
	if err != nil || !s.versioned || s.touchKey == nil || len(rows) == 0 {
		return rows, err
	}
	tx, ok := any(db).(interface{ TransactionCallbacks() TransactionCallbacks })
	if !ok || !txhooks.HasPending(tx.TransactionCallbacks()) {
		return rows, nil
	}
	for i := range rows {
		if err := s.advanceTouch(db, s.touchKey(&rows[i])); err != nil {
			return nil, err
		}
	}
	return rows, nil
}

// Every successful keyed write increments the database version by one.
// Move the deferred expectation by the same amount, even when it differs
// from the writer's version. Otherwise a write could catch up to a future
// expectation and silently turn a stale touch into a successful one.
// Replace the entry in this scope so rollback restores the prior expectation.
func (s StoreFor[T, D]) advanceTouch(db D, keys []any) error {
	if !s.versioned {
		return nil
	}
	scope, key, p := s.pendingTouch(db, keys)
	if p == nil || !p.store.versioned {
		return nil
	}
	next := *p
	next.keys = slices.Clone(p.keys)
	i := len(s.keys)
	switch v := p.keys[i].(type) {
	case int:
		next.keys[i] = v + 1
	case int32:
		next.keys[i] = v + 1
	case int64:
		next.keys[i] = v + 1
	default:
		return ErrStale
	}
	return txhooks.Set(scope, key, &next)
}
