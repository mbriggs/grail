package job

import (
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

	"github.com/mbriggs/grail/internal/assert"
	"github.com/mbriggs/grail/internal/errtree"
)

// ErrRegistrationLost marks an expired heartbeat or a missing registration.
var ErrRegistrationLost = errors.New("job: process registration expired or removed")

// Process describes an independently restartable service. Service-specific
// configuration is captured once, and a fresh run starts on every replacement.
type Process struct {
	schedule    scheduleConfig
	validate    func() error
	serve       func(context.Context, processStore) error
	dispatcher  *DispatcherStatus
	sqlite      *SQLiteService
	name, kind  string
	concurrency int
}

func (w Worker) Process(name string) Process {
	return Process{name: name, kind: "worker", concurrency: max(1, w.Concurrency), validate: w.Check,
		serve: func(ctx context.Context, _ processStore) error { return w.Run(ctx) }}
}

// Supervisor runs processes in goroutines. OnError may run concurrently.
type Supervisor struct {
	OnError      func(error)
	Lifecycle    Lifecycle
	Heartbeat    time.Duration
	Timeout      time.Duration
	RestartDelay time.Duration
}

type ProcessStatus struct {
	ID                                int64
	Supervisor, Name, Kind, Hostname  string
	PID, Concurrency, Active          int
	StartedAt, HeartbeatAt, ExpiresAt time.Time
	Expired                           bool
	Dispatcher                        *DispatcherStatus `json:",omitempty"`
}

type registration struct {
	last   time.Time
	ready  func() // Set only in a supervised OS child.
	name   string
	group  string
	id     int64
	active atomic.Int32
}
type registrationKey struct{}

type scheduleConfig interface{ Check() error }
type processStore interface {
	sqlite() bool
	missing() bool
	registerGroup(context.Context, Supervisor, []Process, scheduleConfig, string, string, []*registration) error
	registerOne(context.Context, Supervisor, Process, string, string) (*registration, error)
	prune(context.Context, int) (int64, error)
	remove(context.Context, *registration) error
	renew(context.Context, *registration, time.Duration) error
	prepareChildren(context.Context, []Process, scheduleConfig) error
	reap(context.Context, string, string, int) error
}

// Check validates a PostgreSQL process group without opening a database,
// synchronizing tasks, starting hooks or polling. It cannot detect conflicts
// with dynamic tasks already registered in the database.
func (s Supervisor) Check(children ...Process) error {
	_, err := s.configure(false, children)
	return err
}

// CheckSQLite validates a group for RunSQLite. SQLiteService.Validate
// callbacks must be safe to call without starting the service.
func (s Supervisor) CheckSQLite(children ...Process) error {
	_, err := s.configure(true, children)
	return err
}

func (s *Supervisor) configure(lite bool, children []Process) (scheduleConfig, error) {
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
	return processSchedule(lite, children)
}
func processSchedule(lite bool, children []Process) (scheduleConfig, error) {
	names := map[string]bool{}
	var scheduler scheduleConfig
	var scheduled bool
	for _, p := range children {
		if strings.TrimSpace(p.name) == "" || !validText(p.name) || names[p.name] {
			return nil, fmt.Errorf("job: missing or duplicate process name %q", p.name)
		}
		if p.kind != "worker" && lite != (p.sqlite != nil) {
			return nil, fmt.Errorf("job: process %q and supervisor use different databases", p.name)
		}
		names[p.name] = true
		if err := p.validate(); err != nil {
			return nil, fmt.Errorf("job: %s %q: %w", p.kind, p.name, err)
		}
		if p.kind == "scheduler" {
			if scheduled {
				return nil, errors.New("job: expected at most one scheduler")
			}
			scheduled = true
			scheduler = p.schedule
		}
	}
	return scheduler, nil
}

func (s Supervisor) run(ctx context.Context, db processStore, children []Process) error {
	if db.missing() {
		return errors.New("job: missing supervisor database")
	}
	scheduler, err := s.configure(db.sqlite(), children)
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
	err = db.registerGroup(startup, s, children, scheduler, group, host, registrations)
	if err != nil {
		threadError(startup, "startup", Event{Err: err})
		return err
	}
	life := s.Lifecycle.start(ctx, ProcessInfo{Kind: "supervisor", Concurrency: len(children)}, s.OnError)
	defer life.exit(ctx)
	var wg sync.WaitGroup
	for i, p := range children {
		wg.Go(func() { s.supervise(ctx, db, p, group, host, registrations[i]) })
	}
	s.maintain(ctx, db)
	life.stop(ctx)
	wg.Wait()
	return nil
}

func (s Supervisor) maintain(ctx context.Context, db processStore) {
	ticker := time.NewTicker(s.Timeout)
	defer ticker.Stop()
	for ctx.Err() == nil {
		prune, cancel := context.WithTimeout(ctx, min(s.Heartbeat, 5*time.Second))
		n, err := db.prune(prune, 50)
		cancel()
		if err != nil && ctx.Err() == nil {
			threadError(operationContext(ctx), "prune", Event{Err: err})
			s.OnError(err)
		}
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
	for {
		if r != nil {
			err := s.runOnce(ctx, db, p, r)
			if err != nil && ctx.Err() == nil {
				s.OnError(err)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(s.RestartDelay):
		}
		if ctx.Err() != nil {
			return
		}
		register, cancel := context.WithTimeout(ctx, min(s.Timeout, 5*time.Second))
		next, err := s.registerOne(register, db, p, group, host)
		cancel()
		if err != nil && ctx.Err() == nil {
			threadError(operationContext(processContext(ctx, p, nil)), "register", Event{ProcessName: p.name, Err: err})
			s.OnError(err)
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
	err := p.run(child, db)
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
		s.OnError(removeErr)
	}
	observer(ctx).emit(ctx, Event{Kind: ProcessStopped, ProcessID: r.id, ProcessName: p.name, Err: errors.Join(err, removeErr)})
	return err
}

func (p Process) run(ctx context.Context, db processStore) (err error) {
	defer func() {
		if v := recover(); v != nil {
			assert.Rethrow(v)
			err = fmt.Errorf("job process panic: %v\n%s", v, debug.Stack())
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
			s.OnError(err)
			continue
		}
		r.last = started
	}
}
