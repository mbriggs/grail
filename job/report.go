package job

import (
	"context"
	"strconv"

	"github.com/mbriggs/grail/internal/errtree"
	"github.com/mbriggs/grail/internal/jobrun"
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
//
// LogEvents leaves the event to the report when WithLogging writes that.
func threadError(ctx context.Context, operation string, e Event) {
	if e.Err == nil || canceled(ctx, e.Err) {
		return
	}
	e.Kind = ThreadError
	e.Operation = operation
	ctx, line := hold(ctx)
	defer func() { line.release(line.loggedReport()) }()
	observer(ctx).emit(ctx, e)
	if report.Enabled(ctx) {
		report.Send(ctx, e.Err, report.Options{Unhandled: true, Source: "application.solid_queue", Fields: report.Fields{"operation": operation}})
	}
}

func canceled(ctx context.Context, err error) bool {
	return ctx.Err() != nil && errtree.Only(err, ctx.Err())
}

// reported marks an error for the default handler if threadError or its job's attempt has
// sent it to a subscriber.
func reported(ctx context.Context, err error) error {
	if jobrun.Attempt(err) == nil && canceled(ctx, err) {
		return err
	}
	return jobrun.Reported(ctx, err)
}

func processContext(ctx context.Context, p Process, r *registration) context.Context {
	if r != nil {
		ctx = context.WithValue(ctx, registrationKey{}, r)
		ctx = context.WithValue(ctx, jobrun.ActiveKey{}, &r.active)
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

func errorHandler(service string, handle func(error)) func(error) {
	return jobrun.ErrorHandler(service, handle)
}
