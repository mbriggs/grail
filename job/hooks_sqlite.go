package job

import (
	"context"
	"fmt"

	"github.com/mbriggs/grail/internal/errtree"
	"github.com/mbriggs/grail/internal/jobrun"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/sqlite"
)

// SubmitWith opens a transaction or savepoint for the hook and job.
// Returning nil without calling next rolls back the submission and returns job.ErrAborted.
func (p Producer[T]) sqliteSubmitWith(ctx context.Context, db record.DB, value T, opts Options) (err error) {
	report := observeSQLiteEnqueue(ctx, string(p.Queue), db, 0)
	defer report(&opts, &err)
	if !jobrun.ValidQueue(string(p.Queue)) {
		return errSQLiteSchedule
	}
	entry := Entry[T]{Value: value, Options: opts}
	return sqliteWriteTransaction(ctx, db, func(tx *sqlite.Tx) error {
		if _, nested := db.(record.Tx); !nested && observer(ctx) != nil {
			// Observe a durable insert even if a later commit callback panics.
			if afterCommitErr := tx.AfterCommit(func() { report(&opts, &err) }); afterCommitErr != nil {
				return afterCommitErr
			}
		}
		err := p.AroundEnqueue.run(ctx, tx, &entry, func(inner context.Context) error {
			opts = entry.Options
			return p.Queue.sqliteEnqueue(inner, tx, entry.Value, opts)
		})
		if errtree.Exact(err, jobrun.ErrHookSkipped) {
			err = ErrAborted
		}
		return err
	})
}

func sqliteWriteTransaction(ctx context.Context, db record.DB, run func(*sqlite.Tx) error) error {
	if err := checkSQLite(db); err != nil {
		return err
	}
	return db.Transaction(ctx, func(scope record.Tx) error {
		tx, checkErr := sqliteWriterTx(scope)
		if checkErr != nil {
			return checkErr
		}
		return run(tx)
	})
}

func (r Runner[T]) sqlitePerform(ctx context.Context, tx record.Tx, id int64, value *T, fn func(context.Context, record.Tx, int64, T) error) error {
	if r.Resolve == nil && r.AroundPerform == nil {
		return fn(ctx, tx, id, *value)
	}
	// Only the handler owns the continuation. A successful checkpoint
	// pauses the attempt after the hook finishes.
	steps, _ := ctx.Value(jobrun.StepsKey{}).(*jobrun.Steps)
	if steps != nil {
		ctx = context.WithValue(ctx, jobrun.StepsKey{}, (*jobrun.Steps)(nil))
	}
	if r.Resolve != nil {
		if err := r.Resolve(ctx, tx, value); err != nil {
			return fmt.Errorf("%w: %w", ErrDeserialization, err)
		}
	}
	return r.AroundPerform.run(ctx, tx, value, func(inner context.Context) error {
		if steps == nil {
			return fn(inner, tx, id, *value)
		}
		defer func() { steps.Closed = true }()
		err := fn(context.WithValue(inner, jobrun.StepsKey{}, steps), tx, id, *value)
		if errtree.Only(err, jobrun.ErrYield) && errtree.Only(steps.Stopped, jobrun.ErrYield) {
			return nil
		}
		return err
	})
}
