package record

import (
	"context"
	"time"

	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/record/core"
)

// StoreFor shares mutation types across adapters and generated models.
type StoreFor[T, D any] = core.StoreFor[T, D]
type Row[T any] = core.Row[T]

// BulkRow is the spelling shared with the SQLite adapter for a row of assignments.
type BulkRow[T any] = core.Row[T]
type Targets[T any] = core.Targets[T]
type InsertOptions[T any] = core.InsertOptions[T]
type UpsertOptions[T any] = core.UpsertOptions[T]
type UniqueIndex = core.UniqueIndex
type ChildWrites[T, D any] = core.ChildWrites[T, D]
type Lookup[T any] = core.Lookup[T]
type CounterUpdate[T any] = core.CounterUpdate[T]
type Timestamps[T any] = core.Timestamps[T]
type TouchOptions[T any] = core.TouchOptions[T]

func NewStoreFor[T, D any](schema, name string, keys, writable, timestamps []string, scan func(context.Context, D, arel.Statement) (T, error), touch arel.Expr[*T, time.Time]) StoreFor[T, D] {
	return core.NewStoreFor(schema, name, keys, writable, timestamps, scan, touch)
}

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
