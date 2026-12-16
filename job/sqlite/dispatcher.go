package sqlitejob

import (
	"context"
	"database/sql"
	"errors"
	"math"
	"time"

	"github.com/mbriggs/grail/internal/jobrun"
	engine "github.com/mbriggs/grail/internal/sqlitejob"
	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/report"
)

// Dispatcher advances due schedules and expired reservations without
// consuming jobs. SQLite has one writer, so maintenance runs between pages.
type Dispatcher struct {
	Lifecycle               job.Lifecycle
	BatchSize               int
	Interval                time.Duration
	MaintenanceInterval     time.Duration
	DisableBatchMaintenance bool
	OnError                 func(error)
}

func (d Dispatcher) settings() (Dispatcher, error) {
	if d.BatchSize < 0 || d.BatchSize > math.MaxInt32 || d.Interval < 0 || d.MaintenanceInterval < 0 {
		return d, errors.New("sqlitejob: invalid dispatcher configuration")
	}
	if d.BatchSize == 0 {
		d.BatchSize = job.DefaultBatchSize
	}
	if d.Interval == 0 {
		d.Interval = time.Second
	}
	if d.MaintenanceInterval == 0 {
		d.MaintenanceInterval = 10 * time.Minute
	}
	return d, nil
}

// DispatchNext processes one global page. The count includes schedules
// that were blocked or discarded. Expired reservations are counted separately
// by SweepBlocked when run on its own.
func (d Dispatcher) DispatchNext(ctx context.Context, db *sql.DB) (int, error) {
	if db == nil {
		return 0, errors.New("sqlitejob: missing database")
	}
	settings, err := d.settings()
	if err != nil {
		return 0, err
	}
	n, _, err := dispatchPage(ctx, db, "", settings.BatchSize, false)
	return n, err
}

// DispatchNext selects schedules and waiting keys for q. An expired
// reservation goes to the highest priority waiter across the shared key.
func (q Queue[T]) DispatchNext(ctx context.Context, db *sql.DB, size int) (int, error) {
	if db == nil || q == "" || size < 1 || size > math.MaxInt32 {
		return 0, errors.New("sqlitejob: expected a queue and positive dispatch size")
	}
	n, _, err := dispatchPage(ctx, db, string(q), size, false)
	return n, err
}

// SweepBlocked promotes one waiter per expired key up to size keys.
// It leaves scheduled jobs untouched and returns the number promoted.
func SweepBlocked(ctx context.Context, db *sql.DB, size int) (int64, error) {
	if db == nil || size < 1 || size > math.MaxInt32 {
		return 0, errors.New("sqlitejob: invalid release batch size")
	}
	_, n, err := dispatchPage(ctx, db, "", size, true)
	return n, err
}

func (d Dispatcher) service() job.SQLiteService {
	d, err := d.settings()
	status := job.DispatcherStatus{BatchSize: d.BatchSize, Interval: d.Interval, MaintenanceInterval: d.MaintenanceInterval, ConcurrencyMaintenance: true, BatchMaintenance: !d.DisableBatchMaintenance}
	return job.SQLiteService{Dispatcher: &status, Validate: func() error { return err }, Loop: d.loop, Lifecycle: d.Lifecycle, OnError: d.OnError}
}

// Process runs dispatch and maintenance under a SQLite supervisor.
func (d Dispatcher) Process(name string) job.Process { return d.service().Process(name) }

// Run drains successful pages immediately. Idle polls and failed writer
// attempts wait Interval (one second by default). Batch recovery runs at
// startup and every MaintenanceInterval (ten minutes by default).
func (d Dispatcher) Run(ctx context.Context, db *sql.DB) error {
	return d.service().Run(ctx, db)
}

func (d Dispatcher) loop(ctx context.Context, db *sql.DB) error {
	notify := jobrun.ErrorHandler("dispatcher", d.OnError)
	failure := func(operation string, err error) {
		if err != nil && ctx.Err() == nil {
			report.Send(report.Scope(ctx), err, report.Options{Unhandled: true, Source: "application.solid_queue", Fields: report.Fields{"operation": operation}})
			notify(err)
		}
	}
	var next time.Time
	for ctx.Err() == nil {
		n, err := d.DispatchNext(ctx, db)
		failure("dispatch", err)
		if !d.DisableBatchMaintenance && !time.Now().Before(next) && ctx.Err() == nil {
			_, full, sweepErr := sweepPage(ctx, db, d.BatchSize)
			failure("sweep_batches", sweepErr)
			if sweepErr != nil || !full {
				next = time.Now().Add(d.MaintenanceInterval)
			} else {
				continue
			}
		}
		if n > 0 {
			continue
		}
		wait := d.Interval
		if !d.DisableBatchMaintenance {
			wait = min(wait, time.Until(next))
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(wait):
		}
	}
	return nil
}

func dispatchPage(ctx context.Context, db *sql.DB, queue string, size int, onlyBlocked bool) (int, int64, error) {
	o := observer(ctx)
	if o == nil {
		return engine.Dispatch(ctx, db, queue, size, onlyBlocked, nil)
	}
	start := time.Now()
	n, released, err := engine.Dispatch(ctx, db, queue, size, onlyBlocked, promoter(ctx))
	e := job.Event{Kind: job.DispatchScheduled, Execution: job.Execution{Queue: queue}, Count: size, Affected: int64(n), Duration: time.Since(start), Err: err}
	if onlyBlocked {
		e.Kind, e.Affected = job.ReleaseManyBlocked, released
	} else if n == 0 && (err == nil || ctx.Err() == context.Canceled && errors.Is(err, context.Canceled)) {
		return n, released, err
	}
	o(ctx, e)
	return n, released, err
}
