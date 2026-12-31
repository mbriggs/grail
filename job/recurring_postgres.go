package job

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/mbriggs/grail/internal/assert"
	"github.com/mbriggs/grail/internal/jobrun"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/sqlite"
)

// ScheduledProducer binds a typed enqueue hook to one scheduler queue.
// Register the same producers on every scheduler polling a database.
type ScheduledProducer struct {
	run    func(context.Context, record.Tx, *scheduledEntry) error
	sqlite func(context.Context, *sqlite.Tx, *sqliteScheduledEntry) error
	queue  string
}

// Scheduled applies this producer to static and dynamic tasks for its queue.
// The database holds only a digest of a recurring concurrency key. Leaving
// Concurrency empty inherits the stored reservation settings, and so does a zero StartWithin.
func (p Producer[T]) Scheduled() ScheduledProducer {
	return ScheduledProducer{queue: string(p.Queue), run: p.runScheduled, sqlite: p.sqliteScheduled()}
}

type scheduledEntry struct {
	occurrence
	payload  []byte
	priority int32
	inserted int64
}

func (p Producer[T]) runScheduled(ctx context.Context, tx record.Tx, task *scheduledEntry) error {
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
	return promotionTransaction(ctx, db, func(tx record.Tx) (int64, error) {
		task := scheduledEntry{occurrence: t}
		var recorded bool
		err := record.ScanRow(ctx, tx, `UPDATE grail_jobs.recurring_tasks SET next_at=$6
 WHERE id=(SELECT id FROM grail_jobs.recurring_tasks
 WHERE id=$1 AND next_at=$2 AND schedule=$3 AND queue=$4 AND task_key=$5 FOR UPDATE SKIP LOCKED)
 RETURNING payload,priority,EXISTS(SELECT FROM grail_jobs.recurring_executions WHERE task_key=$5 AND run_at=$7)`, []any{t.id, t.due, t.spec, t.queue, t.key, next, t.at}, &task.payload, &task.priority, &recorded)
		if errors.Is(err, sql.ErrNoRows) {
			return 0, nil
		}
		if err != nil || recorded {
			return 0, err
		}

		if _, nested := db.(record.Tx); !nested {
			if hookErr := tx.AfterCommit(func() { committed = task.inserted }); hookErr != nil && !errors.Is(hookErr, record.ErrUnmanagedTransaction) {
				return 0, hookErr
			}
		}
		err = tx.Transaction(ctx, func(work record.Tx) error {
			return p.run(ctx, work, &task)
		})
		if hookSkipped(err) {
			return 0, nil
		}
		return task.inserted, err
	})
}

func (t occurrence) insert(ctx context.Context, tx record.Tx, payload []byte, opts Options) (int64, error) {
	limit, err := opts.limitColumns(t.queue)
	if err != nil {
		return 0, err
	}
	within, err := opts.startWithin()
	if err != nil {
		return 0, err
	}
	// The limit counts from the occurrence, however late the scheduler or a hook makes it.
	args := []any{t.id, payload, opts.Priority, opts.due(), t.at, within}
	columns := "concurrency_key,concurrency_limit,reservation_duration,discard_on_conflict,discard_if_waiting"
	if limit != nil {
		columns = "$7,$8,$9,$10,$11"
		args = append(append(args, limit...), opts.Concurrency.OnConflict == DiscardIfWaiting)
	}
	extra, param, args := environmentColumn(ctx, args)
	var id int64
	err = record.ScanRow(ctx, tx, `INSERT INTO grail_jobs.pending(queue,payload,priority,available_at,start_by,
 task_id,concurrency_key,concurrency_limit,reservation_duration,discard_on_conflict,discard_if_waiting`+extra+`)
 SELECT queue,$2,$3,coalesce($4,statement_timestamp()),$5::timestamptz+coalesce($6::interval,start_within),id,`+columns+param+` FROM grail_jobs.recurring_tasks WHERE id=$1 RETURNING id`, args, &id)
	if errors.Is(err, sql.ErrNoRows) && !t.manual {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	return t.recordExecution(ctx, tx, id)
}
func (t occurrence) recordExecution(ctx context.Context, tx record.Tx, id int64) (int64, error) {
	if t.manual {
		return admitted(ctx, tx, id)
	}
	// An AFTER INSERT admission trigger may already have discarded the job.
	tag, err := tx.Exec(ctx, `INSERT INTO grail_jobs.recurring_executions(task_key,run_at,job_id)
 SELECT $1,$2,id FROM grail_jobs.pending WHERE id=$3`, t.key, t.at, id)
	if err != nil || tag == 0 {
		return 0, err
	}
	return id, nil
}

// Recurring makes a task with the queue's name. Unless the options say otherwise, its runs
// don't overlap: one that is due while the last one waits or runs is skipped. Without a
// Concurrency.Key it takes the queue's name, and Discard in place of Keep. The rest stays,
// and so does a key of yours with its OnConflict. For two tasks on one queue, call the
// function Recurring.
func (q Queue[T]) Recurring(spec string, value T, opts Options) (Task, error) {
	if opts.Concurrency.Key == "" {
		opts.Concurrency.Key = string(q)
		if opts.Concurrency.OnConflict == Keep {
			opts.Concurrency.OnConflict = Discard
		}
	}
	return Recurring(string(q), spec, q, value, opts)
}

// Recurring binds a queue to a cron expression.
// Use CRON_TZ= or a trailing IANA name or UTC offset.
// The default is UTC unless overridden by Scheduler.TimeZone.
func Recurring[T any](key, spec string, q Queue[T], value T, opts Options) (Task, error) {
	schedule, err := jobrun.ParseSchedule(spec, "")
	if err != nil {
		return Task{}, err
	}
	if !validText(key) || !jobrun.ValidQueue(string(q)) || strings.TrimSpace(key) == "" || opts.Batch != 0 || !opts.At.IsZero() {
		return Task{}, errors.New("job: recurring tasks require a key, queue and no explicit At or Batch")
	}
	if limitErr := jobrun.ValidStartWithin(opts.StartWithin); limitErr != nil {
		return Task{}, limitErr
	}
	if waitErr := opts.checkWaiting(string(q)); waitErr != nil {
		return Task{}, waitErr
	}
	spec = schedule.Expression()
	payload, err := jobrun.Encode(value)
	if err != nil {
		return Task{}, err
	}
	limit, err := opts.Concurrency.normalized()
	if err != nil {
		return Task{}, err
	}
	return Task{key: key, spec: spec, queue: string(q), payload: payload, priority: opts.Priority, concurrency: limit, startWithin: opts.StartWithin}, nil
}

const insertTask = `INSERT INTO grail_jobs.recurring_tasks AS t(task_key,dynamic,schedule,next_at,queue,payload,priority,concurrency_key,concurrency_limit,reservation_duration,discard_on_conflict,start_within,discard_if_waiting)
 VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13)`
const syncTask = insertTask + ` ON CONFLICT(task_key) DO UPDATE SET
 schedule=excluded.schedule,next_at=CASE WHEN t.schedule=excluded.schedule THEN t.next_at ELSE excluded.next_at END,
 queue=excluded.queue,payload=excluded.payload,priority=excluded.priority,
 concurrency_key=excluded.concurrency_key,concurrency_limit=excluded.concurrency_limit,
 reservation_duration=excluded.reservation_duration,discard_on_conflict=excluded.discard_on_conflict,start_within=excluded.start_within,
 discard_if_waiting=excluded.discard_if_waiting
 WHERE NOT t.dynamic`

func (t Task) arguments(dynamic bool, now time.Time) ([]any, error) {
	next, err := t.Next(now)
	if err != nil {
		return nil, err
	}
	if payloadErr := checkJSONB(t.payload); payloadErr != nil {
		return nil, payloadErr
	}
	limit, err := t.concurrency.columns(t.queue)
	if err != nil {
		return nil, err
	}
	if limit == nil {
		limit = []any{nil, nil, nil, false}
	}
	args := []any{t.key, dynamic, t.spec, next, t.queue, t.payload, t.priority}
	within, err := Options{StartWithin: t.startWithin}.startWithin()
	return append(append(args, limit...), within, t.concurrency.OnConflict == DiscardIfWaiting), err
}

func syncTasks(ctx context.Context, tx record.Tx, tasks []Task, zone string, now time.Time) error {
	args := make([][]any, len(tasks))
	for i, t := range tasks {
		row, err := t.withZone(zone).arguments(false, now)
		if err != nil {
			return err
		}
		args[i] = row
	}
	var counts []int64
	if pipeline, ok := tx.(interface {
		ExecBatch(context.Context, string, [][]any) ([]int64, error)
	}); ok {
		result, err := pipeline.ExecBatch(ctx, syncTask, args)
		if err != nil {
			return err
		}
		if len(result) != len(tasks) {
			return errors.New("job: incomplete scheduler batch")
		}
		counts = result
	} else {
		for _, row := range args {
			//grail:ignore query-in-loop adapters without pipelining execute one statement per task
			n, err := tx.Exec(ctx, syncTask, row...)
			if err != nil {
				return err
			}
			counts = append(counts, n)
		}
	}
	for i, n := range counts {
		if n == 0 {
			return fmt.Errorf("job: dynamic task owns %q", tasks[i].key)
		}
	}
	return nil
}

// Unschedule removes a dynamic task. Jobs already enqueued remain pending.
func Unschedule(ctx context.Context, db record.DB, key string) error {
	if isSQLite(db) {
		return sqliteUnschedule(ctx, db, key)
	}
	if checkErr := checkPostgres(db); checkErr != nil {
		return checkErr
	}
	tag, err := db.Exec(ctx, "DELETE FROM grail_jobs.recurring_tasks WHERE task_key=$1 AND dynamic", key)
	if err == nil && tag == 0 {
		return sql.ErrNoRows
	}
	return err
}

// Scheduler owns one database's static schedule. Dynamic tasks are opt-in.
type Scheduler struct {
	OnError     func(error)
	TimeZone    string // Default for static schedules. Empty means UTC.
	Static      []Task
	Producers   []ScheduledProducer
	Interval    time.Duration
	BatchSize   int // Task rows per page during Sync and Tick. Zero uses DefaultBatchSize.
	Concurrency int // Enqueues in flight during Tick. Values above one require a PostgreSQL pool.
	// CatchUp replays missed occurrences one per task per tick. The default coalesces downtime.
	CatchUp bool
	Dynamic bool
	// KeepRuns is how long Run keeps the record of each scheduled run, or 30 days if it is
	// zero. The newest one of every task stays. A negative value keeps them all.
	KeepRuns time.Duration

	waits *taskWaits // Set while Run ticks.
}

// Sync replaces the static configuration atomically. A nil slice leaves it
// alone. A non-nil empty slice explicitly removes all static tasks.
func (s Scheduler) Sync(ctx context.Context, db record.DB) error {
	if isSQLite(db) {
		return s.sqliteSync(ctx, db)
	}
	if checkErr := checkPostgres(db); checkErr != nil {
		return checkErr
	}
	keys, zone, err := s.configuration()
	if err != nil || s.Static == nil {
		return err
	}
	return db.Transaction(ctx, func(tx record.Tx) error {
		if _, err := tx.Exec(ctx, "LOCK TABLE grail_jobs.recurring_tasks IN EXCLUSIVE MODE"); err != nil {
			return err
		}
		var now time.Time
		if err := record.ScanRow(ctx, tx, "SELECT clock_timestamp()", nil, &now); err != nil {
			return err
		}
		for page := range slices.Chunk(s.Static, s.pageSize()) {
			if err := syncTasks(ctx, tx, page, zone, now); err != nil {
				return err
			}
		}
		_, err := tx.Exec(ctx, "DELETE FROM grail_jobs.recurring_tasks WHERE NOT dynamic AND NOT (task_key=ANY($1))", keys)
		return err
	})
}

// Run synchronizes configuration and polls until cancellation. A failed
// occurrence remains due and is retried after Interval, then after twice as long each time,
// up to five seconds. Other tasks don't wait for it.
func (s Scheduler) Run(ctx context.Context, db record.DB) error {
	if isSQLite(db) {
		return s.sqliteRun(ctx, db)
	}
	if _, err := s.validateRunner(db); err != nil {
		return err
	}
	if s.Interval == 0 {
		s.Interval = 250 * time.Millisecond
	}
	s.OnError = errorHandler("scheduler", s.OnError)
	startup := operationContext(ctx)
	if err := limitCall(startup, limitsFor(ctx).app, func(ctx context.Context) error { return s.Sync(ctx, db) }); err != nil {
		threadError(startup, "schedule_sync", Event{Err: err})
		return err
	}
	return s.runTicks(ctx, db)
}

func (s Scheduler) runTicks(ctx context.Context, db record.DB) error {
	s.waits = new(taskWaits)
	old := s.runClearer()
	return s.everyInterval(ctx, func() bool {
		_, read, err := s.postgresTick(ctx, db)
		if err != nil && ctx.Err() == nil {
			// A tick reports its failures one by one, but not that it ran out of pages.
			if !errors.Is(err, jobrun.ErrWorkLimit) {
				err = reported(ctx, err)
			}
			s.OnError(err)
		}
		if !read {
			return false
		}
		err = limitCall(ctx, limitsFor(ctx).call, func(ctx context.Context) error { return old.tick(ctx, db, time.Now()) })
		if err != nil && ctx.Err() == nil {
			threadError(operationContext(ctx), "schedule_clear", Event{Err: err})
			s.OnError(reported(ctx, err))
		}
		return true
	})
}

// everyInterval ticks until ctx ends, and less often while tick can't read the schedule.
func (s Scheduler) everyInterval(ctx context.Context, tick func() bool) error {
	ticker := time.NewTicker(s.Interval)
	defer ticker.Stop()
	var failures retries
	for ctx.Err() == nil {
		read := tick()
		if wait := failures.wait(!read, s.Interval); !read {
			sleep(ctx, wait)
			ticker.Reset(s.Interval)
			continue
		}
		select {
		case <-ctx.Done():
		case <-ticker.C:
		}
	}
	return nil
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
	zone, err := jobrun.DefaultZone(s.TimeZone)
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
func (t Task) Schedule(ctx context.Context, tx record.Tx) error {
	if isSQLite(tx) {
		return t.sqliteSchedule(ctx, tx)
	}
	if checkErr := checkPostgres(tx); checkErr != nil {
		return checkErr
	}
	var now time.Time
	if err := record.ScanRow(ctx, tx, "SELECT clock_timestamp()", nil, &now); err != nil {
		return err
	}

	args, err := t.arguments(true, now)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, insertTask, args...)
	return err
}

// Resolve returns a task with the scheduler's default time zone applied.
// Sync does this for static tasks. Resolve before Next or Schedule to use
// the same default for previews and dynamic registrations.
func (s Scheduler) Resolve(t Task) (Task, error) {
	if t.spec == "" {
		return Task{}, errors.New("job: empty task")
	}
	zone, err := jobrun.DefaultZone(s.TimeZone)
	if err != nil {
		return Task{}, err
	}
	return t.withZone(zone), nil
}
