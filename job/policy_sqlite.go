package job

import (
	"context"
	"database/sql"
	"fmt"
	"sync/atomic"
	"time"

	"github.com/mbriggs/grail/internal/jobrun"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/sqlite"
)

func (r Runner[T]) sqliteBind(transactional bool, fn func(context.Context, record.Tx, int64, T) error) (sqliteClaimHandler, error) {
	if r.DispatchBatchSize != 0 {
		return sqliteClaimHandler{}, fmt.Errorf("job: queue %q sets DispatchBatchSize, which SQLite does not support", r.Queue)
	}
	worker := sqliteClaimRunner{Queue: string(r.Queue), Attempts: r.Attempts, Wait: r.Wait}
	if p := r.Resume; p != nil {
		worker.Resume = &jobrun.Resume{MaxResumptions: p.MaxResumptions, Wait: p.Wait, Queue: string(p.Queue), Priority: p.Priority, DisableResumeOnError: p.DisableResumeOnError}
	}
	if len(r.Rules) > 0 {
		worker.Decide = func(counts map[string]int, cause error) (jobrun.Decision, bool) {
			return jobrun.Decide(r.Rules, Rule[T].policy, counts, cause)
		}
	}
	build := func(callbacks bool) sqliteClaimHandler {
		var decoded *T
		attempt := worker
		if callbacks {
			attempt.Unstarted = func(payload []byte) { decoded = r.unstarted(payload) }
			attempt.Stop = func(ctx context.Context, tx *sqlite.Tx, c sqliteLease, d jobrun.Decision) (bool, error) {
				return r.sqliteStop(ctx, tx, c, d, decoded)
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
			return r.sqlitePerform(ctx, tx, id, &value, fn)
		}
		if transactional {
			return attempt.handleTx(func(work context.Context, tx *sqlite.Tx, id int64, payload []byte) error {
				return run(work, tx, id, payload)
			})
		}
		return attempt.handle(func(work context.Context, id int64, payload []byte) error { return run(work, nil, id, payload) })
	}
	callbacks := r.hasCallbacks()
	shared := build(false)
	return sqliteClaimHandler{Queue: worker.Queue, Run: func(ctx context.Context, db *sql.DB, c sqliteLease, polled time.Time) error {
		ctx = claimed(ctx)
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
		execution := Execution{
			Queue: c.Queue, JobID: c.ID, Attempt: c.Attempt, Priority: c.Priority, Resumptions: c.resumptions(),
			EnqueuedAt: sqliteSubmissionTime(c.EnqueuedAt), ScheduledAt: sqliteSubmissionTime(c.ScheduledAt),
		}
		ctx = context.WithValue(ctx, jobrun.ExecutionKey{}, execution)
		o := observer(ctx)
		if o != nil {
			o(ctx, Event{Kind: Claim, Execution: execution, Count: 1, Duration: time.Since(polled)})
		}
		ctx, c.EnvironmentErr = restoreSQLiteEnvironment(ctx, c.Environment)
		ctx = jobrun.AttemptContext(ctx, c.Queue, c.ID, c.Attempt, CurrentEnvironment(ctx).RequestID)
		if o != nil {
			c.Outcome = &sqliteClaimOutcome{}
			o(ctx, Event{Kind: Started, Execution: execution})
			defer sqliteObserveResult(ctx, o, execution, BatchID(c.BatchID), c.Outcome, time.Now())
		}
		return h.Run(ctx, db, c, polled)
	}}, nil
}

func (r Runner[T]) sqliteStop(ctx context.Context, tx *sqlite.Tx, c sqliteLease, d jobrun.Decision, decoded *T) (settled bool, err error) {
	stop := Stop{JobID: c.ID, Attempts: c.Attempt, Rule: d.Name, Cause: d.Cause, Discarded: d.Discard, settled: new(bool)}
	if d.Index >= 0 {
		if err := r.Rules[d.Index].Handle(ctx, tx, decoded, stop); err != nil {
			return false, err
		}
	}
	if r.OnStop != nil {
		if err := r.OnStop(ctx, tx, decoded, stop); err != nil {
			return false, err
		}
	}
	return stop.settles(), nil
}
