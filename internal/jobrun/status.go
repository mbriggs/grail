package jobrun

import (
	"math"
	"time"

	"github.com/mbriggs/grail/calendar"
)

// BatchID names a group of logical jobs across the runtime and its inspection API.
type BatchID int64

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

// PostgresFailureID identifies one terminal failure. A retried job retains its job
// ID but receives a different FailureID if it fails again.
type PostgresFailureID int64

type Failure struct {
	ID          PostgresFailureID
	JobID       int64
	Attempts    int
	Priority    int32
	FailedAt    time.Time
	LastError   string
	EnqueuedAt  time.Time `json:",omitzero"`
	ScheduledAt time.Time `json:",omitzero"`
}

// DispatcherStatus records the effective settings for a supervised dispatcher.
type DispatcherStatus struct {
	BatchSize              int
	Interval               time.Duration
	MaintenanceInterval    time.Duration
	ConcurrencyMaintenance bool
	BatchMaintenance       bool
}

// FailureID distinguishes successive failures of the same durable job.
type FailureID struct {
	JobID      int64
	Generation int64
}

type SQLiteFailure struct {
	FailureID
	EnqueuedAt, ScheduledAt time.Time `json:",omitzero"`
	Priority                int32
	Attempts                int
	FailedAt                time.Time
	LastError               string
}

const AwaitingProducer = `EXISTS(SELECT FROM grail_jobs.producer_batches b WHERE b.id=s.id)`

const (
	SQLiteResolved      = "started_at IS NOT NULL AND finished_at IS NULL AND pending=0"
	SQLiteNeedsProducer = `(coalesce(json_extract(CAST(callbacks AS TEXT),'$[2].RequireProducer'),0) OR
 coalesce(json_extract(CAST(callbacks AS TEXT),CASE WHEN failed>0 THEN '$[1].RequireProducer' ELSE '$[0].RequireProducer' END),0))`
	SQLiteAwaitingProducer = SQLiteResolved + " AND " + SQLiteNeedsProducer
)
