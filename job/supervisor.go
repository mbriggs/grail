package job

import (
	"cmp"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"runtime/debug"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/internal/assert"
	"github.com/mbriggs/grail/internal/errtree"
	"github.com/mbriggs/grail/internal/jobrun"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/report"
)

// ErrRegistrationLost marks an expired heartbeat or a missing registration.
var ErrRegistrationLost = errors.New("job: process registration expired or removed")

// Process describes an independently restartable service. Service-specific
// configuration is captured once, and a fresh run starts on every replacement.
type Process struct {
	schedule    *Scheduler
	dispatch    *Dispatcher
	validate    func() error
	serve       func(context.Context, processStore) error
	dispatcher  *jobrun.DispatcherStatus
	sqlite      *jobrun.SQLiteService
	name, kind  string
	concurrency int
	grace       time.Duration // Only a worker has one.
}

func (w Worker) Process(name string) Process {
	return Process{name: name, kind: "worker", concurrency: max(1, w.Concurrency), grace: cmp.Or(w.Grace, defaultGrace), validate: w.Check,
		serve: func(ctx context.Context, _ processStore) error { return w.Run(ctx) }}
}

// Supervisor runs processes in goroutines. OnError may run concurrently.
type Supervisor struct {
	OnError   func(error)
	Heartbeat time.Duration
	Timeout   time.Duration
	// RestartDelay is the wait before a process starts again, one second by default. It
	// doubles, up to five seconds, while the process ends soon after each start or can't
	// register.
	RestartDelay time.Duration
}

type registration struct {
	last   time.Time
	ran    time.Duration // Without registering and cleaning up.
	ready  func()        // Set only in a supervised OS child.
	name   string
	group  string
	id     int64
	active atomic.Int32
}
type registrationKey struct{}

// bindProcesses picks the engine for each service once the database is known.
// It leaves the caller's processes unbound.
func bindProcesses(lite bool, children []Process) []Process {
	bound := make([]Process, len(children))
	for i, p := range children {
		switch {
		case p.dispatch != nil && lite:
			p = p.bindSQLite(p.dispatch.sqliteService())
		case p.schedule != nil && lite:
			p = p.bindSQLite(p.schedule.sqliteService())
		case p.dispatch != nil:
			p = p.dispatch.bindPostgres(p)
		case p.schedule != nil:
			p = p.schedule.bindPostgres(p)
		}
		bound[i] = p
	}
	return bound
}

type processStore interface {
	sqlite() bool
	missing() bool
	registerGroup(context.Context, Supervisor, []Process, *Scheduler, string, string, []*registration) error
	registerOne(context.Context, Supervisor, Process, string, string) (*registration, error)
	prune(context.Context, int) (int64, error)
	remove(context.Context, *registration) error
	renew(context.Context, *registration, time.Duration) error
	prepareChildren(context.Context, []Process, *Scheduler) error
	reap(context.Context, string, string, int) error
	clear(ctx context.Context, group string) error
}

// Run registers the entire group before starting any child. The pool
// determines the dialect. Cancellation drains all children.
func (s Supervisor) Run(ctx context.Context, db record.DB, children ...Process) error {
	store, err := processDatabase(db)
	if err != nil {
		return err
	}
	return s.run(ctx, store, children)
}

func processDatabase(db record.DB) (processStore, error) {
	if !nilHandle(db) && db.Dialect() == arel.SQLite {
		pool, err := sqlitePool(db)
		if err != nil {
			return nil, err
		}
		return sqliteProcesses{pool}, nil
	}
	if err := checkPool(db); err != nil {
		return nil, err
	}
	return postgresProcesses{db}, nil
}

// Check validates the group without opening a database or synchronizing tasks.
// Run also rejects settings the database's engine does not support.
func (s Supervisor) Check(children ...Process) error {
	_, err := s.configure(children)
	return err
}

func (s *Supervisor) configure(children []Process) (*Scheduler, error) {
	if s.Heartbeat == 0 {
		s.Heartbeat = time.Minute
	}
	if s.Timeout == 0 {
		s.Timeout = 5 * time.Minute
	}
	if s.RestartDelay == 0 {
		s.RestartDelay = time.Second
	}
	if len(children) == 0 {
		return nil, errors.New("job: no processes configured")
	}
	if s.Heartbeat < time.Millisecond || s.Timeout <= s.Heartbeat || s.RestartDelay < 0 {
		return nil, errors.New("job: invalid supervisor configuration")
	}
	s.OnError = errorHandler("supervisor", s.OnError)
	return processSchedule(children)
}

func processSchedule(children []Process) (*Scheduler, error) {
	names := map[string]bool{}
	var scheduler *Scheduler
	for _, p := range children {
		if strings.TrimSpace(p.name) == "" || !validText(p.name) || names[p.name] {
			return nil, fmt.Errorf("job: missing or duplicate process name %q", p.name)
		}
		names[p.name] = true
		if err := p.validate(); err != nil {
			return nil, fmt.Errorf("job: %s %q: %w", p.kind, p.name, err)
		}
		if p.kind == "scheduler" {
			if scheduler != nil {
				return nil, errors.New("job: expected at most one scheduler")
			}
			scheduler = p.schedule
		}
	}
	return scheduler, nil
}

func (s Supervisor) run(ctx context.Context, db processStore, children []Process) error {
	if db.missing() {
		return errors.New("job: missing supervisor database")
	}
	children = bindProcesses(db.sqlite(), children)
	scheduler, err := s.configure(children)
	if err != nil {
		return err
	}
	host, err := os.Hostname()
	if err != nil {
		return err
	}
	group := rand.Text()
	registrations := make([]*registration, len(children))
	startup := operationContext(ctx)
	err = limitStartup(startup, db, limitsFor(ctx).app, func(ctx context.Context) error {
		return db.registerGroup(ctx, s, children, scheduler, group, host, registrations)
	})
	if err != nil {
		threadError(startup, "startup", Event{Err: err})
		return err
	}
	var wg sync.WaitGroup
	for i, p := range children {
		wg.Go(func() { s.supervise(ctx, db, p, group, host, registrations[i]) })
	}
	s.maintain(ctx, db)
	wg.Wait()
	return nil
}

func limitStartup(ctx context.Context, db processStore, after time.Duration, start func(context.Context) error) error {
	if db.sqlite() {
		return start(ctx)
	}
	return limitCall(ctx, after, start)
}

func (s Supervisor) maintain(ctx context.Context, db processStore) {
	ticker := time.NewTicker(s.Timeout)
	defer ticker.Stop()
	for ctx.Err() == nil {
		var n int64
		err := serve(ctx, 0, func(ctx context.Context) (err error) {
			ctx, cancel := context.WithTimeout(ctx, min(s.Heartbeat, 5*time.Second))
			defer cancel()
			n, err = db.prune(ctx, 50)
			return err
		}, func(err error) {
			threadError(operationContext(ctx), "prune", Event{Err: err})
			s.OnError(reported(ctx, err))
		})
		if err == nil && n == 50 {
			continue
		}
		select {
		case <-ctx.Done():
		case <-ticker.C:
		}
	}
}

func (s Supervisor) registerOne(ctx context.Context, db processStore, p Process, group, host string) (*registration, error) {
	return db.registerOne(ctx, s, p, group, host)
}

func (s Supervisor) supervise(ctx context.Context, db processStore, p Process, group, host string, r *registration) {
	var ends retries
	for {
		ranAWhile := false
		if r != nil {
			err := s.runOnce(ctx, db, p, r)
			ranAWhile = r.ran >= maxBackoff
			if err != nil && ctx.Err() == nil {
				s.OnError(err)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(ends.restart(ranAWhile, s.RestartDelay)):
		}
		if ctx.Err() != nil {
			return
		}
		register, cancel := context.WithTimeout(ctx, min(s.Timeout, 5*time.Second))
		next, err := s.registerOne(register, db, p, group, host)
		cancel()
		if err != nil && ctx.Err() == nil {
			threadError(operationContext(processContext(ctx, p, nil)), "register", Event{ProcessName: p.name, Err: err})
			s.OnError(reported(ctx, err))
		}
		r = nil
		if err == nil {
			r = next
		}
	}
}

func (s Supervisor) runOnce(ctx context.Context, db processStore, p Process, r *registration) error {
	ctx = processContext(ctx, p, r)
	child, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	// Continue heartbeats during a graceful drain. Never start a replacement
	// until the old worker and its heartbeat have both returned.
	monitor, done := context.WithCancel(context.WithoutCancel(ctx))
	stopped := make(chan error, 1)
	go func() {
		err := s.monitor(monitor, db, r)
		if err != nil {
			stop(err)
		}
		stopped <- err
	}()
	observer(ctx).emit(ctx, Event{Kind: ProcessRegistered, ProcessID: r.id, ProcessName: p.name})
	if r.ready != nil && child.Err() == nil {
		r.ready()
	}
	started := time.Now()
	err := p.run(child, db)
	r.ran = time.Since(started)
	done()
	heartbeatErr := <-stopped
	if child.Err() != nil && errtree.Only(err, child.Err()) {
		err = nil
	}
	if heartbeatErr != nil {
		threadError(operationContext(ctx), "heartbeat", Event{ProcessName: p.name, Err: heartbeatErr})
		err = errors.Join(heartbeatErr, err)
	}
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), min(5*time.Second, s.Timeout))
	defer cancel()
	removeErr := db.remove(cleanup, r)
	if removeErr != nil {
		threadError(operationContext(context.WithoutCancel(ctx)), "deregister", Event{ProcessName: p.name, Err: removeErr})
		s.OnError(reported(ctx, removeErr))
	}
	observer(ctx).emit(ctx, Event{Kind: ProcessStopped, ProcessID: r.id, ProcessName: p.name, Err: errors.Join(err, removeErr)})
	return err
}

func (p Process) run(ctx context.Context, db processStore) (err error) {
	defer func() {
		if v := recover(); v != nil {
			assert.Rethrow(v)
			err = fmt.Errorf("job process panic: %w", &report.Panic{Value: v, Stack: debug.Stack()})
			threadError(operationContext(ctx), "process", Event{ProcessName: p.name, Err: err})
		}
	}()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return p.serve(ctx, db)
}

func (s Supervisor) monitor(ctx context.Context, db processStore, r *registration) error {
	ticker := time.NewTicker(s.Heartbeat)
	defer ticker.Stop()
	for {
		deadline := r.last.Add(s.Timeout)
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(time.Until(deadline)):
			return ErrRegistrationLost
		case <-ticker.C:
		}
		started := time.Now()
		if !started.Before(deadline) {
			return ErrRegistrationLost
		}
		beat, cancel := context.WithTimeout(ctx, min(s.Heartbeat, time.Until(deadline)))
		err := db.renew(beat, r, s.Timeout)
		cancel()
		if errors.Is(err, ErrRegistrationLost) {
			return err
		}
		if ctx.Err() != nil {
			return nil
		}
		if err != nil {
			if !time.Now().Before(deadline) {
				return errors.Join(ErrRegistrationLost, err)
			}
			threadError(operationContext(ctx), "heartbeat", Event{Err: err})
			s.OnError(reported(ctx, err))
			continue
		}
		r.last = started
	}
}
