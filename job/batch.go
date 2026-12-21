package job

import (
	"encoding/json/jsontext"

	"time"

	"github.com/mbriggs/grail/internal/jobrun"
)

// BatchID identifies a group of logical jobs. Zero selects independent work.
type BatchID = jobrun.BatchID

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

func (BatchResult) hasArguments() bool          { return false }
func (BatchNotification[T]) hasArguments() bool { return true }

// CallbackPayload restricts producer registration to BatchResult and BatchNotification[T].
type CallbackPayload interface{ hasArguments() bool }
