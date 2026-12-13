package job

import (
	"context"
	"errors"
	"math"
	"time"
)

const DefaultBatchSize = 500

// DispatchNext admits up to size due concurrency-limited jobs and checks
// up to size keys for expired reservations. The count includes blocked and
// discarded schedules. Jobs without limits become eligible by time alone.
func (q Admin) DispatchNext(ctx context.Context, db queryRow, size int) (int, error) {
	if size <= 0 || size > math.MaxInt32 {
		return 0, errors.New("job: invalid dispatch batch size")
	}
	return dispatchPage(ctx, db, q, size, "SELECT grail_jobs.dispatch_batch($1,$2)", string(q), size)
}

func dispatchPage(ctx context.Context, db queryRow, q Admin, size int, query string, args ...any) (int, error) {
	report := observeChange(ctx, db, q, DispatchScheduled, size)
	var n int
	err := promotionQuery(ctx, db, func(db queryRow) error {
		return db.QueryRow(ctx, query, args...).Scan(&n)
	})
	// An idle service poll can be canceled by normal shutdown. Preserve
	// cancellation for the caller without reporting a failed dispatch.
	if n == 0 && (err == nil || errors.Is(err, context.Canceled) && ctx.Err() == context.Canceled) {
		return 0, err
	}
	// The count may have been scanned before a deferred constraint failed.
	if err != nil {
		n = 0
	}
	affected := int64(n)
	report(&affected, &err)
	return n, err
}

// ClearReadyInBatches clears ready admissions up to the starting cutoff.
// Each statement commits independently on a pool or connection. The count
// includes completed batches even if a later statement fails. An explicit
// transaction retains all locks and controls the final commit.
func (q Admin) ClearReadyInBatches(ctx context.Context, db queryRow, size int) (affected int64, err error) {
	if size <= 0 || size > math.MaxInt32 {
		return 0, errors.New("job: invalid clear batch size")
	}
	defer observeChange(ctx, db, q, ClearReady, 0)(&affected, &err)
	var end int64
	var cutoff time.Time
	err = db.QueryRow(ctx, `SELECT coalesce(max(admission_id),0),statement_timestamp()
 FROM grail_jobs.pending WHERE queue=$1 AND failed_at IS NULL AND claim_token IS NULL
 AND (concurrency_key IS NULL OR slot IS NOT NULL)`, string(q)).Scan(&end, &cutoff)
	if err != nil || end == 0 {
		return 0, err
	}
	observed, err := clearObserver(ctx, db)
	if err != nil {
		return 0, err
	}
	const remove = `WITH selected AS (
 SELECT id,admission_id FROM grail_jobs.pending
 WHERE queue=$1 AND admission_id>$2 AND admission_id<=$3 AND available_at<=$4
 AND failed_at IS NULL AND claim_token IS NULL AND (concurrency_key IS NULL OR slot IS NOT NULL)
 ORDER BY admission_id LIMIT $5 FOR UPDATE
 )
 DELETE FROM grail_jobs.pending p USING selected s
 WHERE p.id=s.id AND p.admission_id=s.admission_id`
	var total, after int64
	for after < end {
		args := []any{string(q), after, end, cutoff, size}
		var page clearedPage
		if observed != nil {
			page, err = q.observedClear(ctx, observed, remove, args...)
		} else {
			err = db.QueryRow(ctx, `WITH removed AS (`+remove+` RETURNING p.admission_id)
 SELECT count(*),coalesce(max(admission_id),0) FROM removed`, args...).Scan(&page.count, &page.last)
		}
		if err != nil {
			return total, err
		}
		total += page.count
		if page.count < int64(size) {
			break
		}
		after = page.last
	}
	return total, nil
}
