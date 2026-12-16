package jobrun

import (
	"fmt"
	"log/slog"
)

// A broken notification hook must not take down the heartbeat goroutine or
// prevent cleanup of a process that the supervisor needs to replace.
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
