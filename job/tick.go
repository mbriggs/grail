//go:build !grail_sqlite

package job

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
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
	if _, ok := db.(*pgxpool.Pool); !ok && s.Concurrency > 1 {
		return nil, errors.New("job: concurrent scheduling requires a pgx pool")
	}
	return s.validate()
}

type occurrence struct {
	cutoff           time.Time
	at               time.Time
	key, queue, spec string
	id               int64
}

// A generic plan cannot estimate how many tasks precede the parameterized
// cutoff. Supply the same current-time bound as the first page so sparse
// schedules can use recurring_due. If the database clock moved backwards,
// only the original cutoff applies. Exactly one branch runs per statement.
const nextTaskPage = `WITH due AS NOT MATERIALIZED (
 SELECT id,next_at,task_key,queue,schedule FROM grail_jobs.recurring_tasks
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
	producers, err := s.validateRunner(db)
	if err != nil {
		return 0, err
	}
	var cutoff time.Time
	var after, end int64
	var count int
	var failures []error
	for range jobrun.MaxPages {
		if err := ctx.Err(); err != nil {
			return count, errors.Join(append(failures, err)...)
		}
		var rows pgx.Rows
		var err error
		first := after == 0
		if first {
			//grail:ignore query-in-loop one bounded query per scheduler page
			rows, err = db.Query(ctx, `SELECT id,next_at,task_key,queue,schedule,statement_timestamp(),
 (SELECT max(id) FROM grail_jobs.recurring_tasks) FROM grail_jobs.recurring_tasks
 WHERE next_at<=statement_timestamp() AND ($1 OR NOT dynamic) ORDER BY id LIMIT $2`, s.Dynamic, s.pageSize())
		} else {
			//grail:ignore query-in-loop one bounded query per scheduler page
			rows, err = db.Query(ctx, nextTaskPage, cutoff, s.Dynamic, after, end, s.pageSize())
		}
		if err != nil {
			threadError(operationContext(ctx), "schedule_read", Event{Err: err})
			return count, errors.Join(append(failures, err)...)
		}
		tasks, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (occurrence, error) {
			var t occurrence
			dest := []any{&t.id, &t.at, &t.key, &t.queue, &t.spec}
			if first {
				dest = append(dest, &cutoff, &end)
			}
			scanErr := row.Scan(dest...)
			return t, scanErr
		})
		if err != nil {
			threadError(operationContext(ctx), "schedule_read", Event{Err: err})
			return count, errors.Join(append(failures, err)...)
		}
		if len(tasks) == 0 {
			return count, errors.Join(failures...)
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
			return count, errors.Join(append(failures, err)...)
		}
		after = tasks[len(tasks)-1].id
		if len(tasks) < s.pageSize() || after >= end {
			return count, errors.Join(failures...)
		}
	}
	return count, errors.Join(append(failures, jobrun.ErrWorkLimit)...)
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
			id, err := t.enqueue(ctx, db, producers[t.queue])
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
	if report.Enabled(ctx) {
		ctx = report.WithFields(report.Scope(ctx), report.Fields{"task": t.key, "queue": t.queue, "scheduled_at": t.at.UTC().Format(time.RFC3339Nano)})
	}
	_, nested := db.(pgx.Tx)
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
		observer(ctx).emit(ctx, event)
		threadError(ctx, "schedule_enqueue", event)
	}()
	after := t.at
	if t.cutoff.After(after) {
		after = t.cutoff
	}
	next, err := nextRun(t.spec, after)
	if err != nil {
		return 0, err
	}
	if producer.run == nil && CurrentEnvironment(ctx) != (Environment{}) {
		producer.run = func(ctx context.Context, tx pgx.Tx, task *scheduledEntry) error {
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
	execute := func(conn record.DB) (int64, error) {
		rows, err := conn.Query(ctx, "SELECT grail_jobs.enqueue_recurring($1,$2,$3,$4,$5)", t.id, t.at, t.spec, t.queue, next)
		if err != nil {
			return 0, err
		}
		// A deferred constraint can fail after the server sent the result row.
		jobID, err := pgx.CollectExactlyOneRow(rows, pgx.RowTo[int64])
		if err != nil {
			return 0, err
		}
		return jobID, nil
	}
	if nested || observer(ctx) != nil {
		return promotionTransaction(ctx, db, func(tx pgx.Tx) (int64, error) { return execute(tx) })
	}
	return execute(db)
}
