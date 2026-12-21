package admin

import (
	"context"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"time"

	"github.com/mbriggs/grail/internal/errtree"
	"github.com/mbriggs/grail/internal/jobrun"
	"github.com/mbriggs/grail/internal/wirejson"
	"github.com/mbriggs/grail/record/sqlite"
)

// SQLiteQueues lists queues with pending work or an active pause in name order.
func SQLiteQueues(ctx context.Context, db *sql.DB) (names []string, failure error) {
	rows, err := db.QueryContext(ctx, "SELECT queue FROM grail_jobs_pending UNION SELECT queue FROM grail_jobs_pauses ORDER BY queue")
	if err != nil {
		return nil, err
	}
	defer func() { errtree.Append(&failure, rows.Close()) }()
	names = []string{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		names = append(names, name)
	}
	return names, rows.Err()
}

// SQLiteRecurringTasks lists task metadata without arguments or concurrency keys.
func SQLiteRecurringTasks(ctx context.Context, db *sql.DB) (tasks []TaskStatus, failure error) {
	rows, err := db.QueryContext(ctx, `SELECT task_key,dynamic,schedule,queue,priority,next_at,
 (SELECT max(run_at) FROM grail_jobs_recurring_executions e WHERE e.task_key=t.task_key)
 FROM grail_jobs_recurring_tasks t ORDER BY task_key`)
	if err != nil {
		return nil, err
	}
	defer func() { errtree.Append(&failure, rows.Close()) }()
	tasks = []TaskStatus{}
	for rows.Next() {
		var t TaskStatus
		var next int64
		var last sql.NullInt64
		if err := rows.Scan(&t.Key, &t.Dynamic, &t.Schedule, &t.Queue, &t.Priority, &next, &last); err != nil {
			return nil, err
		}
		t.NextRun = time.UnixMilli(next).UTC()
		if last.Valid {
			at := time.UnixMilli(last.Int64).UTC()
			t.LastRun = &at
		}
		tasks = append(tasks, t)
	}
	return tasks, rows.Err()
}

// SQLiteProcesses lists active and expired registrations at database time.
func SQLiteProcesses(ctx context.Context, db *sql.DB) (processes []ProcessStatus, failure error) {
	rows, err := db.QueryContext(ctx, `SELECT id,supervisor,name,kind,hostname,pid,concurrency,active,
 started_at,heartbeat_at,expires_at,dispatcher,expires_at<=`+jobrun.SQLiteNow+` FROM grail_jobs_processes ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer func() { errtree.Append(&failure, rows.Close()) }()
	out := []ProcessStatus{}
	for rows.Next() {
		var p ProcessStatus
		var settings sql.NullString
		var started, beat, expires int64
		if err := rows.Scan(&p.ID, &p.Supervisor, &p.Name, &p.Kind, &p.Hostname, &p.PID, &p.Concurrency, &p.Active, &started, &beat, &expires, &settings, &p.Expired); err != nil {
			return nil, err
		}
		if settings.Valid {
			if err := json.Unmarshal([]byte(settings.String), &p.Dispatcher, wirejson.Stored()); err != nil {
				return nil, err
			}
		}
		p.StartedAt = time.UnixMilli(started).UTC()
		p.HeartbeatAt = time.UnixMilli(beat).UTC()
		p.ExpiresAt = time.UnixMilli(expires).UTC()
		out = append(out, p)
	}
	return out, rows.Err()
}

// SQLiteBatch reads the logical counts, including resolved discards.
func SQLiteBatch(ctx context.Context, db sqlite.DB, id jobrun.BatchID) (status BatchStatus, failure error) {
	var b BatchStatus
	rows, err := db.QueryContext(ctx, "SELECT id,description,metadata,total,pending,total-pending-failed,failed,started_at,finished_at,callback_error,"+jobrun.SQLiteAwaitingProducer+" FROM grail_jobs_batches WHERE id=?", id)
	if err != nil {
		return b, err
	}
	defer func() { errtree.Append(&failure, rows.Close()) }()
	if !rows.Next() {
		if rowsErr := rows.Err(); rowsErr != nil {
			return b, rowsErr
		}
		return b, sql.ErrNoRows
	}
	var start, end *int64
	err = rows.Scan(&b.ID, &b.Description, &b.Metadata, &b.Total, &b.Pending, &b.Completed, &b.Failed, &start, &end, &b.CallbackError, &b.AwaitingProducer)
	b.StartedAt, b.FinishedAt = batchTime(start), batchTime(end)
	if err == nil {
		err = jobrun.CheckCounts(b.Total, b.Pending, b.Completed, b.Failed)
	}
	return b, err
}

func batchTime(ms *int64) *time.Time {
	if ms == nil {
		return nil
	}
	t := time.UnixMilli(*ms).UTC()
	return &t
}

// SQLiteClearBatches removes successful history. Callback payloads are independent.
func SQLiteClearBatches(ctx context.Context, db sqlite.Execer, before time.Time, size int) (int64, error) {
	if before.IsZero() || size <= 0 {
		return 0, errors.New("sqlitejob: invalid schedule")
	}
	res, err := db.ExecContext(ctx, "DELETE FROM grail_jobs_batches WHERE id IN (SELECT id FROM grail_jobs_batches WHERE failed=0 AND finished_at<? ORDER BY finished_at,id LIMIT ?)", before.UnixMilli(), size)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// SQLiteBatches pages through history newest first without exposing application data.
// Pass zero to start, then the last ID received to continue.
func SQLiteBatches(ctx context.Context, db sqlite.DB, before jobrun.BatchID, size int) (summaries []BatchSummary, failure error) {
	if before < 0 || size <= 0 {
		return nil, errors.New("sqlitejob: invalid schedule")
	}
	rows, err := db.QueryContext(ctx, `SELECT id,total,pending,total-pending-failed,failed,finished_at,callback_error,`+jobrun.SQLiteAwaitingProducer+`
 FROM grail_jobs_batches WHERE id<=coalesce(nullif(?,0)-1,9223372036854775807) ORDER BY id DESC LIMIT ?`, before, size)
	if err != nil {
		return nil, err
	}
	defer func() { errtree.Append(&failure, rows.Close()) }()
	page := []BatchSummary{}
	for rows.Next() {
		var b BatchSummary
		var end *int64
		if err := rows.Scan(&b.ID, &b.Total, &b.Pending, &b.Completed, &b.Failed, &end, &b.CallbackError, &b.AwaitingProducer); err != nil {
			return nil, err
		}
		b.FinishedAt = batchTime(end)
		page = append(page, b)
	}
	return page, rows.Err()
}

// SQLiteClearRecurring removes at most size markers before the cutoff, retaining
// markers for pending jobs (including parked failures).
func SQLiteClearRecurring(ctx context.Context, db sqlite.Execer, before time.Time, size int) (int64, error) {
	if before.IsZero() || size < 1 {
		return 0, errors.New("sqlitejob: expected a cutoff and positive batch size")
	}
	res, err := db.ExecContext(ctx, `DELETE FROM grail_jobs_recurring_executions WHERE (task_key,run_at) IN (
 SELECT task_key,run_at FROM grail_jobs_recurring_executions e WHERE run_at<=?
 AND NOT EXISTS (SELECT 1 FROM grail_jobs_pending WHERE id=e.job_id)
 ORDER BY run_at LIMIT ?)`, before.Add(-time.Nanosecond).UnixMilli(), size)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// SQLitePruneProcesses removes expired registrations without changing job leases.
func SQLitePruneProcesses(ctx context.Context, db *sql.DB, size int) (int64, error) {
	return jobrun.SQLitePruneProcesses(ctx, db, size)
}
