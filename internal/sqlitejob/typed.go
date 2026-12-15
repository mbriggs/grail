package sqlitejob

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"

	"grail/internal/jobrun"
	"grail/record/sqlite"
)

// Queue is the typed inventory trial. Encoding happens before insertion.
// A decoding error parks the claim before the handler runs.
type Queue[T any] string

func (q Queue[T]) Enqueue(ctx context.Context, tx writer, value T) error {
	return q.EnqueueAt(ctx, tx, value, time.Time{})
}

// EnqueueAt uses the caller's transaction. Zero means immediate.
func (q Queue[T]) EnqueueAt(ctx context.Context, tx writer, value T, at time.Time) error {
	if q == "" {
		return errSchedule
	}
	payload, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return enqueueAt(ctx, tx, string(q), payload, at)
}

func (q Queue[T]) Poll(db *sql.DB, handle func(context.Context, int64, T) error) func(context.Context) (bool, error) {
	if handle == nil || q == "" || db == nil {
		return nil
	}
	r := Runner{Queue: string(q)}
	return func(ctx context.Context) (bool, error) {
		return r.PerformOne(ctx, db, func(work context.Context, id int64, payload []byte) error {
			var value T
			if err := jobrun.Decode(payload, &value); err != nil {
				return err
			}
			return handle(work, id, value)
		})
	}
}

// PollTx is for short database effects only. A durable claim counts
// a process exit against the same attempt budget as an external job.
func (q Queue[T]) PollTx(db *sql.DB, handle func(context.Context, *sqlite.Tx, int64, T) error) func(context.Context) (bool, error) {
	if handle == nil || q == "" || db == nil {
		return nil
	}
	r := Runner{Queue: string(q)}
	return func(ctx context.Context) (bool, error) {
		return r.perform(ctx, db, func(r Runner, c Claim, _ time.Time) error {
			ctx := jobrun.AttemptContext(ctx, r.Queue, c.ID, c.Attempt)
			return r.transaction(ctx, db, c, func(tx *sqlite.Tx) error {
				var value T
				if err := jobrun.Decode(c.Payload, &value); err != nil {
					return err
				}
				return handle(ctx, tx, c.ID, value)
			})
		})
	}
}

type workFailure struct{ error }

func (e *workFailure) Unwrap() error { return e.error }

func (r Runner) transaction(ctx context.Context, db *sql.DB, c Claim, handle func(*sqlite.Tx) error) error {
	_, err := sqlite.Transaction(ctx, db, func(tx *sqlite.Tx) (struct{}, error) {
		// Recheck ownership after acquiring the writer. No other connection
		// can renew or reclaim this row until the transaction ends.
		if err := c.Renew(ctx, tx); err != nil {
			return struct{}{}, err
		}
		if failure := r.invoke(c, func() error { return handle(tx) }); failure != nil {
			return struct{}{}, &workFailure{failure}
		}
		return struct{}{}, c.Finish(ctx, tx)
	})
	// Only a clean rollback returns the handler error directly. Never
	// reschedule a job here after a cleanup or commit failure.
	if failed, ok := err.(*workFailure); ok {
		return r.resolve(ctx, db, c, failed.error)
	}
	return jobrun.Finish(context.WithoutCancel(ctx), nil, err, false)
}
