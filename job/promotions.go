//go:build !grail_sqlite

package job

import (
	"context"
	"encoding/hex"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/mbriggs/grail/internal/errtree"
	"github.com/mbriggs/grail/record"
)

// ObservePromotions runs work in a transaction or savepoint and reports jobs
// promoted by database triggers, including work done through direct SQL.
// Nested operations share the outer capture so each promotion is emitted once.
func ObservePromotions(ctx context.Context, db record.DB, work func(pgx.Tx) error) error {
	return record.TransactionFunc(ctx, db, func(tx pgx.Tx) error {
		return capturePromotions(ctx, tx, work)
	})
}

// tx already belongs to the caller. Do not introduce a savepoint that
// changes how a statement error affects the caller's transaction.
func capturePromotions(ctx context.Context, tx pgx.Tx, work func(pgx.Tx) error) error {
	o := observer(ctx)
	if o == nil {
		return work(tx)
	}
	var started bool
	err := tx.QueryRow(ctx, `SELECT CASE WHEN
 has_database_privilege(current_database(),'TEMP')
 AND current_setting('grail_jobs.capture_promotions',true) IS DISTINCT FROM 'on'
 THEN set_config('grail_jobs.capture_promotions','on',true)='on'
 ELSE false END`).Scan(&started)
	if err != nil {
		return err
	}
	if !started {
		return work(tx)
	}
	// Register before application callbacks. A panic in an after-commit
	// callback must not hide an already committed promotion.
	var deliver func(bool)
	managedErr := record.AfterCommit(tx, func() {
		if deliver != nil {
			deliver(false)
		}
	})
	if managedErr != nil && !errors.Is(managedErr, record.ErrUnmanagedTransaction) {
		return managedErr
	}
	err = work(tx)
	if errtree.Exact(err, errGraceExpired) || (err != nil && tx.Conn().PgConn().TxStatus() != 'T') {
		return err
	}
	rows, readErr := tx.Query(ctx, "SELECT *,true FROM grail_jobs.drain_promotions()")
	if readErr != nil {
		return errors.Join(err, readErr)
	}
	changes, readErr := pgx.CollectRows(rows, scanRelease)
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

func promotionTransaction[T any](ctx context.Context, db record.DB, work func(pgx.Tx) (T, error)) (T, error) {
	return record.Transaction(ctx, db, func(tx pgx.Tx) (T, error) {
		var v T
		err := capturePromotions(ctx, tx, func(tx pgx.Tx) error {
			var e error
			v, e = work(tx)
			return e
		})
		return v, err
	})
}

// A single statement can run directly on a narrow adapter. Native handles
// can also drain the trigger results on the same connection before commit.
func promotionStatement(ctx context.Context, db any, direct func() error, work func(pgx.Tx) error) error {
	conn, ok := db.(record.DB)
	if !ok || observer(ctx) == nil {
		return direct()
	}
	if tx, ok := conn.(pgx.Tx); ok {
		return capturePromotions(ctx, tx, work)
	}
	return ObservePromotions(ctx, conn, work)
}

func promotionQuery(ctx context.Context, db queryRow, work func(queryRow) error) error {
	return promotionStatement(ctx, db, func() error { return work(db) }, func(tx pgx.Tx) error { return work(tx) })
}

func promotionExec(ctx context.Context, db record.Execer, query string, args ...any) (pgconn.CommandTag, error) {
	var tag pgconn.CommandTag
	run := func(conn record.Execer) error {
		var e error
		tag, e = conn.Exec(ctx, query, args...)
		return e
	}
	err := promotionStatement(ctx, db, func() error { return run(db) }, func(tx pgx.Tx) error { return run(tx) })
	if err != nil {
		return pgconn.CommandTag{}, err
	}
	return tag, nil
}
