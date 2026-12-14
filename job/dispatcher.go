package job

import (
	"context"
	"errors"
	"math"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Dispatcher admits due concurrency-limited jobs across all queues. Unkeyed
// jobs become eligible by timestamp. Workers may still admit their own jobs.
type Dispatcher struct {
	BatchSize                     int
	Interval                      time.Duration
	MaintenanceInterval           time.Duration
	DisableConcurrencyMaintenance bool
	DisableBatchMaintenance       bool
	OnError                       func(error)
	Lifecycle                     Lifecycle
}

// DispatcherStatus records the effective settings for a supervised dispatcher.
type DispatcherStatus struct {
	BatchSize              int
	Interval               time.Duration
	MaintenanceInterval    time.Duration
	ConcurrencyMaintenance bool
	BatchMaintenance       bool
}

func (d Dispatcher) settings() DispatcherStatus {
	s := DispatcherStatus{
		BatchSize:              d.BatchSize,
		Interval:               d.Interval,
		MaintenanceInterval:    d.MaintenanceInterval,
		ConcurrencyMaintenance: !d.DisableConcurrencyMaintenance,
		BatchMaintenance:       !d.DisableBatchMaintenance,
	}
	if s.BatchSize == 0 {
		s.BatchSize = DefaultBatchSize
	}
	if s.Interval == 0 {
		s.Interval = time.Second
	}
	if !s.ConcurrencyMaintenance && !s.BatchMaintenance {
		s.MaintenanceInterval = 0
	} else if s.MaintenanceInterval == 0 {
		s.MaintenanceInterval = 10 * time.Minute
	}
	return s
}

func (d Dispatcher) validate() error {
	if d.BatchSize < 0 || d.BatchSize > math.MaxInt32 || d.Interval < 0 || d.MaintenanceInterval < 0 {
		return errors.New("job: invalid dispatcher batch size or interval")
	}
	return nil
}

func (d Dispatcher) Process(name string) Process {
	settings := d.settings()
	return Process{name: name, kind: "dispatcher", concurrency: 1, dispatcher: &settings, validate: d.validate, serve: d.Run}
}

// DispatchNext admits one globally ordered page without executing jobs.
// The count includes jobs blocked or discarded during admission.
func (d Dispatcher) DispatchNext(ctx context.Context, db queryRow) (int, error) {
	if err := d.validate(); err != nil {
		return 0, err
	}
	size := d.settings().BatchSize
	return dispatchPage(ctx, db, "", size, "SELECT grail_jobs.dispatch_batch($1)", size)
}

// Run drains due pages without sleeping between successful admissions.
// Both maintenance sweeps share a separate timer and start immediately.
func (d Dispatcher) Run(ctx context.Context, db *pgxpool.Pool) error {
	if err := d.validate(); err != nil {
		return err
	}
	if db == nil {
		return errors.New("job: dispatcher requires a database pool")
	}
	settings := d.settings()
	d.OnError = errorHandler("dispatcher", d.OnError)
	life := d.Lifecycle.start(ctx, ProcessInfo{Kind: "dispatcher", Concurrency: 1, BatchSize: settings.BatchSize}, d.OnError)
	defer life.exit(ctx)
	defer life.stop(ctx)
	if settings.MaintenanceInterval > 0 {
		maintenance, cancel := context.WithCancel(ctx)
		stopped := make(chan struct{})
		go func() {
			defer close(stopped)
			d.maintain(maintenance, db, settings)
		}()
		defer func() { cancel(); <-stopped }()
	}
	for ctx.Err() == nil {
		n, err := d.DispatchNext(ctx, db)
		if err != nil && ctx.Err() == nil {
			d.failure(ctx, "dispatch", err)
		}
		if n > 0 && err == nil {
			continue
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(settings.Interval):
		}
	}
	return nil
}

func (d Dispatcher) maintain(ctx context.Context, db *pgxpool.Pool, s DispatcherStatus) {
	for ctx.Err() == nil {
		d.sweep(ctx, db, s)
		select {
		case <-ctx.Done():
			return
		case <-time.After(s.MaintenanceInterval):
		}
	}
}

// The maintenance goroutine is outside the supervisor's panic boundary.
// Keep running subsequent cycles even if a database callback panics.
func (d Dispatcher) sweep(ctx context.Context, db *pgxpool.Pool, s DispatcherStatus) {
	defer func() {
		if recover() != nil {
			d.failure(ctx, "maintenance", errors.New("job: panic during dispatcher maintenance"))
		}
	}()
	if s.ConcurrencyMaintenance {
		if _, err := SweepBlocked(ctx, db, s.BatchSize); err != nil && ctx.Err() == nil {
			d.failure(ctx, "sweep_blocked", err)
		}
	}
	var batches batchSweep
	for s.BatchMaintenance && ctx.Err() == nil {
		_, err := batches.page(ctx, db, s.BatchSize)
		if err != nil && ctx.Err() == nil {
			d.failure(ctx, "sweep_batches", err)
		}
		if err != nil || batches.attempted < s.BatchSize {
			return
		}
	}
}

func (d Dispatcher) failure(ctx context.Context, operation string, err error) {
	threadError(operationContext(ctx), operation, Event{Err: err})
	d.OnError(err)
}
