package job

import (
	"context"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"time"

	"github.com/mbriggs/grail/internal/errtree"
	"github.com/mbriggs/grail/record"
)

// Failures lists parked jobs without decoding their payloads. Start at zero
// and pass the last JobID for the next page. Restart to see older jobs
// that failed after their page was read.
func (q Queue[T]) sqliteFailures(ctx context.Context, db record.DB, afterJobID int64, limit int) (failures []Failure, failure error) {
	if q == "" {
		return nil, errors.New("job: expected a queue")
	}
	if err := checkSQLite(db); err != nil {
		return nil, err
	}
	rows, err := db.Query(ctx, `SELECT id,failures,priority,attempts,failed_at,coalesce(last_error,''),enqueued_at,scheduled_at FROM grail_jobs_pending
 WHERE queue=? AND id>? AND failed_at IS NOT NULL ORDER BY id LIMIT ?`, string(q), afterJobID, limit)
	if err != nil {
		return nil, err
	}
	defer func() { errtree.Append(&failure, rows.Close()) }()
	var out []Failure
	for rows.Next() {
		var f Failure
		var ms int64
		var submitted, due sql.NullInt64
		if err := rows.Scan(&f.JobID, &f.ID.Generation, &f.Priority, &f.Attempts, &ms, &f.LastError, &submitted, &due); err != nil {
			return nil, err
		}
		f.EnqueuedAt, f.ScheduledAt = sqliteSubmissionTime(submitted), sqliteSubmissionTime(due)
		f.ID.JobID = f.JobID
		f.FailedAt = time.UnixMilli(ms).UTC()
		out = append(out, f)
	}
	return out, rows.Err()
}

func (q Queue[T]) sqliteRetry(ctx context.Context, db record.DB, ids []FailureID) (int64, error) {
	return sqliteResolve(ctx, db, string(q), RetryFailures, ids, `UPDATE grail_jobs_pending SET admission=CASE WHEN key_digest IS NULL THEN 'ready' ELSE 'admit' END,failed_at=NULL,start_by=NULL,last_error=NULL,attempts=0,retry_counts=NULL,available_at=`+sqliteNow)
}

func (q Queue[T]) sqliteDiscard(ctx context.Context, db record.DB, ids []FailureID) (int64, error) {
	return sqliteResolve(ctx, db, string(q), DiscardFailures, ids, "DELETE FROM grail_jobs_pending")
}

// One statement resolves the whole selection, so it succeeds or fails together
// on a pool too. The count excludes missing, duplicate and stale IDs.
func sqliteResolve(ctx context.Context, db record.DB, queue string, kind EventKind, ids []FailureID, statement string) (affected int64, err error) {
	if queue == "" {
		return 0, errors.New("job: expected a queue")
	}
	selected := make([][2]int64, len(ids))
	for i, id := range ids {
		if id.ID != 0 || id.JobID <= 0 || id.Generation <= 0 {
			return 0, errFailureID
		}
		selected[i] = [2]int64{id.JobID, id.Generation}
	}
	data, err := json.Marshal(selected)
	if err != nil {
		return 0, err
	}
	defer observeChange(ctx, db, queue, kind, len(ids))(&affected, &err)
	return db.Exec(ctx, statement+` WHERE queue=?1 AND failed_at IS NOT NULL
 AND id IN (SELECT json_extract(value,'$[0]') FROM json_each(?2))
 AND EXISTS(SELECT 1 FROM json_each(?2) WHERE json_extract(value,'$[0]')=grail_jobs_pending.id AND json_extract(value,'$[1]')=failures)`, queue, string(data))
}

func sqliteSubmissionTime(ms sql.NullInt64) time.Time {
	if !ms.Valid {
		return time.Time{}
	}
	return time.UnixMilli(ms.Int64).UTC()
}
