package sqlitejob

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"sync/atomic"
	"time"

	"github.com/mbriggs/grail/internal/jobrun"
	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/sqlite"
)

// ResumePolicy schedules a new attempt after a checkpoint. Zero allows
// unlimited resumptions. A nil Wait uses five seconds.
type ResumePolicy[T any] struct {
	Wait                 job.Delay
	Priority             *int32
	Queue                Queue[T]
	MaxResumptions       int
	DisableResumeOnError bool
}

// Rule matches one class of errors. A retry rule needs a stable Name.
// Causes matching the same rule share a budget. A discard rule needs
// only Match and Discard. Queue and Priority apply on the next attempt.
type Rule[T any] struct {
	Match    func(error) bool
	Wait     job.Delay
	Priority *int32
	// Handle consumes a discard or an exhausted retry. The decoded value
	// is nil if decoding failed. A failed callback parks the job.
	Handle   func(context.Context, record.Tx, *T, job.Stop) error
	Name     string
	Queue    Queue[T]
	Attempts int
	Discard  bool
	Report   bool
}

func (r Rule[T]) policy() jobrun.Rule {
	return jobrun.Rule{Name: r.Name, Queue: string(r.Queue), Match: r.Match, Discard: r.Discard, Report: r.Report,
		HasHandler: r.Handle != nil, Attempts: r.Attempts, Wait: r.Wait, Priority: r.Priority}
}

func (r Runner[T]) bind(transactional bool, fn func(context.Context, record.Tx, int64, T) error) Handler {
	if !jobrun.ValidQueue(string(r.Queue)) || r.Attempts < 0 || r.Wait < 0 {
		return Handler{err: fmt.Errorf("job: invalid queue or retry settings for %q", r.Queue)}
	}
	if err := jobrun.ValidateRules(r.Rules, Rule[T].policy); err != nil {
		return Handler{err: fmt.Errorf("job: retry rules for %q: %w", r.Queue, err)}
	}
	worker := claimRunner{Queue: string(r.Queue), Attempts: r.Attempts, Wait: r.Wait}
	if p := r.Resume; p != nil {
		queue := string(p.Queue)
		if p.MaxResumptions < 0 || !jobrun.ValidOverride(queue) {
			return Handler{err: fmt.Errorf("job: invalid resume policy for %q", r.Queue)}
		}
		worker.Resume = &jobrun.Resume{MaxResumptions: p.MaxResumptions, Wait: p.Wait, Queue: queue, Priority: p.Priority, DisableResumeOnError: p.DisableResumeOnError}
	}
	if len(r.Rules) > 0 {
		worker.Decide = func(counts map[string]int, cause error) (jobrun.Decision, bool) {
			return jobrun.Decide(r.Rules, Rule[T].policy, counts, cause)
		}
	}
	build := func(callbacks bool) claimHandler {
		var decoded *T
		attempt := worker
		if callbacks {
			attempt.Stop = func(ctx context.Context, tx *sqlite.Tx, c lease, d jobrun.Decision) error {
				return r.stop(ctx, tx, c, d, decoded)
			}
		}
		run := func(ctx context.Context, tx record.Tx, id int64, payload []byte) error {
			var value T
			if err := jobrun.Decode(payload, &value); err != nil {
				return err
			}
			if callbacks {
				decoded = &value
			}
			return r.perform(ctx, tx, id, &value, fn)
		}
		if transactional {
			return attempt.handleTx(func(work context.Context, tx *sqlite.Tx, id int64, payload []byte) error {
				return run(work, tx, id, payload)
			})
		}
		return attempt.handle(func(work context.Context, id int64, payload []byte) error { return run(work, nil, id, payload) })
	}
	callbacks := r.OnStop != nil || slices.ContainsFunc(r.Rules, func(rule Rule[T]) bool { return rule.Handle != nil })
	shared := build(false)
	return Handler{worker: claimHandler{Queue: worker.Queue, Run: func(ctx context.Context, db *sql.DB, c lease, polled time.Time) error {
		if active, _ := ctx.Value(jobrun.ActiveKey{}).(*atomic.Int32); active != nil {
			active.Add(1)
			defer active.Add(-1)
		}
		h := shared
		if callbacks {
			h = build(true)
		}
		if ctx.Value(jobrun.StepsKey{}) != nil {
			ctx = context.WithValue(ctx, jobrun.StepsKey{}, (*jobrun.Steps)(nil))
		}
		execution := job.Execution{
			Queue: c.Queue, JobID: c.ID, Attempt: c.Attempt, Priority: c.Priority, Resumptions: c.resumptions(),
			EnqueuedAt: submissionTime(c.EnqueuedAt), ScheduledAt: submissionTime(c.ScheduledAt),
		}
		ctx = context.WithValue(ctx, jobrun.ExecutionKey{}, execution)
		o := observer(ctx)
		if o != nil {
			o(ctx, job.Event{Kind: job.Claim, Execution: execution, Count: 1, Duration: time.Since(polled)})
		}
		ctx, c.EnvironmentErr = restoreEnvironment(ctx, c.Environment)
		ctx = jobrun.AttemptContext(ctx, c.Queue, c.ID, c.Attempt, job.CurrentEnvironment(ctx).RequestID)
		if o != nil {
			c.Outcome = &claimOutcome{}
			o(ctx, job.Event{Kind: job.Started, Execution: execution})
			defer observeResult(ctx, o, execution, job.BatchID(c.BatchID), c.Outcome, time.Now())
		}
		return h.Run(ctx, db, c, polled)
	}}}
}

func (r Runner[T]) stop(ctx context.Context, tx *sqlite.Tx, c lease, d jobrun.Decision, decoded *T) error {
	stop := job.Stop{JobID: c.ID, Attempts: c.Attempt, Rule: d.Name, Cause: d.Cause, Discarded: d.Discard}
	if d.Index >= 0 {
		if err := r.Rules[d.Index].Handle(ctx, tx, decoded, stop); err != nil {
			return err
		}
	}
	if r.OnStop != nil {
		return r.OnStop(ctx, tx, stop)
	}
	return nil
}
