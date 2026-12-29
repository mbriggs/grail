package admin

import (
	"context"
	"errors"
	"time"

	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/internal/jobrun"
	"github.com/mbriggs/grail/record"
)

func dialect(db record.DB) arel.Dialect {
	if db == nil {
		return ^arel.Dialect(0)
	}
	return db.Dialect()
}

// Queues includes paused queues with no pending jobs.
func Queues(ctx context.Context, db record.DB) ([]string, error) {
	switch dialect(db) {
	case arel.SQLite:
		return sqliteQueues(ctx, db)
	case arel.PostgreSQL:
		return record.Collect(ctx, db, `SELECT queue FROM grail_jobs.pending UNION SELECT queue FROM grail_jobs.pauses ORDER BY queue`, nil, record.RowTo[string])
	default:
		return nil, record.ErrDialectMismatch
	}
}

// Stats counts the jobs of every queue at one time, by name. It includes paused queues
// without jobs. It reads every job in the database, so a page shouldn't ask each second.
func Stats(ctx context.Context, db record.DB) ([]QueueStats, error) {
	d := dialect(db)
	if d != arel.SQLite && d != arel.PostgreSQL {
		return nil, record.ErrDialectMismatch
	}
	return jobrun.AllQueues(ctx, db, d == arel.SQLite)
}

// RecurringTasks lists the database's configured schedules in key order.
func RecurringTasks(ctx context.Context, db record.DB) ([]TaskStatus, error) {
	switch dialect(db) {
	case arel.SQLite:
		return sqliteRecurringTasks(ctx, db)
	case arel.PostgreSQL:
		// The empty key of retry_counts has the times that a job went on after a saved step.
		// Those are attempts, but not failures.
		return record.Collect(ctx, db, `SELECT task_key,dynamic,schedule,queue,priority,next_at,registered_at,
 (SELECT max(run_at) FROM grail_jobs.recurring_executions e WHERE e.task_key=t.task_key),
 (SELECT max(succeeded_at) FROM grail_jobs.task_successes s WHERE s.task_id=t.id),
 EXISTS (SELECT FROM grail_jobs.pending p WHERE p.task_id=t.id AND p.claim_token IS NOT NULL AND p.available_at>statement_timestamp())
 OR `+jobrun.TaskLockID("t.id")+` IN (SELECT objid::bigint FROM pg_locks WHERE locktype='advisory' AND classid=`+jobrun.TaskLockClass+` AND objsubid=2
  AND granted AND database=(SELECT oid FROM pg_database WHERE datname=current_database())),
 EXISTS (SELECT FROM grail_jobs.pending p WHERE p.task_id=t.id AND p.claim_token IS NULL AND p.failed_at IS NULL AND p.attempts>coalesce((p.retry_counts->>'')::integer,0) AND p.last_error IS NOT NULL)
 FROM grail_jobs.recurring_tasks t ORDER BY task_key`, nil, func(row record.Scanner) (TaskStatus, error) {
			var task TaskStatus
			scanErr := row.Scan(&task.Key, &task.Dynamic, &task.Schedule, &task.Queue, &task.Priority, &task.NextRun, &task.RegisteredAt, &task.LastRun, &task.LastSuccess, &task.Running, &task.Retrying)
			return task, scanErr
		})
	default:
		return nil, record.ErrDialectMismatch
	}
}

// Processes returns a database-time snapshot. Active counts attempts in progress
// at the last heartbeat. Expired registrations remain visible until pruned.
func Processes(ctx context.Context, db record.DB) ([]ProcessStatus, error) {
	switch dialect(db) {
	case arel.SQLite:
		return sqliteProcesses(ctx, db)
	case arel.PostgreSQL:
		return record.Collect(ctx, db, `SELECT id,supervisor,name,kind,hostname,pid,concurrency,active,
 started_at,heartbeat_at,expires_at,expires_at<=statement_timestamp(),dispatcher FROM grail_jobs.processes ORDER BY id`, nil, func(row record.Scanner) (ProcessStatus, error) {
			var p ProcessStatus
			scanErr := row.Scan(&p.ID, &p.Supervisor, &p.Name, &p.Kind, &p.Hostname, &p.PID, &p.Concurrency, &p.Active,
				&p.StartedAt, &p.HeartbeatAt, &p.ExpiresAt, &p.Expired, &p.Dispatcher)
			return p, scanErr
		})
	default:
		return nil, record.ErrDialectMismatch
	}
}

// Batch returns the current member counts and callback status.
func Batch(ctx context.Context, db record.DB, id BatchID) (BatchStatus, error) {
	switch dialect(db) {
	case arel.SQLite:
		return sqliteBatch(ctx, db, id)
	case arel.PostgreSQL:
		var b BatchStatus
		err := record.ScanRow(ctx, db, `SELECT id,description,metadata,total,pending,total-pending-failed,failed,
 started_at,finished_at,coalesce(callback_error,''),`+jobrun.AwaitingProducer+` FROM grail_jobs.batch_status s WHERE id=$1`, []any{id}, &b.ID, &b.Description, &b.Metadata, &b.Total, &b.Pending, &b.Completed, &b.Failed, &b.StartedAt, &b.FinishedAt, &b.CallbackError, &b.AwaitingProducer)
		if err == nil {
			err = jobrun.CheckCounts(b.Total, b.Pending, b.Completed, b.Failed)
		}
		return b, err
	default:
		return BatchStatus{}, record.ErrDialectMismatch
	}
}

// Batches returns the newest batches first. Pass zero for the first page and
// the last ID on a page to continue.
func Batches(ctx context.Context, db record.DB, before BatchID, size int) ([]BatchSummary, error) {
	if before < 0 || size <= 0 {
		return nil, errors.New("job: invalid batch cursor or size")
	}
	switch dialect(db) {
	case arel.SQLite:
		return sqliteBatches(ctx, db, before, size)
	case arel.PostgreSQL:
		return record.Collect(ctx, db, `SELECT id,total,pending,total-pending-failed,failed,finished_at,coalesce(callback_error,''),`+jobrun.AwaitingProducer+`
 FROM grail_jobs.batch_status s WHERE $1::bigint=0 OR id<$1 ORDER BY id DESC LIMIT $2`, []any{before, size}, func(row record.Scanner) (BatchSummary, error) {
			var b BatchSummary
			scanErr := row.Scan(&b.ID, &b.Total, &b.Pending, &b.Completed, &b.Failed, &b.FinishedAt, &b.CallbackError, &b.AwaitingProducer)
			return b, scanErr
		})
	default:
		return nil, record.ErrDialectMismatch
	}
}

// ClearRecurring removes one batch of old execution markers whose jobs
// have finished. Retain markers for as long as an occurrence may be replayed.
func ClearRecurring(ctx context.Context, db record.DB, before time.Time, size int) (int64, error) {
	if before.IsZero() || size <= 0 {
		return 0, errors.New("job: expected a cutoff and positive batch size")
	}
	switch dialect(db) {
	case arel.SQLite:
		return sqliteClearRecurring(ctx, db, before, size)
	case arel.PostgreSQL:
		return db.Exec(ctx, `DELETE FROM grail_jobs.recurring_executions WHERE (task_key,run_at) IN (
 SELECT e.task_key,e.run_at FROM grail_jobs.recurring_executions e
 WHERE e.run_at<$1 AND NOT EXISTS (SELECT FROM grail_jobs.pending p WHERE p.id=e.job_id)
 ORDER BY e.run_at LIMIT $2 FOR UPDATE OF e SKIP LOCKED)`, before, size)
	default:
		return 0, record.ErrDialectMismatch
	}
}

// PruneProcesses removes expired registrations without changing job leases.
func PruneProcesses(ctx context.Context, db record.DB, size int) (int64, error) {
	if size < 1 {
		return 0, errors.New("job: expected a positive prune size")
	}
	switch dialect(db) {
	case arel.SQLite:
		return jobrun.SQLitePruneProcesses(ctx, db.Exec, size)
	case arel.PostgreSQL:
		return jobrun.PruneProcesses(ctx, db.Exec, size)
	default:
		return 0, record.ErrDialectMismatch
	}
}

// ClearBatches deletes at most size successful batches older than before.
func ClearBatches(ctx context.Context, db record.DB, before time.Time, size int) (n int64, err error) {
	if notify := jobrun.Maintenance(ctx).Cleared; notify != nil {
		start := time.Now()
		_, nested := db.(record.Tx)
		defer func() { notify(ctx, size, n, err, time.Since(start), nested) }()
	}
	if before.IsZero() || size <= 0 {
		return 0, errors.New("job: expected a cutoff and positive batch size")
	}
	switch dialect(db) {
	case arel.SQLite:
		return sqliteClearBatches(ctx, db, before, size)
	case arel.PostgreSQL:
		return db.Exec(ctx, `DELETE FROM grail_jobs.batches WHERE id IN (
 SELECT id FROM grail_jobs.batches WHERE failed=0 AND finished_at<$1
 ORDER BY finished_at,id LIMIT $2 FOR UPDATE SKIP LOCKED)`, before, size)
	default:
		return 0, record.ErrDialectMismatch
	}
}
