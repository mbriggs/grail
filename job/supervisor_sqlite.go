package job

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"time"

	"github.com/mbriggs/grail/internal/jobrun"
)

// RunSQLite registers a group of Worker.Process values in a SQLite job
// database. It uses the same drain and restart policy as Run. Worker polls
// capture their own database handles.
func (s Supervisor) RunSQLite(ctx context.Context, db *sql.DB, workers ...Process) error {
	return s.run(ctx, processStore{lite: db}, workers)
}

// SQLiteProcesses lists active and expired registrations at database time.
func SQLiteProcesses(ctx context.Context, db *sql.DB) ([]ProcessStatus, error) {
	rows, err := db.QueryContext(ctx, `SELECT id,supervisor,name,kind,hostname,pid,concurrency,active,
 started_at,heartbeat_at,expires_at,expires_at<=`+jobrun.SQLiteNow+` FROM grail_jobs_processes ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ProcessStatus{}
	for rows.Next() {
		var p ProcessStatus
		var started, beat, expires int64
		if err := rows.Scan(&p.ID, &p.Supervisor, &p.Name, &p.Kind, &p.Hostname, &p.PID, &p.Concurrency, &p.Active, &started, &beat, &expires, &p.Expired); err != nil {
			return nil, err
		}
		p.StartedAt = time.UnixMilli(started).UTC()
		p.HeartbeatAt = time.UnixMilli(beat).UTC()
		p.ExpiresAt = time.UnixMilli(expires).UTC()
		out = append(out, p)
	}
	return out, rows.Err()
}

// PruneSQLiteProcesses removes at most size expired registrations.
// It never changes a job's token or lease.
func PruneSQLiteProcesses(ctx context.Context, db *sql.DB, size int) (int64, error) {
	if size <= 0 {
		return 0, errors.New("job: expected a positive prune size")
	}
	result, err := db.ExecContext(ctx, `DELETE FROM grail_jobs_processes WHERE id IN (
 SELECT id FROM grail_jobs_processes WHERE expires_at<=`+jobrun.SQLiteNow+` ORDER BY expires_at,id LIMIT ?)`, size)
	var n int64
	if err == nil {
		n, err = result.RowsAffected()
	}
	observer(ctx).emit(ctx, Event{Kind: ProcessesPruned, Affected: n, Err: err})
	return n, err
}

func (s Supervisor) registerSQLiteGroup(ctx context.Context, db *sql.DB, workers []Process, group, host string, registrations []*registration) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for i, p := range workers {
		registrations[i], err = s.registerSQLite(ctx, tx, p, group, host)
		if err != nil {
			return err
		}
	}
	return tx.Commit()
}

type processWriter interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}

func (s Supervisor) registerSQLite(ctx context.Context, db processWriter, p Process, group, host string) (*registration, error) {
	r := &registration{name: p.name, group: group, last: time.Now()}
	result, err := db.ExecContext(ctx, `INSERT INTO grail_jobs_processes
 (supervisor,name,kind,hostname,pid,concurrency,started_at,heartbeat_at,expires_at)
 SELECT ?,?,?,?,?,?,stamp,stamp,stamp+? FROM (SELECT `+jobrun.SQLiteNow+` AS stamp)`, group, p.name, p.kind, host, os.Getpid(), p.concurrency, s.Timeout.Milliseconds())
	if err != nil {
		return nil, err
	}
	r.id, err = result.LastInsertId()
	return r, err
}

func (r *registration) renewSQLite(ctx context.Context, db *sql.DB, timeout time.Duration) error {
	const now = jobrun.SQLiteNow
	result, err := db.ExecContext(ctx, `UPDATE grail_jobs_processes SET heartbeat_at=`+now+`,
 expires_at=`+now+`+?,active=? WHERE id=? AND supervisor=? AND expires_at>`+now, timeout.Milliseconds(), r.active.Load(), r.id, r.group)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err == nil && n != 1 {
		return ErrRegistrationLost
	}
	return err
}
