package record

import (
	"time"

	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/record/internal/core"
)

// StoreFor shares mutation types across adapters and generated models.
type StoreFor[T, D any] = core.StoreFor[T, D]
type Row[T any] = core.Row[T]

type Targets[T any] = core.Targets[T]
type InsertOptions[T any] = core.InsertOptions[T]
type UpsertOptions[T any] = core.UpsertOptions[T]
type UniqueIndex = core.UniqueIndex
type ChildWrites[T, D any] = core.ChildWrites[T, D]
type Lookup[T any] = core.Lookup[T]
type CounterUpdate[T any] = core.CounterUpdate[T]
type Timestamps[T any] = core.Timestamps[T]
type TouchOptions[T any] = core.TouchOptions[T]

func Add[T, V, S, A any](column arel.Numeric[*T, V, S, A], delta V) CounterUpdate[T] {
	return core.Add(column, delta)
}

func Recount[T, V, S, A any](column arel.Numeric[*T, V, S, A], association interface{ CountExpr() arel.Expr[*T, int64] }) CounterUpdate[T] {
	return core.Recount(column, association)
}

func Touch[T any](column Writable[T, time.Time]) CounterUpdate[T] {
	return core.Touch(column)
}

func TouchAt[T any](column Writable[T, time.Time], at time.Time) CounterUpdate[T] {
	return core.TouchAt(column, at)
}
