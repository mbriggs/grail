package sqlite

import (
	"time"

	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/record/core"
)

// These types also appear in generated method signatures. Aliases keep
// values interchangeable with the shared record implementation.
type (
	Assignment[T any]    = core.Assignment[T]
	BulkRow[T any]       = core.Row[T]
	Targets[T any]       = core.Targets[T]
	InsertOptions[T any] = core.InsertOptions[T]
	UniqueIndex          = core.UniqueIndex
	UpsertOptions[T any] = core.UpsertOptions[T]
	Key[T any]           = core.Key[T]
	Lookup[T any]        = core.Lookup[T]
	BatchOptions[T any]  = core.BatchOptions[T]
	CounterUpdate[T any] = core.CounterUpdate[T]
	Timestamps[T any]    = core.Timestamps[T]
	TouchOptions[T any]  = core.TouchOptions[T]
	Writable[T, V any]   = core.Writable[T, V]
)

// Add increments a counter in an UpdateCounters operation.
func Add[T, V, S, A any](column arel.Numeric[*T, V, S, A], delta V) CounterUpdate[T] {
	return core.Add(column, delta)
}

// Touch updates a timestamp in the same statement as the counters.
func Touch[T any](column Writable[T, time.Time]) CounterUpdate[T] {
	return core.Touch(column)
}

// TouchAt sets an explicit instant in a counter write.
func TouchAt[T any](column Writable[T, time.Time], at time.Time) CounterUpdate[T] {
	return core.TouchAt(column, at)
}
