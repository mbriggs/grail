// Package sqlitejob provides durable typed queues for SQLite and job.Worker.
package sqlitejob

import (
	"context"
	"database/sql"
	"embed"
	"encoding/json"
	"errors"
	"io/fs"
	"strings"
	"time"

	"github.com/mbriggs/grail/internal/jobrun"
	engine "github.com/mbriggs/grail/internal/sqlitejob"
	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/record/sqlite"
)

//go:embed migrations/*.sql
var scripts embed.FS

// Migrations supplies the same schema as grail g install --sqlite job.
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
type Options struct {
	Batch       job.BatchID
	At          time.Time
	Priority    int32
	Concurrency job.Concurrency
}

// EnqueueWith stores scheduling and priority in the caller's transaction.
func (q Queue[T]) EnqueueWith(ctx context.Context, tx sqlite.Execer, value T, opts Options) (err error) {
	if o := observer(ctx); o != nil {
		defer observeEnqueue(ctx, o, string(q), tx, opts, time.Now(), &err)
	}
	if q == "" {
		return engine.ErrSchedule
	}
	payload, err := json.Marshal(value)
	if err != nil {
		return err
	}
	env, err := environment(ctx)
	if err != nil {
		return err
	}
	err = engine.EnqueueWith(ctx, tx, string(q), payload, env, opts.At, opts.Priority, jobrun.Concurrency(opts.Concurrency), int64(opts.Batch))
	if err != nil && opts.Batch != 0 && strings.Contains(err.Error(), "batch already finished") {
		return errors.Join(job.ErrBatchFinished, err)
	}
	return err
}

// Runner sets the retry policy at the consumer. Zero selects five attempts
// including the first, with a fixed three-second wait between failures.
//
// Poll and PollTx return a nil poller for an empty queue name, nil database
// or handler, invalid rules or negative retry setting. job.Worker rejects nil pollers at
// startup. Check for nil before calling a poller directly.
type Runner[T any] struct {
	Queue    Queue[T]
	Attempts int
	Wait     time.Duration
	// Rules are checked in order. Attempts and Wait apply to unmatched errors.
	Rules []Rule[T]
	// Resume enables job.Step and job.RunCursor. Keep a compatible handler
	// registered until every saved job has finished, including parked jobs.
	Resume *ResumePolicy[T]
	// OnStop runs after any rule handler, on discard or terminal failure.
	OnStop func(context.Context, *sqlite.Tx, job.Stop) error
}

// Poll runs outside the writer transaction. The handler must tolerate
// redelivery after process loss. Use the job ID to deduplicate external effects.
func (q Queue[T]) Poll(db *sql.DB, handle func(context.Context, int64, T) error) func(context.Context) (bool, error) {
	return Runner[T]{Queue: q}.Poll(db, handle)
}

// Poll uses the configured attempt budget and delay with Queue.Poll.
func (r Runner[T]) Poll(db *sql.DB, handle func(context.Context, int64, T) error) func(context.Context) (bool, error) {
	return r.Handle(handle).poll(db)
}

// PollTx runs short database effects and acknowledgement in one SQLite writer transaction.
// Cancellation while acquiring the writer releases the unused attempt
// after clean rollback if the lease is still owned and release succeeds.
// Use Poll for network calls and other external effects.
func (q Queue[T]) PollTx(db *sql.DB, handle func(context.Context, *sqlite.Tx, int64, T) error) func(context.Context) (bool, error) {
	return Runner[T]{Queue: q}.PollTx(db, handle)
}

// PollTx uses the configured attempt budget and delay with Queue.PollTx.
func (r Runner[T]) PollTx(db *sql.DB, handle func(context.Context, *sqlite.Tx, int64, T) error) func(context.Context) (bool, error) {
	return r.HandleTx(handle).poll(db)
}
