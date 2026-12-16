package sqlitejob

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/mbriggs/grail/internal/errtree"
	"github.com/mbriggs/grail/internal/jobrun"
	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/record/sqlite"
)

// Hook wraps one submission or decoded attempt. Edit the value before
// calling next. An external handler has no transaction.
type Hook[T any] func(context.Context, *sqlite.Tx, *T, job.Next) error

func (h Hook[T]) run(ctx context.Context, tx *sqlite.Tx, value *T, next job.Next) error {
	if h == nil {
		return next(ctx)
	}
	return jobrun.Around(func(run job.Next) error { return h(ctx, tx, value, run) }, next)
}

// Producer wraps individual submissions. Queue bulk methods bypass hooks.
type Producer[T any] struct {
	Queue         Queue[T]
	AroundEnqueue Hook[Entry[T]]
}

func (p Producer[T]) Enqueue(ctx context.Context, db sqlite.Execer, value T) error {
	return p.EnqueueWith(ctx, db, value, Options{})
}

func (p Producer[T]) EnqueueAt(ctx context.Context, db sqlite.Execer, value T, at time.Time) error {
	return p.EnqueueWith(ctx, db, value, Options{At: at})
}

// EnqueueWith opens a transaction on *sql.DB or a savepoint on *sqlite.Tx.
// Returning nil without calling next rolls back the submission and returns job.ErrAborted.
func (p Producer[T]) EnqueueWith(ctx context.Context, db sqlite.Execer, value T, opts Options) (err error) {
	report := observeEnqueue(ctx, string(p.Queue), db, 0)
	defer report(&opts, &err)
	entry := Entry[T]{Value: value, Options: opts}
	run := func(tx *sqlite.Tx) (struct{}, error) {
		if _, pool := db.(*sql.DB); pool && observer(ctx) != nil {
			// Observe a durable insert even if a later commit callback panics.
			if err := sqlite.AfterCommit(tx, func() { report(&opts, &err) }); err != nil {
				return struct{}{}, err
			}
		}
		err := p.AroundEnqueue.run(ctx, tx, &entry, func(inner context.Context) error {
			opts = entry.Options
			return p.Queue.enqueue(inner, tx, entry.Value, opts)
		})
		if err == jobrun.ErrHookSkipped {
			err = job.ErrAborted
		}
		return struct{}{}, err
	}
	switch db := db.(type) {
	case *sql.DB:
		if db == nil {
			return sql.ErrConnDone
		}
		_, err = sqlite.Transaction(ctx, db, run)
	case *sqlite.Tx:
		_, err = sqlite.Savepoint(ctx, db, run)
	default:
		return errors.New("sqlitejob: producer requires *sql.DB or *sqlite.Tx")
	}
	return err
}

func (r Runner[T]) perform(ctx context.Context, tx *sqlite.Tx, id int64, value *T, fn func(context.Context, *sqlite.Tx, int64, T) error) error {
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
			return fmt.Errorf("%w: %w", job.ErrDeserialization, err)
		}
	}
	return r.AroundPerform.run(ctx, tx, value, func(inner context.Context) error {
		if steps == nil {
			return fn(inner, tx, id, *value)
		}
		defer func() { steps.Closed = true }()
		err := fn(context.WithValue(inner, jobrun.StepsKey{}, steps), tx, id, *value)
		yield := func(e error) bool { return e == jobrun.ErrYield }
		if errtree.Single(err, yield) && errtree.Single(steps.Stopped, yield) {
			return nil
		}
		return err
	})
}
