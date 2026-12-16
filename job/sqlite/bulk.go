package sqlitejob

import (
	"context"
	"time"

	"github.com/mbriggs/grail/internal/jobrun"
	engine "github.com/mbriggs/grail/internal/sqlitejob"
	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/record/sqlite"
)

// Entry pairs a payload with its scheduling and admission options.
type Entry[T any] = job.Entry[T]

// EnqueueAll submits values in order in the caller's transaction.
func (q Queue[T]) EnqueueAll(ctx context.Context, tx *sqlite.Tx, values []T) error {
	return q.EnqueueAllWith(ctx, tx, values, Options{})
}

// EnqueueAllWith applies the same options to every value.
func (q Queue[T]) EnqueueAllWith(ctx context.Context, tx *sqlite.Tx, values []T, opts Options) error {
	return q.bulk(ctx, tx, len(values), opts, func(i int) Entry[T] { return Entry[T]{Value: values[i], Options: opts} })
}

// EnqueueBatch admits entries in input order. A failed submission rolls back
// all its pages. Discard-on-conflict is a successful admission decision.
func (q Queue[T]) EnqueueBatch(ctx context.Context, tx *sqlite.Tx, entries []Entry[T]) error {
	var opts Options
	if len(entries) > 0 && observer(ctx) != nil {
		opts.Batch = entries[0].Options.Batch
		for _, e := range entries[1:] {
			if e.Options.Batch != opts.Batch {
				opts.Batch = 0
				break
			}
		}
	}
	return q.bulk(ctx, tx, len(entries), opts, func(i int) Entry[T] { return entries[i] })
}

func (q Queue[T]) bulk(ctx context.Context, tx *sqlite.Tx, n int, opts Options, entry func(int) Entry[T]) (err error) {
	if n == 0 {
		return nil
	}
	if o := observer(ctx); o != nil {
		defer observeEnqueue(ctx, o, string(q), tx, opts, n, time.Now(), &err)
	}
	if q == "" {
		return engine.ErrSchedule
	}
	env, err := environment(ctx)
	if err != nil {
		return err
	}
	_, err = sqlite.Savepoint(ctx, tx, func(sp *sqlite.Tx) (struct{}, error) {
		now, err := clock(ctx, sp)
		if err != nil {
			return struct{}{}, err
		}
		err = engine.EnqueueMany(ctx, sp, string(q), env, n, func(i int) (engine.Submission, error) {
			e := entry(i)
			payload, err := jobrun.Encode(e.Value)
			o := e.Options
			if o.At.IsZero() {
				o.At = now
			}
			return engine.Submission{Payload: payload, At: o.At, Priority: o.Priority, Limit: jobrun.Concurrency(o.Concurrency), Batch: int64(o.Batch)}, err
		})
		return struct{}{}, err
	})
	return err
}
