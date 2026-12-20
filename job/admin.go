package job

import (
	"math"
	"time"

	"github.com/mbriggs/grail/calendar"
)

// Stats classifies every pending job once. Expired leases are reclaimable
// but remain separate from unclaimed ready jobs until a worker takes them.
type Stats struct {
	Paused                                              bool
	Ready, Scheduled, Blocked, Claimed, Expired, Failed int64
	Latency                                             time.Duration
}

// HumanLatency describes the age of the oldest ready job in whole seconds.
func (s Stats) HumanLatency() string {
	label := calendar.Decompose(s.Latency.Truncate(time.Second)).String()
	if s.Latency == math.MaxInt64 {
		return "at least " + label
	}
	return label
}

// FailureID identifies one terminal failure. A retried job retains its job
// ID but receives a different FailureID if it fails again.
type FailureID int64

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

// TaskStatus excludes payloads and concurrency keys. LastRun is the latest
// retained scheduled instant successfully enqueued, regardless of completion.
type TaskStatus struct {
	Key      string
	Dynamic  bool
	Schedule string
	Queue    string
	Priority int32
	NextRun  time.Time
	LastRun  *time.Time
}

const DefaultBatchSize = 500

// DispatcherStatus records the effective settings for a supervised dispatcher.
type DispatcherStatus struct {
	BatchSize              int
	Interval               time.Duration
	MaintenanceInterval    time.Duration
	ConcurrencyMaintenance bool
	BatchMaintenance       bool
}
