package sqlitejob

import (
	"context"
	"database/sql"
	"time"

	"github.com/mbriggs/grail/internal/jobrun"
	"github.com/mbriggs/grail/record/sqlite"
)

func (r Runner) HandleTx(handle func(context.Context, *sqlite.Tx, int64, []byte) error) Handler {
	if handle == nil {
		return Handler{}
	}
	return r.bind(func(ctx context.Context, db *sql.DB, r Runner, c Claim, _ time.Time) error {
		work := jobrun.AttemptContext(ctx, r.Queue, c.ID, c.Attempt, "")
		return r.transaction(work, db, c, func(inner context.Context, tx *sqlite.Tx) error { return handle(inner, tx, c.ID, c.Payload) })
	})
}

type workFailure struct{ error }

func (e *workFailure) Unwrap() error { return e.error }

func (r Runner) transaction(ctx context.Context, db *sql.DB, c Claim, handle func(context.Context, *sqlite.Tx) error) error {
	started := false
	_, err := sqlite.Transaction(ctx, db, func(tx *sqlite.Tx) (struct{}, error) {
		// Recheck ownership after acquiring the writer. No other connection
		// can renew or reclaim this row until the transaction ends.
		if err := c.Renew(ctx, tx); err != nil {
			return struct{}{}, err
		}
		started = true
		resume, failure := r.invoke(ctx, c, true, func(inner context.Context) error { return handle(inner, tx) })
		if failure != nil {
			return struct{}{}, &workFailure{failure}
		}
		if resume.Progress != nil {
			return struct{}{}, c.applyDecision(ctx, tx, resume)
		}
		return struct{}{}, c.Finish(ctx, tx)
	})
	// Only a clean rollback returns the handler error directly. Never
	// reschedule a job here after a cleanup or commit failure.
	if failed, ok := err.(*workFailure); ok {
		return r.resolve(ctx, db, c, failed.error)
	}
	// A cancellation before invocation spent no attempt. Match only the
	// direct error so a joined rollback failure leaves the lease fenced.
	if !started && err != nil && err == ctx.Err() {
		finish, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if jobrun.Interrupted(ctx, err) {
			err = nil
		}
		return jobrun.Finish(finish, err, c.Release(finish, db), false)
	}
	return jobrun.Finish(context.WithoutCancel(ctx), nil, err, false)
}
