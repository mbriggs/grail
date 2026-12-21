package sqlitejob

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/mbriggs/grail/internal/assert"
	"github.com/mbriggs/grail/internal/errtree"
	"github.com/mbriggs/grail/internal/jobrun"
	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/sqlite"
)

type occurrence struct {
	key, spec, queue string
	cutoff           int64
	id, at           int64
}

// Tick tries each due task once. Each occurrence commits independently.
// A failed occurrence stays due and does not prevent later tasks running.
// With a managed transaction, each occurrence gets a savepoint and the count is provisional.
func (s Scheduler) Tick(ctx context.Context, handle record.DB) (int, error) {
	var db sqlite.DB
	var err error
	if tx, ok := handle.(record.Tx); ok {
		db, err = writerTx(tx)
	} else {
		db, err = sqlite.UnwrapPool(handle)
	}
	if err != nil {
		return 0, err
	}
	return s.tick(ctx, db, func(run func(*sqlite.Tx) (int64, error)) (int64, error) {
		return sqlite.Transaction(ctx, db, run)
	})
}

type transaction func(func(*sqlite.Tx) (int64, error)) (int64, error)

func (s Scheduler) tick(ctx context.Context, db sqlite.DB, commit transaction) (int, error) {
	if err := s.validate(); err != nil {
		return 0, err
	}
	size := s.BatchSize
	if size == 0 {
		size = job.DefaultBatchSize
	}
	var cutoff, end, after int64
	count := 0
	var failures []error
	for range jobrun.MaxPages {
		if err := ctx.Err(); err != nil {
			return count, errors.Join(append(failures, err)...)
		}
		page, err := s.page(ctx, db, after, end, cutoff, size)
		if err != nil {
			return count, errors.Join(append(failures, err)...)
		}
		if after == 0 {
			cutoff, end = page.cutoff, page.end
		}
		pageStart := after
		for _, o := range page.tasks {
			if err := ctx.Err(); err != nil {
				return count, errors.Join(append(failures, err)...)
			}
			if !s.CatchUp {
				o.cutoff = cutoff
			}
			id, err := o.enqueue(ctx, db, commit, s.producerFor(o.queue))
			if err != nil {
				failures = append(failures, fmt.Errorf("sqlitejob: task %q: %w", o.key, err))
			}
			if id != 0 {
				count++
			}
			after = o.id
		}
		page.checkAdvance(pageStart, after)
		if len(page.tasks) < size || after >= end {
			return count, errors.Join(failures...)
		}
	}
	return count, errors.Join(append(failures, jobrun.ErrWorkLimit)...)
}

type taskPage struct {
	tasks       []occurrence
	cutoff, end int64
}

// Freeze both bounds on the first read. Close rows before waiting for
// the writer, even when the connection pool holds just one connection.
func (s Scheduler) page(ctx context.Context, db sqlite.DB, after, end, cutoff int64, size int) (_ taskPage, failure error) {
	var page taskPage
	const first = `SELECT id,next_at,task_key,schedule,queue,` + nowSQL + `,(SELECT max(id) FROM grail_jobs_recurring_tasks)
 FROM grail_jobs_recurring_tasks WHERE next_at<=` + nowSQL + ` AND (? OR NOT dynamic) ORDER BY id LIMIT ?`
	const more = `SELECT id,next_at,task_key,schedule,queue,?,? FROM grail_jobs_recurring_tasks
 WHERE next_at<=?1 AND id<=?2 AND id>? AND (? OR NOT dynamic) ORDER BY id LIMIT ?`
	var rows *sql.Rows
	var err error
	if after == 0 {
		rows, err = db.QueryContext(ctx, first, s.Dynamic, size)
	} else {
		rows, err = db.QueryContext(ctx, more, cutoff, end, after, s.Dynamic, size)
	}
	if err != nil {
		return page, err
	}
	defer func() { errtree.Append(&failure, rows.Close()) }()
	for rows.Next() {
		var o occurrence
		if err := rows.Scan(&o.id, &o.at, &o.key, &o.spec, &o.queue, &page.cutoff, &page.end); err != nil {
			return page, err
		}
		if o.id <= after || o.id > page.end {
			return page, jobrun.ErrInvalidPayload
		}
		after = o.id
		page.tasks = append(page.tasks, o)
	}
	return page, rows.Err()
}

func (p taskPage) checkAdvance(before, after int64) {
	if n := len(p.tasks); n > 0 {
		assert.That(after > before && after == p.tasks[n-1].id, "sqlitejob: skipped recurring page tail")
	}
}

func (o occurrence) enqueue(ctx context.Context, db sqlite.DB, commit transaction, producer ScheduledProducer) (id int64, err error) {
	if observe := observer(ctx); observe != nil {
		start := time.Now()
		_, nested := db.(*sqlite.Tx)
		defer func() {
			observe(ctx, job.Event{
				Kind: job.EnqueueRecurring, TaskKey: o.key,
				Execution:     job.Execution{Queue: o.queue, JobID: id, ScheduledAt: time.UnixMilli(o.at).UTC()},
				InTransaction: nested, Skipped: id == 0 && err == nil, Err: err, Duration: time.Since(start),
			})
		}()
	}

	schedule, err := jobrun.ParseSchedule(o.spec, "")
	if err != nil {
		return 0, err
	}
	after := max(o.at, o.cutoff)
	next, err := schedule.Next(time.UnixMilli(after))
	if err != nil {
		return 0, err
	}
	if producer.run != nil {
		return producer.enqueue(ctx, commit, o, next)
	}
	env, err := environment(ctx)
	if err != nil {
		return 0, err
	}
	return commit(func(tx *sqlite.Tx) (int64, error) {
		// Recheck the observed schedule under the writer lock. Read payload
		// and limits from the current row so a same-time edit takes effect.
		changed, err := tx.ExecContext(ctx, `UPDATE grail_jobs_recurring_tasks SET next_at=?
 WHERE id=? AND next_at=? AND schedule=? AND queue=?`, next.UnixMilli(), o.id, o.at, o.spec, o.queue)
		if err != nil {
			return 0, err
		}
		if n, rowsAffectedErr := changed.RowsAffected(); rowsAffectedErr != nil || n == 0 {
			return 0, rowsAffectedErr
		}
		inserted, err := tx.ExecContext(ctx, `INSERT INTO grail_jobs_pending
 (queue,payload,priority,key_digest,capacity,duration_ms,discard_conflict,available_at,environment)
 SELECT queue,payload,priority,key_digest,capacity,duration_ms,discard_conflict,`+nowSQL+`,?
 FROM grail_jobs_recurring_tasks WHERE id=? AND NOT EXISTS
 (SELECT 1 FROM grail_jobs_recurring_executions WHERE task_key=? AND run_at=?)`, env, o.id, o.key, o.at)
		if err != nil {
			return 0, err
		}
		if n, rowsAffectedErr := inserted.RowsAffected(); rowsAffectedErr != nil || n == 0 {
			return 0, rowsAffectedErr
		}
		id, err := inserted.LastInsertId()
		if err != nil {
			return 0, err
		}
		return o.mark(ctx, tx, id)
	})
}

func (o occurrence) mark(ctx context.Context, tx *sqlite.Tx, id int64) (int64, error) {
	// A conflict-discard trigger may have removed the inserted job.
	marked, err := tx.ExecContext(ctx, `INSERT INTO grail_jobs_recurring_executions(task_key,run_at,job_id)
 SELECT ?,?,id FROM grail_jobs_pending WHERE id=?`, o.key, o.at, id)
	if err != nil {
		return 0, err
	}
	n, err := marked.RowsAffected()
	if err != nil || n == 0 {
		return 0, err
	}
	return id, nil
}

func (s Scheduler) service() jobrun.SQLiteService {
	apply, err := s.prepare()
	return jobrun.SQLiteService{Validate: func() error { return err }, Sync: apply, Loop: s.loop}
}

// Process synchronizes static tasks once at group startup.
func (s Scheduler) Process(name string) job.Process { return job.SQLiteProcess(name, s.service()) }

// Run syncs once and ticks immediately, then every Interval (default
// 250 ms). Tick errors go to the reporter and OnError. A nil
// OnError logs the error type and continues.
func (s Scheduler) Run(ctx context.Context, handle record.DB) error {
	db, poolErr := sqlite.UnwrapPool(handle)
	if poolErr != nil {
		return poolErr
	}
	return s.service().Run(ctx, db)
}

func (s Scheduler) loop(ctx context.Context, db *sql.DB) error {
	if s.Interval == 0 {
		s.Interval = 250 * time.Millisecond
	}
	notify := jobrun.ErrorHandler("scheduler", s.OnError)
	ticker := time.NewTicker(s.Interval)
	defer ticker.Stop()
	for ctx.Err() == nil {
		_, err := s.Tick(ctx, sqlite.Wrap(db))
		serviceError(ctx, "schedule_tick", err, notify)
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
	return nil
}
