package sqlitejob

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/mbriggs/grail/internal/errtree"
	engine "github.com/mbriggs/grail/internal/sqlitejob"
	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/record/sqlite"
)

// Pause prevents new claims once the transaction commits. Producers,
// retries and holders of existing leases can continue.
func (q Queue[T]) Pause(ctx context.Context, db sqlite.Execer) error {
	if q == "" {
		return errors.New("sqlitejob: expected a queue")
	}
	_, err := db.ExecContext(ctx, "INSERT INTO grail_jobs_pauses(queue) VALUES(?) ON CONFLICT DO NOTHING", string(q))
	return err
}

// Resume allows workers to claim eligible jobs again.
func (q Queue[T]) Resume(ctx context.Context, db sqlite.Execer) error {
	if q == "" {
		return errors.New("sqlitejob: expected a queue")
	}
	_, err := db.ExecContext(ctx, "DELETE FROM grail_jobs_pauses WHERE queue=?", string(q))
	return err
}

// Queues lists queues with pending work or an active pause in name order.
func Queues(ctx context.Context, db *sql.DB) (names []string, failure error) {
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

// Stats counts jobs at one SQLite statement snapshot. Pausing leaves
// eligibility unchanged. Legacy zero timestamps have no measurable age.
func (q Queue[T]) Stats(ctx context.Context, db *sql.DB) (job.Stats, error) {
	var s job.Stats
	if q == "" {
		return s, errors.New("sqlitejob: expected a queue")
	}
	var now int64
	var oldest sql.NullInt64
	err := db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM grail_jobs_pauses WHERE queue=?1),
 count(*) FILTER (WHERE waiting AND due),
 count(*) FILTER (WHERE (waiting AND NOT due) OR admission='scheduled'),
 count(*) FILTER (WHERE admission='blocked'),
 count(*) FILTER (WHERE claimed AND NOT due),
 count(*) FILTER (WHERE claimed AND due),
 count(*) FILTER (WHERE failed),
 `+engine.NowSQL+`, min(nullif(available_at,0)) FILTER (WHERE waiting AND due)
 FROM (SELECT admission, admission='ready' AND failed_at IS NULL AND token IS NULL AS waiting,
 failed_at IS NULL AND token IS NOT NULL AS claimed, failed_at IS NOT NULL AS failed,
 available_at, available_at<=`+engine.NowSQL+` AS due
 FROM grail_jobs_pending WHERE queue=?1)`, string(q)).Scan(&s.Paused, &s.Ready, &s.Scheduled, &s.Blocked, &s.Claimed, &s.Expired, &s.Failed, &now, &oldest)
	if err != nil {
		return job.Stats{}, err
	}
	if oldest.Valid {
		s.Latency = time.UnixMilli(now).Sub(time.UnixMilli(oldest.Int64))
	}
	return s, nil
}
