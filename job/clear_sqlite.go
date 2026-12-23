package job

import (
	"context"
	"database/sql"
	"errors"
	"math"
	"time"

	"github.com/mbriggs/grail/internal/errtree"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/sqlite"
)

const sqliteReady = " FROM grail_jobs_pending WHERE queue=?1 AND admission='ready' AND token IS NULL AND failed_at IS NULL AND available_at<="

// Keep the statement and its capture in the same transaction or savepoint.
// A managed caller may still roll back the outer stock edit.
func sqliteObservedClear(ctx context.Context, tx *sqlite.Tx, work func() (int64, error)) (int64, error) {
	if err := sqliteWatchPromotions(ctx, tx); err != nil {
		return 0, err
	}
	n, err := work()
	if err != nil {
		return 0, err
	}
	promotions, err := sqliteReadPromotions(ctx, tx)
	if err != nil {
		return 0, err
	}
	if len(promotions) > 0 {
		err = tx.AfterCommit(func() { sqlitePublishPromotions(ctx, promotions) })
	}
	return n, err
}

func sqliteClearSummary(ctx context.Context, db sqliteWriter, queue string, start time.Time, n *int64, err *error) {
	e := Event{Kind: ClearReady, Execution: Execution{Queue: queue}, Duration: time.Since(start), Affected: *n, Err: *err}
	switch db.(type) {
	case *sql.Tx, *sqlite.Tx:
		e.InTransaction = true
	}
	observer(ctx)(ctx, e)
}

// ClearReadyInBatches deletes at most size ready jobs per transaction.
// It returns the number committed before any failure.
func (q Queue[T]) sqliteClearReadyInBatches(ctx context.Context, handle record.DB, size int) (total int64, err error) {
	db, poolErr := sqlite.UnwrapPool(handle)
	if poolErr != nil {
		return 0, poolErr
	}
	if q == "" || size < 1 || size > math.MaxInt32 {
		return 0, errors.New("job: expected a queue and positive batch size")
	}
	if observer(ctx) != nil {
		defer sqliteClearSummary(ctx, db, string(q), time.Now(), &total, &err)
	}
	// Start with a write. The generation, job ID bound and clock belong
	// to one SQLite writer turn. Later clears can safely overlap this one.
	const begin = `INSERT INTO grail_jobs_clears(singleton,generation) VALUES(1,1)
 ON CONFLICT(singleton) DO UPDATE SET generation=generation+1
 RETURNING generation,(SELECT coalesce(max(id),0) FROM grail_jobs_pending),` + sqliteNow
	var generation, last, cutoff int64
	if err := db.QueryRowContext(ctx, begin).Scan(&generation, &last, &cutoff); err != nil {
		return 0, err
	}
	var after int64
	for after < last {
		n, next, err := sqliteClearPage(ctx, db, string(q), cutoff, after, last, generation, size)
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

func sqliteClearPage(ctx context.Context, db *sql.DB, queue string, cutoff, after, last, generation int64, size int) (_, _ int64, failure error) {
	n, err := sqliteTransaction(ctx, db, func(tx *sqlite.Tx) (int64, error) {
		work := func() (int64, error) {
			rows, err := tx.QueryContext(ctx, `DELETE FROM grail_jobs_pending WHERE id IN (
 SELECT id`+sqliteReady+`?2 AND id>?3 AND id<=?4 AND readmitted<?5 ORDER BY id LIMIT ?6)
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
		return sqliteObservedClear(ctx, tx, work)
	})
	return n, after, err
}
