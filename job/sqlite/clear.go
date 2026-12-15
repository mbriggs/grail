package sqlitejob

import (
	"context"
	"database/sql"
	"errors"
	"math"

	engine "github.com/mbriggs/grail/internal/sqlitejob"
	"github.com/mbriggs/grail/record/sqlite"
)

const ready = " FROM grail_jobs_pending WHERE queue=?1 AND admission='ready' AND token IS NULL AND failed_at IS NULL AND available_at<="

// ClearReady permanently deletes due, unclaimed work in one statement.
// Failed jobs and all leases, including expired ones, survive.
func (q Queue[T]) ClearReady(ctx context.Context, db sqlite.Execer) (int64, error) {
	if q == "" {
		return 0, errors.New("sqlitejob: expected a queue")
	}
	result, err := db.ExecContext(ctx, "DELETE"+ready+engine.NowSQL, string(q))
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}

// ClearReadyInBatches deletes at most size ready jobs per transaction.
// It returns the number committed before any failure.
func (q Queue[T]) ClearReadyInBatches(ctx context.Context, db *sql.DB, size int) (int64, error) {
	if q == "" || size < 1 || size > math.MaxInt32 {
		return 0, errors.New("sqlitejob: expected a queue and positive batch size")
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
	var total, after int64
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

func clearPage(ctx context.Context, db *sql.DB, queue string, cutoff, after, last, generation int64, size int) (int64, int64, error) {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return 0, 0, err
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx, `DELETE FROM grail_jobs_pending WHERE id IN (
 SELECT id`+ready+`?2 AND id>?3 AND id<=?4 AND readmitted<?5 ORDER BY id LIMIT ?6)
 RETURNING id`, queue, cutoff, after, last, generation, size)
	if err != nil {
		return 0, 0, err
	}
	defer rows.Close()
	var n int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return 0, 0, err
		}
		after = max(after, id)
		n++
	}
	if err := rows.Err(); err != nil {
		return 0, 0, err
	}
	return n, after, tx.Commit()
}
