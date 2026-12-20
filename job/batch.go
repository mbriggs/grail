package job

import (
	"encoding/json/jsontext"
	"math"
	"time"

	"github.com/mbriggs/grail/internal/jobrun"
)

// BatchID identifies a group of logical jobs. Zero selects independent work.
type BatchID int64

var ErrBatchFinished = jobrun.ErrBatchFinished

// BatchResult is the immutable payload of a completion callback. It remains
// useful even if an operator clears the successful batch before delivery.
type BatchResult struct {
	ID                       BatchID
	Description              string
	Metadata                 jsontext.Value
	Total, Completed, Failed int64
	FinishedAt               time.Time
}

// BatchNotification pairs the completion snapshot with callback-specific arguments.
type BatchNotification[T any] struct {
	BatchResult
	Arguments T
}

type BatchStatus struct {
	ID                                BatchID
	Description                       string
	Metadata                          jsontext.Value
	Total, Pending, Completed, Failed int64
	StartedAt, FinishedAt             *time.Time
	CallbackError                     string
	AwaitingProducer                  bool
}

type BatchState string

const (
	BatchPending   BatchState = "pending"
	BatchEnqueued  BatchState = "enqueued"
	BatchCompleted BatchState = "completed"
	BatchFailed    BatchState = "failed"
)

// State reports the lifecycle phase. A batch awaiting callback recovery
// stays enqueued even if every member has resolved.
func (b BatchStatus) State() BatchState {
	switch {
	case b.FinishedAt != nil && b.Failed > 0:
		return BatchFailed
	case b.FinishedAt != nil:
		return BatchCompleted
	case b.StartedAt != nil:
		return BatchEnqueued
	default:
		return BatchPending
	}
}

func (b BatchStatus) Progress() float64 {
	if b.Total == 0 {
		return 0
	}
	return math.Round(float64(b.Total-b.Pending)*10000/float64(b.Total)) / 100
}

// BatchSummary excludes application descriptions, metadata and callback options.
type BatchSummary struct {
	ID                                BatchID
	Total, Pending, Completed, Failed int64
	FinishedAt                        *time.Time
	CallbackError                     string
	AwaitingProducer                  bool
}

func (BatchResult) hasArguments() bool          { return false }
func (BatchNotification[T]) hasArguments() bool { return true }

// CallbackPayload restricts producer registration to BatchResult and BatchNotification[T].
type CallbackPayload interface{ hasArguments() bool }
