//go:build !grail_sqlite

package job

import (
	"context"
	"encoding/hex"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/pg"
)

type release struct {
	queue    string
	key      []byte
	id       int64
	released bool
}

func (r release) report(ctx context.Context, db pg.DB, duration time.Duration, err error) {
	if o := observer(ctx); o != nil {
		_, nested := db.(pgx.Tx)
		o.emit(ctx, Event{Kind: ReleaseBlocked, Execution: Execution{Queue: r.queue, JobID: r.id}, ConcurrencyDigest: hex.EncodeToString(r.key), Released: r.released, InTransaction: nested, Duration: duration, Err: err})
	}
}

// ReleaseBlocked tries one waiter for this key. Group defaults to the queue.
// The stored limit and lease determine availability. A shared group can
// promote a higher-priority waiter in a different queue.
func (q Queue[T]) ReleaseBlocked(ctx context.Context, db pg.DB, c Concurrency) (bool, error) {
	if c.Key == "" {
		return false, errors.New("job: missing concurrency key")
	}
	key := c.digest(string(q))
	start := time.Now()
	rows, err := db.Query(ctx, "SELECT $1::bytea, * FROM grail_jobs.dispatch_key($1,true)", key)
	var r release
	if err == nil {
		r, err = pgx.CollectExactlyOneRow(rows, scanRelease)
		if errors.Is(err, pgx.ErrNoRows) {
			return false, nil
		}
	}
	if err != nil {
		r = release{queue: string(q), key: key}
	}
	r.report(ctx, db, time.Since(start), err)
	return r.released, err
}

func scanRelease(row pgx.CollectableRow) (release, error) {
	var r release
	err := row.Scan(&r.key, &r.id, &r.queue, &r.released)
	return r, err
}

// Order waiter groups before counting live holders. A HAVING check can run
// for every key before a hash aggregate sorts even a two-promotion page.
// try_release rechecks under lock. Only successful transfers spend the limit.
const releasePage = `WITH waiting AS MATERIALIZED (
 SELECT w.concurrency_key
 FROM grail_jobs.pending w WHERE w.blocked
 GROUP BY w.concurrency_key ORDER BY w.concurrency_key
)
SELECT w.concurrency_key, r.*, true AS released FROM waiting w
JOIN grail_jobs.key_limits l ON l.digest=w.concurrency_key
CROSS JOIN LATERAL grail_jobs.try_release(w.concurrency_key) r
WHERE l.capacity > (
 SELECT count(*) FROM grail_jobs.pending h
 WHERE h.concurrency_key=w.concurrency_key AND h.slot IS NOT NULL
   AND (CASE WHEN h.claim_token IS NULL THEN h.reserved_until ELSE h.available_at END)>statement_timestamp()
)
LIMIT $1`

// SweepBlocked attempts one promotion per key across all queues.
// It returns the number promoted. A caller-owned transaction can roll back
// both the reservation transfers and the promotions.
func (d Dispatcher) SweepBlocked(ctx context.Context, source record.DB) (n int64, err error) {
	if checkErr := d.validate(); checkErr != nil {
		return 0, checkErr
	}
	size := d.settings().BatchSize
	db, err := pg.Native(source)
	if err != nil {
		return 0, err
	}
	defer observeChange(ctx, db, "", ReleaseManyBlocked, size)(&n, &err)
	if observer(ctx) == nil {
		rows, queryErr := db.Query(ctx, "SELECT count(*) FROM ("+releasePage+") attempts", size)
		if queryErr != nil {
			return 0, queryErr
		}
		return pgx.CollectExactlyOneRow(rows, pgx.RowTo[int64])
	}
	rows, err := db.Query(ctx, releasePage, size)
	if err != nil {
		return 0, err
	}
	results, err := pgx.CollectRows(rows, scanRelease)
	if err != nil {
		return 0, err
	}
	n = int64(len(results))
	for _, r := range results {
		r.report(ctx, db, 0, nil)
	}
	return n, nil
}

// ConcurrencyMaintenance checks for missed promotions and expired holders
// on first poll and at most once a minute thereafter.
func ConcurrencyMaintenance(db pg.DB) Poll {
	return MaintenancePoll(func(ctx context.Context) (int64, bool, error) {
		n, err := (Dispatcher{}).SweepBlocked(ctx, pg.Wrap(db))
		return n, false, err
	})
}
