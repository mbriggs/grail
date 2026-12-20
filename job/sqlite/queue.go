// Package sqlitejob provides durable typed queues for SQLite and job.Worker.
package sqlitejob

import (
	"context"
	"embed"
	"io/fs"
	"time"

	"github.com/mbriggs/grail/internal/jobrun"
	engine "github.com/mbriggs/grail/internal/sqlitejob"
	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/record/sqlite"
)

//go:embed migrations/*.sql
var scripts embed.FS

// Migrations supplies the queue schema. The CLI also installs local mail capture.
func Migrations() fs.FS {
	files, err := fs.Sub(scripts, "migrations")
	if err != nil {
		panic(err)
	}
	return files
}

// Queue names a JSON payload contract. Keep the name stable across deployments.
// A decoding error parks the claim before the handler runs.
type Queue[T any] string

// Submit opens a transaction for a standalone job or a savepoint inside
// a transaction. Use Enqueue for a job that accompanies a record write.
func (q Queue[T]) Submit(ctx context.Context, db sqlite.Execer, value T) error {
	return q.SubmitWith(ctx, db, value, Options{})
}

// SubmitWith schedules a standalone job with the supplied options.
// An enclosing transaction still decides whether the job commits.
func (q Queue[T]) SubmitWith(ctx context.Context, db sqlite.Execer, value T, opts Options) error {
	return Producer[T]{Queue: q}.EnqueueWith(ctx, db, value, opts)
}

// Enqueue uses the caller's transaction. Pass a *sqlite.Tx to couple a
// record write with the job. Older applications can pass a database
// directly for a standalone insert.
func (q Queue[T]) Enqueue(ctx context.Context, tx sqlite.Execer, value T) error {
	return q.EnqueueAt(ctx, tx, value, time.Time{})
}

// EnqueueAt uses the caller's transaction. Zero means immediate.
func (q Queue[T]) EnqueueAt(ctx context.Context, tx sqlite.Execer, value T, at time.Time) error {
	return q.EnqueueWith(ctx, tx, value, Options{At: at})
}

// Options schedules work. Lower numbers run first among eligible jobs.
// Equal priorities use ascending job ID. Concurrency reserves capacity
// when work becomes ready. A full key blocks or discards the job.
type Options = job.Options

// EnqueueWith stores scheduling and priority in the caller's transaction.
func (q Queue[T]) EnqueueWith(ctx context.Context, tx sqlite.Execer, value T, opts Options) (err error) {
	defer observeEnqueue(ctx, string(q), tx, 0)(&opts, &err)
	return q.enqueue(ctx, tx, value, opts)
}

func (q Queue[T]) enqueue(ctx context.Context, tx sqlite.Execer, value T, opts Options) error {
	if q == "" {
		return engine.ErrSchedule
	}
	payload, err := jobrun.Encode(value)
	if err != nil {
		return err
	}
	env, err := environment(ctx)
	if err != nil {
		return err
	}
	return engine.EnqueueWith(ctx, tx, string(q), payload, env, opts.At, opts.Priority, jobrun.Concurrency(opts.Concurrency), int64(opts.Batch))
}

// Runner sets the retry policy at the consumer. Zero selects five attempts
// including the first, with a fixed three-second wait between failures.
//
// To validate settings at startup, use Handle(fn).Poll(db) for external
// work or HandleTx(fn).Poll(db) for transactional work.
type Runner[T any] struct {
	Queue    Queue[T]
	Attempts int
	Wait     time.Duration
	// Resolve loads current records after decoding on every attempt, before
	// AroundPerform. Handle supplies nil. HandleTx supplies the handler transaction.
	Resolve func(context.Context, *sqlite.Tx, *T) error
	// AroundPerform wraps each decoded attempt. Omitting next discards it.
	AroundPerform Hook[T]
	// Rules are checked in order. Attempts and Wait apply to unmatched errors.
	Rules []Rule[T]
	// Resume enables job.Step and job.RunCursor. Keep a compatible handler
	// registered until every saved job has finished, including parked jobs.
	Resume *ResumePolicy[T]
	// OnStop runs after any rule handler, on discard or terminal failure.
	OnStop func(context.Context, *sqlite.Tx, job.Stop) error
}
