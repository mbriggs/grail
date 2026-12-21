// Package sqlitejob provides durable typed queues for SQLite and job.Worker.
package sqlitejob

import (
	"context"
	"embed"
	"io/fs"
	"time"

	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/internal/assert"
	"github.com/mbriggs/grail/internal/jobrun"
	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/sqlite"
)

//go:embed migrations/*.sql
var scripts embed.FS

// Migrations supplies the queue schema. The CLI also installs local mail capture.
func Migrations() fs.FS {
	files, err := fs.Sub(scripts, "migrations")
	assert.That(err == nil, "embedded migration directory is missing")
	return files
}

// Queue names a JSON payload contract. Keep the name stable across deployments.
// A decoding error parks the claim before the handler runs.
type Queue[T any] string

// Submit opens a transaction for a standalone job or a savepoint inside
// a transaction. Use Enqueue for a job that accompanies a record write.
func (q Queue[T]) Submit(ctx context.Context, db record.DB, value T) error {
	return q.SubmitWith(ctx, db, value, job.Options{})
}

// SubmitWith schedules a standalone job with the supplied options.
// An enclosing transaction still decides whether the job commits.
func (q Queue[T]) SubmitWith(ctx context.Context, db record.DB, value T, opts job.Options) error {
	return Producer[T]{Queue: q}.SubmitWith(ctx, db, value, opts)
}

// Enqueue uses the caller's transaction. A rollback removes the job too.
func (q Queue[T]) Enqueue(ctx context.Context, tx record.Tx, value T) error {
	return q.EnqueueWith(ctx, tx, value, job.Options{})
}

// EnqueueWith stores scheduling and priority in the caller's transaction.
func (q Queue[T]) EnqueueWith(ctx context.Context, tx record.Tx, value T, opts job.Options) (err error) {
	defer observeEnqueue(ctx, string(q), tx, 0)(&opts, &err)
	if !jobrun.ValidQueue(string(q)) {
		return errSchedule
	}
	native, err := writerTx(tx)
	if err != nil {
		return err
	}
	return q.enqueue(ctx, native, value, opts)
}

func (q Queue[T]) enqueue(ctx context.Context, tx *sqlite.Tx, value T, opts job.Options) error {
	payload, err := jobrun.Encode(value)
	if err != nil {
		return err
	}
	env, err := environment(ctx)
	if err != nil {
		return err
	}
	return enqueueWith(ctx, tx, string(q), payload, env, opts.At, opts.Priority, jobrun.Concurrency(opts.Concurrency), int64(opts.Batch))
}

func checkDatabase(db record.DB) error {
	if db == nil {
		return record.ErrUnmanagedTransaction
	}
	if db.Dialect() != arel.SQLite {
		return record.ErrDialectMismatch
	}
	return nil
}

// Only the SQLite adapter can fence a savepoint and observe its outcome.
func writerTx(tx record.Tx) (*sqlite.Tx, error) {
	if err := checkDatabase(tx); err != nil {
		return nil, err
	}
	native, ok := tx.(*sqlite.Tx)
	if !ok || native == nil {
		return nil, record.ErrUnmanagedTransaction
	}
	return native, nil
}

// Runner sets the retry policy at the consumer. Zero selects five attempts
// including the first, with a fixed three-second wait between failures.
//
// To validate settings at startup, use Handle(fn).Poll(db) for external
// work or HandleTx(fn).Poll(db) for transactional work.
type Runner[T any] struct {
	// Resolve loads current records after decoding on every attempt, before
	// AroundPerform. Handle supplies nil. HandleTx supplies the handler transaction.
	Resolve func(context.Context, record.Tx, *T) error
	// AroundPerform wraps each decoded attempt. Omitting next discards it.
	AroundPerform Hook[T]
	// Resume enables job.Step and job.RunCursor. Keep a compatible handler
	// registered until every saved job has finished, including parked jobs.
	Resume *ResumePolicy[T]
	// OnStop runs after any rule handler, on discard or terminal failure.
	OnStop func(context.Context, record.Tx, job.Stop) error
	Queue  Queue[T]
	// Rules are checked in order. Attempts and Wait apply to unmatched errors.
	Rules    []Rule[T]
	Attempts int
	Wait     time.Duration
}
