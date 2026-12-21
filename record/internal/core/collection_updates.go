package core

import (
	"context"
	"time"

	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/internal/sqlcore"
)

func counterUpdates[T any](updates []CounterUpdate[T]) []CounterUpdate[any] {
	out := make([]CounterUpdate[any], len(updates))
	for i, u := range updates {
		out[i] = CounterUpdate[any](u)
	}
	return out
}

func touchOptions[T any](opts []TouchOptions[T]) []TouchOptions[any] {
	out := make([]TouchOptions[any], len(opts))
	for i, o := range opts {
		cols := make(Timestamps[any], len(o.Columns))
		for j, col := range o.Columns {
			if col != nil {
				cols[j] = arel.Column[*any, time.Time](sqlcore.Name(col))
			}
		}
		out[i] = TouchOptions[any]{Columns: cols, Time: o.Time, PreserveLockVersion: o.PreserveLockVersion}
	}
	return out
}

func (s Store[T, D, E]) UpdateCounters(ctx context.Context, db D, keys []any, updates ...CounterUpdate[T]) (T, error) {
	if s.store == nil {
		var zero T
		return zero, errReadOnly
	}
	return value[T](s.store.UpdateCounters(ctx, db, keys, counterUpdates(updates)...))
}

func (s Store[T, D, E]) UpdateCountersWhere(ctx context.Context, db D, scope arel.Scope[*T], updates ...CounterUpdate[T]) ([]T, error) {
	if s.store == nil {
		return nil, errReadOnly
	}
	return unpack[T](s.store.UpdateCountersWhere(ctx, db, arel.Query(source(scope)), counterUpdates(updates)...))
}

func (s Store[T, D, E]) TouchFields(ctx context.Context, db D, keys []any, opts ...TouchOptions[T]) (T, error) {
	if s.store == nil {
		var zero T
		return zero, errReadOnly
	}
	return value[T](s.store.TouchFields(ctx, db, keys, touchOptions(opts)...))
}

func (s Store[T, D, E]) TouchWhere(ctx context.Context, db D, scope arel.Scope[*T], opts ...TouchOptions[T]) ([]T, error) {
	if s.store == nil {
		return nil, errReadOnly
	}
	return unpack[T](s.store.TouchWhere(ctx, db, arel.Query(source(scope)), touchOptions(opts)...))
}
