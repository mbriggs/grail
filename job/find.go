package job

import (
	"context"
	"database/sql"
	"encoding/json/v2"
	"time"

	"github.com/mbriggs/grail/record"
)

// Located is a job that is still in the database.
type Located struct {
	JobID int64
	Queue string
	// Failure is set for a parked job. Pass its ID to Retry or Discard on the queue.
	Failure *Failure `json:",omitzero"`
}

// Find looks jobs up by ID, in ID order, for people and agents that know only the ID.
// It leaves out those that finished, were discarded or never existed.
func Find(ctx context.Context, db record.DB, ids ...int64) ([]Located, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	if isSQLite(db) {
		return sqliteFind(ctx, db, ids)
	}
	if err := checkPostgres(db); err != nil {
		return nil, err
	}
	return record.Collect(ctx, db, `SELECT id,queue,failure_id,attempts,priority,failed_at,coalesce(last_error,''),
 CASE WHEN isfinite(enqueued_at) THEN enqueued_at END,CASE WHEN isfinite(scheduled_at) THEN scheduled_at END
 FROM grail_jobs.pending WHERE id=ANY($1) ORDER BY id`, []any{ids}, func(row record.Scanner) (Located, error) {
		var job Located
		var f Failure
		var failure sql.NullInt64
		var failed, submitted, due sql.NullTime
		if err := row.Scan(&job.JobID, &job.Queue, &failure, &f.Attempts, &f.Priority, &failed, &f.LastError, &submitted, &due); err != nil {
			return job, err
		}
		if failure.Valid {
			f.ID.ID, f.JobID, f.FailedAt = failure.Int64, job.JobID, failed.Time
			f.EnqueuedAt, f.ScheduledAt = submitted.Time.UTC(), due.Time.UTC()
			job.Failure = &f
		}
		return job, nil
	})
}

func sqliteFind(ctx context.Context, db record.DB, ids []int64) ([]Located, error) {
	if err := checkSQLite(db); err != nil {
		return nil, err
	}
	list, err := json.Marshal(ids)
	if err != nil {
		return nil, err
	}
	return record.Collect(ctx, db, `SELECT id,queue,failures,attempts,priority,failed_at,coalesce(last_error,''),enqueued_at,scheduled_at
 FROM grail_jobs_pending WHERE id IN (SELECT value FROM json_each(?)) ORDER BY id`, []any{string(list)}, func(row record.Scanner) (Located, error) {
		var job Located
		var f Failure
		var failed, submitted, due sql.NullInt64
		if err := row.Scan(&job.JobID, &job.Queue, &f.ID.Generation, &f.Attempts, &f.Priority, &failed, &f.LastError, &submitted, &due); err != nil {
			return job, err
		}
		if failed.Valid {
			f.ID.JobID, f.JobID, f.FailedAt = job.JobID, job.JobID, time.UnixMilli(failed.Int64).UTC()
			f.EnqueuedAt, f.ScheduledAt = sqliteSubmissionTime(submitted), sqliteSubmissionTime(due)
			job.Failure = &f
		}
		return job, nil
	})
}
