//go:build !grail_sqlite

package job

import (
	"context"
	"errors"
	"os"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/mbriggs/grail/record"
)

func (s Scheduler) Process(name string) Process {
	config := s
	s.Static = nil
	return Process{name: name, kind: "scheduler", concurrency: max(1, s.Concurrency), schedule: &config,
		validate: config.Check,
		serve:    func(ctx context.Context, db processStore) error { return s.Run(ctx, db.(postgresProcesses).pool) }}
}

// Processes returns a database-time snapshot. Active counts attempts in progress
// at the last heartbeat. Expired registrations remain visible until pruned.
func Processes(ctx context.Context, db record.DB) ([]ProcessStatus, error) {
	rows, err := db.Query(ctx, `SELECT id,supervisor,name,kind,hostname,pid,concurrency,active,
 started_at,heartbeat_at,expires_at,expires_at<=statement_timestamp(),to_jsonb(p)->'dispatcher' FROM grail_jobs.processes p ORDER BY id`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (ProcessStatus, error) {
		var p ProcessStatus
		scanErr := row.Scan(&p.ID, &p.Supervisor, &p.Name, &p.Kind, &p.Hostname, &p.PID, &p.Concurrency, &p.Active,
			&p.StartedAt, &p.HeartbeatAt, &p.ExpiresAt, &p.Expired, &p.Dispatcher)
		return p, scanErr
	})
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

// Run validates and registers the entire group before launching any child.
// Cancellation stops new work and waits for all children to drain.
func (s Supervisor) Run(ctx context.Context, db *pgxpool.Pool, children ...Process) error {
	return s.run(ctx, postgresProcesses{db}, children)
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

type postgresProcesses struct{ pool *pgxpool.Pool }

func (db postgresProcesses) sqlite() bool { return false }

func (db postgresProcesses) missing() bool { return db.pool == nil }

func (db postgresProcesses) registerGroup(startup context.Context, s Supervisor, children []Process, scheduler scheduleConfig, group, host string, registrations []*registration) error {
	return pgx.BeginFunc(startup, db.pool, func(tx pgx.Tx) error {
		if scheduler != nil {
			if err := scheduler.(*Scheduler).Sync(startup, tx); err != nil {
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
	return PruneProcesses(ctx, db.pool, n)
}

func (db postgresProcesses) remove(ctx context.Context, r *registration) error {
	_, err := db.pool.Exec(ctx, "DELETE FROM grail_jobs.processes WHERE id=$1", r.id)
	return err
}

func (db postgresProcesses) renew(ctx context.Context, r *registration, d time.Duration) error {
	return r.renew(ctx, db.pool, d)
}

func (db postgresProcesses) prepareChildren(ctx context.Context, _ []Process, scheduler scheduleConfig) error {
	if _, err := db.pool.Exec(ctx, "SELECT 1 FROM grail_jobs.processes LIMIT 0"); err != nil {
		return err
	}
	if scheduler != nil {
		return scheduler.(*Scheduler).Sync(ctx, db.pool)
	}
	return nil
}

func (db postgresProcesses) reap(ctx context.Context, group, name string, pid int) error {
	_, err := db.pool.Exec(ctx, "DELETE FROM grail_jobs.processes WHERE supervisor=$1 AND name=$2 AND pid=$3", group, name, pid)
	return err
}
