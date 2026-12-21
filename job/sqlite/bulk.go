package sqlitejob

import (
	"context"

	"github.com/mbriggs/grail/internal/jobrun"
	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/sqlite"
)

// EnqueueAll submits values in order in the caller's transaction.
func (q Queue[T]) EnqueueAll(ctx context.Context, tx record.Tx, values []T) error {
	return q.EnqueueAllWith(ctx, tx, values, job.Options{})
}

// EnqueueAllWith applies the same options to every value.
func (q Queue[T]) EnqueueAllWith(ctx context.Context, tx record.Tx, values []T, opts job.Options) error {
	return q.bulk(ctx, tx, len(values), opts, func(i int) job.Entry[T] { return job.Entry[T]{Value: values[i], Options: opts} })
}

// EnqueueBatch admits entries in input order. A failed submission rolls back
// all its pages. Discard-on-conflict is a successful admission decision.
func (q Queue[T]) EnqueueBatch(ctx context.Context, tx record.Tx, entries []job.Entry[T]) error {
	var opts job.Options
	if len(entries) > 0 && observer(ctx) != nil {
		opts.Batch = entries[0].Options.Batch
		for _, e := range entries[1:] {
			if e.Options.Batch != opts.Batch {
				opts.Batch = 0
				break
			}
		}
	}
	return q.bulk(ctx, tx, len(entries), opts, func(i int) job.Entry[T] { return entries[i] })
}

func (q Queue[T]) bulk(ctx context.Context, tx record.Tx, n int, opts job.Options, entry func(int) job.Entry[T]) (err error) {
	if n == 0 {
		return nil
	}
	defer observeEnqueue(ctx, string(q), tx, n)(&opts, &err)
	if !jobrun.ValidQueue(string(q)) {
		return errSchedule
	}
	native, err := writerTx(tx)
	if err != nil {
		return err
	}
	env, err := environment(ctx)
	if err != nil {
		return err
	}
	return sqlite.TransactionFunc(ctx, native, func(sp *sqlite.Tx) error {
		now, err := clock(ctx, sp)
		if err != nil {
			return err
		}
		return enqueueMany(ctx, sp, string(q), env, n, func(i int) (submission, error) {
			e := entry(i)
			payload, err := jobrun.Encode(e.Value)
			o := e.Options
			if o.At.IsZero() {
				o.At = now
			}
			return submission{Payload: payload, At: o.At, Priority: o.Priority, Limit: jobrun.Concurrency(o.Concurrency), Batch: int64(o.Batch)}, err
		})
	})
}
