package sqlitejob

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/mbriggs/grail/internal/errtree"
	"github.com/mbriggs/grail/internal/jobrun"
	engine "github.com/mbriggs/grail/internal/sqlitejob"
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
	AroundEnqueue Hook[Entry[T]]
	Queue         Queue[T]
}

// WithEnqueueHook binds a hook to this queue for individual submissions,
// recurring jobs or batch callbacks. A nil hook produces an invalid producer
// so a missing hook cannot silently bypass the application's work.
func (q Queue[T]) WithEnqueueHook(hook Hook[Entry[T]]) Producer[T] {
	if hook == nil {
		return Producer[T]{}
	}
	return Producer[T]{Queue: q, AroundEnqueue: hook}
}

// Submit wraps a single job with AroundEnqueue.
func (p Producer[T]) Submit(ctx context.Context, db sqlite.DB, value T) error {
	return p.SubmitWith(ctx, db, value, Options{})
}

// SubmitWith opens a transaction or savepoint for the hook and job.
// Returning nil without calling next rolls back the submission and returns job.ErrAborted.
func (p Producer[T]) SubmitWith(ctx context.Context, db sqlite.DB, value T, opts Options) (err error) {
	report := observeEnqueue(ctx, string(p.Queue), db, 0)
	defer report(&opts, &err)
	if !jobrun.ValidQueue(string(p.Queue)) {
		return engine.ErrSchedule
	}
	entry := Entry[T]{Value: value, Options: opts}
	return sqlite.TransactionFunc(ctx, db, func(tx *sqlite.Tx) error {
		if _, pool := db.(*sql.DB); pool && observer(ctx) != nil {
			// Observe a durable insert even if a later commit callback panics.
			if afterCommitErr := sqlite.AfterCommit(tx, func() { report(&opts, &err) }); afterCommitErr != nil {
				return afterCommitErr
			}
		}
		err := p.AroundEnqueue.run(ctx, tx, &entry, func(inner context.Context) error {
			opts = entry.Options
			return p.Queue.enqueue(inner, tx, entry.Value, opts)
		})
		if errtree.Exact(err, jobrun.ErrHookSkipped) {
			err = job.ErrAborted
		}
		return err
	})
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
		if errtree.Only(err, jobrun.ErrYield) && errtree.Only(steps.Stopped, jobrun.ErrYield) {
			return nil
		}
		return err
	})
}
