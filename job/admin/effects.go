package admin

import (
	"context"
	"errors"
	"time"

	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/internal/jobrun"
	"github.com/mbriggs/grail/record"
)

// ErrEffectRunning means that the job which made the call still runs.
var ErrEffectRunning = errors.New("job: the job of this call is still running")

// Effect is a call made with job.Once that has no saved outcome. JobID is zero for a call
// from outside a job. Running means that a worker has the job now, so the call may still
// end by itself. It is always false for a call from outside a job. Active means that the
// job hasn't given up. It runs, or it will run again and then usually fails with
// ErrOutcomeUnknown, so a staff page can leave the call out until then.
type Effect struct {
	StartedAt time.Time
	Key       string
	Attempt   string
	Queue     string
	JobID     int64
	Running   bool
	Active    bool
}

const (
	effectRunning = `EXISTS (SELECT FROM grail_jobs.pending p WHERE p.id=e.job_id AND p.claim_token IS NOT NULL AND p.available_at>statement_timestamp())`

	effectActive       = `EXISTS (SELECT FROM grail_jobs.pending p WHERE p.id=e.job_id AND p.failed_at IS NULL)`
	sqliteEffectActive = `EXISTS (SELECT 1 FROM grail_jobs_pending p WHERE p.id=e.job_id AND p.failed_at IS NULL)`

	sqliteEffectRunning = `EXISTS (SELECT 1 FROM grail_jobs_pending p WHERE p.id=e.job_id AND p.token IS NOT NULL AND p.available_at>` + jobrun.SQLiteNow + `)`
)

// OpenEffects lists calls without a saved outcome, oldest first. Start with a zero Effect,
// then pass the last one.
func OpenEffects(ctx context.Context, db record.DB, after Effect, size int) ([]Effect, error) {
	if size <= 0 {
		return nil, errors.New("job: expected a positive page size")
	}
	switch dialect(db) {
	case arel.SQLite:
		since := int64(-1)
		if !after.StartedAt.IsZero() {
			since = after.StartedAt.UnixMilli()
		}
		return record.Collect(ctx, db, `SELECT key,attempt,queue,coalesce(job_id,0),started_at,`+sqliteEffectRunning+`,`+sqliteEffectActive+` FROM grail_jobs_effects e
 WHERE finished_at IS NULL AND (started_at,key)>(?1,?2) ORDER BY started_at,key LIMIT ?3`, []any{since, after.Key, size}, func(row record.Scanner) (Effect, error) {
			var e Effect
			var started int64
			err := row.Scan(&e.Key, &e.Attempt, &e.Queue, &e.JobID, &started, &e.Running, &e.Active)
			e.StartedAt = time.UnixMilli(started).UTC()
			return e, err
		})
	case arel.PostgreSQL:
		return record.Collect(ctx, db, `SELECT key,attempt,queue,coalesce(job_id,0),started_at,`+effectRunning+`,`+effectActive+` FROM grail_jobs.effects e
 WHERE finished_at IS NULL AND (started_at,key)>($1,$2) ORDER BY started_at,key LIMIT $3`, []any{after.StartedAt, after.Key, size}, func(row record.Scanner) (Effect, error) {
			var e Effect
			err := row.Scan(&e.Key, &e.Attempt, &e.Queue, &e.JobID, &e.StartedAt, &e.Running, &e.Active)
			e.StartedAt = e.StartedAt.UTC()
			return e, err
		})
	default:
		return nil, record.ErrDialectMismatch
	}
}

// MarkEffectDone records that the call took effect, so job.Once returns nil for its key from
// now on. It needs the effect's Key and Attempt, and is false if no open call has both.
func MarkEffectDone(ctx context.Context, db record.DB, e Effect) (bool, error) {
	return settle(ctx, db, e, "UPDATE grail_jobs.effects SET finished_at=clock_timestamp() WHERE key=$1 AND attempt=$2 AND finished_at IS NULL",
		"UPDATE grail_jobs_effects SET finished_at="+jobrun.SQLiteNow+" WHERE key=?1 AND attempt=?2 AND finished_at IS NULL")
}

// ReleaseEffect lets job.Once make the call again, which is the second time if the first one
// did take effect. Nothing here can tell, so check with the service first. It doesn't retry
// the job.
//
// It returns ErrEffectRunning while a worker has the job. It can't see a call from outside a
// job, or one that goes on after its worker lost the job. It needs the effect's Key and
// Attempt, and is false if no open call has both.
func ReleaseEffect(ctx context.Context, db record.DB, e Effect) (bool, error) {
	released, err := settle(ctx, db, e, "DELETE FROM grail_jobs.effects e WHERE key=$1 AND attempt=$2 AND finished_at IS NULL AND NOT "+effectRunning,
		"DELETE FROM grail_jobs_effects AS e WHERE key=?1 AND attempt=?2 AND finished_at IS NULL AND NOT "+sqliteEffectRunning)
	if released || err != nil {
		return released, err
	}
	query := "SELECT count(*) FROM grail_jobs.effects WHERE key=$1 AND attempt=$2 AND finished_at IS NULL"
	if dialect(db) == arel.SQLite {
		query = "SELECT count(*) FROM grail_jobs_effects WHERE key=?1 AND attempt=?2 AND finished_at IS NULL"
	}
	var open int
	if err := record.ScanRow(ctx, db, query, []any{e.Key, e.Attempt}, &open); err != nil {
		return false, err
	}
	if open > 0 {
		return false, ErrEffectRunning
	}
	return false, nil
}

func settle(ctx context.Context, db record.DB, e Effect, postgres, sqlite string) (bool, error) {
	if e.Key == "" || e.Attempt == "" {
		return false, errors.New("job: expected the effect's key and attempt")
	}
	query := postgres
	switch dialect(db) {
	case arel.SQLite:
		query = sqlite
	case arel.PostgreSQL:
	default:
		return false, record.ErrDialectMismatch
	}
	n, err := db.Exec(ctx, query, e.Key, e.Attempt)
	return n == 1, err
}
