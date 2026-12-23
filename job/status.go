package job

import (
	"errors"
	"time"

	"github.com/mbriggs/grail/internal/jobrun"
)

// Stats is a queue snapshot at a single database timestamp.
type Stats = jobrun.Stats

// FailureID identifies one terminal failure. A retried job gets a different
// FailureID if it fails again, so a stale ID never acts on a later failure.
// Copy it whole. PostgreSQL sets ID and SQLite sets JobID and Generation.
type FailureID struct {
	ID         int64 `json:",omitzero"`
	JobID      int64 `json:",omitzero"`
	Generation int64 `json:",omitzero"`
}

var errFailureID = errors.New("job: failure ID doesn't belong to this database engine")

// Failure describes one parked job.
type Failure struct {
	ID          FailureID
	JobID       int64
	Attempts    int
	Priority    int32
	FailedAt    time.Time
	LastError   string
	EnqueuedAt  time.Time `json:",omitzero"`
	ScheduledAt time.Time `json:",omitzero"`
}

// Cursor returns the value to pass to Failures for the next page.
func (f Failure) Cursor() int64 {
	if f.ID.ID != 0 {
		return f.ID.ID
	}
	return f.ID.JobID
}

// DispatcherStatus describes active dispatch and maintenance settings.
type DispatcherStatus = jobrun.DispatcherStatus
