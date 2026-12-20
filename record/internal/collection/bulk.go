package collection

import (
	"context"

	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/record/core"
)

// Keep the difference between omitted and explicitly empty lists. The
// latter must fail validation instead of selecting the default conflict key.
func targets[T any](keys core.Targets[T]) core.Targets[any] {
	if keys == nil {
		return nil
	}
	out := make(core.Targets[any], len(keys))
	for i, k := range keys {
		if k != nil {
			out[i] = arel.ColumnTarget[*any](arel.Name(k))
		}
	}
	return out
}

func source[T any](s arel.Scope[*T]) arel.Scope[*any] {
	if s == nil {
		return nil
	}
	return arel.Plan[*any](s.Scope())
}

func input[T any](rows []core.Row[T]) []core.Row[any] {
	out := make([]core.Row[any], len(rows))
	for i, r := range rows {
		out[i] = assignments(r)
	}
	return out
}

func (s Store[T, D, E]) InsertAll(ctx context.Context, db D, rows []core.Row[T], opts core.InsertOptions[T]) ([]T, error) {
	if s.store == nil {
		return nil, errReadOnly
	}
	return unpack[T](s.store.InsertAll(ctx, db, input(rows), core.InsertOptions[any]{
		Strict: opts.Strict, CreateFrom: source(opts.CreateFrom), SkipTimestamps: opts.SkipTimestamps,
		UniqueIndex: opts.UniqueIndex, UniqueBy: targets(opts.UniqueBy), IndexWhere: predicates(opts.IndexWhere),
	}))
}

func (s Store[T, D, E]) UpsertAll(ctx context.Context, db D, rows []core.Row[T], opts core.UpsertOptions[T]) ([]T, error) {
	if s.store == nil {
		return nil, errReadOnly
	}
	return unpack[T](s.store.UpsertAll(ctx, db, input(rows), core.UpsertOptions[any]{
		CreateFrom: source(opts.CreateFrom), SkipTimestamps: opts.SkipTimestamps,
		UniqueIndex: opts.UniqueIndex, UniqueBy: targets(opts.UniqueBy), IndexWhere: predicates(opts.IndexWhere),
		UpdateOnly: targets(opts.UpdateOnly), UpdateSet: assignments(opts.UpdateSet), UpdateWhere: predicates(opts.UpdateWhere),
	}))
}
