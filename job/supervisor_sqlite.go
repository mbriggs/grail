package job

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"time"

	"github.com/mbriggs/grail/internal/jobrun"
	"github.com/mbriggs/grail/record/sqlite"
)

// SQLiteService connects a SQLite scheduler or dispatcher to Supervisor.
// Applications normally use Process on sqlitejob.Scheduler or sqlitejob.Dispatcher.
// Sync runs once before the group launches. Loop runs on
// every start, including replacements. A nil Dispatcher selects scheduling.
type SQLiteService struct {
	Sync       func(context.Context, *sqlite.Tx) error
	Dispatcher *DispatcherStatus
	Loop       func(context.Context, *sql.DB) error
	Validate   func() error
	Lifecycle  Lifecycle
	OnError    func(error)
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
	return Process{name: name, kind: s.kind(), concurrency: 1, validate: s.validate, sqlite: &s, dispatcher: s.Dispatcher}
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
	_, err := sqlite.Transaction(ctx, db, func(tx *sqlite.Tx) (struct{}, error) { return struct{}{}, s.Sync(ctx, tx) })
	return err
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
	return s.run(ctx, processStore{lite: db}, children)
}

// SQLiteProcesses lists active and expired registrations at database time.
func SQLiteProcesses(ctx context.Context, db *sql.DB) ([]ProcessStatus, error) {
	rows, err := db.QueryContext(ctx, `SELECT id,supervisor,name,kind,hostname,pid,concurrency,active,
 started_at,heartbeat_at,expires_at,dispatcher,expires_at<=`+jobrun.SQLiteNow+` FROM grail_jobs_processes ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ProcessStatus{}
	for rows.Next() {
		var p ProcessStatus
		var settings sql.NullString
		var started, beat, expires int64
		if err := rows.Scan(&p.ID, &p.Supervisor, &p.Name, &p.Kind, &p.Hostname, &p.PID, &p.Concurrency, &p.Active, &started, &beat, &expires, &settings, &p.Expired); err != nil {
			return nil, err
		}
		if settings.Valid {
			if err := json.Unmarshal([]byte(settings.String), &p.Dispatcher); err != nil {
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
	_, err := sqlite.Transaction(ctx, db, func(tx *sqlite.Tx) (struct{}, error) {
		for i, p := range children {
			if p.sqlite != nil && p.sqlite.Sync != nil {
				if err := p.sqlite.Sync(ctx, tx); err != nil {
					return struct{}{}, err
				}
			}
			r, err := s.registerSQLite(ctx, tx, p, group, host)
			if err != nil {
				return struct{}{}, err
			}
			registrations[i] = r
		}
		return struct{}{}, nil
	})
	return err
}

func (s Supervisor) registerSQLite(ctx context.Context, db sqlite.Execer, p Process, group, host string) (*registration, error) {
	r := &registration{name: p.name, group: group, last: time.Now()}
	var settings any
	if p.dispatcher != nil {
		data, err := json.Marshal(p.dispatcher)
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
