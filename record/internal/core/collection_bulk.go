package core

import (
	"context"

	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/internal/sqlcore"
)

// Keep the difference between omitted and explicitly empty lists. The
// latter must fail validation instead of selecting the default conflict key.
func targets[T any](keys Targets[T]) Targets[any] {
	if keys == nil {
		return nil
	}
	out := make(Targets[any], len(keys))
	for i, k := range keys {
		if k != nil {
			out[i] = arel.Column[*any, any](sqlcore.Name(k))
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

func input[T any](rows []Row[T]) []Row[any] {
	out := make([]Row[any], len(rows))
	for i, r := range rows {
		out[i] = assignments(r)
	}
	return out
}

func insertOptions[T any](opts InsertOptions[T]) InsertOptions[any] {
	return InsertOptions[any]{
		Strict: opts.Strict, CreateFrom: source(opts.CreateFrom), SkipTimestamps: opts.SkipTimestamps,
		UniqueIndex: opts.UniqueIndex, UniqueBy: targets(opts.UniqueBy), IndexWhere: predicates(opts.IndexWhere),
	}
}

func upsertOptions[T any](opts UpsertOptions[T]) UpsertOptions[any] {
	return UpsertOptions[any]{
		CreateFrom: source(opts.CreateFrom), SkipTimestamps: opts.SkipTimestamps,
		UniqueIndex: opts.UniqueIndex, UniqueBy: targets(opts.UniqueBy), IndexWhere: predicates(opts.IndexWhere),
		UpdateOnly: targets(opts.UpdateOnly), UpdateSet: assignments(opts.UpdateSet), UpdateWhere: predicates(opts.UpdateWhere),
	}
}

func (s Store[T, D, E]) InsertAll(ctx context.Context, db D, rows []Row[T], opts InsertOptions[T]) ([]T, error) {
	if s.store == nil {
		return nil, errReadOnly
	}
	return unpack[T](s.store.InsertAll(ctx, db, input(rows), insertOptions(opts)))
}

func (s Store[T, D, E]) BuildInsert(rows []Row[T], opts InsertOptions[T]) (arel.Mutation[*T], error) {
	if s.store == nil {
		return arel.Mutation[*T]{}, errReadOnly
	}
	m, err := s.store.BuildInsert(input(rows), insertOptions(opts))
	return arel.Mutation[*T](m), err
}

func (s Store[T, D, E]) UpsertAll(ctx context.Context, db D, rows []Row[T], opts UpsertOptions[T]) ([]T, error) {
	if s.store == nil {
		return nil, errReadOnly
	}
	return unpack[T](s.store.UpsertAll(ctx, db, input(rows), upsertOptions(opts)))
}

func (s Store[T, D, E]) BuildUpsert(rows []Row[T], opts UpsertOptions[T]) (arel.Mutation[*T], error) {
	if s.store == nil {
		return arel.Mutation[*T]{}, errReadOnly
	}
	m, err := s.store.BuildUpsert(input(rows), upsertOptions(opts))
	return arel.Mutation[*T](m), err
}
