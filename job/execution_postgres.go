package job

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"runtime/debug"
	"strings"
	"time"

	"github.com/mbriggs/grail/internal/assert"
	"github.com/mbriggs/grail/internal/errtree"
	"github.com/mbriggs/grail/internal/jobrun"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/report"
)

const lease = jobrun.Lease

type claim struct {
	polled              time.Time
	counts              map[string]int
	enqueued, scheduled sql.NullTime
	token               string
	task                int64 // The recurring task that queued it, or 0.
	payload             []byte
	environment         []byte
	progress            []byte
	id                  int64
	attempt             int
	priority            int32
	more                bool
	late                bool // Too late to start, and nothing of it is done.
	batched             bool
	unclear             bool // Late, with a call of unknown outcome.
}

func (c claim) execution(queue string) Execution {
	return Execution{Queue: queue, JobID: c.id, Attempt: c.attempt, Resumptions: c.counts[""], Priority: c.priority,
		EnqueuedAt: c.enqueued.Time.UTC(), ScheduledAt: c.scheduled.Time.UTC()}
}

func (c *claim) poll(ctx context.Context, tx record.Tx, source string, args []any, dest ...any) error {
	query := "SELECT * FROM " + source
	var id *int64
	dest = append(dest, &id, &c.attempt, &c.payload, &c.counts)
	c.polled = time.Now()
	if err := record.ScanRow(ctx, tx, query, args, dest...); err != nil {
		return err
	}
	if id == nil {
		c.more = true
		return nil
	}
	c.id = *id
	// A volatile poll can see a retry newer than the calling statement's
	// snapshot. Read our own locked row in a second statement. A manual
	// retry can reset attempts, so only the lease token proves ownership. The
	// advisory lock shows a recurring task at work before this commits.
	query = `SELECT coalesce(environment,'{}'::jsonb),continuation,priority,CASE WHEN isfinite(enqueued_at) THEN enqueued_at END,CASE WHEN isfinite(scheduled_at) THEN scheduled_at END,
 coalesce(start_by<clock_timestamp() AND continuation='{}'::jsonb,false),batch_id IS NOT NULL,
 CASE WHEN start_by<clock_timestamp() THEN EXISTS(SELECT FROM grail_jobs.effects e WHERE e.job_id=pending.id AND e.finished_at IS NULL) ELSE false END,
 CASE WHEN task_id IS NULL THEN 0 WHEN pg_try_advisory_xact_lock_shared(` + jobrun.TaskLockClass + `,` + jobrun.TaskLockID("task_id") + `) THEN task_id ELSE task_id END
 FROM grail_jobs.pending WHERE id=$1 AND claim_token=$2`
	err := record.ScanRow(ctx, tx, query, []any{c.id, c.token}, &c.environment, &c.progress, &c.priority, &c.enqueued, &c.scheduled, &c.late, &c.batched, &c.unclear, &c.task)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrClaimLost
	}
	return err
}

// Commit even an idle poll: dispatch may have promoted another queue.
func take(ctx context.Context, pool record.DB, queue string, batchSize int) (claim, error) {
	var c claim
	var pollErr error
	// If a commit's reply is lost, the claim may stand. Nobody runs it, and it expires.
	_, err := limitClaim(ctx, pool, func(ctx context.Context, limit *claimLimit) (struct{}, error) {
		return struct{}{}, observePromotions(ctx, pool, func(tx record.Tx) error {
			limit.begun = true
			c, pollErr = takeTx(ctx, tx, queue, batchSize)
			if errors.Is(pollErr, sql.ErrNoRows) {
				return nil
			}
			return pollErr
		})
	})
	if err != nil {
		return claim{}, err
	}
	return c, pollErr
}

// available_at is the next eligible time, including after a worker crash.
// The token fences late completions even if an operator retries the same ID.
func takeTx(ctx context.Context, db record.Tx, queue string, batchSize int) (claim, error) {
	if batchSize == 0 {
		batchSize = DefaultBatchSize
	}
	c := claim{token: rand.Text()}
	err := c.poll(ctx, db, "grail_jobs.poll($1,$2,$3,$4)", []any{queue, c.token, lease, batchSize})
	if err != nil {
		return claim{}, err
	}
	return c, nil
}

var errClaimExpired = errors.New("job: final claim expired")

func (r Runner[T]) mayStart(c claim) error {
	if c.defaultAttempt() > r.attempts() {
		return errClaimExpired
	}
	if c.late {
		return lateError(c.unclear)
	}
	return nil
}

// start returns the job's saved steps, or why it may not run.
func (r Runner[T]) start(attempt *attemptResult, c claim) (*continuation, error) {
	if err := r.mayStart(c); err != nil {
		return nil, err
	}
	if attempt.environmentErr != nil {
		return nil, attempt.environmentErr
	}
	return r.claimProgress(c)
}

// Both execution modes enter hooks after decoding and inside panic recovery.
func (r Runner[T]) perform(ctx context.Context, attempt *attemptResult, tx record.Tx, c claim, handle func(context.Context, T) error) (decoded *T, err error) {
	defer func() {
		if v := recover(); v != nil {
			assert.Rethrow(v)
			err = fmt.Errorf("job panic: %w", &report.Panic{Value: v, Stack: debug.Stack()})
		}
	}()
	steps, err := r.start(attempt, c)
	if err != nil {
		return r.unstarted(c.payload), err
	}
	if tx != nil {
		ctx = inTransaction(ctx) // For the hooks too.
	}
	var value T
	if decodeErr := unmarshalPayload(c.payload, &value); decodeErr != nil {
		return nil, decodeErr
	}
	decoded = &value
	if r.Resolve != nil {
		if resolveErr := r.Resolve(ctx, tx, &value); resolveErr != nil {
			return decoded, fmt.Errorf("%w: %w", ErrDeserialization, resolveErr)
		}
	}
	run := func(inner context.Context) error {
		if steps != nil {
			steps.Transactional = tx != nil
			if steps.Current != "" || len(steps.Completed) > 0 {
				emitStep(steps, inner, ContinuationResumed, Event{Step: steps.Current}, 0, nil)
			}
			inner = context.WithValue(inner, continuationKey{}, steps)
			defer func() { steps.Closed = true }()
		}
		handleErr := handle(inner, value)
		// The continuation retains the pause. Hooks should see successful
		// page work, while a pause joined with a real failure still fails.
		if steps != nil && errtree.Only(handleErr, errYield) && errtree.Only(steps.Stopped, errYield) {
			return nil
		}
		return handleErr
	}
	err = r.AroundPerform.run(ctx, tx, &value, run)
	if steps != nil && !hookSkipped(err) {
		if graceInterrupted(ctx, err) {
			if !steps.Transactional && steps.Advanced {
				raw, encodeErr := marshalPayload(steps.Progress)
				if encodeErr != nil {
					return decoded, encodeErr
				}
				attempt.result.progress = raw
			}
			return decoded, err
		}
		return decoded, r.Resume.finish(ctx, attempt, steps, tx != nil, err)
	}
	return decoded, err
}

// succeedTask acknowledges a recurring task's job and keeps the time. It never waits
// for another job of the same task, so a few older rows can outlive a busy moment.
const succeedTask = `WITH done AS (
 DELETE FROM grail_jobs.pending WHERE id=$1 AND claim_token=$2 RETURNING id,batch_id
), stale AS (
 DELETE FROM grail_jobs.task_successes WHERE (task_id,succeeded_at,job_id) IN (
  SELECT task_id,succeeded_at,job_id FROM grail_jobs.task_successes
  WHERE task_id=$3 AND EXISTS (SELECT FROM done) FOR UPDATE SKIP LOCKED)
), succeeded AS (
 INSERT INTO grail_jobs.task_successes(task_id,succeeded_at,job_id)
 SELECT $3,clock_timestamp(),id FROM done
 WHERE EXISTS (SELECT FROM grail_jobs.recurring_tasks WHERE id=$3)
) SELECT coalesce(batch_id,0) FROM done`

// transition fences every transition, including discard and retry routing, on the
// original lease. A later owner must never inherit the previous owner's writes.
func (c claim) transition(result resolution) (string, []any) {
	assert.That(c.token != "", "job: unfenced claim resolution")
	query := "DELETE FROM grail_jobs.pending WHERE id=$1 AND claim_token=$2 RETURNING coalesce(batch_id,0)"
	args := []any{c.id, c.token}
	if result.progress == nil && result.action == acknowledge && c.task != 0 {
		return succeedTask, append(args, c.task)
	}
	if result.progress != nil {
		// The empty key cannot be a rule name. It keeps successful resumptions
		// out of the crash budget and resets with the other counters on replay.
		return `UPDATE grail_jobs.pending SET claim_token=NULL,last_error=NULL,failed_at=NULL,
 available_at=clock_timestamp()+$3::interval,continuation=$4,
 retry_counts=retry_counts || jsonb_build_object('',coalesce((retry_counts->>'')::integer,0)+1),
 queue=coalesce(nullif($5::text,''),queue),priority=coalesce($6::integer,priority)
 WHERE id=$1 AND claim_token=$2`, append(args, waitInterval(result.wait), result.progress, result.queue, result.priority)
	}
	if result.action == park || result.action == reschedule {
		message := strings.ToValidUTF8(strings.ReplaceAll(fmt.Sprint(result.cause), "\x00", ""), "?")
		query = `UPDATE grail_jobs.pending SET claim_token=NULL,last_error=left($3,8192),
 failed_at=CASE WHEN $4 THEN clock_timestamp() END,
 available_at=CASE WHEN $4 THEN 'infinity'::timestamptz ELSE clock_timestamp()+$5::interval END,
 retry_counts=CASE WHEN $6::text='' THEN retry_counts ELSE
 retry_counts || jsonb_build_object($6::text,coalesce((retry_counts->>$6::text)::integer,0)+1) END,
 queue=coalesce(nullif($7::text,''),queue),priority=coalesce($8::integer,priority),continuation=coalesce($9,continuation),
 attempts=attempts-CASE WHEN $10 THEN 1 ELSE 0 END
 WHERE id=$1 AND claim_token=$2`
		args = append(args, message, result.action == park, waitInterval(result.wait), result.rule, result.queue, result.priority, result.kept, result.deferred)
	}
	return query, args
}

func (c claim) apply(ctx context.Context, db record.DB, result resolution) error {
	query, args := c.transition(result)
	tag, err := db.Exec(ctx, query, args...)
	if err == nil && tag != 1 {
		return ErrClaimLost
	}
	return err
}

// Capture the trigger outcome before another worker can finish the batch.
// Only observed acknowledgements need this transaction boundary.
func (a *attemptResult) acknowledge(ctx context.Context, db record.DB, c claim) error {
	if observer(ctx) == nil {
		return c.apply(ctx, db, a.result)
	}
	apply := func(tx record.Tx) error {
		if a.result.action == reschedule {
			return c.apply(ctx, tx, a.result)
		}
		query, args := c.transition(a.result)
		if a.result.action == park { // A deletion returns the batch already.
			query += " RETURNING coalesce(batch_id,0)"
		}
		var id BatchID
		err := record.ScanRow(ctx, tx, query, args, &id)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrClaimLost
		}
		if err == nil && id != 0 {
			a.progress = batchProgress(ctx, tx, id)
		}
		return err
	}
	if tx, ok := db.(record.Tx); ok {
		return apply(tx)
	}
	return observePromotions(ctx, db, apply)
}

// Only a clean savepoint rollback lets the caller record an application
// failure and commit the surrounding transaction. A failed RELEASE or
// ROLLBACK TO can leave PostgreSQL ready to commit the work we meant to undo.
//
// owned means that the transaction is the job's own. Its deferred constraints are checked
// here, where a violation is an ordinary failure that rules and OnStop hear of. The commit
// would only lose the whole transaction, again and again. A caller's constraints can wait.
func workSavepoint(ctx context.Context, tx record.Tx, owned bool, run func(record.Tx) error) (failure, storage error) {
	err := tx.Transaction(ctx, func(work record.Tx) error {
		err := run(work)
		if err == nil && owned {
			_, err = work.Exec(ctx, "SET CONSTRAINTS ALL IMMEDIATE")
		}
		if err != nil {
			return &workFailure{err}
		}
		return nil
	})
	// Match only the direct return. TransactionFunc joins any cleanup
	// error to it, and the application error itself may already be a join.
	//nolint:errorlint // Only a direct work failure can be retried. A wrapper may also carry a storage failure.
	if failed, ok := err.(*workFailure); ok {
		return failed.error, nil
	}
	return nil, err
}

type workFailure struct{ error }

func (e *workFailure) Unwrap() error { return e.error }

// decide runs once for each attempt, however often its result has to be saved.
func (r Runner[T]) decide(ctx context.Context, c claim, value *T, failure error, attempt *attemptResult) {
	if failure != nil || attempt.result.progress == nil {
		attempt.result = r.resolve(c, value, failure)
		attempt.result.kept = attempt.kept
	}
	if r.OnStop != nil {
		attempt.result.onStop = func(ctx context.Context, tx record.Tx, stop Stop) error { return r.OnStop(ctx, tx, value, stop) }
	}
	if attempt.result.reportHandled {
		report.Send(ctx, attempt.result.cause, report.Options{Source: "application.active_job"})
	}
}

func (r Runner[T]) finalize(ctx context.Context, db record.DB, c claim, attempt *attemptResult) error {
	result := &attempt.result
	if (result.onStop == nil && result.handle == nil) || (result.action != park && result.action != discard) {
		return attempt.acknowledge(ctx, db, c)
	}
	// Lock and verify ownership before running application code. If the
	// callback fails, roll back its writes and preserve the job for inspection.
	return observePromotions(ctx, db, func(tx record.Tx) error {
		// External handlers finalize in their own transaction. A transactional
		// handler already tracks the enclosing acknowledgement transaction.
		if _, nested := db.(record.Tx); !nested {
			if err := tx.AfterCommit(attempt.markCommitted); err != nil {
				return err
			}
		}
		var id int64
		err := record.ScanRow(ctx, tx, "SELECT id FROM grail_jobs.pending WHERE id=$1 AND claim_token=$2 FOR UPDATE", []any{c.id, c.token}, &id)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrClaimLost
		}
		if err != nil {
			return err
		}
		event := Stop{JobID: c.id, Attempts: c.attempt, Rule: result.rule, Cause: result.cause, Discarded: result.action == discard, settled: new(bool)}
		callbackErr, storage := workSavepoint(ctx, tx, !attempt.nested, func(work record.Tx) (err error) {
			defer func() {
				if v := recover(); v != nil {
					assert.Rethrow(v)
					err = fmt.Errorf("job stop callback panic: %w", &report.Panic{Value: v, Stack: debug.Stack()})
				}
			}()
			inner := inTransaction(ctx)
			if result.handle != nil {
				if err := result.handle(inner, work, event); err != nil {
					return err
				}
			}
			if result.onStop != nil {
				return result.onStop(inner, work, event)
			}
			return nil
		})
		if storage != nil {
			return storage
		}
		if callbackErr != nil {
			result.action = park
			result.cause = errors.Join(result.cause, callbackErr)
		}
		if err = attempt.acknowledge(ctx, tx, c); err != nil || callbackErr != nil || !event.settles() {
			return err
		}
		// Failing it first counts it in its batch and frees its concurrency slot. After a crash
		// only the open mark shows that a call may have been made.
		_, err = tx.Exec(ctx, `DELETE FROM grail_jobs.pending p WHERE id=$1 AND failed_at IS NOT NULL
 AND NOT EXISTS (SELECT FROM grail_jobs.effects e WHERE e.job_id=p.id AND e.finished_at IS NULL)`, c.id)
		return err
	})
}

// pollTx works in a caller's transaction. Its savepoint keeps a failed handler's writes
// apart from the retry, and the caller owns the commit of both.
func (h Handler) pollTx(ctx context.Context, db record.Tx) (bool, error) {
	report := observeClaim(ctx)
	var attempt attemptResult
	work := ctx
	defer func() { attempt.unwind(work) }()
	for page := 0; page < jobrun.MaxPages; page++ {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		more := false
		worked, err := promotionTransaction(ctx, db, func(tx record.Tx) (bool, error) {
			c, err := takeTx(ctx, tx, h.name, h.batch)
			if errors.Is(err, sql.ErrNoRows) {
				return false, nil
			}
			if err != nil {
				return false, err
			}
			if c.more {
				more = true
				return false, nil
			}
			report(h.name, c, true, nil)
			work, attempt = beginAttempt(ctx, h.name, c) //nolint:fatcontext // Each attempt derives from the original caller context.
			attempt.nested, attempt.limit = true, &claimLimit{lifted: true}
			return true, h.tx(work, &attempt, tx, c)
		})
		if !more || err != nil {
			if err != nil && attempt.start.IsZero() {
				report(h.name, claim{}, true, err)
			}
			return worked, attempt.finish(work, err)
		}
	}
	return false, jobrun.ErrWorkLimit
}

// run starts a claimed job.
func (h Handler) run(ctx context.Context, pool record.DB, c claim) error {
	if h.external != nil {
		return h.external(ctx, pool, c)
	}
	return h.workTx(ctx, pool, c)
}

// workTx commits a handler's writes together with the job's result. The claim is already
// committed, so that an attempt counts even if this commit fails or the worker dies.
func (h Handler) workTx(ctx context.Context, pool record.DB, c claim) error {
	work, attempt := beginAttempt(ctx, h.name, c)
	defer func() { attempt.unwind(work) }()
	_, err := limitClaim(work, pool, func(claiming context.Context, limit *claimLimit) (struct{}, error) {
		return struct{}{}, observePromotions(claiming, pool, func(tx record.Tx) error {
			limit.begun = true
			attempt.limit = limit
			// Polls skip a locked row, so nobody takes the job back while the handler runs,
			// however long that is. The advisory lock shows that a recurring task is at work
			// even then.
			var locked bool
			err := record.ScanRow(claiming, tx, `SELECT CASE WHEN task_id IS NULL THEN true ELSE
 pg_try_advisory_xact_lock_shared(`+jobrun.TaskLockClass+`,`+jobrun.TaskLockID("task_id")+`) END
 FROM grail_jobs.pending WHERE id=$1 AND claim_token=$2 FOR UPDATE`, []any{c.id, c.token}, &locked)
			if errors.Is(err, sql.ErrNoRows) {
				return ErrClaimLost
			}
			if err != nil {
				return err
			}
			return limit.run(work, func() error { return h.tx(work, &attempt, tx, c) })
		})
	})
	if !attempt.committed && graceInterrupted(work, operationError(err)) {
		err = errGraceExpired // It can also run out after the handler, up to the commit.
	}
	if err != nil && !attempt.committed && !errors.Is(err, ErrClaimLost) {
		err = c.putBack(work, pool, &attempt, err)
	}
	return attempt.finish(work, err)
}

// operationError leaves out that the rollbacks failed too, since cancelling a statement
// also closes its connection.
func operationError(err error) error {
	//nolint:errorlint // Only what the transaction helper itself added.
	if undone, ok := err.(*record.RollbackError); ok {
		return operationError(undone.OpErr)
	}
	return err
}

// putBack releases a job whose transaction failed. If the commit went through and only its
// answer was lost, the job is gone or has no token, and this changes nothing. Don't hold up
// the worker for long. Nothing is lost if the job waits for its claim to run out.
//
// A job stopped by the grace period gets its attempt back. If its claim had run out by then,
// another worker may take it first, and that attempt counts.
func (c claim) putBack(ctx context.Context, pool record.DB, attempt *attemptResult, cause error) error {
	err := jobrun.Save(ctx, limitsFor(ctx).saveUntil(time.Now()), func(saving context.Context) error {
		if !attempt.ran || errtree.Exact(cause, errGraceExpired) {
			return c.releaseInterrupted(saving, pool, nil)
		}
		wait := min(time.Second<<min(c.attempt-1, 12), time.Hour)
		saved := attemptResult{result: resolution{action: reschedule, cause: cause, wait: wait}}
		return saved.acknowledge(saving, pool, c)
	})
	if errors.Is(err, ErrClaimLost) && errtree.Exact(cause, errGraceExpired) {
		return err // Nothing was interrupted: the work is committed, or another worker has the job.
	}
	if err == nil || errors.Is(err, ErrClaimLost) {
		return cause
	}
	return errors.Join(cause, err)
}

// Register before the handler's savepoint transfers any application callbacks.
func (a *attemptResult) markCommitted() {
	assert.That(!a.committed, "job: duplicate attempt commit")
	a.committed = true
}

func (r Runner[T]) executeTx(ctx context.Context, attempt *attemptResult, tx record.Tx, c claim, handle func(context.Context, record.Tx, int64, T) error) error {
	if !attempt.nested {
		if err := tx.AfterCommit(attempt.markCommitted); err != nil && !errors.Is(err, record.ErrUnmanagedTransaction) {
			return err
		}
	}
	// The handler gets ctx, and what surrounds it a context with a limit.
	limit := attempt.limit
	saving := limit.within(ctx)
	limit.start(limitsFor(ctx).call)
	var decoded *T
	// The transaction helper rolls back with its own bounded cleanup
	// context, even when grace expired inside the handler.
	failure, storage := workSavepoint(saving, tx, !attempt.nested, func(work record.Tx) error {
		return limit.run(ctx, func() (err error) {
			attempt.ran = true
			decoded, err = r.perform(ctx, attempt, work, c, func(ctx context.Context, value T) error { return handle(ctx, work, c.id, value) })
			return err
		})
	})
	if graceInterrupted(ctx, failure) || graceInterrupted(ctx, storage) {
		// Abort the entire claim, including its attempt increment.
		return errGraceExpired
	}
	if storage != nil {
		return storage
	}
	if errtree.Exact(failure, errSilent) {
		return failure // The handler never started.
	}
	r.decide(saving, c, decoded, failure, attempt)
	return r.finalize(saving, tx, c, attempt)
}

// pollClaimed commits the claim before the job starts.
func (h Handler) pollClaimed(ctx context.Context, pool record.DB) (bool, error) {
	report := observeClaim(ctx)
	var c claim
	var err error
	for page := 0; page < jobrun.MaxPages; page++ {
		if err = ctx.Err(); err != nil {
			break
		}
		c, err = take(ctx, pool, h.name, h.batch)
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		if err != nil || !c.more {
			break
		}
	}
	if c.more && err == nil {
		err = jobrun.ErrWorkLimit
	}
	report(h.name, c, false, err)
	if err != nil {
		return false, err
	}
	return true, h.run(ctx, pool, c)
}

func (r Runner[T]) execute(ctx context.Context, pool record.DB, c claim, handle func(context.Context, int64, T) error) error {
	work, attempt := beginAttempt(ctx, string(r.Queue), c)
	defer attempt.unwind(work)
	var decoded *T
	var failure error
	until, err := c.guard(work, pool, func(guarded context.Context) {
		decoded, failure = r.perform(guarded, &attempt, nil, c, func(ctx context.Context, value T) error { return handle(ctx, c.id, value) })
	})
	if err != nil {
		attempt.result.cause = failure
		return attempt.finish(work, err)
	}
	if graceInterrupted(ctx, failure) {
		attempt.result.action = interrupted
		err = jobrun.Save(work, limitsFor(ctx).saveUntil(until), func(saving context.Context) error {
			return c.releaseInterrupted(saving, pool, attempt.result.progress)
		})
		return attempt.finish(work, err)
	}
	r.decide(context.WithoutCancel(work), c, decoded, failure, &attempt)
	decided := attempt.result
	err = jobrun.Save(work, limitsFor(ctx).saveUntil(until), func(saving context.Context) error {
		// A failed OnStop changes the result, and its transaction may not commit.
		attempt.result, attempt.progress = decided, nil
		return r.finalize(saving, pool, c, &attempt)
	})
	return attempt.finish(work, jobrun.Unsaved(err))
}

// Keep the original slot for its configured reservation window.
func (c claim) releaseInterrupted(ctx context.Context, pool record.DB, progress []byte) error {
	query := `UPDATE grail_jobs.pending SET claim_token=NULL, attempts=attempts-1,
 available_at=clock_timestamp(), reserved_until=CASE WHEN slot IS NOT NULL
 THEN clock_timestamp()+reservation_duration END`
	args := []any{c.id, c.token}
	if progress != nil {
		query += ", continuation=$3"
		args = append(args, progress)
	}
	tag, err := promotionExec(ctx, pool, query+" WHERE id=$1 AND claim_token=$2", args...)
	if err == nil && tag != 1 {
		return ErrClaimLost
	}
	return err
}

func graceInterrupted(ctx context.Context, err error) bool {
	return jobrun.Interrupted(ctx, err)
}

type leaseWriter interface {
	Exec(context.Context, string, ...any) (int64, error)
}

func (c claim) guard(ctx context.Context, db leaseWriter, run func(context.Context)) (time.Time, error) {
	return jobrun.Guard(ctx, c.polled, func(tick context.Context) error { return c.renew(tick, db) }, run)
}

func (c claim) renew(ctx context.Context, db leaseWriter) error {
	// A lock-only wait does not force PostgreSQL to recheck a WHERE
	// predicate. Read the deadline under lock before consulting the clock.
	tag, err := db.Exec(ctx, `WITH locked AS MATERIALIZED (
 SELECT available_at FROM grail_jobs.pending WHERE id=$1 AND claim_token=$2 FOR NO KEY UPDATE
)
UPDATE grail_jobs.pending SET available_at=clock_timestamp()+$3::interval
 WHERE id=$1 AND (SELECT available_at>clock_timestamp() FROM locked)`, c.id, c.token, lease)
	if err == nil && tag != 1 {
		return ErrClaimLost
	}
	return err
}

func observeChange(ctx context.Context, db any, queue string, kind EventKind, count int) func(*int64, *error) {
	o := observer(ctx)
	if o == nil {
		return func(*int64, *error) {}
	}
	_, nested := db.(record.Tx)
	start := time.Now()
	return func(n *int64, err *error) {
		o.emit(ctx, Event{Kind: kind, Execution: Execution{Queue: queue}, Count: count, Affected: *n, Err: *err, Duration: time.Since(start), InTransaction: nested})
	}
}

// observeClaim times a poll across any admission-only pages. Idle polls are
// silent. A failed transaction after execution starts belongs to Interrupted.
func observeClaim(ctx context.Context) func(string, claim, bool, error) {
	o := observer(ctx)
	if o == nil {
		return func(string, claim, bool, error) {}
	}
	start := time.Now()
	return func(queue string, c claim, provisional bool, err error) {
		e := Event{Kind: Claim, Execution: Execution{Queue: queue}, Duration: time.Since(start), InTransaction: provisional, Err: err}
		eventCtx := ctx
		if err == nil {
			e.Execution, e.Count = c.execution(queue), 1
			eventCtx = context.WithValue(ctx, executionKey{}, e.Execution)
		}
		o.emit(eventCtx, e)
	}
}

// attemptResult travels across the transaction boundary so a failed commit
// can never be reported as a completed job or a scheduled retry.
type attemptResult struct {
	limit          *claimLimit // Covers the claim's transaction, if the handler shares it.
	progress       *Event
	kept           []byte
	environmentErr error
	start          time.Time
	result         resolution
	nested         bool
	ran            bool // The handler or a hook may have started, so the attempt counts.
	committed      bool
	finished       bool
}

func beginAttempt(ctx context.Context, queue string, c claim) (context.Context, attemptResult) {
	ctx, err := restoreEnvironment(claimed(ctx), c.environment)
	// Nested queue polls must never operate on the outer handler's steps.
	if ctx.Value(continuationKey{}) != nil {
		ctx = context.WithValue(ctx, continuationKey{}, (*continuation)(nil))
	}
	if r, _ := ctx.Value(registrationKey{}).(*registration); r != nil {
		r.active.Add(1)
	}
	execution := c.execution(queue)
	ctx = context.WithValue(ctx, executionKey{}, execution)
	ctx = jobrun.AttemptContext(ctx, queue, c.id, c.attempt, CurrentEnvironment(ctx).RequestID)
	observer(ctx).emit(ctx, Event{Kind: Started, Execution: execution})
	return ctx, attemptResult{environmentErr: err, start: time.Now()}
}

// A transaction callback may panic after the database has already committed.
// Preserve that panic while still recording exactly one outcome and freeing
// the supervised worker slot.
func (a *attemptResult) unwind(ctx context.Context) {
	if a.start.IsZero() || a.finished {
		return
	}
	if a.committed {
		_ = a.finish(ctx, nil)
	} else {
		_ = a.finish(ctx, errors.New("job: attempt exited before acknowledgement"))
	}
}

func (a *attemptResult) finish(ctx context.Context, storage error) error {
	if a.start.IsZero() {
		return storage
	}
	// Only the exact interruption sentinel may clear a storage error.
	if errtree.Exact(storage, errGraceExpired) {
		a.result = resolution{action: interrupted}
		storage = nil
	}
	a.finished = true
	if r, _ := ctx.Value(registrationKey{}).(*registration); r != nil {
		r.active.Add(-1)
	}
	r := a.result
	execution, _ := Current(ctx)
	e := Event{Execution: execution, Duration: time.Since(a.start), Rule: r.rule, InTransaction: a.nested, Cause: r.cause, Err: storage}
	e.setOutcome(r, storage)
	ctx = context.WithoutCancel(ctx)
	var err error
	if e.Kind != Discarded && e.Kind != ResumeScheduled && e.Kind != Deferred {
		err = jobrun.Finish(ctx, r.cause, storage, e.Kind == Failed, r.reportHandled)
	}
	o := observer(ctx)
	if storage == nil && a.progress != nil {
		e.BatchID = a.progress.BatchID
	}
	o.emit(ctx, e)
	if e.BatchID != 0 {
		progress := *a.progress
		progress.Execution, progress.InTransaction = execution, a.nested
		o.emit(ctx, progress)
	}
	return err
}

func (p *ResumePolicy[T]) finish(ctx context.Context, a *attemptResult, c *continuation, tx bool, err error) error {
	execution, _ := Current(ctx)
	c.Transactional = tx
	policy := jobrun.Resume{MaxResumptions: p.MaxResumptions, DisableResumeOnError: p.DisableResumeOnError, Wait: p.Wait, Queue: string(p.Queue), Priority: p.Priority}
	d, err := policy.Resolve(c, execution.Resumptions, err)
	a.kept = d.Kept
	if d.Progress != nil {
		a.result = resolution{action: reschedule, progress: d.Progress, cause: d.Cause, wait: d.Wait, priority: d.Priority, queue: d.Queue}
	}
	return err
}

func (r Runner[T]) claimProgress(c claim) (*continuation, error) {
	if r.Resume != nil {
		return loadContinuation(c.progress)
	}
	if len(c.progress) > 0 && string(c.progress) != "{}" {
		return nil, fmt.Errorf("%w: job has saved progress but handler has no resume policy", ErrInvalidStep)
	}
	return nil, nil //nolint:nilnil // An ordinary job has no continuation.
}

func (e *Event) setOutcome(r resolution, storage error) {
	switch {
	case storage != nil || r.action == interrupted:
		e.Kind = Interrupted
	case r.action == discard:
		e.Kind = Discarded
	case r.action == park:
		e.Kind = Failed
	case r.action == reschedule:
		e.Kind = RetryScheduled
		if r.progress != nil {
			e.Kind = ResumeScheduled
		} else if r.deferred {
			e.Kind = Deferred
		}
		e.Wait = r.wait
		e.RetryQueue = r.queue
		if e.RetryQueue == "" {
			e.RetryQueue = e.Queue
		}
	default:
		e.Kind = Completed
	}

}
