package job

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"runtime/debug"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/mbriggs/grail/record"
)

// ErrRegistrationLost marks an expired heartbeat or a missing registration.
var ErrRegistrationLost = errors.New("job: process registration expired or removed")

// Process describes an independently restartable service. Service-specific
// configuration is captured once, and a fresh run starts on every replacement.
type Process struct {
	name, kind  string
	concurrency int
	validate    func() error
	serve       func(context.Context, *pgxpool.Pool) error
	scheduler   *Scheduler // Static tasks are synchronized with group registration.
	dispatcher  *DispatcherStatus
	sqlite      *SQLiteService
}

func (w Worker) Process(name string) Process {
	return Process{name: name, kind: "worker", concurrency: max(1, w.Concurrency), validate: w.Check,
		serve: func(ctx context.Context, _ *pgxpool.Pool) error { return w.Run(ctx) }}
}

func (s Scheduler) Process(name string) Process {
	config := s
	s.Static = nil
	return Process{name: name, kind: "scheduler", concurrency: max(1, s.Concurrency), scheduler: &config,
		validate: config.Check,
		serve:    func(ctx context.Context, db *pgxpool.Pool) error { return s.Run(ctx, db) }}
}

// Supervisor runs processes in goroutines. OnError may run concurrently.
type Supervisor struct {
	Heartbeat    time.Duration
	Timeout      time.Duration
	RestartDelay time.Duration
	OnError      func(error)
	Lifecycle    Lifecycle
}

type ProcessStatus struct {
	ID                                int64
	Supervisor, Name, Kind, Hostname  string
	PID, Concurrency, Active          int
	StartedAt, HeartbeatAt, ExpiresAt time.Time
	Expired                           bool
	Dispatcher                        *DispatcherStatus `json:",omitempty"`
}

// Processes returns a database-time snapshot. Active counts attempts in progress
// at the last heartbeat. Expired registrations remain visible until pruned.
func Processes(ctx context.Context, db record.DB) ([]ProcessStatus, error) {
	rows, err := db.Query(ctx, `SELECT id,supervisor,name,kind,hostname,pid,concurrency,active,
 started_at,heartbeat_at,expires_at,expires_at<=statement_timestamp(),to_jsonb(p)->'dispatcher' FROM grail_jobs.processes p ORDER BY id`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[ProcessStatus])
}

// PruneProcesses removes one page of stale registrations. Claims are fenced
// separately by their own tokens and deadlines.
func PruneProcesses(ctx context.Context, db record.Execer, size int) (int64, error) {
	if size <= 0 {
		return 0, errors.New("job: expected a positive prune size")
	}
	tag, err := db.Exec(ctx, `DELETE FROM grail_jobs.processes WHERE id IN (
 SELECT id FROM grail_jobs.processes WHERE expires_at<=statement_timestamp()
 ORDER BY expires_at,id LIMIT $1 FOR UPDATE SKIP LOCKED)`, size)
	n := tag.RowsAffected()
	observer(ctx).emit(ctx, Event{Kind: ProcessesPruned, Affected: n, Err: err})
	return n, err
}

type registration struct {
	name   string
	group  string
	id     int64
	last   time.Time
	active atomic.Int32
	ready  func() // Set only in a supervised OS child.
}
type registrationKey struct{}

func (s Supervisor) register(ctx context.Context, db queryRow, p Process, group, host string) (*registration, error) {
	r := &registration{name: p.name, last: time.Now()}
	// Worker-only installations can migrate independently of dispatcher rollout.
	const insert = `INSERT INTO grail_jobs.processes(supervisor,name,kind,hostname,pid,concurrency,expires_at`
	const values = `) VALUES($1,$2,$3,$4,$5,$6,statement_timestamp()+$7::interval`
	args := []any{group, p.name, p.kind, host, os.Getpid(), p.concurrency, s.Timeout}
	query := insert + values + ") RETURNING id"
	if p.dispatcher != nil {
		query = insert + ",dispatcher" + values + ",$8) RETURNING id"
		args = append(args, p.dispatcher)
	}
	err := db.QueryRow(ctx, query, args...).Scan(&r.id)
	return r, err
}

type processStore struct {
	pg   *pgxpool.Pool
	lite *sql.DB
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

func (s *Supervisor) configure(lite bool, children []Process) (*Scheduler, error) {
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
	names := map[string]bool{}
	var scheduler *Scheduler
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
			scheduler = p.scheduler
		}
	}
	return scheduler, nil
}

// Run validates and registers the entire group before launching any child.
// Cancellation stops new work and waits for all children to drain.
func (s Supervisor) Run(ctx context.Context, db *pgxpool.Pool, children ...Process) error {
	return s.run(ctx, processStore{pg: db}, children)
}

func (s Supervisor) run(ctx context.Context, db processStore, children []Process) error {
	if db.pg == nil && db.lite == nil {
		return errors.New("job: missing supervisor database")
	}
	scheduler, err := s.configure(db.lite != nil, children)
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
	if db.lite != nil {
		err = s.registerSQLiteGroup(startup, db.lite, children, group, host, registrations)
	} else {
		err = pgx.BeginFunc(startup, db.pg, func(tx pgx.Tx) error {
			if scheduler != nil {
				if err := scheduler.Sync(startup, tx); err != nil {
					return err
				}
			}
			for i, p := range children {
				r, err := s.register(startup, tx, p, group, host)
				if err != nil {
					return err
				}
				registrations[i] = r
			}
			return nil
		})
	}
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
		var n int64
		var err error
		if db.lite != nil {
			n, err = PruneSQLiteProcesses(prune, db.lite, 50)
		} else {
			n, err = PruneProcesses(prune, db.pg, 50)
		}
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
	if db.lite != nil {
		return s.registerSQLite(ctx, db.lite, p, group, host)
	}
	return s.register(ctx, db.pg, p, group, host)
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
	if child.Err() != nil && wrappedOnly(err, child.Err()) {
		err = nil
	}
	if heartbeatErr != nil {
		threadError(operationContext(ctx), "heartbeat", Event{ProcessName: p.name, Err: heartbeatErr})
		err = errors.Join(heartbeatErr, err)
	}
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), min(5*time.Second, s.Timeout))
	defer cancel()
	var removeErr error
	if db.lite != nil {
		_, removeErr = db.lite.ExecContext(cleanup, "DELETE FROM grail_jobs_processes WHERE id=? AND supervisor=?", r.id, r.group)
	} else {
		_, removeErr = db.pg.Exec(cleanup, "DELETE FROM grail_jobs.processes WHERE id=$1", r.id)
	}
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
			err = fmt.Errorf("job process panic: %v\n%s", v, debug.Stack())
			threadError(operationContext(ctx), "process", Event{ProcessName: p.name, Err: err})
		}
	}()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if p.sqlite != nil {
		return p.sqlite.loop(ctx, db.lite)
	}
	return p.serve(ctx, db.pg)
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
		var err error
		if db.lite != nil {
			err = r.renewSQLite(beat, db.lite, s.Timeout)
		} else {
			err = r.renew(beat, db.pg, s.Timeout)
		}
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

func (r *registration) renew(ctx context.Context, db record.Execer, timeout time.Duration) error {
	// As with a job lease, check expiry after any row lock wait.
	tag, err := db.Exec(ctx, `WITH locked AS MATERIALIZED (
 SELECT expires_at FROM grail_jobs.processes WHERE id=$1 FOR NO KEY UPDATE
)
UPDATE grail_jobs.processes SET heartbeat_at=statement_timestamp(),
 expires_at=statement_timestamp()+$2::interval,active=$3
 WHERE id=$1 AND (SELECT expires_at>clock_timestamp() FROM locked)`, r.id, timeout, r.active.Load())
	if err == nil && tag.RowsAffected() != 1 {
		return ErrRegistrationLost
	}
	return err
}
