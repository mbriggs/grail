package job

import (
	"context"

	"github.com/jackc/pgx/v5"
	"grail/record"
)

// Both clear paths acquire locks in admission order, even when the heap
// or the priority index visits jobs in another order.
const readyRows = ` FROM grail_jobs.pending
 WHERE queue=$1 AND failed_at IS NULL AND claim_token IS NULL
 AND (concurrency_key IS NULL OR slot IS NOT NULL)`

// A narrow Exec-only or QueryRow-only adapter can report the clear count.
// A native handle can also read trigger results before releasing the locks.
func clearObserver(ctx context.Context, db any) (record.Database, error) {
	if observer(ctx) == nil {
		return nil, nil
	}
	conn, ok := db.(interface {
		record.Database
		queryRow
	})
	if !ok {
		return nil, nil
	}
	var installed bool
	err := conn.QueryRow(ctx, "SELECT to_regclass('grail_jobs.batch_counts') IS NOT NULL").Scan(&installed)
	if err != nil || !installed {
		return nil, err
	}
	return conn, nil
}

type clearedPage struct {
	count, last int64
}

// Read one row per affected batch, including a single group for all
// independent jobs. The next statement sees the AFTER DELETE triggers.
func (q Admin) observedClear(ctx context.Context, db record.Database, remove string, args ...any) (clearedPage, error) {
	outer, nested := db.(pgx.Tx)
	var events []Event
	clear := func(tx pgx.Tx) (clearedPage, error) {
		var page clearedPage
		rows, err := tx.Query(ctx, `WITH removed AS (`+remove+` RETURNING p.admission_id,p.batch_id)
 SELECT coalesce(batch_id,0),count(*),max(admission_id) FROM removed GROUP BY batch_id ORDER BY batch_id`, args...)
		if err != nil {
			return page, err
		}
		var id BatchID
		var count, last int64
		_, err = pgx.ForEachRow(rows, []any{&id, &count, &last}, func() error {
			page.count += count
			page.last = max(page.last, last)
			if id != 0 {
				events = append(events, Event{BatchID: id, Affected: count, Execution: Execution{Queue: string(q)}, InTransaction: nested})
			}
			return nil
		})
		if err == nil && len(events) > 0 {
			readBatchProgress(ctx, tx, events)
		}
		return page, err
	}
	// An observer must not turn an ordinary delete error in a caller-owned
	// transaction into a recoverable savepoint error.
	var page clearedPage
	var err error
	if nested {
		err = capturePromotions(ctx, outer, func(tx pgx.Tx) error {
			var e error
			page, e = clear(tx)
			return e
		})
	} else {
		page, err = promotionTransaction(ctx, db, clear)
	}
	if err != nil {
		return clearedPage{}, err
	}
	o := observer(ctx)
	for _, e := range events {
		o.emit(ctx, e)
	}
	return page, nil
}
