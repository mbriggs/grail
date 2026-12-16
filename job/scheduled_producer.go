package job

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/mbriggs/grail/internal/jobrun"
	"github.com/mbriggs/grail/record"
)

// Occurrence identifies the schedule being submitted. ScheduledAt is
// the original occurrence, even when the job is delayed by its hook.
type Occurrence struct {
	TaskKey     string
	Queue       string
	ScheduledAt time.Time
}

// CurrentOccurrence reports the recurring submission enclosing a hook.
func CurrentOccurrence(ctx context.Context) (Occurrence, bool) {
	o, ok := ctx.Value(jobrun.OccurrenceKey{}).(Occurrence)
	return o, ok
}

// ScheduledProducer binds a typed enqueue hook to one scheduler queue.
// Register the same producers on every scheduler polling a database.
type ScheduledProducer struct {
	queue string
	run   func(context.Context, pgx.Tx, *scheduledEntry) error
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
		if recover() != nil {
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
			if err := record.AfterCommit(tx, func() { committed = task.inserted }); err != nil && !errors.Is(err, record.ErrUnmanagedTransaction) {
				return 0, err
			}
		}
		err = record.TransactionFunc(ctx, tx, func(work pgx.Tx) error {
			return p.run(ctx, work, &task)
		})
		if err == errHookSkipped {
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
	// An AFTER INSERT admission trigger may already have discarded the job.
	tag, err := tx.Exec(ctx, `INSERT INTO grail_jobs.recurring_executions(task_key,run_at,job_id)
 SELECT $1,$2,id FROM grail_jobs.pending WHERE id=$3`, t.key, t.at, id)
	if err != nil || tag.RowsAffected() == 0 {
		return 0, err
	}
	return id, nil
}
