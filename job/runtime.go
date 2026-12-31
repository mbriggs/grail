package job

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/mbriggs/grail/record"
)

// Runtime builds a worker and its dispatcher from registered handlers. The
// database passed to Run selects PostgreSQL or SQLite. Set Scheduler for
// recurring tasks and Callbacks for batch producers. A zero Scheduler starts
// none. Worker.Queues may include additional application pollers.
type Runtime struct {
	// Name tells this runtime from others in job/admin and in events. Its processes are then
	// called "wraps worker" and so on, instead of "worker", "dispatcher" and "scheduler".
	Name       string
	Handlers   []Handler
	Queues     []string
	Callbacks  []CallbackProducer
	Supervisor Supervisor
	Worker     Worker
	Dispatcher Dispatcher
	Scheduler  Scheduler
	// ShutdownTimeout is ExecSupervisor's, for RunProcesses. Run doesn't use it.
	ShutdownTimeout time.Duration
}

// Any setting asks for a scheduler, so an invalid one is still reported.
func (s Scheduler) enabled() bool {
	return s.OnError != nil || s.TimeZone != "" || s.Static != nil || s.Producers != nil ||
		s.Interval != 0 || s.BatchSize != 0 || s.Concurrency != 0 || s.CatchUp || s.Dynamic || s.KeepRuns != 0
}

func (r *Runtime) bindWorker(db record.DB) error {
	w := &r.Worker
	w.Queues = slices.Clip(w.Queues)
	if len(r.Handlers) > 0 || len(r.Queues) > 0 {
		poll, err := Select(db, r.Queues, r.Handlers...)
		if err != nil {
			return err
		}
		w.Queues = append(w.Queues, poll)
	}
	if len(r.Callbacks) > 0 {
		poll, err := BatchCallbacks(db, r.Callbacks...)
		if err != nil {
			return err
		}
		w.Queues = append(w.Queues, poll)
	}
	// PostgreSQL finishes a batch with its last job. On SQLite a poll has to.
	if isSQLite(db) && len(w.Queues) > 0 && !r.Dispatcher.DisableBatchMaintenance {
		w.Queues = append(w.Queues, r.Dispatcher.BatchMaintenance(db))
	}
	return nil
}

func (r *Runtime) plan(db record.DB) ([]Process, error) {
	store, poolErr := processDatabase(db)
	if poolErr != nil {
		return nil, poolErr
	}
	if err := r.bindWorker(db); err != nil {
		return nil, err
	}
	prefix := ""
	if name := strings.TrimSpace(r.Name); name != "" {
		prefix = name + " "
	}
	children := []Process{r.Worker.Process(prefix + "worker"), r.Dispatcher.Process(prefix + "dispatcher")}
	if r.Scheduler.enabled() {
		children = append(children, r.Scheduler.Process(prefix+"scheduler"))
	}
	supervisor := r.Supervisor
	if _, err := supervisor.configure(bindProcesses(store.sqlite(), children)); err != nil {
		return nil, err
	}
	_, err := shutdownTimeout(r.ShutdownTimeout, children)
	return children, err
}

// Check validates registration and settings without polling or writing.
func (r Runtime) Check(db record.DB) error {
	_, err := r.plan(db)
	return err
}

// Run supervises the worker, dispatcher and optional scheduler in this process.
func (r Runtime) Run(ctx context.Context, db record.DB) error {
	children, err := r.plan(db)
	if err != nil {
		return err
	}
	return r.Supervisor.Run(ctx, db, children...)
}

// RunProcesses supervises each service in its own OS process on Unix.
// Each invocation of the command must construct the same runtime.
func (r Runtime) RunProcesses(ctx context.Context, db record.DB) error {
	children, err := r.plan(db)
	if err != nil {
		return err
	}
	return (ExecSupervisor{Supervisor: r.Supervisor, ShutdownTimeout: r.ShutdownTimeout}).Run(ctx, db, children...)
}

// Drain synchronizes schedules, performs maintenance and polls serially
// until no work is available. It does not wait for future jobs.
func (r Runtime) Drain(ctx context.Context, db record.DB) error {
	if _, err := r.plan(db); err != nil {
		return err
	}
	w := r.Worker
	if r.Scheduler.enabled() {
		if err := r.Scheduler.Sync(ctx, db); err != nil {
			return err
		}
		w.Queues = append(w.Queues, func(ctx context.Context) (bool, error) {
			n, err := r.Scheduler.Tick(ctx, db)
			return n > 0, err
		})
	}
	d := r.Dispatcher
	w.Queues = append(w.Queues, func(ctx context.Context) (bool, error) {
		n, err := d.DispatchNext(ctx, db)
		return n > 0, err
	})
	if !d.DisableConcurrencyMaintenance {
		if _, err := d.SweepBlocked(ctx, db); err != nil {
			return err
		}
	}
	if !d.DisableBatchMaintenance {
		w.Queues = append(w.Queues, d.BatchMaintenance(db))
	}
	return w.Drain(ctx)
}
