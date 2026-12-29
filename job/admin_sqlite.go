package job

import (
	"context"
	"errors"

	"github.com/mbriggs/grail/internal/jobrun"
	"github.com/mbriggs/grail/record"
)

// Pause prevents new claims once the transaction commits. Producers,
// retries and holders of existing leases can continue.
func (q Queue[T]) sqlitePause(ctx context.Context, db record.DB) error {
	if q == "" {
		return errors.New("job: expected a queue")
	}
	if err := checkSQLite(db); err != nil {
		return err
	}
	_, err := db.Exec(ctx, "INSERT INTO grail_jobs_pauses(queue) VALUES(?) ON CONFLICT DO NOTHING", string(q))
	return err
}

// Resume allows workers to claim eligible jobs again.
func (q Queue[T]) sqliteResume(ctx context.Context, db record.DB) error {
	if q == "" {
		return errors.New("job: expected a queue")
	}
	if err := checkSQLite(db); err != nil {
		return err
	}
	_, err := db.Exec(ctx, "DELETE FROM grail_jobs_pauses WHERE queue=?", string(q))
	return err
}

// Stats counts jobs at one SQLite statement snapshot. Pausing leaves
// eligibility unchanged.
func (q Queue[T]) sqliteStats(ctx context.Context, db record.DB) (Stats, error) {
	if err := checkSQLite(db); err != nil {
		return Stats{}, err
	}
	if q == "" {
		return Stats{}, errors.New("job: expected a queue")
	}
	return jobrun.CountQueue(ctx, db, true, string(q))
}
