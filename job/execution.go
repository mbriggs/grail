package job

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"runtime/debug"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"grail/record"
	"grail/report"
)

// ErrClaimLost means another worker may now own the job.
var ErrClaimLost = errors.New("job: claim lost")

const maxAttempts = 5
const lease = time.Minute

type claim struct {
	polled              time.Time
	id                  int64
	token               string
	attempt             int
	payload             []byte
	more                bool
	counts              map[string]int
	observeBatch        bool
	environment         []byte
	progress            []byte
	priority            int32
	enqueued, scheduled pgtype.Timestamptz
}

type queryRow interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}

func (c claim) execution(queue string) Execution {
	return Execution{Queue: queue, JobID: c.id, Attempt: c.attempt, Resumptions: c.counts[""], Priority: c.priority,
		EnqueuedAt: c.enqueued.Time.UTC(), ScheduledAt: c.scheduled.Time.UTC()}
}

// The outer defaults resolve only if the inner table lacks a column. This
// keeps older installations readable without fetching or re-encoding payloads.
const submissionDefaults = `(SELECT NULL::jsonb AS environment, NULL::jsonb AS continuation,
 NULL::timestamptz AS enqueued_at, NULL::timestamptz AS scheduled_at) AS defaults`

func (c *claim) poll(ctx context.Context, tx pgx.Tx, source string, args []any, dest ...any) error {
	query := "SELECT claimed.*"
	var id *int64
	dest = append(dest, &id, &c.attempt, &c.payload, &c.counts)
	if observer(ctx) != nil {
		query += ", to_regclass('grail_jobs.batch_counts') IS NOT NULL"
		dest = append(dest, &c.observeBatch)
	}
	query += " FROM " + source + " AS claimed"
	c.polled = time.Now()
	if err := tx.QueryRow(ctx, query, args...).Scan(dest...); err != nil {
		return err
	}
	if id == nil {
		c.more = true
		return nil
	}
	c.id = *id
	// A volatile poll can see a retry newer than the calling statement's
	// snapshot. Read our own locked row in a second statement. A manual
	// retry can reset attempts, so only the lease token proves ownership.
	query = "SELECT meta.* FROM " + submissionDefaults + ` CROSS JOIN LATERAL (
 SELECT coalesce(environment,'{}'::jsonb),continuation,priority,enqueued_at,scheduled_at
 FROM grail_jobs.pending WHERE id=$1 AND claim_token=$2) AS meta`
	err := tx.QueryRow(ctx, query, c.id, c.token).Scan(&c.environment, &c.progress, &c.priority, &c.enqueued, &c.scheduled)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrClaimLost
	}
	return err
}

// Commit even an idle poll: dispatch may have promoted another queue.
func take(ctx context.Context, pool *pgxpool.Pool, queue string, batchSize int) (claim, error) {
	var c claim
	var pollErr error
	err := ObservePromotions(ctx, pool, func(tx pgx.Tx) error {
		c, pollErr = takeTx(ctx, tx, queue, batchSize)
		if errors.Is(pollErr, pgx.ErrNoRows) {
			return nil
		}
		return pollErr
	})
	if err != nil {
		return claim{}, err
	}
	return c, pollErr
}

// available_at is the next eligible time, including after a worker crash.
// The token fences late completions even if an operator retries the same ID.
func takeTx(ctx context.Context, db pgx.Tx, queue string, batchSize int) (claim, error) {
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

// Both execution modes enter hooks after decoding and inside panic recovery.
func (r Runner[T]) perform(attempt *attemptResult, tx pgx.Tx, c claim, handle func(context.Context, T) error) (decoded *T, err error) {
	defer func() {
		if v := recover(); v != nil {
			err = fmt.Errorf("job panic: %v\n%s", v, debug.Stack())
		}
	}()
	if c.defaultAttempt() > maxAttempts {
		return nil, errClaimExpired
	}
	ctx := attempt.ctx
	if attempt.environmentErr != nil {
		return nil, attempt.environmentErr
	}
	var steps *continuation
	if r.Resume != nil {
		steps, err = loadContinuation(c.progress)
		if err != nil {
			return nil, err
		}
	} else if len(c.progress) > 0 && string(c.progress) != "{}" {
		return nil, fmt.Errorf("%w: job has saved progress but handler has no resume policy", ErrInvalidStep)
	}
	var value T
	if err := unmarshalPayload(c.payload, &value); err != nil {
		return nil, err
	}
	decoded = &value
	if r.Resolve != nil {
		if err := r.Resolve(ctx, tx, &value); err != nil {
			return decoded, fmt.Errorf("%w: %w", ErrDeserialization, err)
		}
	}
	run := func(inner context.Context) error {
		if steps != nil {
			steps.transactional = tx != nil
			if steps.Current != "" || len(steps.Completed) > 0 {
				steps.emit(inner, ContinuationResumed, ContinuationEvent{Step: steps.Current}, 0, nil)
			}
			inner = context.WithValue(inner, continuationKey{}, steps)
			defer func() { steps.closed = true }()
		}
		err := handle(inner, value)
		// The continuation retains the pause. Hooks should see successful
		// page work, while a pause joined with a real failure still fails.
		if steps != nil && wrappedOnly(err, errYield) && wrappedOnly(steps.stopped, errYield) {
			return nil
		}
		return err
	}
	err = r.AroundPerform.run(ctx, tx, &value, run)
	if steps != nil && err != errHookSkipped {
		if graceInterrupted(ctx, err) {
			if !steps.transactional && steps.advanced {
				raw, encodeErr := marshalPayload(steps.progress)
				if encodeErr != nil {
					return decoded, encodeErr
				}
				attempt.result.progress = raw
			}
			return decoded, err
		}
		return decoded, r.Resume.finish(attempt, steps, tx != nil, err)
	}
	return decoded, err
}

// pgx truncates time.Duration to microseconds. Round up after division
// so a positive delay never becomes immediate, even at the duration limit.
func (r resolution) retryInterval() pgtype.Interval {
	us := r.wait.Microseconds()
	if r.wait%time.Microsecond > 0 {
		us++
	}
	return pgtype.Interval{Microseconds: us, Valid: true}
}

// transition fences every transition, including discard and retry routing, on the
// original lease. A later owner must never inherit the previous owner's writes.
func (c claim) transition(result resolution) (string, []any) {
	query := "DELETE FROM grail_jobs.pending WHERE id=$1 AND claim_token=$2"
	args := []any{c.id, c.token}
	if result.progress != nil {
		// The empty key cannot be a rule name. It keeps successful resumptions
		// out of the crash budget and resets with the other counters on replay.
		return `UPDATE grail_jobs.pending SET claim_token=NULL,last_error=NULL,failed_at=NULL,
 available_at=clock_timestamp()+$3::interval,continuation=$4,
 retry_counts=retry_counts || jsonb_build_object('',coalesce((retry_counts->>'')::integer,0)+1),
 queue=coalesce(nullif($5::text,''),queue),priority=coalesce($6::integer,priority)
 WHERE id=$1 AND claim_token=$2`, append(args, result.retryInterval(), result.progress, result.queue, result.priority)
	}
	if result.action == park || result.action == reschedule {
		message := strings.ToValidUTF8(strings.ReplaceAll(fmt.Sprint(result.cause), "\x00", ""), "?")
		query = `UPDATE grail_jobs.pending SET claim_token=NULL,last_error=left($3,8192),
 failed_at=CASE WHEN $4 THEN clock_timestamp() END,
 available_at=CASE WHEN $4 THEN 'infinity'::timestamptz ELSE clock_timestamp()+$5::interval END,
 retry_counts=CASE WHEN $6::text='' THEN retry_counts ELSE
 retry_counts || jsonb_build_object($6::text,coalesce((retry_counts->>$6::text)::integer,0)+1) END,
 queue=coalesce(nullif($7::text,''),queue),priority=coalesce($8::integer,priority)
 WHERE id=$1 AND claim_token=$2`
		args = append(args, message, result.action == park, result.retryInterval(), result.rule, result.queue, result.priority)
	}
	return query, args
}

func (c claim) apply(ctx context.Context, db record.Execer, result resolution) error {
	query, args := c.transition(result)
	tag, err := db.Exec(ctx, query, args...)
	if err == nil && tag.RowsAffected() != 1 {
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
	apply := func(tx pgx.Tx) error {
		if !c.observeBatch || a.result.action == reschedule {
			return c.apply(ctx, tx, a.result)
		}
		query, args := c.transition(a.result)
		var id BatchID
		err := tx.QueryRow(ctx, query+" RETURNING coalesce(batch_id,0)", args...).Scan(&id)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrClaimLost
		}
		if err == nil && id != 0 {
			a.progress = batchProgress(ctx, tx, id)
		}
		return err
	}
	if tx, ok := db.(pgx.Tx); ok {
		return apply(tx)
	}
	return ObservePromotions(ctx, db, apply)
}

func (r Runner[T]) finalize(ctx context.Context, db record.DB, c claim, value *T, failure error, attempt *attemptResult) error {
	if failure != nil || attempt.result.progress == nil {
		attempt.result = r.resolve(c, value, failure)
	}
	result := &attempt.result
	if result.reportHandled {
		report.Send(ctx, result.cause, report.Options{Source: "application.active_job"})
	}
	if (r.OnStop == nil && result.handle == nil) || (result.action != park && result.action != discard) {
		return attempt.acknowledge(ctx, db, c)
	}
	// Lock and verify ownership before running application code. If the
	// callback fails, roll back its writes and preserve the job for inspection.
	return ObservePromotions(ctx, db, func(tx pgx.Tx) error {
		// External handlers finalize in their own transaction. A transactional
		// handler already tracks the enclosing acknowledgement transaction.
		if _, nested := db.(pgx.Tx); !nested {
			if err := record.AfterCommit(tx, attempt.markCommitted); err != nil {
				return err
			}
		}
		var id int64
		err := tx.QueryRow(ctx, "SELECT id FROM grail_jobs.pending WHERE id=$1 AND claim_token=$2 FOR UPDATE", c.id, c.token).Scan(&id)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrClaimLost
		}
		if err != nil {
			return err
		}
		event := Stop{JobID: c.id, Attempts: c.attempt, Rule: result.rule, Cause: result.cause, Discarded: result.action == discard}
		err = pgx.BeginFunc(ctx, tx, func(work pgx.Tx) (err error) {
			defer func() {
				if v := recover(); v != nil {
					err = fmt.Errorf("job stop callback panic: %v\n%s", v, debug.Stack())
				}
			}()
			if result.handle != nil {
				if err := result.handle(ctx, work, event); err != nil {
					return err
				}
			}
			if r.OnStop != nil {
				return r.OnStop(ctx, work, event)
			}
			return nil
		})
		if err != nil {
			result.action = park
			result.cause = errors.Join(result.cause, err)
		}
		return attempt.acknowledge(ctx, tx, c)
	})
}

// Retry resets the current terminal failure by job ID.
// Deprecated: use q.Admin().Retry with the failure ID to avoid retrying a
// newer failure of the same job after a concurrent operator action.
func (q Queue[T]) Retry(ctx context.Context, db record.Execer, id int64) (bool, error) {
	tag, err := promotionExec(ctx, db, `UPDATE grail_jobs.pending SET attempts=0,last_error=NULL,
 failed_at=NULL,available_at=clock_timestamp() WHERE id=$1 AND queue=$2 AND failed_at IS NOT NULL`, id, string(q))
	return tag.RowsAffected() == 1, err
}

// WorkOneTx is for short, database-only work. Handler writes commit with the
// acknowledgement. Failures roll back to a savepoint before recording retry.
func (q Queue[T]) WorkOneTx(ctx context.Context, db record.DB, handle func(context.Context, pgx.Tx, int64, T) error) (bool, error) {
	return Runner[T]{Queue: q}.WorkOneTx(ctx, db, handle)
}

// WorkOneTx applies the runner's rules after a failed handler rolls back.
func (r Runner[T]) WorkOneTx(ctx context.Context, db record.DB, handle func(context.Context, pgx.Tx, int64, T) error) (bool, error) {
	if err := r.validate(); err != nil {
		return false, err
	}
	report := observeClaim(ctx)
	var attempt attemptResult
	defer attempt.unwind()
	_, nested := db.(pgx.Tx)
	for {
		more := false
		worked, err := promotionTransaction(ctx, db, func(tx pgx.Tx) (bool, error) {
			c, err := takeTx(ctx, tx, string(r.Queue), r.DispatchBatchSize)
			if errors.Is(err, pgx.ErrNoRows) {
				return false, nil
			}
			if err != nil {
				return false, err
			}
			if c.more {
				more = true
				return false, nil
			}
			report(string(r.Queue), c, true, nil)
			attempt = beginAttempt(ctx, string(r.Queue), c)
			attempt.nested = nested
			return true, r.executeTx(&attempt, tx, c, handle)
		})
		if !more || err != nil {
			if err != nil && attempt.ctx == nil {
				report(string(r.Queue), claim{}, nested, err)
			}
			return worked, attempt.finish(err)
		}
	}
}

// Register before the handler's savepoint transfers any application callbacks.
func (a *attemptResult) markCommitted() { a.committed = true }

func (r Runner[T]) executeTx(attempt *attemptResult, tx pgx.Tx, c claim, handle func(context.Context, pgx.Tx, int64, T) error) error {
	if !attempt.nested {
		if err := record.AfterCommit(tx, attempt.markCommitted); err != nil && !errors.Is(err, record.ErrUnmanagedTransaction) {
			return err
		}
	}
	ctx := attempt.ctx
	var decoded *T
	// The transaction helper rolls back with its own bounded cleanup
	// context, even when grace expired inside the handler.
	failure := record.TransactionFunc(ctx, tx, func(work pgx.Tx) error {
		var err error
		decoded, err = r.perform(attempt, work, c, func(ctx context.Context, value T) error { return handle(ctx, work, c.id, value) })
		return err
	})
	if graceInterrupted(ctx, failure) {
		// Abort the entire claim, including its attempt increment.
		return errGraceExpired
	}
	return r.finalize(ctx, tx, c, decoded, failure, attempt)
}

// WorkOne runs a transactional handler.
// Deprecated: use WorkOneTx for short database jobs or PerformOne for external work.
func (q Queue[T]) WorkOne(ctx context.Context, db record.DB, handle func(context.Context, pgx.Tx, int64, T) error) (bool, error) {
	return q.WorkOneTx(ctx, db, handle)
}

// PerformOne executes outside a transaction. Delivery is at least once.
// Pass the stable job ID to external services as an idempotency key.
func (q Queue[T]) PerformOne(ctx context.Context, pool *pgxpool.Pool, handle func(context.Context, int64, T) error) (bool, error) {
	return Runner[T]{Queue: q}.PerformOne(ctx, pool, handle)
}

// PerformOne runs the external handler without holding a database connection.
func (r Runner[T]) PerformOne(ctx context.Context, pool *pgxpool.Pool, handle func(context.Context, int64, T) error) (bool, error) {
	if err := r.validate(); err != nil {
		return false, err
	}
	report := observeClaim(ctx)
	var c claim
	var err error
	for {
		c, err = take(ctx, pool, string(r.Queue), r.DispatchBatchSize)
		if errors.Is(err, pgx.ErrNoRows) {
			return false, nil
		}
		if err != nil || !c.more {
			break
		}
	}
	report(string(r.Queue), c, false, err)
	if err != nil {
		return false, err
	}
	return true, r.execute(ctx, pool, c, handle)
}

func (r Runner[T]) execute(ctx context.Context, pool *pgxpool.Pool, c claim, handle func(context.Context, int64, T) error) error {
	attempt := beginAttempt(ctx, string(r.Queue), c)
	defer attempt.unwind()
	var decoded *T
	var failure error
	err := c.guard(attempt.ctx, pool, func(work context.Context) {
		attempt.ctx = work
		decoded, failure = r.perform(&attempt, nil, c, func(ctx context.Context, value T) error { return handle(ctx, c.id, value) })
	})
	if err != nil {
		attempt.result.cause = failure
		return attempt.finish(err)
	}
	finish, stop := context.WithTimeout(context.WithoutCancel(attempt.ctx), 5*time.Second)
	defer stop()
	if graceInterrupted(ctx, failure) {
		attempt.result.action = interrupted
		err := c.releaseInterrupted(finish, pool, attempt.result.progress)
		return attempt.finish(err)
	}
	err = r.finalize(finish, pool, c, decoded, failure, &attempt)
	return attempt.finish(err)
}

// Keep the original slot for its configured reservation window. Older
// schemas without continuations can still release ordinary jobs.
func (c claim) releaseInterrupted(ctx context.Context, pool *pgxpool.Pool, progress []byte) error {
	query := `UPDATE grail_jobs.pending SET claim_token=NULL, attempts=attempts-1,
 available_at=clock_timestamp(), reserved_until=CASE WHEN slot IS NOT NULL
 THEN clock_timestamp()+reservation_duration END`
	args := []any{c.id, c.token}
	if progress != nil {
		query += ", continuation=$3"
		args = append(args, progress)
	}
	tag, err := promotionExec(ctx, pool, query+" WHERE id=$1 AND claim_token=$2", args...)
	if err == nil && tag.RowsAffected() != 1 {
		return ErrClaimLost
	}
	return err
}

func graceInterrupted(ctx context.Context, err error) bool {
	return context.Cause(ctx) == errGraceExpired && wrappedOnly(err, context.Canceled)
}

// Cancellation asks the handler to unwind. Keep renewing until it actually
// returns, even if the worker's grace period has already elapsed.
func (c claim) guard(ctx context.Context, db record.Execer, run func(context.Context)) error {
	if time.Since(c.polled) >= lease {
		return ErrClaimLost
	}
	work, cancel := context.WithCancel(ctx)
	defer cancel()
	beats, stop := context.WithCancel(context.WithoutCancel(ctx))
	defer stop()
	done := make(chan error, 1)
	go func() {
		err := c.heartbeat(beats, db)
		cancel()
		done <- err
	}()
	run(work)
	stop()
	return <-done
}

func (c claim) heartbeat(ctx context.Context, db record.Execer) error {
	// Request start is a conservative lower bound on the database grant.
	start := c.polled
	deadline := start.Add(lease)
	next := start.Add(lease / 3)
	var last error
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(time.Until(next)):
		}
		started := time.Now()
		if !started.Before(deadline) {
			return errors.Join(ErrClaimLost, last)
		}
		tick, cancel := context.WithDeadline(ctx, minTime(deadline, started.Add(lease/3)))
		err := c.renew(tick, db)
		cancel()
		if errors.Is(err, ErrClaimLost) {
			return err
		}
		if ctx.Err() != nil {
			return nil
		}
		if err != nil {
			last = err
			next = minTime(deadline, time.Now().Add(time.Second))
			continue
		}
		last = nil
		deadline = started.Add(lease)
		next = started.Add(lease / 3)
	}
}

func minTime(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}

func (c claim) renew(ctx context.Context, db record.Execer) error {
	tag, err := db.Exec(ctx, `UPDATE grail_jobs.pending SET available_at=clock_timestamp()+$3::interval WHERE id=$1 AND claim_token=$2 AND available_at>clock_timestamp()`, c.id, c.token, lease)
	if err == nil && tag.RowsAffected() != 1 {
		return ErrClaimLost
	}
	return err
}
