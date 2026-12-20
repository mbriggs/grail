package collection

import (
	"context"
	"time"

	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/record/core"
)

func counterUpdates[T any](updates []core.CounterUpdate[T]) []core.CounterUpdate[any] {
	out := make([]core.CounterUpdate[any], len(updates))
	for i, u := range updates {
		out[i] = core.CounterUpdate[any](u)
	}
	return out
}

func touchOptions[T any](opts []core.TouchOptions[T]) []core.TouchOptions[any] {
	out := make([]core.TouchOptions[any], len(opts))
	for i, o := range opts {
		cols := make(core.Timestamps[any], len(o.Columns))
		for j, col := range o.Columns {
			if col != nil {
				cols[j] = arel.Column[*any, time.Time](arel.Name(col))
			}
		}
		out[i] = core.TouchOptions[any]{Columns: cols, Time: o.Time, PreserveLockVersion: o.PreserveLockVersion}
	}
	return out
}

func (s Store[T, D, E]) UpdateCounters(ctx context.Context, db D, keys []any, updates ...core.CounterUpdate[T]) (T, error) {
	if s.store == nil {
		var zero T
		return zero, errReadOnly
	}
	return value[T](s.store.UpdateCounters(ctx, db, keys, counterUpdates(updates)...))
}

func (s Store[T, D, E]) UpdateCountersWhere(ctx context.Context, db D, scope arel.Scope[*T], updates ...core.CounterUpdate[T]) ([]T, error) {
	if s.store == nil {
		return nil, errReadOnly
	}
	return unpack[T](s.store.UpdateCountersWhere(ctx, db, arel.Query(source(scope)), counterUpdates(updates)...))
}

func (s Store[T, D, E]) TouchFields(ctx context.Context, db D, keys []any, opts ...core.TouchOptions[T]) (T, error) {
	if s.store == nil {
		var zero T
		return zero, errReadOnly
	}
	return value[T](s.store.TouchFields(ctx, db, keys, touchOptions(opts)...))
}

func (s Store[T, D, E]) TouchWhere(ctx context.Context, db D, scope arel.Scope[*T], opts ...core.TouchOptions[T]) ([]T, error) {
	if s.store == nil {
		return nil, errReadOnly
	}
	return unpack[T](s.store.TouchWhere(ctx, db, arel.Query(source(scope)), touchOptions(opts)...))
}
