package admin

import (
	"context"
	"database/sql"
	"encoding/json/v2"
	"time"

	"github.com/mbriggs/grail/internal/jobrun"
	"github.com/mbriggs/grail/internal/wirejson"
	"github.com/mbriggs/grail/record"
)

func sqliteQueues(ctx context.Context, db record.DB) ([]string, error) {
	return record.Collect(ctx, db, "SELECT queue FROM grail_jobs_pending UNION SELECT queue FROM grail_jobs_pauses ORDER BY queue", nil, record.RowTo[string])
}

func sqliteRecurringTasks(ctx context.Context, db record.DB) ([]TaskStatus, error) {
	return record.Collect(ctx, db, `SELECT task_key,dynamic,schedule,queue,priority,next_at,registered_at,
 (SELECT max(run_at) FROM grail_jobs_recurring_executions e WHERE e.task_key=t.task_key),
 (SELECT succeeded_at FROM grail_jobs_task_successes s WHERE s.task_id=t.id),
 EXISTS (SELECT 1 FROM grail_jobs_pending p WHERE p.task_id=t.id AND p.token IS NOT NULL AND p.available_at>`+jobrun.SQLiteNow+`),
 EXISTS (SELECT 1 FROM grail_jobs_pending p WHERE p.task_id=t.id AND p.token IS NULL AND p.failed_at IS NULL AND p.attempts>coalesce(p.retry_counts->>'$.""',0) AND p.last_error IS NOT NULL)
 FROM grail_jobs_recurring_tasks t ORDER BY task_key`, nil, func(row record.Scanner) (TaskStatus, error) {
		var t TaskStatus
		var next, registered int64
		var last, succeeded *int64
		if err := row.Scan(&t.Key, &t.Dynamic, &t.Schedule, &t.Queue, &t.Priority, &next, &registered, &last, &succeeded, &t.Running, &t.Retrying); err != nil {
			return t, err
		}
		t.NextRun, t.RegisteredAt = time.UnixMilli(next).UTC(), time.UnixMilli(registered).UTC()
		t.LastRun, t.LastSuccess = batchTime(last), batchTime(succeeded)
		return t, nil
	})
}

func sqliteProcesses(ctx context.Context, db record.DB) ([]ProcessStatus, error) {
	return record.Collect(ctx, db, `SELECT id,supervisor,name,kind,hostname,pid,concurrency,active,
 started_at,heartbeat_at,expires_at,dispatcher,expires_at<=`+jobrun.SQLiteNow+` FROM grail_jobs_processes ORDER BY id`, nil, func(row record.Scanner) (ProcessStatus, error) {
		var p ProcessStatus
		var settings sql.NullString
		var started, beat, expires int64
		if err := row.Scan(&p.ID, &p.Supervisor, &p.Name, &p.Kind, &p.Hostname, &p.PID, &p.Concurrency, &p.Active, &started, &beat, &expires, &settings, &p.Expired); err != nil {
			return p, err
		}
		if settings.Valid {
			if err := json.Unmarshal([]byte(settings.String), &p.Dispatcher, wirejson.Stored()); err != nil {
				return p, err
			}
		}
		p.StartedAt = time.UnixMilli(started).UTC()
		p.HeartbeatAt = time.UnixMilli(beat).UTC()
		p.ExpiresAt = time.UnixMilli(expires).UTC()
		return p, nil
	})
}

func sqliteBatch(ctx context.Context, db record.DB, id BatchID) (BatchStatus, error) {
	var b BatchStatus
	var start, end *int64
	err := record.ScanRow(ctx, db, "SELECT id,description,metadata,total,pending,total-pending-failed,failed,started_at,finished_at,callback_error,"+jobrun.SQLiteAwaitingProducer+" FROM grail_jobs_batches WHERE id=?", []any{id}, &b.ID, &b.Description, &b.Metadata, &b.Total, &b.Pending, &b.Completed, &b.Failed, &start, &end, &b.CallbackError, &b.AwaitingProducer)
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

func sqliteClearBatches(ctx context.Context, db record.DB, before time.Time, size int) (int64, error) {
	return db.Exec(ctx, "DELETE FROM grail_jobs_batches WHERE id IN (SELECT id FROM grail_jobs_batches WHERE failed=0 AND finished_at<? ORDER BY finished_at,id LIMIT ?)", before.UnixMilli(), size)
}

func sqliteBatches(ctx context.Context, db record.DB, before BatchID, size int) ([]BatchSummary, error) {
	return record.Collect(ctx, db, `SELECT id,total,pending,total-pending-failed,failed,finished_at,callback_error,`+jobrun.SQLiteAwaitingProducer+`
 FROM grail_jobs_batches WHERE id<=coalesce(nullif(?,0)-1,9223372036854775807) ORDER BY id DESC LIMIT ?`, []any{before, size}, func(row record.Scanner) (BatchSummary, error) {
		var b BatchSummary
		var end *int64
		if err := row.Scan(&b.ID, &b.Total, &b.Pending, &b.Completed, &b.Failed, &end, &b.CallbackError, &b.AwaitingProducer); err != nil {
			return b, err
		}
		b.FinishedAt = batchTime(end)
		return b, nil
	})
}

func sqliteClearRecurring(ctx context.Context, db record.DB, before time.Time, size int) (int64, error) {
	return db.Exec(ctx, `DELETE FROM grail_jobs_recurring_executions WHERE (task_key,run_at) IN (
 SELECT task_key,run_at FROM grail_jobs_recurring_executions e WHERE run_at<=?
 AND NOT EXISTS (SELECT 1 FROM grail_jobs_pending WHERE id=e.job_id)
 ORDER BY run_at LIMIT ?)`, before.Add(-time.Nanosecond).UnixMilli(), size)
}
