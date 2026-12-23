// Package job runs typed jobs on PostgreSQL or SQLite. The database handle
// selects the engine.
package job

import "time"

// DefaultBatchSize bounds a dispatcher page when no size is specified.
const DefaultBatchSize = 500

// Queue names one payload type. Give each type its own persistent queue name.
type Queue[T any] string

// Options schedules a job. Among eligible jobs in one queue, lower priority
// numbers run first. Equal priorities use ascending job IDs.
type Options struct {
	At          time.Time
	Concurrency Concurrency
	Batch       BatchID
	Priority    int32
}

// Entry specifies the payload and scheduling options for one job in a batch.
type Entry[T any] struct {
	Value   T
	Options Options
}
