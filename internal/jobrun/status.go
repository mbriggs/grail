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
//
// Latency is how long the queue has needed a worker: since the oldest ready job could have
// started, or since the claim of a dead worker ended. A blocked job counts if it had its
// turn and nobody started it, until a worker takes a job with its key.
type Stats struct {
	Paused                                              bool
	Ready, Scheduled, Blocked, Claimed, Expired, Failed int64
	Latency                                             time.Duration
}

// Waiting counts the jobs whose time has come and that no worker has: ready ones, and those
// whose worker died. A paused queue keeps them waiting. Blocked jobs aren't in it.
func (s Stats) Waiting() int64 { return s.Ready + s.Expired }

// HumanLatency describes Latency in whole seconds.
func (s Stats) HumanLatency() string {
	label := calendar.Decompose(s.Latency.Truncate(time.Second)).String()
	if s.Latency == math.MaxInt64 {
		return "at least " + label
	}
	return label
}

// DispatcherStatus records the effective settings for a supervised dispatcher.
type DispatcherStatus struct {
	BatchSize              int
	Interval               time.Duration
	MaintenanceInterval    time.Duration
	ConcurrencyMaintenance bool
	BatchMaintenance       bool
}

const AwaitingProducer = `EXISTS(SELECT FROM grail_jobs.producer_batches b WHERE b.id=s.id)`

const (
	SQLiteResolved      = "started_at IS NOT NULL AND finished_at IS NULL AND pending=0"
	SQLiteNeedsProducer = `(coalesce(json_extract(CAST(callbacks AS TEXT),'$[2].RequireProducer'),0) OR
 coalesce(json_extract(CAST(callbacks AS TEXT),CASE WHEN failed>0 THEN '$[1].RequireProducer' ELSE '$[0].RequireProducer' END),0))`
	SQLiteAwaitingProducer = SQLiteResolved + " AND " + SQLiteNeedsProducer
)
