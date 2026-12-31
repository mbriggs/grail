package job

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/mbriggs/grail/internal/assert"
	"github.com/mbriggs/grail/internal/errtree"
	"github.com/mbriggs/grail/internal/jobrun"
	"github.com/mbriggs/grail/record/sqlite"
)

type sqliteScheduledEntry struct {
	payload []byte
	sqliteOccurrence
	inserted int64
	priority int32
}

// Scheduled wraps static and dynamic tasks. Call next once synchronously
// to enqueue the edited entry. Returning nil without next skips this run
// and rolls back hook writes. An error leaves the occurrence due.
// Empty Concurrency inherits the task's stored reservation, and a zero StartWithin its limit.
func (p Producer[T]) sqliteScheduled() func(context.Context, *sqlite.Tx, *sqliteScheduledEntry) error {
	return func(ctx context.Context, tx *sqlite.Tx, t *sqliteScheduledEntry) error {
		ctx = context.WithValue(ctx, jobrun.OccurrenceKey{}, Occurrence{TaskKey: t.key, Queue: t.queue, ScheduledAt: time.UnixMilli(t.at).UTC()})
		e := Entry[T]{Options: Options{Priority: t.priority}}
		encode, err := jobrun.Stored(t.payload, &e.Value, jobrun.Encode)
		if err != nil {
			return err
		}
		return p.AroundEnqueue.run(ctx, tx, &e, func(inner context.Context) error {
			if e.Options.Batch != 0 {
				return errors.New("job: recurring jobs cannot join a batch")
			}
			data, err := encode()
			if err != nil {
				return err
			}
			t.inserted, err = t.insert(inner, tx, data, e.Options)
			return err
		})
	}
}

func (s Scheduler) sqliteProducerFor(queue string) ScheduledProducer {
	for _, p := range s.Producers {
		if p.queue == queue {
			return p
		}
	}
	return ScheduledProducer{}
}

func (p ScheduledProducer) sqliteEnqueue(ctx context.Context, commit sqliteCommit, o sqliteOccurrence, next time.Time) (id int64, err error) {
	var committed int64
	defer func() {
		if v := recover(); v != nil {
			assert.Rethrow(v)
			id, err = committed, errors.New("job: panic during recurring enqueue")
		}
	}()
	return commit(func(tx *sqlite.Tx) (int64, error) {
		task := sqliteScheduledEntry{sqliteOccurrence: o}
		var recorded bool
		err := tx.QueryRowContext(ctx, `UPDATE grail_jobs_recurring_tasks SET next_at=?
 WHERE id=? AND next_at=? AND schedule=? AND queue=? AND task_key=?
 RETURNING payload,priority,EXISTS(SELECT 1 FROM grail_jobs_recurring_executions WHERE task_key=? AND run_at=?)`, next.UnixMilli(), o.id, o.due, o.spec, o.queue, o.key, o.key, o.at).Scan(&task.payload, &task.priority, &recorded)
		if errors.Is(err, sql.ErrNoRows) {
			return 0, nil
		}
		if err != nil || recorded {
			return 0, err
		}
		// Record the durable ID before running application commit callbacks.
		if afterCommitErr := tx.AfterCommit(func() { committed = task.inserted }); afterCommitErr != nil {
			return 0, afterCommitErr
		}
		err = sqliteTransactionFunc(ctx, tx, func(work *sqlite.Tx) error { return p.sqlite(ctx, work, &task) })
		if errtree.Exact(err, jobrun.ErrHookSkipped) {
			return 0, nil
		}
		return task.inserted, err
	})
}

func (t sqliteScheduledEntry) insert(ctx context.Context, tx *sqlite.Tx, data []byte, opts Options) (int64, error) {
	env, err := sqliteEnvironment(ctx)
	if err != nil {
		return 0, err
	}
	due, err := sqliteDueMillis(opts.At)
	if err != nil {
		return 0, err
	}
	cols := "key_digest,capacity,duration_ms,discard_conflict"
	within, err := sqliteStartWithin(opts.StartWithin)
	if err != nil {
		return 0, err
	}
	// The limit counts from the occurrence, however late the scheduler or a hook makes it.
	args := []any{data, opts.Priority, due, t.at, within, env}
	if waitErr := opts.checkWaiting(t.queue); waitErr != nil {
		return 0, waitErr
	}
	if opts.Concurrency != (Concurrency{}) {
		limit, limitColumnsErr := sqliteLimitColumns(t.queue, jobrun.Concurrency(opts.Concurrency))
		if limitColumnsErr != nil {
			return 0, limitColumnsErr
		}
		cols = "?,?,?,?"
		args = append(args, limit[:]...)
	}
	args = append(args, t.id)
	var id int64
	err = tx.QueryRowContext(ctx, `INSERT INTO grail_jobs_pending(task_id,queue,payload,priority,available_at,start_by,environment,key_digest,capacity,duration_ms,discard_conflict)
 SELECT id,queue,?,?,coalesce(?,`+sqliteNow+`),?+coalesce(?,start_within_ms),?,`+cols+` FROM grail_jobs_recurring_tasks WHERE id=? RETURNING id`, args...).Scan(&id)
	if err != nil {
		return 0, err
	}
	return t.mark(ctx, tx, id)
}
