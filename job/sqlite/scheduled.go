package sqlitejob

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/mbriggs/grail/internal/assert"
	"github.com/mbriggs/grail/internal/errtree"
	"github.com/mbriggs/grail/internal/jobrun"
	engine "github.com/mbriggs/grail/internal/sqlitejob"
	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/record/sqlite"
)

// ScheduledProducer applies a typed enqueue hook to one recurring queue.
// Register the same producers on every scheduler polling the database.
type ScheduledProducer struct {
	run   func(context.Context, *sqlite.Tx, *scheduledEntry) error
	queue string
}

type scheduledEntry struct {
	payload []byte
	occurrence
	inserted int64
	priority int32
}

// Scheduled wraps static and dynamic tasks. Call next once synchronously
// to enqueue the edited entry. Returning nil without next skips this run
// and rolls back hook writes. An error leaves the occurrence due.
// Empty Concurrency inherits the task's stored reservation.
func (p Producer[T]) Scheduled() ScheduledProducer {
	return ScheduledProducer{queue: string(p.Queue), run: func(ctx context.Context, tx *sqlite.Tx, t *scheduledEntry) error {
		ctx = context.WithValue(ctx, jobrun.OccurrenceKey{}, job.Occurrence{TaskKey: t.key, Queue: t.queue, ScheduledAt: time.UnixMilli(t.at).UTC()})
		e := Entry[T]{Options: Options{Priority: t.priority}}
		encode, err := jobrun.Stored(t.payload, &e.Value, jobrun.Encode)
		if err != nil {
			return err
		}
		return p.AroundEnqueue.run(ctx, tx, &e, func(inner context.Context) error {
			if e.Options.Batch != 0 {
				return errors.New("sqlitejob: recurring jobs cannot join a batch")
			}
			data, err := encode()
			if err != nil {
				return err
			}
			t.inserted, err = t.insert(inner, tx, data, e.Options)
			return err
		})
	}}
}

func (s Scheduler) producerFor(queue string) ScheduledProducer {
	for _, p := range s.Producers {
		if p.queue == queue {
			return p
		}
	}
	return ScheduledProducer{}
}

func (p ScheduledProducer) enqueue(ctx context.Context, commit transaction, o occurrence, next time.Time) (id int64, err error) {
	var committed int64
	defer func() {
		if v := recover(); v != nil {
			assert.Rethrow(v)
			id, err = committed, errors.New("sqlitejob: panic during recurring enqueue")
		}
	}()
	return commit(func(tx *sqlite.Tx) (int64, error) {
		task := scheduledEntry{occurrence: o}
		var recorded bool
		err := tx.QueryRowContext(ctx, `UPDATE grail_jobs_recurring_tasks SET next_at=?
 WHERE id=? AND next_at=? AND schedule=? AND queue=? AND task_key=?
 RETURNING payload,priority,EXISTS(SELECT 1 FROM grail_jobs_recurring_executions WHERE task_key=? AND run_at=?)`, next.UnixMilli(), o.id, o.at, o.spec, o.queue, o.key, o.key, o.at).Scan(&task.payload, &task.priority, &recorded)
		if errors.Is(err, sql.ErrNoRows) {
			return 0, nil
		}
		if err != nil || recorded {
			return 0, err
		}
		// Record the durable ID before running application commit callbacks.
		if afterCommitErr := sqlite.AfterCommit(tx, func() { committed = task.inserted }); afterCommitErr != nil {
			return 0, afterCommitErr
		}
		err = sqlite.TransactionFunc(ctx, tx, func(work *sqlite.Tx) error { return p.run(ctx, work, &task) })
		if errtree.Exact(err, jobrun.ErrHookSkipped) {
			return 0, nil
		}
		return task.inserted, err
	})
}

func (t scheduledEntry) insert(ctx context.Context, tx *sqlite.Tx, data []byte, opts Options) (int64, error) {
	env, err := environment(ctx)
	if err != nil {
		return 0, err
	}
	due, err := engine.DueMillis(opts.At)
	if err != nil {
		return 0, err
	}
	cols := "key_digest,capacity,duration_ms,discard_conflict"
	args := []any{data, opts.Priority, due, env}
	if opts.Concurrency != (job.Concurrency{}) {
		limit, limitColumnsErr := engine.LimitColumns(t.queue, jobrun.Concurrency(opts.Concurrency))
		if limitColumnsErr != nil {
			return 0, limitColumnsErr
		}
		cols = "?,?,?,?"
		args = append(args, limit[:]...)
	}
	args = append(args, t.id)
	var id int64
	err = tx.QueryRowContext(ctx, `INSERT INTO grail_jobs_pending(queue,payload,priority,available_at,environment,key_digest,capacity,duration_ms,discard_conflict)
 SELECT queue,?,?,coalesce(?,`+engine.NowSQL+`),?,`+cols+` FROM grail_jobs_recurring_tasks WHERE id=? RETURNING id`, args...).Scan(&id)
	if err != nil {
		return 0, err
	}
	return t.mark(ctx, tx, id)
}
