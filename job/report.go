package job

import (
	"context"
	"fmt"
	"log/slog"
	"strconv"

	"github.com/mbriggs/grail/report"
)

// Each infrastructure operation owns one report scope. Two failed heartbeats
// may return the same sentinel, even across process restarts.
func operationContext(ctx context.Context) context.Context {
	if !report.Enabled(ctx) {
		return ctx
	}
	return report.Scope(ctx)
}

// Like SolidQueue::AppExecutor, emit instrumentation before notifying the
// reporter. Normal cancellation is part of stopping a service.
func threadError(ctx context.Context, operation string, e Event) {
	if e.Err == nil || (ctx.Err() != nil && wrappedOnly(e.Err, ctx.Err())) {
		return
	}
	e.Kind = ThreadError
	e.Operation = operation
	observer(ctx).emit(ctx, e)
	if report.Enabled(ctx) {
		report.Send(ctx, e.Err, report.Options{Unhandled: true, Source: "application.solid_queue", Fields: report.Fields{"operation": operation}})
	}
}

func processContext(ctx context.Context, p Process, r *registration) context.Context {
	if r != nil {
		ctx = context.WithValue(ctx, registrationKey{}, r)
	}
	if !report.Enabled(ctx) {
		return ctx
	}
	fields := report.Fields{"process": p.name}
	if r != nil {
		fields["process_id"] = strconv.FormatInt(r.id, 10)
	}
	return report.WithFields(ctx, fields)
}

// A broken notification hook must not take down the heartbeat goroutine or
// prevent cleanup of a process that the supervisor needs to replace.
func errorHandler(service string, handle func(error)) func(error) {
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
