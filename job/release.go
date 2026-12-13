package job

import (
	"context"
	"encoding/hex"
	"errors"
	"math"
	"time"

	"github.com/jackc/pgx/v5"
	"grail/record"
)

type release struct {
	key      []byte
	id       int64
	queue    string
	released bool
}

func (r release) report(ctx context.Context, db record.DB, duration time.Duration, err error) {
	if o := observer(ctx); o != nil {
		_, nested := db.(pgx.Tx)
		o.emit(ctx, Event{Kind: ReleaseBlocked, Execution: Execution{Queue: r.queue, JobID: r.id}, ConcurrencyDigest: hex.EncodeToString(r.key), Released: r.released, InTransaction: nested, Duration: duration, Err: err})
	}
}

// ReleaseBlocked tries one waiter for this key. Group defaults to the queue.
// The stored limit and lease determine availability. A shared group can
// promote a higher-priority waiter in a different queue.
func (q Admin) ReleaseBlocked(ctx context.Context, db record.DB, c Concurrency) (bool, error) {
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

// Inspect only keys with waiters and a gap or expired reservation. Lock in
// key order, skipping busy keys before applying the page limit. dispatch_key
// checks the actual slot and lease again under that same row lock.
const releasePage = `WITH eligible AS MATERIALIZED (
 SELECT w.concurrency_key FROM grail_jobs.pending w WHERE w.blocked
 GROUP BY w.concurrency_key
 HAVING min(w.concurrency_limit) > (
   SELECT count(*) FROM grail_jobs.pending h
   WHERE h.concurrency_key=w.concurrency_key AND h.slot IS NOT NULL
     AND (CASE WHEN h.claim_token IS NULL THEN h.reserved_until ELSE h.available_at END)>statement_timestamp()
 )
 ORDER BY w.concurrency_key
), locked AS MATERIALIZED (
 SELECT e.concurrency_key FROM eligible e JOIN grail_jobs.key_limits l ON l.digest=e.concurrency_key
 ORDER BY e.concurrency_key LIMIT $1 FOR UPDATE OF l SKIP LOCKED
)
SELECT concurrency_key, r.* FROM locked CROSS JOIN LATERAL grail_jobs.dispatch_key(concurrency_key,true) r`

// SweepBlocked attempts one promotion per key across all queues.
// It returns the number promoted. A caller-owned transaction can roll back
// both the reservation transfers and the promotions.
func SweepBlocked(ctx context.Context, db record.DB, size int) (n int64, err error) {
	if size < 1 || size > math.MaxInt32 {
		return 0, errors.New("job: invalid release batch size")
	}
	defer observeChange(ctx, db, "", ReleaseManyBlocked, size)(&n, &err)
	if observer(ctx) == nil {
		rows, err := db.Query(ctx, "SELECT count(*) FROM ("+releasePage+") attempts WHERE released", size)
		if err != nil {
			return 0, err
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
	for _, r := range results {
		if r.released {
			n++
		}
		r.report(ctx, db, 0, nil)
	}
	return n, nil
}

// ConcurrencyMaintenance checks for missed promotions and expired holders
// on first poll and at most once a minute thereafter.
func ConcurrencyMaintenance(db record.DB) Poll {
	return maintenancePoll(func(ctx context.Context) (int64, error) { return SweepBlocked(ctx, db, DefaultBatchSize) })
}
