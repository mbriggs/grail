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
//
// LastSuccess is when one of the task's jobs last finished its work, scheduled or
// started by hand. A job that was discarded, skipped or given up isn't one. It is nil
// until that happens, and for a task that was removed and came back. Running means that
// a worker has one now. On SQLite, one that uses HandleTx for longer than its lease
// stops showing. Neither knows about jobs from before the task_success migration, or
// from a scheduler of an earlier version.
type TaskStatus struct {
	NextRun time.Time
	LastRun *time.Time
	// RegisteredAt is when the task was added, or the task_registered migration if that
	// is later. Count from it while there is no LastSuccess.
	RegisteredAt time.Time
	LastSuccess  *time.Time
	Key          string
	Schedule     string
	Queue        string
	Priority     int32
	Dynamic      bool
	Running      bool
	// Retrying means that one of its jobs failed and waits for its next attempt. A job that
	// only returned WaitUntil hasn't failed.
	Retrying bool
}

// QueueStats has the numbers of queue.Stats for the named queue.
type QueueStats = jobrun.QueueStats

// Next returns the first scheduled instant after the argument, however late the
// scheduler is.
func (t TaskStatus) Next(after time.Time) (time.Time, error) {
	return jobrun.NextRun(t.Schedule, after)
}

type ProcessStatus struct {
	ID                                int64
	Supervisor, Name, Kind, Hostname  string
	PID, Concurrency, Active          int
	StartedAt, HeartbeatAt, ExpiresAt time.Time
	Expired                           bool
	Dispatcher                        *DispatcherStatus `json:",omitempty"`
}

// DispatcherStatus reports the effective settings of a running dispatcher.
type DispatcherStatus = jobrun.DispatcherStatus

// BatchID identifies a batch created by either queue backend.
type BatchID = jobrun.BatchID

// BatchStatus includes the application metadata and any callback error.
type BatchStatus struct {
	StartedAt, FinishedAt             *time.Time
	Description                       string
	CallbackError                     string
	Metadata                          jsontext.Value
	ID                                BatchID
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
	ID                                BatchID
	Total, Pending, Completed, Failed int64
	AwaitingProducer                  bool
}
