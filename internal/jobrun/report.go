package jobrun

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/mbriggs/grail/internal/assert"
	"github.com/mbriggs/grail/internal/errtree"
	"github.com/mbriggs/grail/report"
)

// ErrorHandler isolates notification failures so a broken hook cannot stop
// heartbeats or prevent the supervisor from replacing a process.
//
// Without a handler it logs the type of each error that no report subscriber has received.
func ErrorHandler(service string, handle func(error)) func(error) {
	return func(err error) {
		var sent bool
		//nolint:errorlint // Reported wraps the whole error and never goes further.
		if r, ok := err.(reportedError); ok {
			err, sent = r.error, true
		}
		if handle == nil {
			if !sent {
				args := []any{"error_type", fmt.Sprintf("%T", err)}
				for _, attr := range errtree.AppendCauses(nil, err) {
					args = append(args, attr)
				}
				slog.Error("job "+service, args...)
			}
			return
		}
		defer func() {
			if v := recover(); v != nil {
				assert.Rethrow(v)
				slog.Error("job error handler panicked", "service", service)
			}
		}()
		handle(err)
	}
}

type reportedError struct{ error }

// Reported marks an error for ErrorHandler that has just gone to the report subscribers.
// The caller's own handler gets the error without the mark. An attempt knows itself whether
// it was reported, since a poll can run it with other subscribers.
func Reported(ctx context.Context, err error) error {
	sent := report.Enabled(ctx)
	if attempt := Attempt(err); attempt != nil {
		sent = attempt.Sent
	}
	if err == nil || !sent {
		return err
	}
	return reportedError{err}
}
