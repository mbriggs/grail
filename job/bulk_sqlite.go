package job

import (
	"context"

	"github.com/mbriggs/grail/internal/jobrun"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/sqlite"
)

// EnqueueAllWith applies the same options to every value.
func (q Queue[T]) sqliteEnqueueAllWith(ctx context.Context, tx record.Tx, values []T, opts Options) error {
	return q.sqliteBulk(ctx, tx, len(values), opts, func(i int) Entry[T] { return Entry[T]{Value: values[i], Options: opts} })
}

// EnqueueBatch admits entries in input order. A failed submission rolls back
// all its pages. Discard-on-conflict is a successful admission decision.
func (q Queue[T]) sqliteEnqueueBatch(ctx context.Context, tx record.Tx, entries []Entry[T]) error {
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
	return q.sqliteBulk(ctx, tx, len(entries), opts, func(i int) Entry[T] { return entries[i] })
}

func (q Queue[T]) sqliteBulk(ctx context.Context, tx record.Tx, n int, opts Options, entry func(int) Entry[T]) (err error) {
	if n == 0 {
		return nil
	}
	defer observeSQLiteEnqueue(ctx, string(q), tx, n)(&opts, &err)
	if !jobrun.ValidQueue(string(q)) {
		return errSQLiteSchedule
	}
	native, err := sqliteWriterTx(tx)
	if err != nil {
		return err
	}
	env, err := sqliteEnvironment(ctx)
	if err != nil {
		return err
	}
	return sqliteTransactionFunc(ctx, native, func(sp *sqlite.Tx) error {
		now, err := sqliteClock(ctx, sp)
		if err != nil {
			return err
		}
		return sqliteEnqueueMany(ctx, sp, string(q), env, n, func(i int) (sqliteSubmission, error) {
			e := entry(i)
			o := e.Options
			if err := o.checkWaiting(string(q)); err != nil {
				return sqliteSubmission{}, err
			}
			payload, err := jobrun.Encode(e.Value)
			if o.At.IsZero() {
				o.At = now
			}
			return sqliteSubmission{Payload: payload, At: o.At, Within: o.StartWithin, Priority: o.Priority, Limit: jobrun.Concurrency(o.Concurrency), Batch: int64(o.Batch)}, err
		})
	})
}
