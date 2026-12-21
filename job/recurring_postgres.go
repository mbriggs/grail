//go:build !grail_sqlite

package job

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/mbriggs/grail/internal/assert"
	"github.com/mbriggs/grail/internal/jobrun"
	"github.com/mbriggs/grail/record"
)

// ScheduledProducer binds a typed enqueue hook to one scheduler queue.
// Register the same producers on every scheduler polling a database.
type ScheduledProducer struct {
	run   func(context.Context, pgx.Tx, *scheduledEntry) error
	queue string
}

// Scheduled applies this producer to static and dynamic tasks for its queue.
// The database holds only a digest of a recurring concurrency key. Leaving
// Concurrency empty inherits the stored reservation settings.
func (p Producer[T]) Scheduled() ScheduledProducer {
	return ScheduledProducer{queue: string(p.Queue), run: p.runScheduled}
}

type scheduledEntry struct {
	occurrence
	payload  []byte
	priority int32
	inserted int64
}

func (p Producer[T]) runScheduled(ctx context.Context, tx pgx.Tx, task *scheduledEntry) error {
	ctx = context.WithValue(ctx, jobrun.OccurrenceKey{}, Occurrence{TaskKey: task.key, Queue: task.queue, ScheduledAt: task.at})
	return p.runStored(ctx, tx, task.payload, Options{Priority: task.priority}, func(ctx context.Context, data []byte, opts Options) error {
		var err error
		task.inserted, err = task.insert(ctx, tx, data, opts)
		return err
	})
}

// Lock, recheck and advance before calling application code. A hook veto
// rolls back just its savepoint. Any failure rolls back the schedule too.
func (p ScheduledProducer) enqueue(ctx context.Context, db record.DB, t occurrence, next time.Time) (id int64, err error) {
	// Scheduler goroutines must survive application panics. AfterCommit can
	// panic after the job and marker are already durable.
	var committed int64
	defer func() {
		if v := recover(); v != nil {
			assert.Rethrow(v)
			id, err = committed, errors.New("job: panic during recurring enqueue")
		}
	}()
	return promotionTransaction(ctx, db, func(tx pgx.Tx) (int64, error) {
		task := scheduledEntry{occurrence: t}
		var recorded bool
		err := tx.QueryRow(ctx, `UPDATE grail_jobs.recurring_tasks SET next_at=$6
 WHERE id=(SELECT id FROM grail_jobs.recurring_tasks
 WHERE id=$1 AND next_at=$2 AND schedule=$3 AND queue=$4 AND task_key=$5 FOR UPDATE SKIP LOCKED)
 RETURNING payload,priority,EXISTS(SELECT FROM grail_jobs.recurring_executions WHERE task_key=$5 AND run_at=$2)`,
			t.id, t.at, t.spec, t.queue, t.key, next).Scan(&task.payload, &task.priority, &recorded)
		if errors.Is(err, pgx.ErrNoRows) {
			return 0, nil
		}
		if err != nil || recorded {
			return 0, err
		}

		if _, nested := db.(pgx.Tx); !nested {
			if hookErr := record.AfterCommit(tx, func() { committed = task.inserted }); hookErr != nil && !errors.Is(hookErr, record.ErrUnmanagedTransaction) {
				return 0, hookErr
			}
		}
		err = record.TransactionFunc(ctx, tx, func(work pgx.Tx) error {
			return p.run(ctx, work, &task)
		})
		if hookSkipped(err) {
			return 0, nil
		}
		return task.inserted, err
	})
}

func (t occurrence) insert(ctx context.Context, tx pgx.Tx, payload []byte, opts Options) (int64, error) {
	limit, err := opts.Concurrency.columns(t.queue)
	if err != nil {
		return 0, err
	}
	args := []any{t.id, payload, opts.Priority, opts.due()}
	columns := "concurrency_key,concurrency_limit,reservation_duration,discard_on_conflict"
	if limit != nil {
		columns = "$5,$6,$7,$8"
		args = append(args, limit...)
	}
	extra, param, args := environmentColumn(ctx, args)
	var id int64
	err = tx.QueryRow(ctx, `INSERT INTO grail_jobs.pending(queue,payload,priority,available_at,
 concurrency_key,concurrency_limit,reservation_duration,discard_on_conflict`+extra+`)
 SELECT queue,$2,$3,coalesce($4,statement_timestamp()),`+columns+param+` FROM grail_jobs.recurring_tasks WHERE id=$1 RETURNING id`, args...).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	return t.recordExecution(ctx, tx, id)
}
func (t occurrence) recordExecution(ctx context.Context, tx pgx.Tx, id int64) (int64, error) {
	// An AFTER INSERT admission trigger may already have discarded the job.
	tag, err := tx.Exec(ctx, `INSERT INTO grail_jobs.recurring_executions(task_key,run_at,job_id)
 SELECT $1,$2,id FROM grail_jobs.pending WHERE id=$3`, t.key, t.at, id)
	if err != nil || tag.RowsAffected() == 0 {
		return 0, err
	}
	return id, nil
}

// Recurring binds a queue to a cron expression.
// Use CRON_TZ= or a trailing IANA name or UTC offset.
// The default is UTC unless overridden by Scheduler.TimeZone.
func Recurring[T any](key, spec string, q Queue[T], value T, opts Options) (Task, error) {
	schedule, err := ParseSchedule(spec, "")
	if err != nil {
		return Task{}, err
	}
	if !validText(key) || !jobrun.ValidQueue(string(q)) || strings.TrimSpace(key) == "" || opts.Batch != 0 || !opts.At.IsZero() {
		return Task{}, errors.New("job: recurring tasks require a key, queue and no explicit At or Batch")
	}
	spec = schedule.Expression()
	payload, err := marshalPayload(value)
	if err != nil {
		return Task{}, err
	}
	limit, err := opts.Concurrency.columns(string(q))
	if err != nil {
		return Task{}, err
	}
	if limit == nil {
		limit = []any{nil, nil, nil, false}
	}
	return Task{key: key, spec: spec, queue: string(q), payload: payload, priority: opts.Priority, limit: limit}, nil
}

func (t Task) queueSave(b *pgx.Batch, dynamic bool, now time.Time) error {
	next, err := t.Next(now)
	if err != nil {
		return err
	}
	query := `INSERT INTO grail_jobs.recurring_tasks AS t(task_key,dynamic,schedule,next_at,queue,payload,priority,concurrency_key,concurrency_limit,reservation_duration,discard_on_conflict)
 VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11)`
	if !dynamic {
		query += ` ON CONFLICT(task_key) DO UPDATE SET
 schedule=excluded.schedule,next_at=CASE WHEN t.schedule=excluded.schedule THEN t.next_at ELSE excluded.next_at END,
 queue=excluded.queue,payload=excluded.payload,priority=excluded.priority,
 concurrency_key=excluded.concurrency_key,concurrency_limit=excluded.concurrency_limit,
 reservation_duration=excluded.reservation_duration,discard_on_conflict=excluded.discard_on_conflict
 WHERE NOT t.dynamic`
	}
	args := []any{t.key, dynamic, t.spec, next, t.queue, t.payload, t.priority}
	b.Queue(query, append(args, t.limit...)...).Exec(func(tag pgconn.CommandTag) error {
		if tag.RowsAffected() == 0 {
			return fmt.Errorf("job: dynamic task owns %q", t.key)
		}
		return nil
	})
	return nil
}

// Unschedule removes a dynamic task. Jobs already enqueued remain pending.
func Unschedule(ctx context.Context, db record.Execer, key string) error {
	tag, err := db.Exec(ctx, "DELETE FROM grail_jobs.recurring_tasks WHERE task_key=$1 AND dynamic", key)
	if err == nil && tag.RowsAffected() == 0 {
		return pgx.ErrNoRows
	}
	return err
}

// Scheduler owns one database's static schedule. Dynamic tasks are opt-in.
type Scheduler struct {
	OnError     func(error)
	TimeZone    string // Default for static schedules. Empty means UTC.
	Lifecycle   Lifecycle
	Static      []Task
	Producers   []ScheduledProducer
	Interval    time.Duration
	BatchSize   int // Task rows per page during Sync and Tick. Zero uses DefaultBatchSize.
	Concurrency int // Enqueues in flight during Tick. Values above one require a pgx pool.
	// CatchUp replays missed occurrences one per task per tick. The default coalesces downtime.
	CatchUp bool
	Dynamic bool
}

// Sync replaces the static configuration atomically. A nil slice leaves it
// alone. A non-nil empty slice explicitly removes all static tasks.
func (s Scheduler) Sync(ctx context.Context, db record.DB) error {
	keys, zone, err := s.configuration()
	if err != nil || s.Static == nil {
		return err
	}
	return pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "LOCK TABLE grail_jobs.recurring_tasks IN EXCLUSIVE MODE"); err != nil {
			return err
		}
		var now time.Time
		if err := tx.QueryRow(ctx, "SELECT clock_timestamp()").Scan(&now); err != nil {
			return err
		}
		for page := range slices.Chunk(s.Static, s.pageSize()) {
			var b pgx.Batch
			for _, t := range page {
				if err := t.withZone(zone).queueSave(&b, false, now); err != nil {
					return err
				}
			}
			if err := tx.SendBatch(ctx, &b).Close(); err != nil {
				return err
			}
		}
		_, err := tx.Exec(ctx, "DELETE FROM grail_jobs.recurring_tasks WHERE NOT dynamic AND NOT (task_key=ANY($1))", keys)
		return err
	})
}

// Run synchronizes configuration and polls until cancellation. A failed
// occurrence remains due and is retried on the next tick.
func (s Scheduler) Run(ctx context.Context, db record.DB) error {
	if _, err := s.validateRunner(db); err != nil {
		return err
	}
	if s.Interval == 0 {
		s.Interval = 250 * time.Millisecond
	}
	s.OnError = errorHandler("scheduler", s.OnError)
	startup := operationContext(ctx)
	if err := s.Sync(startup, db); err != nil {
		threadError(startup, "schedule_sync", Event{Err: err})
		return err
	}
	return s.runTicks(ctx, db)
}
func (s Scheduler) runTicks(ctx context.Context, db record.DB) error {
	life := s.Lifecycle.start(ctx, ProcessInfo{Kind: "scheduler", Concurrency: s.Concurrency}, s.OnError)
	defer life.exit(ctx)
	defer life.stop(ctx)
	ticker := time.NewTicker(s.Interval)
	defer ticker.Stop()
	for ctx.Err() == nil {
		if _, err := s.Tick(ctx, db); err != nil && ctx.Err() == nil {
			s.OnError(err)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
	return nil
}

// ClearRecurring removes one batch of old execution markers whose jobs
// have finished. Retain markers for as long as an occurrence may be replayed.
func ClearRecurring(ctx context.Context, db record.Execer, before time.Time, size int) (int64, error) {
	if before.IsZero() || size <= 0 {
		return 0, errors.New("job: expected a cutoff and positive batch size")
	}
	tag, err := db.Exec(ctx, `DELETE FROM grail_jobs.recurring_executions WHERE (task_key,run_at) IN (
 SELECT e.task_key,e.run_at FROM grail_jobs.recurring_executions e
 WHERE e.run_at<$1 AND NOT EXISTS (SELECT FROM grail_jobs.pending p WHERE p.id=e.job_id)
 ORDER BY e.run_at LIMIT $2 FOR UPDATE OF e SKIP LOCKED)`, before, size)
	return tag.RowsAffected(), err
}

// Check validates scheduler settings and static tasks without syncing them.
func (s Scheduler) Check() error {
	_, _, err := s.configuration()
	return err
}

func (s Scheduler) configuration() ([]string, string, error) {
	if _, err := s.validate(); err != nil {
		return nil, "", err
	}
	zone, err := defaultZone(s.TimeZone)
	if err != nil {
		return nil, "", err
	}
	if s.Static == nil {
		return nil, "", nil
	}
	keys := make([]string, 0, len(s.Static))
	seen := map[string]bool{}
	for _, t := range s.Static {
		if t.key == "" || seen[t.key] {
			return nil, "", fmt.Errorf("job: empty or duplicate task key %q", t.key)
		}
		seen[t.key] = true
		keys = append(keys, t.key)
	}
	return keys, zone, nil
}

// Schedule creates a dynamic task in the caller's transaction.
func (t Task) Schedule(ctx context.Context, tx pgx.Tx) error {
	var now time.Time
	if err := tx.QueryRow(ctx, "SELECT clock_timestamp()").Scan(&now); err != nil {
		return err
	}
	var b pgx.Batch
	if err := t.queueSave(&b, true, now); err != nil {
		return err
	}
	return tx.SendBatch(ctx, &b).Close()
}

// Resolve returns a task with the scheduler's default time zone applied.
// Sync does this for static tasks. Resolve before Next or Schedule to use
// the same default for previews and dynamic registrations.
func (s Scheduler) Resolve(t Task) (Task, error) {
	if t.spec == "" {
		return Task{}, errors.New("job: empty task")
	}
	zone, err := defaultZone(s.TimeZone)
	if err != nil {
		return Task{}, err
	}
	return t.withZone(zone), nil
}
