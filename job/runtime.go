package job

import (
	"context"
	"errors"
	"slices"

	"github.com/mbriggs/grail/record"
)

// Runtime builds a worker and its dispatcher from registered handlers.
// Configure Scheduler for recurring tasks and Callbacks for batch producers.
// Worker.Queues may include additional application pollers.
type Runtime struct {
	Dispatcher interface {
		Process(string) Process
		DispatchNext(context.Context, record.DB) (int, error)
		SweepBlocked(context.Context, record.DB) (int64, error)
		BatchMaintenance(record.DB) Poll
	}
	Scheduler interface {
		Process(string) Process
		Sync(context.Context, record.DB) error
		Tick(context.Context, record.DB) (int, error)
	}
	Handlers   []Handler
	Queues     []string
	Callbacks  []CallbackProducer
	Supervisor Supervisor
	Worker     Worker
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
	return nil
}

func (r *Runtime) plan(db record.DB) ([]Process, error) {
	store, poolErr := processDatabase(db)
	if poolErr != nil {
		return nil, poolErr
	}
	if r.Dispatcher == nil {
		r.Dispatcher = Dispatcher{}
	}
	if nilHandle(r.Dispatcher) || r.Scheduler != nil && nilHandle(r.Scheduler) {
		return nil, errors.New("job: nil runtime service")
	}
	if err := r.bindWorker(db); err != nil {
		return nil, err
	}
	dispatcher := r.Dispatcher.Process("dispatcher")
	if dispatcher.kind != "dispatcher" || dispatcher.dispatcher == nil {
		return nil, errors.New("job: missing runtime dispatcher")
	}
	children := []Process{r.Worker.Process("worker"), dispatcher}
	if r.Scheduler != nil {
		scheduler := r.Scheduler.Process("scheduler")
		if scheduler.kind != "scheduler" {
			return nil, errors.New("job: missing runtime scheduler")
		}
		children = append(children, scheduler)
	}
	supervisor := r.Supervisor
	_, err := supervisor.configure(store.sqlite(), children)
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
	return (ExecSupervisor{Supervisor: r.Supervisor}).Run(ctx, db, children...)
}

// Drain synchronizes schedules, performs maintenance and polls serially
// until no work is available. It does not wait for future jobs.
func (r Runtime) Drain(ctx context.Context, db record.DB) error {
	children, err := r.plan(db)
	if err != nil {
		return err
	}
	w := r.Worker
	if r.Scheduler != nil {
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
	settings := children[1].dispatcher
	if settings.ConcurrencyMaintenance {
		if _, err := d.SweepBlocked(ctx, db); err != nil {
			return err
		}
	}
	if settings.BatchMaintenance {
		w.Queues = append(w.Queues, d.BatchMaintenance(db))
	}
	return w.Drain(ctx)
}
