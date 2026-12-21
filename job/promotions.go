//go:build !grail_sqlite

package job

import (
	"context"
	"encoding/hex"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/mbriggs/grail/internal/jobrun"
	"github.com/mbriggs/grail/record/pg"
)

// observePromotions runs work in a transaction or savepoint and reports jobs
// promoted by database triggers, including work done through direct SQL.
// Nested operations share the outer capture so each promotion is emitted once.
func observePromotions(ctx context.Context, db pg.DB, work func(pgx.Tx) error) error {
	return pg.TransactionFunc(ctx, db, func(tx pgx.Tx) error {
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
	return jobrun.ObservePromotions(ctx, tx, work, func(notify context.Context, queue string, id int64, key []byte, nested bool) {
		o.emit(notify, Event{
			Kind: ReleaseBlocked, Execution: Execution{Queue: queue, JobID: id},
			Released: true, ConcurrencyDigest: hex.EncodeToString(key), InTransaction: nested,
		})
	})
}

func promotionTransaction[T any](ctx context.Context, db pg.DB, work func(pgx.Tx) (T, error)) (T, error) {
	return pg.Transaction(ctx, db, func(tx pgx.Tx) (T, error) {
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
	conn, ok := db.(pg.DB)
	if !ok || observer(ctx) == nil {
		return direct()
	}
	if tx, ok := conn.(pgx.Tx); ok {
		return capturePromotions(ctx, tx, work)
	}
	return observePromotions(ctx, conn, work)
}

func promotionQuery(ctx context.Context, db queryRow, work func(queryRow) error) error {
	return promotionStatement(ctx, db, func() error { return work(db) }, func(tx pgx.Tx) error { return work(tx) })
}

func promotionExec(ctx context.Context, db pg.Execer, query string, args ...any) (pgconn.CommandTag, error) {
	var tag pgconn.CommandTag
	run := func(conn pg.Execer) error {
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
