package sqlitejob

import (
	"context"
	"database/sql"
	"errors"
	"math"
	"time"

	"github.com/mbriggs/grail/internal/errtree"
	engine "github.com/mbriggs/grail/internal/sqlitejob"
	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/record/sqlite"
)

const ready = " FROM grail_jobs_pending WHERE queue=?1 AND admission='ready' AND token IS NULL AND failed_at IS NULL AND available_at<="

// ClearReady permanently deletes due, unclaimed work in one statement.
// Failed jobs and all leases, including expired ones, survive.
func (q Queue[T]) ClearReady(ctx context.Context, db sqlite.Execer) (n int64, err error) {
	if q == "" {
		return 0, errors.New("sqlitejob: expected a queue")
	}
	work := func(db sqlite.Execer) (int64, error) {
		result, execErr := db.ExecContext(ctx, "DELETE"+ready+engine.NowSQL, string(q))
		if execErr != nil {
			return 0, execErr
		}
		return result.RowsAffected()
	}
	if observer(ctx) == nil {
		return work(db)
	}
	defer clearSummary(ctx, db, string(q), time.Now(), &n, &err)
	run := func(tx *sqlite.Tx) (int64, error) {
		return observedClear(ctx, tx, func() (int64, error) { return work(tx) })
	}
	switch tx := db.(type) {
	case *sql.DB:
		return sqlite.Transaction(ctx, tx, run)
	case *sqlite.Tx:
		return sqlite.Transaction(ctx, tx, run)
	default:
		return work(db)
	}
}

// Keep the statement and its capture in the same transaction or savepoint.
// A managed caller may still roll back the outer stock edit.
func observedClear(ctx context.Context, tx *sqlite.Tx, work func() (int64, error)) (int64, error) {
	if err := engine.WatchPromotions(ctx, tx); err != nil {
		return 0, err
	}
	n, err := work()
	if err != nil {
		return 0, err
	}
	promotions, err := engine.ReadPromotions(ctx, tx)
	if err != nil {
		return 0, err
	}
	if len(promotions) > 0 {
		err = sqlite.AfterCommit(tx, func() { publishPromotions(ctx, promotions) })
	}
	return n, err
}

func clearSummary(ctx context.Context, db sqlite.Execer, queue string, start time.Time, n *int64, err *error) {
	e := job.Event{Kind: job.ClearReady, Execution: job.Execution{Queue: queue}, Duration: time.Since(start), Affected: *n, Err: *err}
	switch db.(type) {
	case *sql.Tx, *sqlite.Tx:
		e.InTransaction = true
	}
	observer(ctx)(ctx, e)
}

// ClearReadyInBatches deletes at most size ready jobs per transaction.
// It returns the number committed before any failure.
func (q Queue[T]) ClearReadyInBatches(ctx context.Context, db *sql.DB, size int) (total int64, err error) {
	if q == "" || size < 1 || size > math.MaxInt32 {
		return 0, errors.New("sqlitejob: expected a queue and positive batch size")
	}
	if observer(ctx) != nil {
		defer clearSummary(ctx, db, string(q), time.Now(), &total, &err)
	}
	// Start with a write. The generation, job ID bound and clock belong
	// to one SQLite writer turn. Later clears can safely overlap this one.
	const begin = `INSERT INTO grail_jobs_clears(singleton,generation) VALUES(1,1)
 ON CONFLICT(singleton) DO UPDATE SET generation=generation+1
 RETURNING generation,(SELECT coalesce(max(id),0) FROM grail_jobs_pending),` + engine.NowSQL
	var generation, last, cutoff int64
	if err := db.QueryRowContext(ctx, begin).Scan(&generation, &last, &cutoff); err != nil {
		return 0, err
	}
	var after int64
	for after < last {
		n, next, err := clearPage(ctx, db, string(q), cutoff, after, last, generation, size)
		if err != nil {
			return total, err
		}
		total += n
		if n < int64(size) {
			break
		}
		after = next
	}
	return total, nil
}

func clearPage(ctx context.Context, db *sql.DB, queue string, cutoff, after, last, generation int64, size int) (_, _ int64, failure error) {
	n, err := sqlite.Transaction(ctx, db, func(tx *sqlite.Tx) (int64, error) {
		work := func() (int64, error) {
			rows, err := tx.QueryContext(ctx, `DELETE FROM grail_jobs_pending WHERE id IN (
 SELECT id`+ready+`?2 AND id>?3 AND id<=?4 AND readmitted<?5 ORDER BY id LIMIT ?6)
 RETURNING id`, queue, cutoff, after, last, generation, size)
			if err != nil {
				return 0, err
			}
			defer func() { errtree.Append(&failure, rows.Close()) }()
			var n int64
			for rows.Next() {
				var id int64
				if err := rows.Scan(&id); err != nil {
					return 0, err
				}
				after = max(after, id)
				n++
			}
			if err := rows.Err(); err != nil {
				return 0, err
			}
			return n, nil
		}
		if observer(ctx) == nil {
			return work()
		}
		return observedClear(ctx, tx, work)
	})
	return n, after, err
}
