package jobrun

import (
	"fmt"
	"log/slog"
)

// ErrorHandler isolates notification failures so a broken hook cannot stop
// heartbeats or prevent the supervisor from replacing a process.
func ErrorHandler(service string, handle func(error)) func(error) {
	if handle == nil {
		return func(err error) { slog.Error("job "+service, "error_type", fmt.Sprintf("%T", err)) }
	}
	return func(err error) {
		defer func() {
			if recover() != nil {
				slog.Error("job error handler panicked", "service", service)
			}
		}()
		handle(err)
	}
}
