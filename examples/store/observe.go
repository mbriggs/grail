package main

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/web"
)

// The worker inherits only the ID. It has its own deadlines and observers.
func observeRequests(next http.Handler, logger *slog.Logger) http.Handler {
	observe := job.LogEvents(logger)
	return web.RequestIDs(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		id := web.RequestID(r.Context())
		env := job.CurrentEnvironment(r.Context())
		env.RequestID = id
		ctx, err := job.WithEnvironment(r.Context(), env)
		if err != nil {
			web.Failure(w, r, err)
			return
		}
		next.ServeHTTP(w, r.WithContext(job.WithObserver(ctx, observe)))
		logger.InfoContext(ctx, "request", "request_id", id, "duration", time.Since(start))
	}))
}

// Time pgx queries without copying SQL, bind values or diagnostics into logs.
type queryLog struct{ logger *slog.Logger }
type queryStart struct{}

func (q queryLog) TraceQueryStart(ctx context.Context, _ *pgx.Conn, _ pgx.TraceQueryStartData) context.Context {
	if job.CurrentEnvironment(ctx).RequestID == "" {
		return ctx
	}
	return context.WithValue(ctx, queryStart{}, time.Now())
}

func (q queryLog) TraceQueryEnd(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryEndData) {
	if start, ok := ctx.Value(queryStart{}).(time.Time); ok {
		execution, _ := job.Current(ctx)
		q.logger.InfoContext(ctx, "sql", "request_id", job.CurrentEnvironment(ctx).RequestID,
			"job_id", execution.JobID, "attempt", execution.Attempt, "duration", time.Since(start), "failed", data.Err != nil)
	}
}
