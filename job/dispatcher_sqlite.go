package job

import (
	"context"
	"database/sql"
	"errors"
	"math"
	"time"

	"github.com/mbriggs/grail/internal/assert"
	"github.com/mbriggs/grail/internal/jobrun"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/sqlite"
)

func (d Dispatcher) sqliteSettings() (Dispatcher, error) {
	if err := d.validate(); err != nil {
		return d, err
	}
	if d.DisableConcurrencyMaintenance {
		return d, errors.New("job: SQLite recovers reservations while dispatching and does not support DisableConcurrencyMaintenance")
	}
	if d.BatchSize == 0 {
		d.BatchSize = DefaultBatchSize
	}
	if d.Interval == 0 {
		d.Interval = time.Second
	}
	if d.MaintenanceInterval == 0 {
		d.MaintenanceInterval = 10 * time.Minute
	}
	assert.That(d.BatchSize > 0 && d.Interval > 0 && d.MaintenanceInterval > 0, "job: invalid normalized dispatch settings")
	return d, nil
}

// DispatchNext processes one global page. The count includes schedules
// that were blocked or discarded. Expired reservations are counted separately
// by SweepBlocked when run on its own.
func (d Dispatcher) sqliteDispatchNext(ctx context.Context, handle record.DB) (int, error) {
	db, poolErr := sqlite.UnwrapPool(handle)
	if poolErr != nil {
		return 0, poolErr
	}
	settings, err := d.sqliteSettings()
	if err != nil {
		return 0, err
	}
	n, _, err := sqliteDispatchPage(ctx, db, "", settings.BatchSize, false)
	return n, err
}

// DispatchNext selects schedules and waiting keys for q. An expired
// reservation goes to the highest priority waiter across the shared key.
func (q Queue[T]) sqliteDispatchNext(ctx context.Context, handle record.DB, size int) (int, error) {
	db, poolErr := sqlite.UnwrapPool(handle)
	if poolErr != nil {
		return 0, poolErr
	}
	if q == "" || size < 1 || size > math.MaxInt32 {
		return 0, errors.New("job: expected a queue and positive dispatch size")
	}
	n, _, err := sqliteDispatchPage(ctx, db, string(q), size, false)
	return n, err
}

// SweepBlocked promotes one waiter per expired key up to size keys.
// It leaves scheduled jobs untouched and returns the number promoted.
func (d Dispatcher) sqliteSweepBlocked(ctx context.Context, handle record.DB) (int64, error) {
	db, poolErr := sqlite.UnwrapPool(handle)
	if poolErr != nil {
		return 0, poolErr
	}
	settings, checkErr := d.sqliteSettings()
	if checkErr != nil {
		return 0, checkErr
	}
	size := settings.BatchSize
	_, n, err := sqliteDispatchPage(ctx, db, "", size, true)
	return n, err
}

func (d Dispatcher) sqliteService() jobrun.SQLiteService {
	d, err := d.sqliteSettings()
	status := jobrun.DispatcherStatus{BatchSize: d.BatchSize, Interval: d.Interval, MaintenanceInterval: d.MaintenanceInterval, ConcurrencyMaintenance: true, BatchMaintenance: !d.DisableBatchMaintenance}
	return jobrun.SQLiteService{Dispatcher: &status, Validate: func() error { return err }, Loop: d.sqliteLoop}
}

// Run drains successful pages immediately. Idle polls and failed writer
// attempts wait Interval (one second by default). Batch recovery runs at
// startup and every MaintenanceInterval (ten minutes by default).
func (d Dispatcher) sqliteRun(ctx context.Context, handle record.DB) error {
	db, poolErr := sqlite.UnwrapPool(handle)
	if poolErr != nil {
		return poolErr
	}
	return d.sqliteService().Run(ctx, db)
}

func (d Dispatcher) sqliteLoop(ctx context.Context, db *sql.DB) error {
	notify := jobrun.ErrorHandler("dispatcher", d.OnError)
	var next time.Time
	var failures retries
	for ctx.Err() == nil {
		var n int
		err := serve(ctx, 0, func(ctx context.Context) (err error) {
			n, err = d.sqliteDispatchNext(ctx, sqlite.Wrap(db))
			return err
		}, func(err error) { sqliteServiceError(ctx, "dispatch", err, notify) })
		wait := failures.wait(err != nil, d.Interval)
		if err != nil {
			sleep(ctx, wait)
			continue
		}
		if !d.DisableBatchMaintenance && !time.Now().Before(next) && ctx.Err() == nil {
			var full bool
			sweepErr := serve(ctx, 0, func(ctx context.Context) (err error) {
				_, full, err = sweepSQLiteBatches(ctx, db, d.BatchSize)
				return err
			}, func(err error) { sqliteServiceError(ctx, "sweep_batches", err, notify) })
			if sweepErr != nil || !full {
				next = time.Now().Add(d.MaintenanceInterval)
			} else {
				continue
			}
		}
		if n > 0 {
			continue
		}
		if !d.DisableBatchMaintenance {
			wait = min(wait, time.Until(next))
		}
		sleep(ctx, wait)
	}
	return nil
}

func sqliteDispatchPage(ctx context.Context, db *sql.DB, queue string, size int, onlyBlocked bool) (int, int64, error) {
	o := observer(ctx)
	if o == nil {
		return sqliteDispatchClaims(ctx, db, queue, size, onlyBlocked, nil)
	}
	start := time.Now()
	n, released, err := sqliteDispatchClaims(ctx, db, queue, size, onlyBlocked, sqlitePromoter(ctx))
	e := Event{Kind: DispatchScheduled, Execution: Execution{Queue: queue}, Count: size, Affected: int64(n), Duration: time.Since(start), Err: err}
	if onlyBlocked {
		e.Kind, e.Affected = ReleaseManyBlocked, released
	} else if n == 0 && (err == nil || ctx.Err() == context.Canceled && errors.Is(err, context.Canceled)) {
		return n, released, err
	}
	o(ctx, e)
	return n, released, err
}
