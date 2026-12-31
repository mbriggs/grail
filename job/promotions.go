package job

import (
	"context"
	"encoding/hex"
	"errors"

	"github.com/mbriggs/grail/internal/errtree"
	"github.com/mbriggs/grail/record"
)

// observePromotions runs work in a transaction or savepoint and reports jobs
// promoted by database triggers, including work done through direct SQL.
// Nested operations share the outer capture so each promotion is emitted once.
func observePromotions(ctx context.Context, db record.DB, work func(record.Tx) error) error {
	return db.Transaction(ctx, func(tx record.Tx) error {
		return capturePromotions(ctx, tx, work)
	})
}

// tx already belongs to the caller. Do not introduce a savepoint that
// changes how a statement error affects the caller's transaction.
func capturePromotions(ctx context.Context, tx record.Tx, work func(record.Tx) error) error {
	o := observer(ctx)
	if o == nil {
		return work(tx)
	}
	var started bool
	err := record.ScanRow(ctx, tx, `SELECT CASE WHEN
 has_database_privilege(current_database(),'TEMP')
 AND current_setting('grail_jobs.capture_promotions',true) IS DISTINCT FROM 'on'
 THEN set_config('grail_jobs.capture_promotions','on',true)='on'
 ELSE false END`, nil, &started)
	if err != nil {
		return err
	}
	if !started {
		return work(tx)
	}
	// Register before application callbacks. A panic in an after-commit
	// callback must not hide an already committed promotion.
	var deliver func(bool)
	managedErr := tx.AfterCommit(func() {
		if deliver != nil {
			deliver(false)
		}
	})
	if managedErr != nil && !errors.Is(managedErr, record.ErrUnmanagedTransaction) {
		return managedErr
	}
	err = work(tx)
	if errtree.Exact(err, errGraceExpired) || err != nil && (aborted(tx) || ctx.Err() != nil) {
		return err
	}
	type promotion struct {
		queue string
		key   []byte
		id    int64
	}
	changes, readErr := record.Collect(ctx, tx, "SELECT digest,job_id,queue FROM grail_jobs.drain_promotions()", nil, func(row record.Scanner) (promotion, error) {
		var change promotion
		scanErr := row.Scan(&change.key, &change.id, &change.queue)
		return change, scanErr
	})
	if readErr != nil {
		return errors.Join(err, readErr)
	}
	if err != nil {
		return err
	}
	if len(changes) == 0 {
		return nil
	}
	deliver = func(nested bool) {
		notify := context.WithoutCancel(ctx)
		for _, r := range changes {
			o.emit(notify, Event{
				Kind: ReleaseBlocked, Execution: Execution{Queue: r.queue, JobID: r.id},
				Released: true, ConcurrencyDigest: hex.EncodeToString(r.key), InTransaction: nested,
			})
		}
	}
	if managedErr != nil {
		deliver(true)
	}
	return nil
}

func promotionTransaction[T any](ctx context.Context, db record.DB, work func(record.Tx) (T, error)) (T, error) {
	return record.Transaction(ctx, db, func(tx record.Tx) (T, error) {
		var v T
		err := capturePromotions(ctx, tx, func(tx record.Tx) error {
			var e error
			v, e = work(tx)
			return e
		})
		return v, err
	})
}

// Drain promotions in the same transaction as the triggering statement.
func promotionQuery(ctx context.Context, db record.DB, work func(record.DB) error) error {
	if checkErr := checkPostgres(db); checkErr != nil {
		return checkErr
	}
	if observer(ctx) == nil {
		return work(db)
	}
	run := func(tx record.Tx) error { return work(tx) }
	if tx, ok := db.(record.Tx); ok {
		return capturePromotions(ctx, tx, run)
	}
	return observePromotions(ctx, db, run)
}

func promotionExec(ctx context.Context, db record.DB, query string, args ...any) (int64, error) {
	var affected int64
	err := promotionQuery(ctx, db, func(conn record.DB) error {
		var err error
		affected, err = conn.Exec(ctx, query, args...)
		return err
	})
	if err != nil {
		return 0, err
	}
	return affected, nil
}
