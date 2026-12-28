// Package job runs typed jobs on PostgreSQL or SQLite. The database handle
// selects the engine.
package job

import (
	"time"

	"github.com/mbriggs/grail/internal/jobrun"
)

// DefaultBatchSize bounds a dispatcher page when no size is specified.
const DefaultBatchSize = 500

// ErrExpired is the Cause of a job that was too late for its StartWithin and didn't run.
var ErrExpired = jobrun.ErrExpired

// Queue names one payload type. Give each type its own persistent queue name.
type Queue[T any] string

// Options schedules a job. Among eligible jobs in one queue, lower priority
// numbers run first. Equal priorities use ascending job IDs.
type Options struct {
	At          time.Time
	Concurrency Concurrency
	// StartWithin drops a job instead of starting an attempt too late, retries included. It
	// counts from At, or from the enqueue without one, and for a recurring task from the
	// scheduled time. The job is discarded with ErrExpired, or fails with it in a batch. A job
	// that has saved a step goes on. Zero is no limit.
	StartWithin time.Duration
	Batch       BatchID
	Priority    int32
}

func lateError(unclear bool) error {
	if unclear {
		return jobrun.ErrLateAndUnclear
	}
	return jobrun.ErrStartedLate
}

// Entry specifies the payload and scheduling options for one job in a batch.
type Entry[T any] struct {
	Value   T
	Options Options
}
