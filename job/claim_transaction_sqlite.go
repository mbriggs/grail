package job

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/mbriggs/grail/internal/errtree"
	"github.com/mbriggs/grail/internal/jobrun"
	"github.com/mbriggs/grail/record/sqlite"
)

func (r sqliteClaimRunner) handleTx(handle func(context.Context, *sqlite.Tx, int64, []byte) error) sqliteClaimHandler {
	if handle == nil {
		return sqliteClaimHandler{}
	}
	return r.bind(func(ctx context.Context, db *sql.DB, r sqliteClaimRunner, c sqliteLease, _ time.Time) error {
		return r.transaction(ctx, db, c, func(inner context.Context, tx *sqlite.Tx) error { return handle(inner, tx, c.ID, c.Payload) })
	})
}

// unstarted gives a claim back whose handler never ran, with its attempt. The cause goes
// to the worker, which reports it and rests before its next poll.
func (c sqliteLease) unstarted(ctx context.Context, db *sql.DB, cause error) error {
	err := c.save(ctx, time.Now().Add(jobrun.Lease), func(saving context.Context) error { return c.refund(saving, db) })
	return c.finish(context.WithoutCancel(ctx), jobrun.Decision{}, errors.Join(cause, err), true)
}

// sqliteBusy reports that another connection kept the writer. Match only the direct
// error, because one from a failed rollback says nothing about the claim.
func sqliteBusy(err error) bool {
	code := errtree.SQLiteCode(err) & 255
	return code == 5 || code == 6 // Busy or locked.
}

type sqliteWorkFailure struct{ error }

func (e *sqliteWorkFailure) Unwrap() error { return e.error }

// Transaction returns the handler's marker directly only after a clean
// rollback. Wrapped errors belong to the storage failure path.
func sqliteDirectFailure(err error) (*sqliteWorkFailure, bool) {
	//nolint:errorlint // Searching the chain would also accept rollback errors.
	failure, ok := err.(*sqliteWorkFailure)
	return failure, ok
}

func (r sqliteClaimRunner) transaction(ctx context.Context, db *sql.DB, c sqliteLease, handle func(context.Context, *sqlite.Tx) error) error {
	var started, returned bool
	var decision jobrun.Decision
	_, err := sqliteTransaction(ctx, db, func(tx *sqlite.Tx) (struct{}, error) {
		// Recheck ownership after acquiring the writer. No other connection
		// can renew or reclaim this row until the transaction ends.
		if err := c.renew(ctx, tx); err != nil {
			if errors.Is(err, ErrClaimLost) {
				err = c.refund(ctx, tx)
				returned = err == nil
			}
			return struct{}{}, err
		}
		if err := c.watchCommit(tx, &decision); err != nil {
			return struct{}{}, err
		}
		started = true
		resume, failure := r.invoke(ctx, c, true, func(inner context.Context) error { return handle(inTransaction(inner), tx) })
		if failure != nil {
			return struct{}{}, &sqliteWorkFailure{failure}
		}
		if resume.Progress != nil {
			decision = resume
			return struct{}{}, c.applyDecision(ctx, tx, resume)
		}
		return struct{}{}, c.succeed(ctx, tx)
	})
	// Only a clean rollback returns the handler error directly. Never
	// reschedule a job here after a cleanup or commit failure.
	if failed, ok := sqliteDirectFailure(err); ok {
		// The work is rolled back, so an unsaved result needs no warning.
		return r.resolve(ctx, db, c, time.Now(), failed.error, func(err error) error { return err })
	}
	if returned && err == nil {
		return c.finish(context.WithoutCancel(ctx), jobrun.Decision{}, nil, true)
	}
	// Another connection kept the writer. A deferred transaction notices only when it
	// renews the claim, and has rolled back.
	if !started && sqliteBusy(err) {
		return c.unstarted(ctx, db, err)
	}
	// A cancellation before invocation spent no attempt. Match only the
	// direct error so a joined rollback failure leaves the lease fenced.
	if !started && err != nil && errtree.Exact(err, ctx.Err()) {
		if jobrun.Interrupted(ctx, err) {
			err = nil
		}
		released := c.save(ctx, time.Now(), func(saving context.Context) error { return c.refund(saving, db) })
		return c.finish(context.WithoutCancel(ctx), jobrun.Decision{Cause: err}, released, true)
	}
	return c.finish(context.WithoutCancel(ctx), decision, err, false)
}

// Record the durable result before an application AfterCommit callback
// can panic. The decision may change during the transaction.
func (c sqliteLease) watchCommit(tx *sqlite.Tx, decision *jobrun.Decision) error {
	if c.Outcome == nil {
		return nil
	}
	return tx.AfterCommit(func() { c.Outcome.Decision, c.Outcome.Finished = *decision, true })
}

type sqliteBatchProgress struct {
	Err                    error
	Total, Pending, Failed int64
}

// Read counts after the member trigger fires, before another writer can
// advance the batch. Retries release capacity without resolving a batch member.
func (c sqliteLease) acknowledge(ctx context.Context, db sqliteWriter, terminal bool, statement string, args ...any) error {
	batch := terminal && c.BatchID != 0
	if c.Outcome == nil || !batch && !c.keyed {
		return c.apply(ctx, db, statement, args...)
	}
	if pool, ok := db.(*sql.DB); ok {
		_, err := sqliteTransaction(ctx, pool, func(tx *sqlite.Tx) (struct{}, error) {
			return struct{}{}, c.acknowledge(ctx, tx, terminal, statement, args...)
		})
		return err
	}
	tx, ok := db.(*sqlite.Tx)
	if !ok {
		return c.apply(ctx, db, statement, args...)
	}
	if c.keyed {
		if err := sqliteWatchPromotions(ctx, tx); err != nil {
			return err
		}
	}
	if err := c.apply(ctx, tx, statement, args...); err != nil {
		return err
	}
	if c.keyed {
		promotions, err := sqliteReadPromotions(ctx, tx)
		if err != nil {
			return err
		}
		c.Outcome.Promotions = promotions
	}
	if !batch {
		return nil
	}
	b := &sqliteBatchProgress{}
	b.Err = tx.QueryRowContext(ctx, "SELECT total,pending,failed FROM grail_jobs_batches WHERE id=?", c.BatchID).Scan(&b.Total, &b.Pending, &b.Failed)
	if b.Err == nil {
		b.Err = jobrun.CheckCounts(b.Total, b.Pending, b.Total-b.Pending-b.Failed, b.Failed)
	}
	c.Outcome.Batch = b
	return nil
}
