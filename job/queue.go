// Package job runs typed PostgreSQL jobs. Install with grail g install job.
package job

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

// Queue names one payload type. Give each type its own persistent queue name.
type Queue[T any] string

// Options schedules a job. Among eligible jobs in one queue, lower priority
// numbers run first. Equal priorities use ascending job IDs.
type Options struct {
	Batch       BatchID
	At          time.Time
	Priority    int32
	Concurrency Concurrency
}

// pgx truncates time.Duration to microseconds. Round up after division
// so a positive delay never becomes immediate, even at the duration limit.
func waitInterval(d time.Duration) pgtype.Interval {
	us := d.Microseconds()
	if d%time.Microsecond > 0 {
		us++
	}
	return pgtype.Interval{Microseconds: us, Valid: true}
}

// PostgreSQL stores microseconds. Use UTC so the JSON callback path
// also preserves instants from zones with sub-minute offsets.
func scheduledAt(at time.Time) time.Time {
	if rem := time.Duration(at.Nanosecond()) % time.Microsecond; rem != 0 {
		at = at.Add(time.Microsecond - rem)
	}
	return at.UTC()
}

func (o Options) due() *time.Time {
	if o.At.IsZero() {
		return nil
	}
	o.At = scheduledAt(o.At)
	return &o.At
}

// Enqueue uses the caller's transaction. A rollback removes the job too.
func (q Queue[T]) Enqueue(ctx context.Context, tx pgx.Tx, value T) error {
	return q.EnqueueAt(ctx, tx, value, time.Time{})
}

// EnqueueAt makes a job eligible at the supplied instant. Zero means immediate.
func (q Queue[T]) EnqueueAt(ctx context.Context, tx pgx.Tx, value T, at time.Time) error {
	return q.EnqueueWith(ctx, tx, value, Options{At: at})
}

// EnqueueWith schedules one job using the caller's transaction.
func (q Queue[T]) EnqueueWith(ctx context.Context, tx pgx.Tx, value T, opts Options) (err error) {
	defer observeEnqueue(ctx, string(q), 1, Enqueue, true)(&opts, &err)
	if opts.Concurrency.Key != "" {
		return capturePromotions(ctx, tx, func(tx pgx.Tx) error { return q.enqueue(ctx, tx, value, opts) })
	}
	return q.enqueue(ctx, tx, value, opts)
}

func (q Queue[T]) enqueue(ctx context.Context, tx pgx.Tx, value T, opts Options) error {
	if opts.Batch != 0 {
		return q.copyAll(ctx, tx, []T{value}, opts)
	}
	payload, err := marshalPayload(value)
	if err != nil {
		return err
	}
	limit, err := opts.Concurrency.columns(string(q))
	if err != nil {
		return err
	}
	args := []any{string(q), payload, opts.due(), opts.Priority}
	columns, values := "queue,payload,available_at,priority", "$1,$2,coalesce($3,statement_timestamp()),$4"
	if limit != nil {
		columns += ",concurrency_key,concurrency_limit,reservation_duration,discard_on_conflict"
		values += ",$5,$6,$7,$8"
		args = append(args, limit...)
	}
	extra, param, args := environmentColumn(ctx, args)
	_, err = tx.Exec(ctx, "INSERT INTO grail_jobs.pending("+columns+extra+") VALUES ("+values+param+")", args...)
	return err
}

// EnqueueAll streams a batch into the same transaction using PostgreSQL COPY.
func (q Queue[T]) EnqueueAll(ctx context.Context, tx pgx.Tx, values []T) error {
	return q.EnqueueAllWith(ctx, tx, values, Options{})
}

// EnqueueAllWith schedules a batch with a common due time and priority.
func (q Queue[T]) EnqueueAllWith(ctx context.Context, tx pgx.Tx, values []T, opts Options) (err error) {
	if len(values) > 0 {
		defer observeEnqueue(ctx, string(q), len(values), EnqueueAll, true)(&opts, &err)
	}
	if len(values) > 0 && opts.Concurrency.Key != "" {
		return capturePromotions(ctx, tx, func(tx pgx.Tx) error { return q.copyAll(ctx, tx, values, opts) })
	}
	return q.copyAll(ctx, tx, values, opts)
}

func (q Queue[T]) copyAll(ctx context.Context, tx pgx.Tx, values []T, opts Options) error {
	if len(values) == 0 {
		return nil
	}
	limit, err := opts.Concurrency.columns(string(q))
	if err != nil {
		return err
	}
	columns := []string{"queue", "payload", "priority"}
	if limit != nil {
		columns = append(columns, "concurrency_key", "concurrency_limit", "reservation_duration", "discard_on_conflict")
	}
	if opts.Batch != 0 {
		columns = append(columns, "batch_id")
	}
	at := scheduledAt(opts.At)
	if !at.IsZero() {
		columns = append(columns, "available_at")
	}
	rowAt := func(i int) ([]any, error) {
		payload, err := marshalCopyPayload(values[i])
		if err != nil {
			return nil, err
		}
		row := append([]any{string(q), payload, opts.Priority}, limit...)
		if opts.Batch != 0 {
			row = append(row, opts.Batch)
		}
		if !at.IsZero() {
			row = append(row, at)
		}
		return row, nil
	}
	// EnqueueWith also uses COPY for one batch member. Encode it before
	// starting COPY so a rejected payload leaves the transaction usable.
	if len(values) == 1 {
		row, err := rowAt(0)
		if err != nil {
			return err
		}
		return copyPending(ctx, tx, columns, pgx.CopyFromRows([][]any{row}))
	}
	return copyPending(ctx, tx, columns, pgx.CopyFromSlice(len(values), rowAt))
}

// Entry specifies the payload and scheduling options for one job in a batch.
type Entry[T any] struct {
	Value   T
	Options Options
}

// EnqueueBatch submits different schedules, priorities and concurrency keys
// in one COPY. PostgreSQL admits all keys in a consistent lock order.
func (q Queue[T]) EnqueueBatch(ctx context.Context, tx pgx.Tx, entries []Entry[T]) (err error) {
	if len(entries) == 0 {
		return nil
	}
	if observer(ctx) != nil {
		batch := entries[0].Options.Batch
		for _, entry := range entries[1:] {
			if entry.Options.Batch != batch {
				batch = 0
				break
			}
		}
		defer observeEnqueue(ctx, string(q), len(entries), EnqueueAll, true)(&Options{Batch: batch}, &err)
	}
	// COPY cannot mix DEFAULT with explicit timestamps in one column. Use
	// one database timestamp for all immediate jobs in this submission.
	var now time.Time
	if err := tx.QueryRow(ctx, "SELECT statement_timestamp()").Scan(&now); err != nil {
		return err
	}
	batched, keyed := false, false
	for _, e := range entries {
		batched = batched || e.Options.Batch != 0
		keyed = keyed || e.Options.Concurrency.Key != ""
		if batched && keyed {
			break
		}
	}
	rows := pgx.CopyFromSlice(len(entries), func(i int) ([]any, error) {
		e := entries[i]
		payload, err := marshalCopyPayload(e.Value)
		if err != nil {
			return nil, err
		}
		at := scheduledAt(e.Options.At)
		if at.IsZero() {
			at = now
		}
		limit, err := e.Options.Concurrency.columns(string(q))
		if err != nil {
			return nil, err
		}
		if limit == nil {
			limit = []any{nil, nil, nil, false}
		}
		row := append([]any{string(q), payload, e.Options.Priority, at}, limit...)
		if batched {
			var id any
			if e.Options.Batch != 0 {
				id = e.Options.Batch
			}
			row = append(row, id)
		}
		return row, nil
	})
	columns := []string{"queue", "payload", "priority", "available_at", "concurrency_key", "concurrency_limit", "reservation_duration", "discard_on_conflict"}
	if batched {
		columns = append(columns, "batch_id")
	}
	if keyed {
		return capturePromotions(ctx, tx, func(tx pgx.Tx) error { return copyPending(ctx, tx, columns, rows) })
	}
	return copyPending(ctx, tx, columns, rows)
}

// COPY reports a client-side serialization failure as a PostgreSQL error.
// Keep the typed source error too. pgx waits for the writer before returning.
func copyPending(ctx context.Context, tx pgx.Tx, columns []string, rows pgx.CopyFromSource) error {
	if env := CurrentEnvironment(ctx); env != (Environment{}) {
		columns = append(columns, "environment")
		rows = environmentRows{rows, env}
	}
	_, err := tx.CopyFrom(ctx, pgx.Identifier{"grail_jobs", "pending"}, columns, rows)
	if source := rows.Err(); source != nil {
		return errors.Join(source, batchError(err))
	}
	return batchError(err)
}

type environmentRows struct {
	pgx.CopyFromSource
	env Environment
}

func (r environmentRows) Values() ([]any, error) {
	row, err := r.CopyFromSource.Values()
	if err != nil {
		return nil, err
	}
	return append(row, r.env), nil
}
