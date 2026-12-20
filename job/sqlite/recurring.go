package sqlitejob

import (
	"context"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/mbriggs/grail/internal/errtree"
	"github.com/mbriggs/grail/internal/jobrun"
	engine "github.com/mbriggs/grail/internal/sqlitejob"
	"github.com/mbriggs/grail/internal/sqlrow"
	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/record/sqlite"
)

// Task snapshots typed arguments and scheduling options at registration.
type Task struct {
	limit      [4]any
	key, queue string
	schedule   job.Schedule
	payload    []byte
	priority   int32
}

// Recurring binds a queue to a cron expression or recurring phrase.
func Recurring[T any](key, spec string, q Queue[T], value T, opts Options) (Task, error) {
	valid := func(s string) bool {
		return strings.TrimSpace(s) != "" && utf8.ValidString(s) && !strings.ContainsRune(s, 0)
	}
	if !valid(key) || !jobrun.ValidQueue(string(q)) || !opts.At.IsZero() || opts.Batch != 0 {
		return Task{}, engine.ErrSchedule
	}
	schedule, err := job.ParseSchedule(spec, "")
	if err != nil {
		return Task{}, err
	}
	limit, err := engine.LimitColumns(string(q), jobrun.Concurrency(opts.Concurrency))
	if err != nil {
		return Task{}, err
	}
	payload, err := jobrun.Encode(value)
	if err != nil {
		return Task{}, err
	}
	return Task{key: key, queue: string(q), schedule: schedule, payload: payload, priority: opts.Priority, limit: limit}, nil
}

// Next returns the next occurrence strictly after the argument.
func (t Task) Next(after time.Time) (time.Time, error) { return t.schedule.Next(after) }

// Expression returns the normalized cron expression.
func (t Task) Expression() string { return t.schedule.Expression() }

// Scheduler owns the static schedule for one SQLite database. Enable
// Dynamic to also enqueue tasks registered in application transactions.
type Scheduler struct {
	// CatchUp replays missed occurrences one per task per tick. The default coalesces downtime.
	CatchUp   bool
	Lifecycle job.Lifecycle
	Static    []Task
	Producers []ScheduledProducer
	TimeZone  string
	Dynamic   bool
	Interval  time.Duration
	BatchSize int
	OnError   func(error)
}

// Resolve applies the scheduler's default time zone to a copy of the task.
func (s Scheduler) Resolve(t Task) (Task, error) {
	schedule, err := job.ParseSchedule(t.Expression(), s.TimeZone)
	if err != nil {
		return Task{}, err
	}
	t.schedule = schedule
	return t, nil
}

func (t Task) save(ctx context.Context, tx sqlite.Execer, dynamic bool, now time.Time) error {
	next, err := t.Next(now)
	if err != nil {
		return err
	}
	query := `INSERT INTO grail_jobs_recurring_tasks AS t
 (task_key,dynamic,schedule,next_at,queue,payload,priority,key_digest,capacity,duration_ms,discard_conflict)
 VALUES (?,?,?,?,?,?,?,?,?,?,?)`
	if !dynamic {
		query += ` ON CONFLICT(task_key) DO UPDATE SET
 next_at=CASE WHEN t.schedule=excluded.schedule THEN t.next_at ELSE excluded.next_at END,
 schedule=excluded.schedule,queue=excluded.queue,payload=excluded.payload,priority=excluded.priority,
 key_digest=excluded.key_digest,capacity=excluded.capacity,duration_ms=excluded.duration_ms,
 discard_conflict=excluded.discard_conflict WHERE NOT t.dynamic`
	}
	args := []any{t.key, dynamic, t.Expression(), next.UnixMilli(), t.queue, t.payload, t.priority}
	res, err := tx.ExecContext(ctx, query, append(args, t.limit[:]...)...)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err == nil && n == 0 {
		return fmt.Errorf("sqlitejob: dynamic task owns %q", t.key)
	}
	return err
}

func clock(ctx context.Context, tx sqlite.DB) (time.Time, error) {
	var ms int64
	err := sqlrow.Scan(ctx, tx, "SELECT "+engine.NowSQL, nil, &ms)
	return time.UnixMilli(ms).UTC(), err
}

// Schedule registers a dynamic task in the caller's transaction.
func (t Task) Schedule(ctx context.Context, tx *sqlite.Tx) error {
	now, err := clock(ctx, tx)
	if err != nil {
		return err
	}
	return t.save(ctx, tx, true, now)
}

// Unschedule removes only a dynamic task. Existing jobs and markers survive.
func Unschedule(ctx context.Context, db sqlite.Execer, key string) error {
	res, err := db.ExecContext(ctx, "DELETE FROM grail_jobs_recurring_tasks WHERE task_key=? AND dynamic", key)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err == nil && n == 0 {
		return sql.ErrNoRows
	}
	return err
}

func (s Scheduler) validate() error {
	if s.Interval < 0 || s.BatchSize < 0 || s.BatchSize > math.MaxInt32 {
		return engine.ErrSchedule
	}
	seen := make(map[string]bool, len(s.Producers))
	for _, p := range s.Producers {
		if !jobrun.ValidQueue(p.queue) || p.run == nil || seen[p.queue] {
			return fmt.Errorf("sqlitejob: invalid or duplicate scheduled producer for %q", p.queue)
		}
		seen[p.queue] = true
	}
	return nil
}

// Sync atomically replaces the static tasks. Nil leaves them untouched.
// An empty non-nil slice removes them all.
func (s Scheduler) Sync(ctx context.Context, db *sql.DB) error {
	apply, err := s.prepare()
	if err != nil || apply == nil {
		return err
	}
	return jobrun.SQLiteStartup(ctx, db, apply)
}

func syncTasks(ctx context.Context, tx *sql.Tx, names string, tasks []Task) error {
	if _, err := tx.ExecContext(ctx, "DELETE FROM grail_jobs_recurring_tasks WHERE NOT dynamic AND task_key NOT IN (SELECT key FROM json_each(?))", names); err != nil {
		return err
	}
	now, err := clock(ctx, tx)
	if err != nil {
		return err
	}
	for _, t := range tasks {
		if err := t.save(ctx, tx, false, now); err != nil {
			return err
		}
	}
	return nil
}

// RecurringTasks lists task metadata without arguments or concurrency keys.
func RecurringTasks(ctx context.Context, db sqlite.DB) (tasks []job.TaskStatus, failure error) {
	rows, err := db.QueryContext(ctx, `SELECT task_key,dynamic,schedule,queue,priority,next_at,
 (SELECT max(run_at) FROM grail_jobs_recurring_executions e WHERE e.task_key=t.task_key)
 FROM grail_jobs_recurring_tasks t ORDER BY task_key`)
	if err != nil {
		return nil, err
	}
	defer func() { errtree.Append(&failure, rows.Close()) }()
	tasks = []job.TaskStatus{}
	for rows.Next() {
		var t job.TaskStatus
		var next int64
		var last sql.NullInt64
		if err := rows.Scan(&t.Key, &t.Dynamic, &t.Schedule, &t.Queue, &t.Priority, &next, &last); err != nil {
			return nil, err
		}
		t.NextRun = time.UnixMilli(next).UTC()
		if last.Valid {
			at := time.UnixMilli(last.Int64).UTC()
			t.LastRun = &at
		}
		tasks = append(tasks, t)
	}
	return tasks, rows.Err()
}

// ClearRecurring removes at most size markers before the cutoff, retaining
// markers for pending jobs (including parked failures).
func ClearRecurring(ctx context.Context, db sqlite.Execer, before time.Time, size int) (int64, error) {
	if before.IsZero() || size < 1 {
		return 0, errors.New("sqlitejob: expected a cutoff and positive batch size")
	}
	res, err := db.ExecContext(ctx, `DELETE FROM grail_jobs_recurring_executions WHERE (task_key,run_at) IN (
 SELECT task_key,run_at FROM grail_jobs_recurring_executions e WHERE run_at<=?
 AND NOT EXISTS (SELECT 1 FROM grail_jobs_pending WHERE id=e.job_id)
 ORDER BY run_at LIMIT ?)`, before.Add(-time.Nanosecond).UnixMilli(), size)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// Check validates scheduler settings and static tasks without syncing them.
func (s Scheduler) Check() error {
	_, err := s.prepare()
	return err
}

// Resolve schedules before taking the SQLite writer lock. Only a nil
// configuration skips synchronization. An empty list clears static tasks.
func (s Scheduler) prepare() (func(context.Context, *sql.Tx) error, error) {
	if err := s.validate(); err != nil {
		return nil, err
	}
	if len(s.Static) == 0 {
		if _, err := job.ParseSchedule("@daily", s.TimeZone); err != nil || s.Static == nil {
			return nil, err
		}
	}
	tasks := make([]Task, len(s.Static))
	keys := make(map[string]bool, len(tasks))
	for i, t := range s.Static {
		if t.key == "" || keys[t.key] {
			return nil, fmt.Errorf("sqlitejob: empty or duplicate task key %q", t.key)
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
		return syncTasks(ctx, tx, string(names), tasks)
	}, nil
}
