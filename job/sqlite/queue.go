// Package sqlitejob provides durable typed queues for SQLite and job.Worker.
package sqlitejob

import (
	"context"
	"database/sql"
	"embed"
	"encoding/json"
	"io/fs"
	"time"

	"github.com/mbriggs/grail/internal/jobrun"
	engine "github.com/mbriggs/grail/internal/sqlitejob"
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
// Equal priorities use ascending job ID.
type Options struct {
	At       time.Time
	Priority int32
}

// EnqueueWith stores scheduling and priority in the caller's transaction.
func (q Queue[T]) EnqueueWith(ctx context.Context, tx sqlite.Execer, value T, opts Options) error {
	if q == "" {
		return engine.ErrSchedule
	}
	payload, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return engine.EnqueueWith(ctx, tx, string(q), payload, opts.At, opts.Priority)
}

// Runner sets the retry policy at the consumer. Zero selects five attempts
// including the first, with a fixed three-second wait between failures.
//
// Poll and PollTx return a nil poller for an empty queue name, nil database
// or handler, or negative retry setting. job.Worker rejects nil pollers at
// startup. Check for nil before calling a poller directly.
type Runner[T any] struct {
	Queue    Queue[T]
	Attempts int
	Wait     time.Duration
}

// Poll runs outside the writer transaction. The handler must tolerate
// redelivery after process loss. Use the job ID to deduplicate external effects.
func (q Queue[T]) Poll(db *sql.DB, handle func(context.Context, int64, T) error) func(context.Context) (bool, error) {
	return Runner[T]{Queue: q}.Poll(db, handle)
}

// Poll uses the configured attempt budget and delay with Queue.Poll.
func (r Runner[T]) Poll(db *sql.DB, handle func(context.Context, int64, T) error) func(context.Context) (bool, error) {
	if handle == nil || db == nil || r.Queue == "" || r.Attempts < 0 || r.Wait < 0 {
		return nil
	}
	runner := engine.Runner{Queue: string(r.Queue), Attempts: r.Attempts, Wait: r.Wait}
	return func(ctx context.Context) (bool, error) {
		return runner.PerformOne(ctx, db, func(work context.Context, id int64, payload []byte) error {
			var value T
			if err := jobrun.Decode(payload, &value); err != nil {
				return err
			}
			return handle(work, id, value)
		})
	}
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
	if handle == nil || db == nil || r.Queue == "" || r.Attempts < 0 || r.Wait < 0 {
		return nil
	}
	runner := engine.Runner{Queue: string(r.Queue), Attempts: r.Attempts, Wait: r.Wait}
	return func(ctx context.Context) (bool, error) {
		return runner.PerformOneTx(ctx, db, func(work context.Context, tx *sqlite.Tx, id int64, payload []byte) error {
			var value T
			if err := jobrun.Decode(payload, &value); err != nil {
				return err
			}
			return handle(work, tx, id, value)
		})
	}
}
