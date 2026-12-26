package job

import (
	"context"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"os"
	"time"

	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/internal/jobrun"
	"github.com/mbriggs/grail/internal/wirejson"
	"github.com/mbriggs/grail/record"
)

func (p Process) bindSQLite(s jobrun.SQLiteService) Process {
	p.sqlite, p.dispatcher, p.validate = &s, s.Dispatcher, s.Check
	p.serve = func(ctx context.Context, db processStore) error { return s.Loop(ctx, db.(sqliteProcesses).pool) }
	return p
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

func (db sqliteProcesses) registerGroup(ctx context.Context, s Supervisor, children []Process, _ *Scheduler, group, host string, registrations []*registration) error {
	return s.registerSQLiteGroup(ctx, db.pool, children, group, host, registrations)
}

func (db sqliteProcesses) registerOne(ctx context.Context, s Supervisor, p Process, group, host string) (*registration, error) {
	return s.registerSQLite(ctx, db.pool, p, group, host)
}

func (db sqliteProcesses) prune(ctx context.Context, n int) (int64, error) {
	return jobrun.SQLitePruneProcesses(ctx, func(ctx context.Context, query string, args ...any) (int64, error) {
		result, err := db.pool.ExecContext(ctx, query, args...)
		if err != nil {
			return 0, err
		}
		return result.RowsAffected()
	}, n)
}

func (db sqliteProcesses) remove(ctx context.Context, r *registration) error {
	_, err := db.pool.ExecContext(ctx, "DELETE FROM grail_jobs_processes WHERE id=? AND supervisor=?", r.id, r.group)
	return err
}

func (db sqliteProcesses) renew(ctx context.Context, r *registration, d time.Duration) error {
	return r.renewSQLite(ctx, db.pool, d)
}

func (db sqliteProcesses) prepareChildren(ctx context.Context, children []Process, _ *Scheduler) error {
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
			return p.sqlite.SyncTasks(ctx, db.pool)
		}
	}
	return nil
}

func (db sqliteProcesses) clear(ctx context.Context, group string) error {
	_, err := db.pool.ExecContext(ctx, "DELETE FROM grail_jobs_processes WHERE supervisor=?", group)
	return err
}

func (db sqliteProcesses) reap(ctx context.Context, group, name string, pid int) error {
	_, err := db.pool.ExecContext(ctx, "DELETE FROM grail_jobs_processes WHERE supervisor=? AND name=? AND pid=?", group, name, pid)
	return err
}

func sqlitePool(db record.DB) (*sql.DB, error) {
	if db != nil && db.Dialect() != arel.SQLite {
		return nil, record.ErrDialectMismatch
	}
	if native, ok := db.(interface{ SQLitePool() *sql.DB }); ok {
		if pool := native.SQLitePool(); pool != nil {
			return pool, nil
		}
	}
	return nil, errors.New("job: expected a SQLite pool")
}
