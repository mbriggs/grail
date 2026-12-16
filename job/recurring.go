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
	"github.com/mbriggs/grail/record"
	"github.com/robfig/cron/v3"
)

// Task holds an immutable snapshot of the schedule and typed job arguments.
type Task struct {
	key, spec, queue string
	payload          []byte
	priority         int32
	limit            []any
}

var cronParser = cron.NewParser(cron.SecondOptional | cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow | cron.Descriptor)

func nextRun(spec string, after time.Time) (time.Time, error) {
	spec, zone, err := scheduleZone(spec)
	if err != nil {
		return time.Time{}, fmt.Errorf("job: invalid schedule: %w", err)
	}
	if strings.Contains(spec, "@every") {
		_, d, _ := strings.Cut(spec, "@every ")
		duration, err := time.ParseDuration(d)
		if err != nil || duration < time.Second || duration%time.Second != 0 {
			return time.Time{}, errors.New("job: @every requires a positive whole number of seconds")
		}
	}
	schedule, rules, err := parseCron(spec)
	if err != nil {
		return time.Time{}, fmt.Errorf("job: invalid schedule: %w", err)
	}
	next := nextInstant(schedule, rules, zone, after.UTC())
	if next.IsZero() || !next.After(after) {
		return time.Time{}, fmt.Errorf("job: no next occurrence for %q", spec)
	}
	return next.UTC(), nil
}

// Schedule is a normalized recurring expression, independent of a database.
type Schedule struct{ spec string }

// ParseSchedule accepts cron expressions and recurring phrases. A zone in
// the expression takes precedence over defaultZone. Empty means UTC.
func ParseSchedule(expression, defaultZone string) (Schedule, error) {
	spec, err := normalizeSchedule(expression)
	if err != nil {
		return Schedule{}, err
	}
	task, err := (Scheduler{TimeZone: defaultZone}).Resolve(Task{spec: spec})
	if err != nil {
		return Schedule{}, err
	}
	if _, err := task.Next(time.Now()); err != nil {
		return Schedule{}, err
	}
	return Schedule{task.spec}, nil
}

// Expression returns the normalized schedule including its effective zone.
func (s Schedule) Expression() string { return s.spec }

// Next returns the first scheduled instant strictly after the argument.
func (s Schedule) Next(after time.Time) (time.Time, error) { return nextRun(s.spec, after) }

// Recurring binds a queue to a cron expression or a recurring phrase such
// as "every day at 9am". Use CRON_TZ= or a trailing IANA name or UTC offset.
// The default is UTC unless overridden by Scheduler.TimeZone.
func Recurring[T any](key, spec string, q Queue[T], value T, opts Options) (Task, error) {
	schedule, err := ParseSchedule(spec, "")
	if err != nil {
		return Task{}, err
	}
	if !validText(key) || !validText(string(q)) || strings.TrimSpace(key) == "" || strings.TrimSpace(string(q)) == "" || opts.Batch != 0 || !opts.At.IsZero() {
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
	return Task{key, spec, string(q), payload, opts.Priority, limit}, nil
}

// Next returns the first scheduled instant strictly after the argument.
func (t Task) Next(after time.Time) (time.Time, error) { return nextRun(t.spec, after) }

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
	Static      []Task
	Producers   []ScheduledProducer
	TimeZone    string // Default for static schedules. Empty means UTC.
	Dynamic     bool
	Interval    time.Duration
	BatchSize   int // Task rows per page during Sync and Tick. Zero uses DefaultBatchSize.
	Concurrency int // Enqueues in flight during Tick. Values above one require a pgx pool.
	OnError     func(error)
	Lifecycle   Lifecycle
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
	zone, err := s.defaultZone()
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
