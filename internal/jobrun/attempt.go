package jobrun

import (
	"context"
	"errors"
	"strconv"

	"github.com/mbriggs/grail/internal/errtree"
	"github.com/mbriggs/grail/report"
)

// ObserverKey carries the protected job.Observer across queue adapters.
type ObserverKey struct{}

func AttemptContext(ctx context.Context, queue string, id int64, attempt int, requestID string) context.Context {
	if !report.Enabled(ctx) {
		return ctx
	}
	fields := report.Fields{
		"queue": queue, "job_id": strconv.FormatInt(id, 10), "attempt": strconv.Itoa(attempt),
	}
	if requestID == "" {
		ctx = report.WithoutField(ctx, "request_id")
	} else {
		fields["request_id"] = requestID
	}
	return report.WithFields(report.Scope(ctx), fields)
}

// AttemptError carries the reporting decision for an attempt, including
// intentionally quiet retries. The worker still calls OnError for every
// failure.
type AttemptError struct {
	error
	Recorded bool
	// Sent means that a report subscriber received the failure.
	Sent bool
}

func (e *AttemptError) Unwrap() error { return e.error }

// Attempt stops at the outer attempt. Its storage failure takes precedence
// over a nested handler that already recorded its own retry.
func Attempt(err error) *AttemptError {
	var attempt *AttemptError
	errtree.Single(err, func(e error) bool {
		//nolint:errorlint // Single controls traversal and stops at the first fork.
		attempt, _ = e.(*AttemptError)
		return attempt != nil
	})
	return attempt
}

// Finish reports only durable terminal failures and failed acknowledgements.
// A recorded retry or parked job allows the worker to poll again immediately.
// The caller has already reported a cause that is handled.
func Finish(ctx context.Context, cause, storage error, parked, handled bool) error {
	if cause == nil && storage == nil {
		return nil
	}
	if storage != nil {
		report.Send(ctx, storage, report.Options{Unhandled: true, Source: "grail.job"})
	} else if parked {
		report.Send(ctx, cause, report.Options{Unhandled: true, Source: "application.active_job"})
	}
	return &AttemptError{error: errors.Join(cause, storage), Recorded: storage == nil, Sent: report.Enabled(ctx) && (storage != nil || parked || handled)}
}

// ActiveKey holds the supervised worker's *atomic.Int32 attempt counter.
type ActiveKey struct{}
