// Package admin inspects durable queues without decoding application payloads.
package admin

import (
	"encoding/json/jsontext"
	"math"
	"time"

	"github.com/mbriggs/grail/internal/jobrun"
)

// TaskStatus excludes payloads and concurrency keys. LastRun is the latest
// retained scheduled instant successfully enqueued, regardless of completion.
type TaskStatus struct {
	NextRun  time.Time
	LastRun  *time.Time
	Key      string
	Schedule string
	Queue    string
	Priority int32
	Dynamic  bool
}

type ProcessStatus struct {
	ID                                int64
	Supervisor, Name, Kind, Hostname  string
	PID, Concurrency, Active          int
	StartedAt, HeartbeatAt, ExpiresAt time.Time
	Expired                           bool
	Dispatcher                        *DispatcherStatus `json:",omitempty"`
}

// Stats counts mutually exclusive job states for one queue.
type Stats = jobrun.Stats

// FailureID identifies a single failed PostgreSQL execution.
type FailureID = jobrun.PostgresFailureID
type Failure = jobrun.Failure

// SQLiteFailureID pairs a job ID with its failure generation.
type SQLiteFailureID = jobrun.FailureID
type SQLiteFailure = jobrun.SQLiteFailure

// DispatcherStatus reports the effective settings of a running dispatcher.
type DispatcherStatus = jobrun.DispatcherStatus

// BatchStatus includes the application metadata and any callback error.
type BatchStatus struct {
	StartedAt, FinishedAt             *time.Time
	Description                       string
	CallbackError                     string
	Metadata                          jsontext.Value
	ID                                jobrun.BatchID
	Total, Pending, Completed, Failed int64
	AwaitingProducer                  bool
}

// Progress reports the resolved percentage, including discarded jobs.
func (b BatchStatus) Progress() float64 {
	if b.Total == 0 {
		return 0
	}
	return math.Round(float64(b.Total-b.Pending)*10000/float64(b.Total)) / 100
}

// BatchSummary excludes application descriptions, metadata and callback options.
type BatchSummary struct {
	FinishedAt                        *time.Time
	CallbackError                     string
	ID                                jobrun.BatchID
	Total, Pending, Completed, Failed int64
	AwaitingProducer                  bool
}
