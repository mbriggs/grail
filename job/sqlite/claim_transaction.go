package sqlitejob

import (
	"context"
	"database/sql"
	"time"

	"github.com/mbriggs/grail/internal/errtree"
	"github.com/mbriggs/grail/internal/jobrun"
	"github.com/mbriggs/grail/record/sqlite"
)

func (r claimRunner) handleTx(handle func(context.Context, *sqlite.Tx, int64, []byte) error) claimHandler {
	if handle == nil {
		return claimHandler{}
	}
	return r.bind(func(ctx context.Context, db *sql.DB, r claimRunner, c lease, _ time.Time) error {
		return r.transaction(ctx, db, c, func(inner context.Context, tx *sqlite.Tx) error { return handle(inner, tx, c.ID, c.Payload) })
	})
}

type workFailure struct{ error }

func (e *workFailure) Unwrap() error { return e.error }

// Transaction returns the handler's marker directly only after a clean
// rollback. Wrapped errors belong to the storage failure path.
func directFailure(err error) (*workFailure, bool) {
	//nolint:errorlint // Searching the chain would also accept rollback errors.
	failure, ok := err.(*workFailure)
	return failure, ok
}

func (r claimRunner) transaction(ctx context.Context, db *sql.DB, c lease, handle func(context.Context, *sqlite.Tx) error) error {
	started := false
	var decision jobrun.Decision
	_, err := sqlite.Transaction(ctx, db, func(tx *sqlite.Tx) (struct{}, error) {
		// Recheck ownership after acquiring the writer. No other connection
		// can renew or reclaim this row until the transaction ends.
		if err := c.renew(ctx, tx); err != nil {
			return struct{}{}, err
		}
		if err := c.watchCommit(tx, &decision); err != nil {
			return struct{}{}, err
		}
		started = true
		resume, failure := r.invoke(ctx, c, true, func(inner context.Context) error { return handle(inner, tx) })
		if failure != nil {
			return struct{}{}, &workFailure{failure}
		}
		if resume.Progress != nil {
			decision = resume
			return struct{}{}, c.applyDecision(ctx, tx, resume)
		}
		return struct{}{}, c.complete(ctx, tx)
	})
	// Only a clean rollback returns the handler error directly. Never
	// reschedule a job here after a cleanup or commit failure.
	if failed, ok := directFailure(err); ok {
		return r.resolve(ctx, db, c, failed.error)
	}
	// A cancellation before invocation spent no attempt. Match only the
	// direct error so a joined rollback failure leaves the lease fenced.
	if !started && err != nil && errtree.Exact(err, ctx.Err()) {
		finish, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if jobrun.Interrupted(ctx, err) {
			err = nil
		}
		return c.finish(finish, jobrun.Decision{Cause: err}, c.release(finish, db), true)
	}
	return c.finish(context.WithoutCancel(ctx), decision, err, false)
}

// Record the durable result before an application AfterCommit callback
// can panic. The decision may change during the transaction.
func (c lease) watchCommit(tx *sqlite.Tx, decision *jobrun.Decision) error {
	if c.Outcome == nil {
		return nil
	}
	return sqlite.AfterCommit(tx, func() { c.Outcome.Decision, c.Outcome.Finished = *decision, true })
}

type batchProgress struct {
	Err                    error
	Total, Pending, Failed int64
}

// Read counts after the member trigger fires, before another writer can
// advance the batch. Retries release capacity without resolving a batch member.
func (c lease) acknowledge(ctx context.Context, db writer, terminal bool, statement string, args ...any) error {
	batch := terminal && c.BatchID != 0
	if c.Outcome == nil || !batch && !c.keyed {
		return c.apply(ctx, db, statement, args...)
	}
	if pool, ok := db.(*sql.DB); ok {
		_, err := sqlite.Transaction(ctx, pool, func(tx *sqlite.Tx) (struct{}, error) {
			return struct{}{}, c.acknowledge(ctx, tx, terminal, statement, args...)
		})
		return err
	}
	tx, ok := db.(*sqlite.Tx)
	if !ok {
		return c.apply(ctx, db, statement, args...)
	}
	if c.keyed {
		if err := watchPromotions(ctx, tx); err != nil {
			return err
		}
	}
	if err := c.apply(ctx, tx, statement, args...); err != nil {
		return err
	}
	if c.keyed {
		promotions, err := readPromotions(ctx, tx)
		if err != nil {
			return err
		}
		c.Outcome.Promotions = promotions
	}
	if !batch {
		return nil
	}
	b := &batchProgress{}
	b.Err = tx.QueryRowContext(ctx, "SELECT total,pending,failed FROM grail_jobs_batches WHERE id=?", c.BatchID).Scan(&b.Total, &b.Pending, &b.Failed)
	if b.Err == nil {
		b.Err = jobrun.CheckCounts(b.Total, b.Pending, b.Total-b.Pending-b.Failed, b.Failed)
	}
	c.Outcome.Batch = b
	return nil
}
