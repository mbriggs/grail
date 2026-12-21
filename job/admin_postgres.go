//go:build !grail_sqlite

package job

import (
	"context"
	"errors"
	"math"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/mbriggs/grail/internal/assert"
	"github.com/mbriggs/grail/internal/errtree"
	"github.com/mbriggs/grail/record"
)

// Admin names a queue without requiring its payload type. Administrative
// operations never decode a job, so malformed jobs are manageable too.
type Admin string

func (q Queue[T]) Admin() Admin { return Admin(q) }

// Queues includes paused queues with no pending jobs.
func Queues(ctx context.Context, db record.DB) ([]Admin, error) {
	rows, err := db.Query(ctx, `SELECT queue FROM grail_jobs.pending UNION SELECT queue FROM grail_jobs.pauses ORDER BY queue`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[Admin])
}

// Pause stops claims whose statement starts after the pause commits.
// It does not cancel existing work, block acknowledgements or prevent enqueue.
func (q Admin) Pause(ctx context.Context, db record.Execer) error {
	_, err := db.Exec(ctx, "INSERT INTO grail_jobs.pauses(queue) VALUES($1) ON CONFLICT DO NOTHING", string(q))
	return err
}

func (q Admin) Resume(ctx context.Context, db record.Execer) error {
	_, err := db.Exec(ctx, "DELETE FROM grail_jobs.pauses WHERE queue=$1", string(q))
	return err
}

// ClearReady deletes only unclaimed jobs already due at statement start.
// Blocked, scheduled, leased (including expired leases) and failed jobs survive.
func (q Admin) ClearReady(ctx context.Context, db record.Execer) (affected int64, err error) {
	defer observeChange(ctx, db, q, ClearReady, 0)(&affected, &err)
	// Match only the row version visible at statement start so a new
	// admission of the same job during a lock wait survives.
	const remove = `DELETE FROM grail_jobs.pending p
 USING (
 SELECT id,ctid` + readyRows + ` AND available_at<=statement_timestamp()
 ORDER BY admission_id,id FOR UPDATE
 ) s WHERE p.id=s.id AND p.ctid=s.ctid`
	observed := clearObserver(ctx, db)
	if observed != nil {
		result, clearErr := q.observedClear(ctx, observed, remove, string(q))
		return result.count, clearErr
	}
	tag, err := db.Exec(ctx, remove, string(q))
	return tag.RowsAffected(), err
}

// Failures lists terminal executions by failure ID. Start with after=0,
// then pass the last ID returned. A fresh pass sees concurrent late commits.
func (q Admin) Failures(ctx context.Context, db record.DB, after FailureID, limit int) ([]Failure, error) {
	if after < 0 || limit < 1 {
		return nil, errors.New("job: expected a nonnegative cursor and positive limit")
	}
	rows, err := db.Query(ctx, `SELECT failure_id,id,attempts,priority,failed_at,coalesce(last_error,''),enqueued_at,scheduled_at
 FROM grail_jobs.pending WHERE queue=$1 AND failure_id>$2 ORDER BY failure_id LIMIT $3`, string(q), after, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (Failure, error) {
		var f Failure
		var submitted, due pgtype.Timestamptz
		err := row.Scan(&f.ID, &f.JobID, &f.Attempts, &f.Priority, &f.FailedAt, &f.LastError, &submitted, &due)
		f.EnqueuedAt, f.ScheduledAt = submitted.Time.UTC(), due.Time.UTC()
		return f, err
	})
}

// Lock overlapping sets in job order. Recheck the failure identity after
// waiting so concurrent retries cannot affect a later failure of the same job.
const selectedFailures = `WITH selected AS (
 SELECT id,failure_id FROM grail_jobs.pending
 WHERE queue=$1 AND failure_id=ANY($2::bigint[]) ORDER BY id FOR UPDATE
) `

// Retry makes selected failures immediately eligible, resetting their
// attempt counters. The count excludes missing, duplicate and stale IDs.
func (q Admin) Retry(ctx context.Context, db record.Execer, ids ...FailureID) (affected int64, err error) {
	if len(ids) == 0 {
		return 0, nil
	}
	defer observeChange(ctx, db, q, RetryFailures, len(ids))(&affected, &err)
	tag, err := promotionExec(ctx, db, selectedFailures+`UPDATE grail_jobs.pending p
 SET attempts=0,last_error=NULL,failed_at=NULL,available_at=statement_timestamp()
 FROM selected s WHERE p.id=s.id AND p.failure_id=s.failure_id`, string(q), ids)
	return tag.RowsAffected(), err
}

// Discard permanently deletes only the selected failures in this queue.
func (q Admin) Discard(ctx context.Context, db record.Execer, ids ...FailureID) (affected int64, err error) {
	if len(ids) == 0 {
		return 0, nil
	}
	defer observeChange(ctx, db, q, DiscardFailures, len(ids))(&affected, &err)
	tag, err := promotionExec(ctx, db, selectedFailures+`DELETE FROM grail_jobs.pending p USING selected s
 WHERE p.id=s.id AND p.failure_id=s.failure_id`, string(q), ids)
	return tag.RowsAffected(), err
}

// RecurringTasks lists the database's configured schedules in key order.
func RecurringTasks(ctx context.Context, db record.DB) ([]TaskStatus, error) {
	rows, err := db.Query(ctx, `SELECT task_key,dynamic,schedule,queue,priority,next_at,
 (SELECT max(run_at) FROM grail_jobs.recurring_executions e WHERE e.task_key=t.task_key)
 FROM grail_jobs.recurring_tasks t ORDER BY task_key`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (TaskStatus, error) {
		var task TaskStatus
		scanErr := row.Scan(&task.Key, &task.Dynamic, &task.Schedule, &task.Queue, &task.Priority, &task.NextRun, &task.LastRun)
		return task, scanErr
	})
}

// DispatchNext admits up to size due concurrency-limited jobs and recovers
// expired reservations on up to size keys. The count includes blocked and
// discarded schedules. Jobs without limits become eligible by time alone.
func (q Admin) DispatchNext(ctx context.Context, db queryRow, size int) (int, error) {
	if size <= 0 || size > math.MaxInt32 {
		return 0, errors.New("job: invalid dispatch batch size")
	}
	return dispatchPage(ctx, db, q, size, "SELECT grail_jobs.dispatch_batch($1,$2)", string(q), size)
}

func dispatchPage(ctx context.Context, db queryRow, q Admin, size int, query string, args ...any) (int, error) {
	report := observeChange(ctx, db, q, DispatchScheduled, size)
	var n int
	err := promotionQuery(ctx, db, func(db queryRow) error {
		return db.QueryRow(ctx, query, args...).Scan(&n)
	})
	// An idle service poll can be canceled by normal shutdown. A separate
	// cleanup or rollback failure must still reach the observer.
	if n == 0 && (err == nil || errtree.Only(err, context.Canceled) && errors.Is(ctx.Err(), context.Canceled)) {
		return 0, err
	}
	// The count may have been scanned before a deferred constraint failed.
	if err != nil {
		n = 0
	}
	affected := int64(n)
	report(&affected, &err)
	return n, err
}

// ClearReadyInBatches clears ready admissions up to the starting cutoff.
// Each statement commits independently on a pool or connection. The count
// includes completed batches even if a later statement fails. An explicit
// transaction retains all locks and controls the final commit.
func (q Admin) ClearReadyInBatches(ctx context.Context, db queryRow, size int) (affected int64, err error) {
	if size <= 0 || size > math.MaxInt32 {
		return 0, errors.New("job: invalid clear batch size")
	}
	defer observeChange(ctx, db, q, ClearReady, 0)(&affected, &err)
	var end int64
	var cutoff time.Time
	err = db.QueryRow(ctx, `SELECT coalesce(max(admission_id),0),statement_timestamp()
 FROM grail_jobs.pending WHERE queue=$1 AND failed_at IS NULL AND claim_token IS NULL
 AND (concurrency_key IS NULL OR slot IS NOT NULL)`, string(q)).Scan(&end, &cutoff)
	if err != nil || end == 0 {
		return 0, err
	}
	observed := clearObserver(ctx, db)
	const remove = `WITH selected AS (
 SELECT id,admission_id` + readyRows + `
 AND admission_id>$2 AND admission_id<=$3 AND available_at<=$4
 ORDER BY admission_id LIMIT $5 FOR UPDATE
 )
 DELETE FROM grail_jobs.pending p USING selected s
 WHERE p.id=s.id AND p.admission_id=s.admission_id`
	var total, after int64
	for after < end {
		args := []any{string(q), after, end, cutoff, size}
		var page clearedPage
		if observed != nil {
			page, err = q.observedClear(ctx, observed, remove, args...)
		} else {
			err = db.QueryRow(ctx, `WITH removed AS (`+remove+` RETURNING p.admission_id)
 SELECT count(*),coalesce(max(admission_id),0) FROM removed`, args...).Scan(&page.count, &page.last)
		}
		if err != nil {
			return total, err
		}
		total += page.count
		if page.count < int64(size) {
			break
		}
		after = page.last
	}
	return total, nil
}

// Dispatcher admits due concurrency-limited jobs across all queues. Unkeyed
// jobs become eligible by timestamp. Workers may still admit their own jobs.
type Dispatcher struct {
	OnError                       func(error)
	Lifecycle                     Lifecycle
	BatchSize                     int
	Interval                      time.Duration
	MaintenanceInterval           time.Duration
	DisableConcurrencyMaintenance bool
	DisableBatchMaintenance       bool
}

func (d Dispatcher) settings() DispatcherStatus {
	s := DispatcherStatus{
		BatchSize:              d.BatchSize,
		Interval:               d.Interval,
		MaintenanceInterval:    d.MaintenanceInterval,
		ConcurrencyMaintenance: !d.DisableConcurrencyMaintenance,
		BatchMaintenance:       !d.DisableBatchMaintenance,
	}
	if s.BatchSize == 0 {
		s.BatchSize = DefaultBatchSize
	}
	if s.Interval == 0 {
		s.Interval = time.Second
	}
	if !s.ConcurrencyMaintenance && !s.BatchMaintenance {
		s.MaintenanceInterval = 0
	} else if s.MaintenanceInterval == 0 {
		s.MaintenanceInterval = 10 * time.Minute
	}
	return s
}

func (d Dispatcher) validate() error {
	if d.BatchSize < 0 || d.BatchSize > math.MaxInt32 || d.Interval < 0 || d.MaintenanceInterval < 0 {
		return errors.New("job: invalid dispatcher batch size or interval")
	}
	return nil
}

func (d Dispatcher) Process(name string) Process {
	settings := d.settings()
	return Process{name: name, kind: "dispatcher", concurrency: 1, dispatcher: &settings, validate: d.validate, serve: func(ctx context.Context, db processStore) error { return d.Run(ctx, db.(postgresProcesses).pool) }}
}

// DispatchNext admits one globally ordered page without executing jobs.
// The count includes jobs blocked or discarded during admission.
func (d Dispatcher) DispatchNext(ctx context.Context, db queryRow) (int, error) {
	if err := d.validate(); err != nil {
		return 0, err
	}
	size := d.settings().BatchSize
	return dispatchPage(ctx, db, "", size, "SELECT grail_jobs.dispatch_batch($1)", size)
}

// Run drains due pages without sleeping between successful admissions.
// Both maintenance sweeps share a separate timer and start immediately.
func (d Dispatcher) Run(ctx context.Context, db *pgxpool.Pool) error {
	if err := d.validate(); err != nil {
		return err
	}
	if db == nil {
		return errors.New("job: dispatcher requires a database pool")
	}
	settings := d.settings()
	d.OnError = errorHandler("dispatcher", d.OnError)
	life := d.Lifecycle.start(ctx, ProcessInfo{Kind: "dispatcher", Concurrency: 1, BatchSize: settings.BatchSize}, d.OnError)
	defer life.exit(ctx)
	defer life.stop(ctx)
	if settings.MaintenanceInterval > 0 {
		maintenance, cancel := context.WithCancel(ctx)
		stopped := make(chan struct{})
		go func() {
			defer close(stopped)
			d.maintain(maintenance, db, settings)
		}()
		defer func() { cancel(); <-stopped }()
	}
	for ctx.Err() == nil {
		n, err := d.DispatchNext(ctx, db)
		if err != nil && ctx.Err() == nil {
			d.failure(ctx, "dispatch", err)
		}
		if n > 0 && err == nil {
			continue
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(settings.Interval):
		}
	}
	return nil
}

func (d Dispatcher) maintain(ctx context.Context, db *pgxpool.Pool, s DispatcherStatus) {
	for ctx.Err() == nil {
		d.sweep(ctx, db, s)
		select {
		case <-ctx.Done():
			return
		case <-time.After(s.MaintenanceInterval):
		}
	}
}

// The maintenance goroutine is outside the supervisor's panic boundary.
// Keep running subsequent cycles even if a database callback panics.
func (d Dispatcher) sweep(ctx context.Context, db *pgxpool.Pool, s DispatcherStatus) {
	defer func() {
		if v := recover(); v != nil {
			assert.Rethrow(v)
			d.failure(ctx, "maintenance", errors.New("job: panic during dispatcher maintenance"))
		}
	}()
	if s.ConcurrencyMaintenance {
		if _, err := SweepBlocked(ctx, db, s.BatchSize); err != nil && ctx.Err() == nil {
			d.failure(ctx, "sweep_blocked", err)
		}
	}
	var batches batchSweep
	for s.BatchMaintenance && ctx.Err() == nil {
		_, err := batches.page(ctx, db, s.BatchSize)
		if err != nil && ctx.Err() == nil {
			d.failure(ctx, "sweep_batches", err)
		}
		if err != nil || batches.attempted < s.BatchSize {
			return
		}
	}
}

func (d Dispatcher) failure(ctx context.Context, operation string, err error) {
	threadError(operationContext(ctx), operation, Event{Err: err})
	d.OnError(err)
}

// Stats returns one statement snapshot. Latency measures the age of the
// oldest ready job since it became eligible, including time spent paused.
// Ages beyond time.Duration, including -infinity, saturate at its maximum.
func (q Admin) Stats(ctx context.Context, db queryRow) (Stats, error) {
	var s Stats
	var now time.Time
	var oldest pgtype.Timestamptz
	err := db.QueryRow(ctx, `SELECT EXISTS (SELECT FROM grail_jobs.pauses WHERE queue=$1),
 count(*) FILTER (WHERE waiting AND due),
 count(*) FILTER (WHERE waiting AND NOT due),
 count(*) FILTER (WHERE blocked),
 count(*) FILTER (WHERE claimed AND NOT due),
 count(*) FILTER (WHERE claimed AND due),
 count(*) FILTER (WHERE failed),
 statement_timestamp(), min(available_at) FILTER (WHERE waiting AND due)
 FROM (SELECT failed_at IS NULL AND claim_token IS NULL AND NOT blocked AS waiting, blocked,
 claim_token IS NOT NULL AS claimed, failed_at IS NOT NULL AS failed,
 available_at, available_at<=statement_timestamp() AND (concurrency_key IS NULL OR slot IS NOT NULL) AS due
 FROM grail_jobs.pending WHERE queue=$1) AS jobs`, string(q)).Scan(&s.Paused, &s.Ready, &s.Scheduled, &s.Blocked, &s.Claimed, &s.Expired, &s.Failed, &now, &oldest)
	if err != nil {
		return Stats{}, err
	}
	if oldest.Valid {
		if oldest.InfinityModifier == pgtype.NegativeInfinity {
			s.Latency = math.MaxInt64
		} else {
			s.Latency = now.Sub(oldest.Time)
		}
	}
	return s, nil
}
