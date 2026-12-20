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
func threadError(ctx context.Context, operation string, e Event) {
	if e.Err == nil || (ctx.Err() != nil && errtree.Only(e.Err, ctx.Err())) {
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
