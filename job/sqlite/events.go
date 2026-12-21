package sqlitejob

import (
	"context"
	"errors"
	"time"

	"github.com/mbriggs/grail/internal/assert"
	"github.com/mbriggs/grail/internal/errtree"
	"github.com/mbriggs/grail/internal/jobrun"
	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/report"
)

func observer(ctx context.Context) job.Observer {
	o, _ := ctx.Value(jobrun.ObserverKey{}).(job.Observer)
	return o
}

func promoter(ctx context.Context) func(promotion) {
	o := observer(ctx)
	if o == nil {
		return nil
	}
	return func(p promotion) {
		o(ctx, job.Event{Kind: job.ReleaseBlocked, Execution: job.Execution{Queue: p.Queue, JobID: p.ID}, ConcurrencyDigest: p.Digest, Released: true})
	}
}

func publishPromotions(ctx context.Context, promotions []promotion) {
	if len(promotions) == 0 {
		return
	}
	emit := promoter(context.WithoutCancel(ctx))
	for _, p := range promotions {
		emit(p)
	}
}

func observeEnqueue(ctx context.Context, queue string, tx record.DB, bulk int) func(*job.Options, *error) {
	o := observer(ctx)
	if o == nil {
		return func(*job.Options, *error) {}
	}
	start := time.Now()
	reported := false
	return func(opts *job.Options, err *error) {
		if reported {
			return
		}
		reported = true
		e := job.Event{Kind: job.Enqueue, Execution: job.Execution{Queue: queue, Priority: opts.Priority, ScheduledAt: opts.At}, BatchID: opts.Batch, Count: 1, Duration: time.Since(start), Err: *err}
		if bulk > 0 {
			e.Kind, e.Count = job.EnqueueAll, bulk
		} else if !opts.At.IsZero() {
			e.Kind = job.EnqueueAt
		}
		_, e.InTransaction = tx.(record.Tx)
		if errtree.Exact(*err, job.ErrAborted) {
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

func claimError(ctx context.Context, queue string, start time.Time, err error) {
	if o := observer(ctx); o != nil {
		o(ctx, job.Event{Kind: job.Claim, Execution: job.Execution{Queue: queue}, Duration: time.Since(start), Err: err})
	}
}

func observeResult(ctx context.Context, o job.Observer, execution job.Execution, batch job.BatchID, result *claimOutcome, start time.Time) {
	d := result.Decision
	e := job.Event{Execution: execution, Rule: d.Name, Cause: d.Cause, Err: result.Storage, Duration: time.Since(start)}
	if !result.Finished {
		e.Err = errors.New("job: attempt exited before acknowledgement")
	}
	switch {
	case e.Err != nil || result.Released:
		e.Kind = job.Interrupted
	case d.Discard:
		e.Kind = job.Discarded
	case d.Progress != nil || d.Retry:
		e.Kind = job.RetryScheduled
		if d.Progress != nil {
			e.Kind = job.ResumeScheduled
		}
		e.Wait, e.RetryQueue = d.Wait, d.Queue
		if e.RetryQueue == "" {
			e.RetryQueue = e.Queue
		}
	case d.Cause != nil:
		e.Kind = job.Failed
	default:
		e.Kind = job.Completed
	}
	ctx = context.WithoutCancel(ctx)
	if e.Kind != job.Interrupted {
		publishPromotions(ctx, result.Promotions)
	}
	observeBatchMember(ctx, o, e, batch, result.Batch)
}

func observeBatchMember(ctx context.Context, o job.Observer, e job.Event, batch job.BatchID, b *batchProgress) {
	if b == nil || e.Kind == job.Interrupted {
		o(ctx, e)
		return
	}
	assert.That(e.Kind != job.RetryScheduled && e.Kind != job.ResumeScheduled, "sqlitejob: retry resolved a batch member")
	e.BatchID = batch
	o(ctx, e)
	progress := job.Event{Kind: job.BatchProgress, Execution: e.Execution, BatchID: batch, TotalJobs: b.Total, PendingJobs: b.Pending, CompletedJobs: b.Total - b.Pending - b.Failed, FailedJobs: b.Failed}
	if b.Err != nil {
		progress.Kind, progress.Err = job.BatchProgressError, b.Err
	}
	o(ctx, progress)
}

// Match the worker's observer, reporter and OnError ordering.
func serviceError(ctx context.Context, operation string, err error, notify func(error)) {
	if err == nil || ctx.Err() != nil {
		return
	}
	ctx = report.Scope(ctx)
	if o := observer(ctx); o != nil {
		o(ctx, job.Event{Kind: job.ThreadError, Operation: operation, Err: err})
	}
	report.Send(ctx, err, report.Options{Unhandled: true, Source: "application.solid_queue", Fields: report.Fields{"operation": operation}})
	notify(err)
}
