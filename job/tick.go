package job

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sync"
	"sync/atomic"
	"time"

	"github.com/mbriggs/grail/internal/assert"
	"github.com/mbriggs/grail/internal/jobrun"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/report"
)

func (s Scheduler) pageSize() int {
	if s.BatchSize == 0 {
		return DefaultBatchSize
	}
	return s.BatchSize
}

func (s Scheduler) validate() (map[string]ScheduledProducer, error) {
	if s.Interval < 0 || s.BatchSize < 0 || s.BatchSize > math.MaxInt32 || s.Concurrency < 0 || s.Concurrency > math.MaxInt32 {
		return nil, errors.New("job: invalid scheduler interval, batch size or concurrency")
	}
	if len(s.Producers) == 0 {
		return nil, nil //nolint:nilnil // An empty scheduler has no work.
	}
	byQueue := make(map[string]ScheduledProducer, len(s.Producers))
	for _, producer := range s.Producers {
		if !jobrun.ValidQueue(producer.queue) || producer.run == nil {
			return nil, errors.New("job: invalid scheduled producer")
		}
		if _, ok := byQueue[producer.queue]; ok {
			return nil, fmt.Errorf("job: duplicate scheduled producer for %q", producer.queue)
		}
		byQueue[producer.queue] = producer
	}
	return byQueue, nil
}

func (s Scheduler) validateRunner(db record.DB) (map[string]ScheduledProducer, error) {
	if checkErr := checkPostgres(db); checkErr != nil {
		return nil, checkErr
	}
	if s.Concurrency > 1 && checkPool(db) != nil {
		return nil, errors.New("job: concurrent scheduling requires a pgx pool")
	}
	return s.validate()
}

type occurrence struct {
	cutoff           time.Time
	at               time.Time
	due              time.Time // What the schedule holds, which is before at if an outage made that run too late.
	key, queue, spec string
	id               int64
	within           int64 // Milliseconds in which a run may start late, or 0.
	manual           bool  // Someone asked for it, outside the schedule.
}

const taskWithin = "coalesce((extract(epoch FROM start_within)*1000)::bigint,0) AS within"

// A generic plan cannot estimate how many tasks precede the parameterized
// cutoff. Supply the same current-time bound as the first page so sparse
// schedules can use recurring_due. If the database clock moved backwards,
// only the original cutoff applies. Exactly one branch runs per statement.
const nextTaskPage = `WITH due AS NOT MATERIALIZED (
 SELECT id,next_at,task_key,queue,schedule,` + taskWithin + ` FROM grail_jobs.recurring_tasks
 WHERE next_at<=$1 AND ($2 OR NOT dynamic) AND id>$3 AND id<=$4
)
(SELECT * FROM due WHERE $1<=statement_timestamp() AND next_at<=statement_timestamp() ORDER BY id LIMIT $5)
UNION ALL
(SELECT * FROM due WHERE $1>statement_timestamp() ORDER BY id LIMIT $5)
ORDER BY id`

// Tick attempts at most one due occurrence per task. Freeze both the time
// cutoff and the upper task ID at the first read. Using the immutable ID
// for pagination prevents a late schedule advancing into the next page.
func (s Scheduler) Tick(ctx context.Context, db record.DB) (int, error) {
	if isSQLite(db) {
		count, _, err := s.sqliteTick(ctx, db)
		return count, err
	}
	count, _, err := s.postgresTick(ctx, db)
	return count, err
}

// postgresTick also reports whether it could read the schedule. Only an unreadable one
// makes Run wait longer. A task that fails by itself mustn't delay the others.
func (s Scheduler) postgresTick(ctx context.Context, db record.DB) (_ int, read bool, _ error) {
	producers, err := s.validateRunner(db)
	if err != nil {
		return 0, true, err
	}
	var cutoff time.Time
	var after, end int64
	var count int
	var failures []error
	for range jobrun.MaxPages {
		if err := ctx.Err(); err != nil {
			return count, true, errors.Join(append(failures, err)...)
		}
		var query string
		var args []any
		first := after == 0
		if first {
			query, args = `SELECT id,next_at,task_key,queue,schedule,`+taskWithin+`,statement_timestamp(),
 (SELECT max(id) FROM grail_jobs.recurring_tasks) FROM grail_jobs.recurring_tasks
 WHERE next_at<=statement_timestamp() AND ($1 OR NOT dynamic) ORDER BY id LIMIT $2`, []any{s.Dynamic, s.pageSize()}
		} else {
			query, args = nextTaskPage, []any{cutoff, s.Dynamic, after, end, s.pageSize()}
		}
		var tasks []occurrence
		err := limitCall(ctx, limitsFor(ctx).call, func(ctx context.Context) (err error) {
			//grail:ignore query-in-loop one bounded query per scheduler page
			tasks, err = record.Collect(ctx, db, query, args, func(row record.Scanner) (occurrence, error) {
				var t occurrence
				dest := []any{&t.id, &t.at, &t.key, &t.queue, &t.spec, &t.within}
				if first {
					dest = append(dest, &cutoff, &end)
				}
				scanErr := row.Scan(dest...)
				return t, scanErr
			})
			return err
		})
		if err != nil {
			threadError(operationContext(ctx), "schedule_read", Event{Err: err})
			return count, false, errors.Join(append(failures, err)...)
		}
		if len(tasks) == 0 {
			return count, true, errors.Join(failures...)
		}
		if !s.CatchUp {
			for i := range tasks {
				tasks[i].cutoff = cutoff
			}
		}
		n, err := s.runPage(ctx, db, tasks, producers)
		count += n
		if err != nil {
			failures = append(failures, err)
		}
		if err := ctx.Err(); err != nil {
			return count, true, errors.Join(append(failures, err)...)
		}
		after = tasks[len(tasks)-1].id
		if len(tasks) < s.pageSize() || after >= end {
			return count, true, errors.Join(failures...)
		}
	}
	return count, true, errors.Join(append(failures, jobrun.ErrWorkLimit)...)
}

func (s Scheduler) runPage(ctx context.Context, db record.DB, tasks []occurrence, producers map[string]ScheduledProducer) (int, error) {
	workers := min(max(1, s.Concurrency), len(tasks))
	var cursor atomic.Int64
	var count atomic.Int64
	failures := make([]error, len(tasks))
	run := func() {
		for ctx.Err() == nil {
			i := int(cursor.Add(1)) - 1
			if i >= len(tasks) {
				return
			}
			t := tasks[i]
			occurrence := taskRun{t.id, t.at.UnixMicro()}
			if s.waits.waiting(occurrence) {
				continue
			}
			id, err := t.enqueue(ctx, db, producers[t.queue])
			s.waits.tried(occurrence, err != nil, s.Interval)
			if err != nil {
				failures[i] = fmt.Errorf("job: recurring task %d: %w", t.id, err)
			}
			if id != 0 {
				count.Add(1)
			}
		}
	}
	var group sync.WaitGroup
	for i := 1; i < workers; i++ {
		group.Go(run)
	}
	run()
	group.Wait()
	n := int(count.Load())
	assert.That(n >= 0 && n <= len(tasks), "job: recurring admissions exceed page")
	return n, errors.Join(failures...)
}

func (t occurrence) enqueue(ctx context.Context, db record.DB, producer ScheduledProducer) (id int64, err error) {
	start := time.Now()
	t, freshErr := t.fresh()
	if report.Enabled(ctx) {
		ctx = report.WithFields(report.Scope(ctx), report.Fields{"task": t.key, "queue": t.queue, "scheduled_at": t.at.UTC().Format(time.RFC3339Nano)})
	}
	_, nested := db.(record.Tx)
	if r, _ := ctx.Value(registrationKey{}).(*registration); r != nil {
		r.active.Add(1)
		defer r.active.Add(-1)
	}
	defer func() {
		event := Event{
			Kind: EnqueueRecurring, TaskKey: t.key,
			Execution: Execution{JobID: id, Queue: t.queue, ScheduledAt: t.at}, InTransaction: nested,
			Skipped: id == 0 && err == nil, Err: err, Duration: time.Since(start),
		}
		inner, line := hold(ctx)
		observer(ctx).emit(inner, event)
		threadError(ctx, "schedule_enqueue", event)
		line.release(err)
	}()
	if freshErr != nil {
		return 0, freshErr
	}
	after := t.at
	if t.cutoff.After(after) {
		after = t.cutoff
	}
	next, err := jobrun.NextRun(t.spec, after)
	if err != nil {
		return 0, err
	}
	if nested {
		// The caller's transaction outlives this call, and so may the hooks' use of ctx.
		return t.insertRun(ctx, db, producer, next)
	}
	err = limitCall(ctx, limitsFor(ctx).app, func(ctx context.Context) (err error) {
		id, err = t.insertRun(ctx, db, producer, next)
		return err
	})
	return id, err
}

// fresh skips the runs that an outage made too late, to one that can still start. Without it
// the first run would be queued and dropped, and the last one never queued.
func (t occurrence) fresh() (occurrence, error) {
	t.due = t.at
	if t.cutoff.IsZero() {
		return t, nil // Catching up queues them all.
	}
	var err error
	t.at, err = jobrun.FreshRun(t.spec, t.at, t.cutoff, time.Duration(t.within)*time.Millisecond)
	return t, err
}

// advance moves the schedule to a fresh run, which enqueue_recurring takes from there. It
// reports false if another scheduler has the task or has moved it.
func (t occurrence) advance(ctx context.Context, tx record.DB) (bool, error) {
	n, err := tx.Exec(ctx, `UPDATE grail_jobs.recurring_tasks SET next_at=$5 WHERE id=(SELECT id FROM grail_jobs.recurring_tasks
 WHERE id=$1 AND next_at=$2 AND schedule=$3 AND queue=$4 FOR UPDATE SKIP LOCKED)`, t.id, t.due, t.spec, t.queue, t.at)
	return n == 1, err
}

func (t occurrence) insertRun(ctx context.Context, db record.DB, producer ScheduledProducer, next time.Time) (int64, error) {
	_, nested := db.(record.Tx)
	if producer.run == nil && CurrentEnvironment(ctx) != (Environment{}) {
		producer.run = func(ctx context.Context, tx record.Tx, task *scheduledEntry) error {
			var err error
			task.inserted, err = task.insert(ctx, tx, task.payload, Options{Priority: task.priority})
			return err
		}
	}
	if producer.run != nil {
		return producer.enqueue(ctx, db, t, next)
	}
	// One PostgreSQL statement is atomic. In a caller's transaction, isolate
	// errors using a savepoint so later tasks can still run.
	late := !t.at.Equal(t.due)
	execute := func(conn record.DB) (int64, error) {
		if late {
			if moved, err := t.advance(ctx, conn); !moved || err != nil {
				return 0, err
			}
		}
		var jobID int64
		err := record.ScanRow(ctx, conn, "SELECT grail_jobs.enqueue_recurring($1,$2,$3,$4,$5)", []any{t.id, t.at, t.spec, t.queue, next}, &jobID)
		if err != nil {
			return 0, err
		}
		return jobID, nil
	}
	if late || nested || observer(ctx) != nil {
		return promotionTransaction(ctx, db, func(tx record.Tx) (int64, error) { return execute(tx) })
	}
	return execute(db)
}
