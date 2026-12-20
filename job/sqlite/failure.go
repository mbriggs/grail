package sqlitejob

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/mbriggs/grail/internal/errtree"
	engine "github.com/mbriggs/grail/internal/sqlitejob"
	"github.com/mbriggs/grail/record/sqlite"
)

// FailureID distinguishes successive failures of the same durable job.
type FailureID struct {
	JobID      int64
	Generation int64
}

type Failure struct {
	FailureID
	EnqueuedAt, ScheduledAt time.Time `json:",omitzero"`
	Priority                int32
	Attempts                int
	FailedAt                time.Time
	LastError               string
}

// Failures lists parked jobs without decoding their payloads. Start at zero
// and pass the last JobID for the next page. Restart to see older jobs
// that failed after their page was read.
func (q Queue[T]) Failures(ctx context.Context, db *sql.DB, afterJobID int64, limit int) (failures []Failure, failure error) {
	if q == "" || afterJobID < 0 || limit < 1 {
		return nil, errors.New("sqlitejob: expected a queue, nonnegative cursor and positive limit")
	}
	rows, err := db.QueryContext(ctx, `SELECT id,failures,priority,attempts,failed_at,coalesce(last_error,''),enqueued_at,scheduled_at FROM grail_jobs_pending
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
		if err := rows.Scan(&f.JobID, &f.Generation, &f.Priority, &f.Attempts, &ms, &f.LastError, &submitted, &due); err != nil {
			return nil, err
		}
		f.EnqueuedAt, f.ScheduledAt = submissionTime(submitted), submissionTime(due)
		f.FailedAt = time.UnixMilli(ms).UTC()
		out = append(out, f)
	}
	return out, rows.Err()
}

// Retry resets the attempt budget only for this queue and failure.
// A stale selection returns false even if the job has already failed again.
func (q Queue[T]) Retry(ctx context.Context, db sqlite.Execer, id FailureID) (bool, error) {
	return resolve(ctx, db, string(q), id, `UPDATE grail_jobs_pending SET admission=CASE WHEN key_digest IS NULL THEN 'ready' ELSE 'admit' END,failed_at=NULL,last_error=NULL,attempts=0,retry_counts=NULL,available_at=`+engine.NowSQL)
}

// Discard permanently removes this parked failure. Stale selections,
// including a retried job that has since failed again, return false.
func (q Queue[T]) Discard(ctx context.Context, db sqlite.Execer, id FailureID) (bool, error) {
	return resolve(ctx, db, string(q), id, "DELETE FROM grail_jobs_pending")
}

func resolve(ctx context.Context, db sqlite.Execer, queue string, id FailureID, statement string) (bool, error) {
	if queue == "" || id.JobID <= 0 || id.Generation <= 0 {
		return false, errors.New("sqlitejob: expected a queue and valid failure ID")
	}
	result, err := db.ExecContext(ctx, statement+" WHERE queue=? AND id=? AND failures=? AND failed_at IS NOT NULL", queue, id.JobID, id.Generation)
	if err != nil {
		return false, err
	}
	n, err := result.RowsAffected()
	return n == 1, err
}

func submissionTime(ms sql.NullInt64) time.Time {
	if !ms.Valid {
		return time.Time{}
	}
	return time.UnixMilli(ms.Int64).UTC()
}
