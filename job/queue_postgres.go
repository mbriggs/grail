package job

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/mbriggs/grail/internal/assert"
	"github.com/mbriggs/grail/internal/jobrun"
	"github.com/mbriggs/grail/record"
)

// pgx truncates time.Duration to microseconds. Round up after division
// so a positive delay never becomes immediate, even at the duration limit.
func waitMicros(d time.Duration) int64 {
	us := d.Microseconds()
	if d%time.Microsecond > 0 {
		us++
	}
	return us
}

func waitInterval(d time.Duration) string {
	// Use the interval clock format understood by PostgreSQL and binary
	// COPY. Keep the full hour count so daylight saving cannot change a delay.
	us := waitMicros(d)
	seconds := us / 1_000_000
	return fmt.Sprintf("%02d:%02d:%02d.%06d", seconds/3600, seconds/60%60, seconds%60, us%1_000_000)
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

// startWithin is an interval for the database, or NULL without a limit.
func (o Options) startWithin() (any, error) {
	if o.StartWithin == 0 {
		return nil, nil //nolint:nilnil // NULL is the value for no limit.
	}
	return waitInterval(o.StartWithin), jobrun.ValidStartWithin(o.StartWithin)
}

// Submit opens a transaction for a standalone job or a savepoint inside
// a transaction. Use Enqueue for a job that accompanies a record write.
func (q Queue[T]) Submit(ctx context.Context, db record.DB, value T) error {
	return q.SubmitWith(ctx, db, value, Options{})
}

// SubmitWith schedules a standalone job with the supplied options.
// An enclosing transaction still decides whether the job commits.
func (q Queue[T]) SubmitWith(ctx context.Context, db record.DB, value T, opts Options) error {
	return Producer[T]{Queue: q}.SubmitWith(ctx, db, value, opts)
}

// Enqueue uses the caller's transaction. A rollback removes the job too.
func (q Queue[T]) Enqueue(ctx context.Context, tx record.Tx, value T) error {
	return q.EnqueueWith(ctx, tx, value, Options{})
}

// EnqueueWith schedules one job using the caller's transaction.
func (q Queue[T]) EnqueueWith(ctx context.Context, tx record.Tx, value T, opts Options) (err error) {
	if isSQLite(tx) {
		return q.sqliteEnqueueWith(ctx, tx, value, opts)
	}
	defer observeEnqueue(ctx, string(q), 1, Enqueue, true)(&opts, &err)
	if err = validateQueueName(string(q)); err != nil {
		return err
	}
	if checkErr := checkPostgres(tx); checkErr != nil {
		return checkErr
	}
	if opts.Concurrency.Key != "" {
		return capturePromotions(ctx, tx, func(tx record.Tx) error { return q.enqueue(ctx, tx, value, opts) })
	}
	return q.enqueue(ctx, tx, value, opts)
}

func (q Queue[T]) enqueue(ctx context.Context, tx record.Tx, value T, opts Options) error {
	if opts.Batch != 0 {
		return q.copyAll(ctx, tx, []T{value}, opts)
	}
	payload, err := marshalPayload(value)
	if err != nil {
		return err
	}
	limit, err := opts.limitColumns(string(q))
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
	// Name the column only when it's needed, so other jobs can be queued before its migration has run.
	if opts.Concurrency.OnConflict == DiscardIfWaiting {
		columns += ",discard_if_waiting"
		values += ",true"
	}
	within, err := opts.startWithin()
	if err != nil {
		return err
	}
	if within != nil {
		args = append(args, within)
		columns += ",start_by"
		values += fmt.Sprintf(",coalesce($3,statement_timestamp())+$%d::interval", len(args))
	}
	extra, param, args := environmentColumn(ctx, args)
	_, err = tx.Exec(ctx, "INSERT INTO grail_jobs.pending("+columns+extra+") VALUES ("+values+param+")", args...)
	return err
}

// EnqueueAll adds many jobs in one transaction. PostgreSQL uses COPY.
func (q Queue[T]) EnqueueAll(ctx context.Context, tx record.Tx, values []T) error {
	return q.EnqueueAllWith(ctx, tx, values, Options{})
}

// EnqueueAllWith schedules a batch with a common due time and priority.
func (q Queue[T]) EnqueueAllWith(ctx context.Context, tx record.Tx, values []T, opts Options) (err error) {
	if isSQLite(tx) {
		return q.sqliteEnqueueAllWith(ctx, tx, values, opts)
	}
	if len(values) > 0 {
		defer observeEnqueue(ctx, string(q), len(values), EnqueueAll, true)(&opts, &err)
	}
	if err = validateQueueName(string(q)); err != nil || len(values) == 0 {
		return err
	}
	if checkErr := checkPostgres(tx); checkErr != nil {
		return checkErr
	}
	if opts.Concurrency.Key != "" {
		return capturePromotions(ctx, tx, func(tx record.Tx) error { return q.copyAll(ctx, tx, values, opts) })
	}
	return q.copyAll(ctx, tx, values, opts)
}

func (q Queue[T]) copyAll(ctx context.Context, tx record.Tx, values []T, opts Options) error {
	limit, err := opts.limitColumns(string(q))
	if err != nil {
		return err
	}
	columns := []string{"queue", "payload", "priority"}
	if limit != nil {
		columns = append(columns, "concurrency_key", "concurrency_limit", "reservation_duration", "discard_on_conflict")
	}
	if opts.Concurrency.OnConflict == DiscardIfWaiting {
		columns = append(columns, "discard_if_waiting")
		limit = append(limit, true)
	}
	if opts.Batch != 0 {
		columns = append(columns, "batch_id")
	}
	if limitErr := jobrun.ValidStartWithin(opts.StartWithin); limitErr != nil {
		return limitErr
	}
	at := scheduledAt(opts.At)
	if opts.StartWithin != 0 && at.IsZero() {
		if at, err = databaseClock(ctx, tx); err != nil {
			return err
		}
	}
	if !at.IsZero() {
		columns = append(columns, "available_at")
	}
	startBy, err := opts.startBy(at)
	if err != nil {
		return err
	}
	if startBy != nil {
		columns = append(columns, "start_by")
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
		if startBy != nil {
			row = append(row, startBy)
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
		return copyPending(ctx, tx, columns, 1, func(int) ([]any, error) { return row, nil })
	}
	return copyPending(ctx, tx, columns, len(values), rowAt)
}

// EnqueueBatch submits different schedules, priorities and concurrency keys
// together. PostgreSQL uses one COPY and admits all keys in a consistent lock
// order. SQLite admits entries in input order.
func (q Queue[T]) EnqueueBatch(ctx context.Context, tx record.Tx, entries []Entry[T]) (err error) {
	if isSQLite(tx) {
		return q.sqliteEnqueueBatch(ctx, tx, entries)
	}
	if err = validateQueueName(string(q)); err != nil {
		return err
	}
	if len(entries) == 0 {
		return nil
	}
	batch, uses := batchOptions(entries)
	if observer(ctx) != nil {
		defer observeEnqueue(ctx, string(q), len(entries), EnqueueAll, true)(&Options{Batch: batch}, &err)
	}
	if checkErr := checkPostgres(tx); checkErr != nil {
		return checkErr
	}
	// COPY cannot mix DEFAULT with explicit timestamps in one column. Use
	// one database timestamp for all immediate jobs in this submission.
	now, err := databaseClock(ctx, tx)
	if err != nil {
		return err
	}
	rows := func(i int) ([]any, error) {
		return batchCopyRow(string(q), entries[i], now, uses)
	}
	columns := []string{"queue", "payload", "priority", "available_at", "concurrency_key", "concurrency_limit", "reservation_duration", "discard_on_conflict"}
	if uses.waiting {
		columns = append(columns, "discard_if_waiting")
	}
	if uses.batch {
		columns = append(columns, "batch_id")
	}
	if uses.limit {
		columns = append(columns, "start_by")
	}
	if uses.key {
		return capturePromotions(ctx, tx, func(tx record.Tx) error { return copyPending(ctx, tx, columns, len(entries), rows) })
	}
	return copyPending(ctx, tx, columns, len(entries), rows)
}

// COPY needs a batch column if any entry uses it, but the observer can
// attribute a submission to a batch only when every entry shares its ID.
func batchOptions[T any](entries []Entry[T]) (shared BatchID, uses optionalColumns) {
	shared = entries[0].Options.Batch
	for i := range entries {
		opts := &entries[i].Options
		if opts.Batch != shared {
			shared = 0
		}
		uses.batch = uses.batch || opts.Batch != 0
		uses.key = uses.key || opts.Concurrency.Key != ""
		uses.waiting = uses.waiting || opts.Concurrency.OnConflict == DiscardIfWaiting
		uses.limit = uses.limit || opts.StartWithin != 0
	}
	return shared, uses
}

type optionalColumns struct{ batch, key, waiting, limit bool }

func databaseClock(ctx context.Context, tx record.Tx) (now time.Time, err error) {
	err = record.ScanRow(ctx, tx, "SELECT statement_timestamp()", nil, &now)
	return now, err
}

// startBy is nil without a limit. at is the job's own time, or the database's now.
func (o Options) startBy(at time.Time) (any, error) {
	if o.StartWithin == 0 {
		return nil, nil //nolint:nilnil // NULL is the value for no limit.
	}
	return scheduledAt(at.Add(o.StartWithin)), jobrun.ValidStartWithin(o.StartWithin)
}

// Every row must match the column list chosen for the whole submission.
// Supply NULL for optional keys and batch IDs absent from this entry.
func batchCopyRow[T any](queue string, e Entry[T], now time.Time, uses optionalColumns) ([]any, error) {
	payload, err := marshalCopyPayload(e.Value)
	if err != nil {
		return nil, err
	}
	at := scheduledAt(e.Options.At)
	if at.IsZero() {
		at = now
	}
	limit, err := e.Options.limitColumns(queue)
	if err != nil {
		return nil, err
	}
	if limit == nil {
		limit = []any{nil, nil, nil, false}
	}
	row := append([]any{queue, payload, e.Options.Priority, at}, limit...)
	if uses.waiting {
		row = append(row, e.Options.Concurrency.OnConflict == DiscardIfWaiting)
	}
	if uses.batch {
		var id any
		if e.Options.Batch != 0 {
			id = e.Options.Batch
		}
		row = append(row, id)
	}
	if uses.limit {
		startBy, limitErr := e.Options.startBy(at)
		if limitErr != nil {
			return nil, limitErr
		}
		row = append(row, startBy)
	}
	return row, nil
}

func copyPending(ctx context.Context, tx record.Tx, columns []string, count int, row func(int) ([]any, error)) error {
	stream, ok := tx.(copier)
	if !ok {
		return errors.New("job: PostgreSQL bulk enqueue requires COPY support")
	}
	if env := CurrentEnvironment(ctx); env != (Environment{}) {
		columns = append(columns, "environment")
		original := row
		row = func(i int) ([]any, error) {
			values, err := original(i)
			if err != nil {
				return nil, err
			}
			return append(values, env), nil
		}
	}
	return batchError(stream.CopyFrom(ctx, []string{"grail_jobs", "pending"}, columns, count, row))
}

// Hook wraps one enqueue or decoded execution. Changes to value before next
// affect the operation. tx is nil for external handlers.
type Hook[T any] func(ctx context.Context, tx record.Tx, value *T, next Next) error

func (h Hook[T]) run(ctx context.Context, tx record.Tx, value *T, run Next) error {
	if h == nil {
		return run(ctx)
	}
	return jobrun.Around(func(next Next) error { return h(ctx, tx, value, next) }, run)
}

func hookSkipped(err error) bool {
	//nolint:errorlint // Only a bare hook sentinel indicates a skip. Never suppress another failure.
	return err == jobrun.ErrHookSkipped
}

// Producer wraps individual submissions in a transaction or savepoint.
// Use Queue directly for bulk inserts, which skip per-job hooks.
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
func (p Producer[T]) Submit(ctx context.Context, db record.DB, value T) error {
	return p.SubmitWith(ctx, db, value, Options{})
}

// SubmitWith opens a transaction or savepoint for the hook and job.
// Returning nil without calling next rolls back the submission and returns ErrAborted.
func (p Producer[T]) SubmitWith(ctx context.Context, db record.DB, value T, opts Options) (err error) {
	if isSQLite(db) {
		return p.sqliteSubmitWith(ctx, db, value, opts)
	}
	_, nested := db.(record.Tx)
	report := observeEnqueue(ctx, string(p.Queue), 1, Enqueue, nested)
	defer report(&opts, &err)
	if nameErr := validateQueueName(string(p.Queue)); nameErr != nil {
		return nameErr
	}
	entry := Entry[T]{Value: value, Options: opts}
	if checkErr := checkPostgres(db); checkErr != nil {
		return checkErr
	}
	return observePromotions(ctx, db, func(tx record.Tx) error {
		// Report a committed enqueue even if an application callback panics.
		if !nested && observer(ctx) != nil {
			if hookErr := tx.AfterCommit(func() { report(&opts, &err) }); hookErr != nil && !errors.Is(hookErr, record.ErrUnmanagedTransaction) {
				return hookErr
			}
		}
		err := p.AroundEnqueue.run(ctx, tx, &entry, func(inner context.Context) error {
			opts = entry.Options
			return p.Queue.enqueue(inner, tx, entry.Value, opts)
		})
		if hookSkipped(err) {
			return ErrAborted
		}
		return err
	})
}

// Recurring tasks and batch callbacks persist the arguments before they
// know which process will enqueue them.
func (p Producer[T]) runStored(ctx context.Context, tx record.Tx, payload []byte, opts Options, insert func(context.Context, []byte, Options) error) error {
	entry := Entry[T]{Options: opts}
	encode, err := jobrun.Stored(payload, &entry.Value, marshalPayload)
	if err != nil {
		return err
	}
	return p.AroundEnqueue.run(ctx, tx, &entry, func(inner context.Context) error {
		if entry.Options.Batch != 0 {
			return errors.New("job: recurring jobs and batch callbacks cannot join a batch")
		}
		data, err := encode()
		if err != nil {
			return err
		}
		return insert(inner, data, entry.Options)
	})
}

func (o Options) limitColumns(queue string) ([]any, error) {
	if err := o.checkWaiting(queue); err != nil {
		return nil, err
	}
	return o.Concurrency.columns(queue)
}

func (c Concurrency) columns(queue string) ([]any, error) {
	c, err := c.normalized()
	if err != nil || c.Key == "" {
		return nil, err
	}
	wait := waitInterval(c.Duration)
	assert.That(c.Limit > 0 && c.Duration > 0, "job: concurrency reservation lost its limit or duration")
	return []any{c.digest(queue), c.Limit, wait, c.OnConflict == Discard}, nil
}

func validateQueueName(name string) error {
	if !jobrun.ValidQueue(name) {
		return errors.New("job: invalid queue name")
	}
	return nil
}
