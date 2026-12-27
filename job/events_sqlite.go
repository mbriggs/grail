package job

import (
	"context"
	"errors"
	"time"

	"github.com/mbriggs/grail/internal/assert"
	"github.com/mbriggs/grail/internal/errtree"
	"github.com/mbriggs/grail/internal/jobrun"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/report"
)

func sqlitePromoter(ctx context.Context) func(sqlitePromotion) {
	o := observer(ctx)
	if o == nil {
		return nil
	}
	return func(p sqlitePromotion) {
		o(ctx, Event{Kind: ReleaseBlocked, Execution: Execution{Queue: p.Queue, JobID: p.ID}, ConcurrencyDigest: p.Digest, Released: true})
	}
}

func sqlitePublishPromotions(ctx context.Context, promotions []sqlitePromotion) {
	if len(promotions) == 0 {
		return
	}
	emit := sqlitePromoter(context.WithoutCancel(ctx))
	for _, p := range promotions {
		emit(p)
	}
}

func observeSQLiteEnqueue(ctx context.Context, queue string, tx record.DB, bulk int) func(*Options, *error) {
	o := observer(ctx)
	if o == nil {
		return func(*Options, *error) {}
	}
	start := time.Now()
	reported := false
	return func(opts *Options, err *error) {
		if reported {
			return
		}
		reported = true
		e := Event{Kind: Enqueue, Execution: Execution{Queue: queue, Priority: opts.Priority, ScheduledAt: opts.At}, BatchID: opts.Batch, Count: 1, Duration: time.Since(start), Err: *err}
		if bulk > 0 {
			e.Kind, e.Count = EnqueueAll, bulk
		} else if !opts.At.IsZero() {
			e.Kind = EnqueueAt
		}
		_, e.InTransaction = tx.(record.Tx)
		if errtree.Exact(*err, ErrAborted) {
			e.Skipped, e.Count, e.Err = true, 0, nil
		}
		if v := recover(); v != nil {
			assert.Rethrow(v)
			e.Err = errors.New("job: panic during enqueue")
			o(ctx, e)
			//grail:panic propagate the original callback panic after reporting it
			panic(v)
		}
		o(ctx, e)
	}
}

func sqliteClaimError(ctx context.Context, queue string, start time.Time, err error) {
	if o := observer(ctx); o != nil {
		o(ctx, Event{Kind: Claim, Execution: Execution{Queue: queue}, Duration: time.Since(start), Err: err})
	}
}

func sqliteObserveResult(ctx context.Context, o Observer, execution Execution, batch BatchID, result *sqliteClaimOutcome, start time.Time) {
	d := result.Decision
	e := Event{Execution: execution, Rule: d.Name, Cause: d.Cause, Err: result.Storage, Duration: time.Since(start)}
	if !result.Finished {
		e.Err = errors.New("job: attempt exited before acknowledgement")
	}
	switch {
	case e.Err != nil || result.Released:
		e.Kind = Interrupted
	case d.Discard:
		e.Kind = Discarded
	case d.Progress != nil || d.Retry:
		e.Kind = RetryScheduled
		if d.Progress != nil {
			e.Kind = ResumeScheduled
		}
		e.Wait, e.RetryQueue = d.Wait, d.Queue
		if e.RetryQueue == "" {
			e.RetryQueue = e.Queue
		}
	case d.Cause != nil:
		e.Kind = Failed
	default:
		e.Kind = Completed
	}
	ctx = context.WithoutCancel(ctx)
	if e.Kind != Interrupted {
		sqlitePublishPromotions(ctx, result.Promotions)
	}
	sqliteObserveBatchMember(ctx, o, e, batch, result.Batch)
}

func sqliteObserveBatchMember(ctx context.Context, o Observer, e Event, batch BatchID, b *sqliteBatchProgress) {
	if b == nil || e.Kind == Interrupted {
		o(ctx, e)
		return
	}
	assert.That(e.Kind != RetryScheduled && e.Kind != ResumeScheduled, "job: retry resolved a batch member")
	e.BatchID = batch
	o(ctx, e)
	progress := Event{Kind: BatchProgress, Execution: e.Execution, BatchID: batch, TotalJobs: b.Total, PendingJobs: b.Pending, CompletedJobs: b.Total - b.Pending - b.Failed, FailedJobs: b.Failed}
	if b.Err != nil {
		progress.Kind, progress.Err = BatchProgressError, b.Err
	}
	o(ctx, progress)
}

// Match the worker's observer, reporter and OnError ordering.
func sqliteServiceError(ctx context.Context, operation string, err error, notify func(error)) {
	if err == nil || ctx.Err() != nil {
		return
	}
	ctx = report.Scope(ctx)
	if o := observer(ctx); o != nil {
		o(ctx, Event{Kind: ThreadError, Operation: operation, Err: err})
	}
	report.Send(ctx, err, report.Options{Unhandled: true, Source: "application.solid_queue", Fields: report.Fields{"operation": operation}})
	notify(jobrun.Reported(ctx, err))
}
