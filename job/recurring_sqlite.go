package job

import (
	"context"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"fmt"
	"time"

	"github.com/mbriggs/grail/internal/jobrun"
	"github.com/mbriggs/grail/internal/sqlrow"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/sqlite"
)

func (t Task) sqliteSave(ctx context.Context, tx sqliteWriter, dynamic bool, now time.Time) error {
	next, err := t.Next(now)
	if err != nil {
		return err
	}
	query := `INSERT INTO grail_jobs_recurring_tasks AS t
 (task_key,dynamic,schedule,next_at,queue,payload,priority,key_digest,capacity,duration_ms,discard_conflict,start_within_ms)
 VALUES (?,?,?,?,?,?,?,?,?,?,?,?)`
	if !dynamic {
		query += ` ON CONFLICT(task_key) DO UPDATE SET
 next_at=CASE WHEN t.schedule=excluded.schedule THEN t.next_at ELSE excluded.next_at END,
 schedule=excluded.schedule,queue=excluded.queue,payload=excluded.payload,priority=excluded.priority,
 key_digest=excluded.key_digest,capacity=excluded.capacity,duration_ms=excluded.duration_ms,
 discard_conflict=excluded.discard_conflict,start_within_ms=excluded.start_within_ms WHERE NOT t.dynamic`
	}
	limit, err := sqliteLimitColumns(t.queue, jobrun.Concurrency(t.concurrency))
	if err != nil {
		return err
	}
	args := []any{t.key, dynamic, t.Expression(), next.UnixMilli(), t.queue, t.payload, t.priority}
	within, err := sqliteStartWithin(t.startWithin)
	if err != nil {
		return err
	}
	res, err := tx.ExecContext(ctx, query, append(append(args, limit[:]...), within)...)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err == nil && n == 0 {
		return fmt.Errorf("job: dynamic task owns %q", t.key)
	}
	return err
}

func sqliteClock(ctx context.Context, tx sqlite.DB) (time.Time, error) {
	var ms int64
	err := sqlrow.Scan(ctx, tx, "SELECT "+sqliteNow, nil, &ms)
	return time.UnixMilli(ms).UTC(), err
}

// Schedule registers a dynamic task in the caller's transaction.
func (t Task) sqliteSchedule(ctx context.Context, scope record.Tx) error {
	tx, err := sqliteWriterTx(scope)
	if err != nil {
		return err
	}
	now, err := sqliteClock(ctx, tx)
	if err != nil {
		return err
	}
	return t.sqliteSave(ctx, tx, true, now)
}

// Unschedule removes only a dynamic task. Existing jobs and markers survive.
func sqliteUnschedule(ctx context.Context, db record.DB, key string) error {
	if err := checkSQLite(db); err != nil {
		return err
	}
	n, err := db.Exec(ctx, "DELETE FROM grail_jobs_recurring_tasks WHERE task_key=? AND dynamic", key)
	if err == nil && n == 0 {
		return sql.ErrNoRows
	}
	return err
}

func (s Scheduler) sqliteValidate() error {
	if _, err := s.validate(); err != nil {
		return err
	}
	if s.Concurrency > 1 {
		return errors.New("job: SQLite has one writer and does not support Scheduler.Concurrency above one")
	}
	return nil
}

// Sync atomically replaces the static tasks. Nil leaves them untouched.
// An empty non-nil slice removes them all.
func (s Scheduler) sqliteSync(ctx context.Context, handle record.DB) error {
	db, poolErr := sqlite.UnwrapPool(handle)
	if poolErr != nil {
		return poolErr
	}
	apply, err := s.sqlitePrepare()
	if err != nil || apply == nil {
		return err
	}
	return jobrun.SQLiteStartup(ctx, db, apply)
}

func syncSQLiteTasks(ctx context.Context, tx *sql.Tx, names string, tasks []Task) error {
	if _, err := tx.ExecContext(ctx, "DELETE FROM grail_jobs_recurring_tasks WHERE NOT dynamic AND task_key NOT IN (SELECT key FROM json_each(?))", names); err != nil {
		return err
	}
	now, err := sqliteClock(ctx, tx)
	if err != nil {
		return err
	}
	for _, t := range tasks {
		if err := t.sqliteSave(ctx, tx, false, now); err != nil {
			return err
		}
	}
	return nil
}

// Resolve schedules before taking the SQLite writer lock. Only a nil
// configuration skips synchronization. An empty list clears static tasks.
func (s Scheduler) sqlitePrepare() (func(context.Context, *sql.Tx) error, error) {
	if err := s.sqliteValidate(); err != nil {
		return nil, err
	}
	if len(s.Static) == 0 {
		if _, err := jobrun.ParseSchedule("@daily", s.TimeZone); err != nil || s.Static == nil {
			return nil, err
		}
	}
	tasks := make([]Task, len(s.Static))
	keys := make(map[string]bool, len(tasks))
	for i, t := range s.Static {
		if t.key == "" || keys[t.key] {
			return nil, fmt.Errorf("job: empty or duplicate task key %q", t.key)
		}
		keys[t.key] = true
		resolved, err := s.Resolve(t)
		if err != nil {
			return nil, err
		}
		tasks[i] = resolved
	}
	names, err := json.Marshal(keys)
	if err != nil {
		return nil, err
	}
	return func(ctx context.Context, tx *sql.Tx) error {
		return syncSQLiteTasks(ctx, tx, string(names), tasks)
	}, nil
}
