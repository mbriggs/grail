package job

import (
	"context"
	"os"
	"time"

	"github.com/mbriggs/grail/internal/jobrun"
	"github.com/mbriggs/grail/record"
)

// Process runs the scheduler under a supervisor, which synchronizes Static once
// before starting any service.
func (s Scheduler) Process(name string) Process {
	return Process{name: name, kind: "scheduler", concurrency: max(1, s.Concurrency), schedule: &s, validate: s.Check}
}

func (s Scheduler) bindPostgres(p Process) Process {
	// The supervisor already synchronized the tasks. A replacement must not.
	s.Static = nil
	p.serve = func(ctx context.Context, db processStore) error { return s.Run(ctx, db.(postgresProcesses).pool) }
	return p
}

func (d Dispatcher) bindPostgres(p Process) Process {
	settings := d.settings()
	p.dispatcher = &settings
	p.serve = func(ctx context.Context, db processStore) error { return d.Run(ctx, db.(postgresProcesses).pool) }
	return p
}

func (s Supervisor) register(ctx context.Context, db record.DB, p Process, group, host string) (*registration, error) {
	r := &registration{name: p.name, last: time.Now()}
	const query = `INSERT INTO grail_jobs.processes(supervisor,name,kind,hostname,pid,concurrency,expires_at,dispatcher)
 VALUES($1,$2,$3,$4,$5,$6,statement_timestamp()+$7::interval,$8) RETURNING id`
	err := record.ScanRow(ctx, db, query, []any{group, p.name, p.kind, host, os.Getpid(), p.concurrency, s.Timeout, p.dispatcher}, &r.id)
	return r, err
}

func (r *registration) renew(ctx context.Context, db record.DB, timeout time.Duration) error {
	// As with a job lease, check expiry after any row lock wait.
	tag, err := db.Exec(ctx, `WITH locked AS MATERIALIZED (
 SELECT expires_at FROM grail_jobs.processes WHERE id=$1 FOR NO KEY UPDATE
)
UPDATE grail_jobs.processes SET heartbeat_at=statement_timestamp(),
 expires_at=statement_timestamp()+$2::interval,active=$3
 WHERE id=$1 AND (SELECT expires_at>clock_timestamp() FROM locked)`, r.id, timeout, r.active.Load())
	if err == nil && tag != 1 {
		return ErrRegistrationLost
	}
	return err
}

type postgresProcesses struct{ pool record.DB }

func (db postgresProcesses) sqlite() bool { return false }

func (db postgresProcesses) missing() bool { return db.pool == nil }

func (db postgresProcesses) registerGroup(startup context.Context, s Supervisor, children []Process, scheduler *Scheduler, group, host string, registrations []*registration) error {
	return db.pool.Transaction(startup, func(tx record.Tx) error {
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

func (db postgresProcesses) registerOne(ctx context.Context, s Supervisor, p Process, group, host string) (*registration, error) {
	return s.register(ctx, db.pool, p, group, host)
}

func (db postgresProcesses) prune(ctx context.Context, n int) (int64, error) {
	return jobrun.PruneProcesses(ctx, db.pool.Exec, n)
}

func (db postgresProcesses) remove(ctx context.Context, r *registration) error {
	_, err := db.pool.Exec(ctx, "DELETE FROM grail_jobs.processes WHERE id=$1", r.id)
	return err
}

func (db postgresProcesses) renew(ctx context.Context, r *registration, d time.Duration) error {
	return r.renew(ctx, db.pool, d)
}

func (db postgresProcesses) prepareChildren(ctx context.Context, _ []Process, scheduler *Scheduler) error {
	if _, err := db.pool.Exec(ctx, "SELECT 1 FROM grail_jobs.processes LIMIT 0"); err != nil {
		return err
	}
	if scheduler != nil {
		return scheduler.Sync(ctx, db.pool)
	}
	return nil
}

func (db postgresProcesses) clear(ctx context.Context, group string) error {
	_, err := db.pool.Exec(ctx, "DELETE FROM grail_jobs.processes WHERE supervisor=$1", group)
	return err
}

func (db postgresProcesses) reap(ctx context.Context, group, name string, pid int) error {
	_, err := db.pool.Exec(ctx, "DELETE FROM grail_jobs.processes WHERE supervisor=$1 AND name=$2 AND pid=$3", group, name, pid)
	return err
}
