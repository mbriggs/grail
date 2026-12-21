package sqlitejob

import (
	"context"
	"slices"

	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/record"
)

// Runtime builds a worker and its dispatcher from registered handlers.
// Configure Scheduler for recurring tasks and Callbacks for batch producers.
// Worker.Queues may include additional application pollers.
type Runtime struct {
	Handlers   []Handler
	Queues     []string
	Callbacks  []CallbackProducer
	Supervisor job.Supervisor
	Worker     job.Worker
	Dispatcher Dispatcher
	Scheduler  Scheduler
}

// Bind the SQLite pollers and leave service startup and maintenance to job.
func (r Runtime) bind(db record.DB) (job.Runtime, error) {
	runtime := job.Runtime{Worker: r.Worker, Supervisor: r.Supervisor, Dispatcher: r.Dispatcher}
	if r.Scheduler.Static != nil || r.Scheduler.Dynamic || len(r.Scheduler.Producers) > 0 {
		runtime.Scheduler = r.Scheduler
	} else if err := r.Scheduler.Check(); err != nil {
		return job.Runtime{}, err
	}
	w := &runtime.Worker
	w.Queues = slices.Clip(w.Queues)
	if len(r.Handlers) > 0 || len(r.Queues) > 0 {
		poll, err := Select(db, r.Queues, r.Handlers...)
		if err != nil {
			return job.Runtime{}, err
		}
		w.Queues = append(w.Queues, poll)
	}
	if len(r.Callbacks) > 0 {
		poll, err := BatchCallbacks(db, r.Callbacks...)
		if err != nil {
			return job.Runtime{}, err
		}
		w.Queues = append(w.Queues, poll)
	}
	return runtime, nil
}

// Check validates registration and settings without polling or writing.
func (r Runtime) Check(db record.DB) error {
	runtime, err := r.bind(db)
	if err != nil {
		return err
	}
	return runtime.Check(db)
}

func (r Runtime) start(ctx context.Context, db record.DB, run func(job.Runtime, context.Context, record.DB) error) error {
	runtime, err := r.bind(db)
	if err != nil {
		return err
	}
	return run(runtime, ctx, db)
}

// Run supervises the worker, dispatcher and optional scheduler in this process.
func (r Runtime) Run(ctx context.Context, db record.DB) error {
	return r.start(ctx, db, job.Runtime.Run)
}

// RunProcesses supervises each service in its own OS process on Unix.
func (r Runtime) RunProcesses(ctx context.Context, db record.DB) error {
	return r.start(ctx, db, job.Runtime.RunProcesses)
}

// Drain synchronizes schedules, performs maintenance and drains available jobs.
func (r Runtime) Drain(ctx context.Context, db record.DB) error {
	return r.start(ctx, db, job.Runtime.Drain)
}
