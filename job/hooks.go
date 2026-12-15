package job

import (
	"bytes"
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/mbriggs/grail/record"
)

// ErrAborted reports a hook that returned nil without invoking next.
// A producer rolls back its enqueue. A runner discards the attempt.
var ErrAborted = errors.New("job: aborted by hook")

// Next runs the operation synchronously with the supplied context.
// Call it at most once, during the hook, on the same goroutine.
type Next func(context.Context) error

// Hook wraps one enqueue or decoded execution. Changes to value before next
// affect the operation. tx is nil for external handlers.
type Hook[T any] func(ctx context.Context, tx pgx.Tx, value *T, next Next) error

func (h Hook[T]) run(ctx context.Context, tx pgx.Tx, value *T, run Next) error {
	if h == nil {
		return run(ctx)
	}
	var called, closed, repeated bool
	var failure error
	defer func() { closed = true }()
	err := h(ctx, tx, value, func(inner context.Context) error {
		if closed || called {
			repeated = true
			return errNext
		}
		called = true
		// A hook recovering a panic cannot accidentally acknowledge the job.
		failure = errIncomplete
		failure = run(inner)
		return failure
	})
	if repeated {
		return errors.Join(errNext, failure, err)
	}
	if failure != nil && !errors.Is(err, failure) {
		if err == nil {
			return failure
		}
		return errors.Join(failure, err)
	}
	if !called && err == nil {
		return errHookSkipped
	}
	return err
}

var (
	// Keep the local control signal private. A handler may itself return
	// ErrAborted from a nested enqueue that needs its own retry policy.
	errHookSkipped = errors.New("job: hook skipped next")
	errNext        = errors.New("job: next must run at most once within the hook")
	errIncomplete  = errors.New("job: next did not return")
)

// Producer wraps individual submissions in a transaction or savepoint.
// Use Queue directly for bulk inserts, which skip per-job hooks.
type Producer[T any] struct {
	Queue         Queue[T]
	AroundEnqueue Hook[Entry[T]]
}

func (p Producer[T]) Enqueue(ctx context.Context, db record.DB, value T) error {
	return p.EnqueueWith(ctx, db, value, Options{})
}

func (p Producer[T]) EnqueueAt(ctx context.Context, db record.DB, value T, at time.Time) error {
	return p.EnqueueWith(ctx, db, value, Options{At: at})
}

func (p Producer[T]) EnqueueWith(ctx context.Context, db record.DB, value T, opts Options) (err error) {
	_, nested := db.(pgx.Tx)
	report := observeEnqueue(ctx, string(p.Queue), 1, Enqueue, nested)
	defer report(&opts, &err)
	entry := Entry[T]{Value: value, Options: opts}
	return ObservePromotions(ctx, db, func(tx pgx.Tx) error {
		// Report a committed enqueue even if an application callback panics.
		if !nested && observer(ctx) != nil {
			if err := record.AfterCommit(tx, func() { report(&opts, &err) }); err != nil && !errors.Is(err, record.ErrUnmanagedTransaction) {
				return err
			}
		}
		err := p.AroundEnqueue.run(ctx, tx, &entry, func(inner context.Context) error {
			opts = entry.Options
			return p.Queue.enqueue(inner, tx, entry.Value, opts)
		})
		if err == errHookSkipped {
			return ErrAborted
		}
		return err
	})
}

// Recurring tasks and batch callbacks persist the arguments before they
// know which process will enqueue them.
func (p Producer[T]) runStored(ctx context.Context, tx pgx.Tx, payload []byte, opts Options, insert func(context.Context, []byte, Options) error) error {
	entry := Entry[T]{Options: opts}
	if err := unmarshalPayload(payload, &entry.Value); err != nil {
		return err
	}
	before, err := marshalPayload(entry.Value)
	if err != nil {
		return err
	}
	return p.AroundEnqueue.run(ctx, tx, &entry, func(inner context.Context) error {
		if entry.Options.Batch != 0 {
			return errors.New("job: recurring jobs and batch callbacks cannot join a batch")
		}
		data, err := marshalPayload(entry.Value)
		if err != nil {
			return err
		}
		// Preserve fields from newer applications for policy-only hooks.
		if bytes.Equal(data, before) {
			data = payload
		}
		return insert(inner, data, entry.Options)
	})
}
