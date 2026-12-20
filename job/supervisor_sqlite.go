package job

import (
	"context"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"os"
	"time"

	"github.com/mbriggs/grail/internal/errtree"
	"github.com/mbriggs/grail/internal/jobrun"
	"github.com/mbriggs/grail/internal/wirejson"
)

// SQLiteService connects a SQLite scheduler or dispatcher to Supervisor.
// Applications normally use Process on sqlitejob.Scheduler or sqlitejob.Dispatcher.
// Sync runs inside the startup transaction. Return an error to cancel
// registration and leave commit or rollback to the supervisor. Loop runs on
// every start, including replacements. A nil Dispatcher selects scheduling.
type SQLiteService struct {
	Sync       func(context.Context, *sql.Tx) error
	Dispatcher *DispatcherStatus
	Loop       func(context.Context, *sql.DB) error
	Validate   func() error
	OnError    func(error)
	Lifecycle  Lifecycle
}

func (s SQLiteService) kind() string {
	if s.Dispatcher != nil {
		return "dispatcher"
	}
	return "scheduler"
}

func (s SQLiteService) validate() error {
	if s.Sync != nil && s.Dispatcher != nil || s.Loop == nil {
		return errors.New("job: invalid SQLite service")
	}
	if s.Validate != nil {
		return s.Validate()
	}
	return nil
}

// Process names the service for RunSQLite.
func (s SQLiteService) Process(name string) Process {
	return Process{
		name: name, kind: s.kind(), concurrency: 1,
		validate: s.validate, sqlite: &s, dispatcher: s.Dispatcher,
		serve: func(ctx context.Context, db processStore) error {
			return s.loop(ctx, db.(sqliteProcesses).pool)
		},
	}
}

// Run starts a standalone service with the same hooks as a supervised child.
func (s SQLiteService) Run(ctx context.Context, db *sql.DB) error {
	if db == nil {
		return errors.New("job: missing SQLite database")
	}
	if err := s.validate(); err != nil {
		return err
	}
	if err := s.sync(ctx, db); err != nil {
		return err
	}
	return s.loop(ctx, db)
}

func (s SQLiteService) sync(ctx context.Context, db *sql.DB) error {
	if s.Sync == nil {
		return nil
	}
	return jobrun.SQLiteStartup(ctx, db, s.Sync)
}

func (s SQLiteService) loop(ctx context.Context, db *sql.DB) error {
	info := ProcessInfo{Kind: s.kind()}
	if s.Dispatcher != nil {
		info.BatchSize = s.Dispatcher.BatchSize
	}
	life := s.Lifecycle.start(ctx, info, errorHandler(info.Kind, s.OnError))
	defer life.exit(ctx)
	defer life.stop(ctx)
	return s.Loop(ctx, db)
}

// RunSQLite registers workers, dispatchers and at most one scheduler.
// Worker polls capture their own database handles.
func (s Supervisor) RunSQLite(ctx context.Context, db *sql.DB, children ...Process) error {
	return s.run(ctx, sqliteProcesses{db}, children)
}

// SQLiteProcesses lists active and expired registrations at database time.
func SQLiteProcesses(ctx context.Context, db *sql.DB) (processes []ProcessStatus, failure error) {
	rows, err := db.QueryContext(ctx, `SELECT id,supervisor,name,kind,hostname,pid,concurrency,active,
 started_at,heartbeat_at,expires_at,dispatcher,expires_at<=`+jobrun.SQLiteNow+` FROM grail_jobs_processes ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer func() { errtree.Append(&failure, rows.Close()) }()
	out := []ProcessStatus{}
	for rows.Next() {
		var p ProcessStatus
		var settings sql.NullString
		var started, beat, expires int64
		if err := rows.Scan(&p.ID, &p.Supervisor, &p.Name, &p.Kind, &p.Hostname, &p.PID, &p.Concurrency, &p.Active, &started, &beat, &expires, &settings, &p.Expired); err != nil {
			return nil, err
		}
		if settings.Valid {
			if err := json.Unmarshal([]byte(settings.String), &p.Dispatcher, wirejson.Stored()); err != nil {
				return nil, err
			}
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

func (s Supervisor) registerSQLiteGroup(ctx context.Context, db *sql.DB, children []Process, group, host string, registrations []*registration) error {
	return jobrun.SQLiteStartup(ctx, db, func(ctx context.Context, tx *sql.Tx) error {
		for i, p := range children {
			if p.sqlite != nil && p.sqlite.Sync != nil {
				if err := p.sqlite.Sync(ctx, tx); err != nil {
					return err
				}
			}
			r, err := s.registerSQLite(ctx, tx, p, group, host)
			if err != nil {
				return err
			}
			registrations[i] = r
		}
		return nil
	})
}

func (s Supervisor) registerSQLite(ctx context.Context, db interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}, p Process, group, host string) (*registration, error) {
	r := &registration{name: p.name, group: group, last: time.Now()}
	var settings any
	if p.dispatcher != nil {
		data, err := json.Marshal(p.dispatcher, wirejson.Stored())
		if err != nil {
			return nil, err
		}
		settings = string(data)
	}
	result, err := db.ExecContext(ctx, `INSERT INTO grail_jobs_processes
 (supervisor,name,kind,hostname,pid,concurrency,dispatcher,started_at,heartbeat_at,expires_at)
 SELECT ?,?,?,?,?,?,?,stamp,stamp,stamp+? FROM (SELECT `+jobrun.SQLiteNow+` AS stamp)`, group, p.name, p.kind, host, os.Getpid(), p.concurrency, settings, s.Timeout.Milliseconds())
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

type sqliteProcesses struct{ pool *sql.DB }

func (db sqliteProcesses) sqlite() bool { return true }

func (db sqliteProcesses) missing() bool { return db.pool == nil }

func (db sqliteProcesses) registerGroup(ctx context.Context, s Supervisor, children []Process, _ scheduleConfig, group, host string, registrations []*registration) error {
	return s.registerSQLiteGroup(ctx, db.pool, children, group, host, registrations)
}

func (db sqliteProcesses) registerOne(ctx context.Context, s Supervisor, p Process, group, host string) (*registration, error) {
	return s.registerSQLite(ctx, db.pool, p, group, host)
}

func (db sqliteProcesses) prune(ctx context.Context, n int) (int64, error) {
	return PruneSQLiteProcesses(ctx, db.pool, n)
}

func (db sqliteProcesses) remove(ctx context.Context, r *registration) error {
	_, err := db.pool.ExecContext(ctx, "DELETE FROM grail_jobs_processes WHERE id=? AND supervisor=?", r.id, r.group)
	return err
}

func (db sqliteProcesses) renew(ctx context.Context, r *registration, d time.Duration) error {
	return r.renewSQLite(ctx, db.pool, d)
}

func (db sqliteProcesses) prepareChildren(ctx context.Context, children []Process, _ scheduleConfig) error {
	var path string
	if err := db.pool.QueryRowContext(ctx, "SELECT file FROM pragma_database_list WHERE name='main'").Scan(&path); err != nil {
		return err
	}
	if path == "" {
		return errors.New("job: SQLite child processes require a file-backed database")
	}
	if _, err := db.pool.ExecContext(ctx, "SELECT 1 FROM grail_jobs_processes LIMIT 0"); err != nil {
		return err
	}
	for _, p := range children {
		if p.sqlite != nil && p.sqlite.Sync != nil {
			return p.sqlite.sync(ctx, db.pool)
		}
	}
	return nil
}

func (db sqliteProcesses) reap(ctx context.Context, group, name string, pid int) error {
	_, err := db.pool.ExecContext(ctx, "DELETE FROM grail_jobs_processes WHERE supervisor=? AND name=? AND pid=?", group, name, pid)
	return err
}
