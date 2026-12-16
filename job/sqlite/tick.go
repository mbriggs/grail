package sqlitejob

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/mbriggs/grail/internal/jobrun"
	engine "github.com/mbriggs/grail/internal/sqlitejob"
	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/report"
)

type occurrence struct {
	id, at           int64
	key, spec, queue string
}

// Tick tries each due task once. Each occurrence commits independently.
// A failed occurrence stays due and does not prevent later tasks running.
func (s Scheduler) Tick(ctx context.Context, db *sql.DB) (int, error) {
	return s.tick(ctx, db, func(run func(*sqlite.Tx) (int64, error)) (int64, error) {
		return sqlite.Transaction(ctx, db, run)
	})
}

// TickTx isolates each occurrence in a savepoint. The count remains
// provisional until the caller commits the transaction.
func (s Scheduler) TickTx(ctx context.Context, tx *sqlite.Tx) (int, error) {
	return s.tick(ctx, tx, func(run func(*sqlite.Tx) (int64, error)) (int64, error) {
		return sqlite.Savepoint(ctx, tx, run)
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
	for {
		page, err := s.page(ctx, db, after, end, cutoff, size)
		if err != nil {
			return count, errors.Join(append(failures, err)...)
		}
		if after == 0 {
			cutoff, end = page.cutoff, page.end
		}
		for _, o := range page.tasks {
			if err := ctx.Err(); err != nil {
				return count, errors.Join(append(failures, err)...)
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
		if len(page.tasks) < size || after >= end {
			return count, errors.Join(failures...)
		}
	}
}

type taskPage struct {
	cutoff, end int64
	tasks       []occurrence
}

// Freeze both bounds on the first read. Close rows before waiting for
// the writer, even when the connection pool holds just one connection.
func (s Scheduler) page(ctx context.Context, db sqlite.DB, after, end, cutoff int64, size int) (taskPage, error) {
	var page taskPage
	const first = `SELECT id,next_at,task_key,schedule,queue,` + engine.NowSQL + `,(SELECT max(id) FROM grail_jobs_recurring_tasks)
 FROM grail_jobs_recurring_tasks WHERE next_at<=` + engine.NowSQL + ` AND (? OR NOT dynamic) ORDER BY id LIMIT ?`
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
	defer rows.Close()
	for rows.Next() {
		var o occurrence
		if err := rows.Scan(&o.id, &o.at, &o.key, &o.spec, &o.queue, &page.cutoff, &page.end); err != nil {
			return page, err
		}
		page.tasks = append(page.tasks, o)
	}
	return page, rows.Err()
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

	schedule, err := job.ParseSchedule(o.spec, "")
	if err != nil {
		return 0, err
	}
	next, err := schedule.Next(time.UnixMilli(o.at))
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
		if n, err := changed.RowsAffected(); err != nil || n == 0 {
			return 0, err
		}
		inserted, err := tx.ExecContext(ctx, `INSERT INTO grail_jobs_pending
 (queue,payload,priority,key_digest,capacity,duration_ms,discard_conflict,available_at,environment)
 SELECT queue,payload,priority,key_digest,capacity,duration_ms,discard_conflict,`+engine.NowSQL+`,?
 FROM grail_jobs_recurring_tasks WHERE id=? AND NOT EXISTS
 (SELECT 1 FROM grail_jobs_recurring_executions WHERE task_key=? AND run_at=?)`, env, o.id, o.key, o.at)
		if err != nil {
			return 0, err
		}
		if n, err := inserted.RowsAffected(); err != nil || n == 0 {
			return 0, err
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

func (s Scheduler) service() job.SQLiteService {
	apply, err := s.prepare()
	return job.SQLiteService{Validate: func() error { return err }, Sync: apply, Loop: s.loop, Lifecycle: s.Lifecycle, OnError: s.OnError}
}

// Process synchronizes static tasks once at group startup.
func (s Scheduler) Process(name string) job.Process { return s.service().Process(name) }

// Run syncs once and ticks immediately, then every Interval (default
// 250 ms). Tick errors go to the reporter and OnError. A nil
// OnError logs the error type and continues.
func (s Scheduler) Run(ctx context.Context, db *sql.DB) error {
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
		if _, err := s.Tick(ctx, db); err != nil && ctx.Err() == nil {
			report.Send(report.Scope(ctx), err, report.Options{Unhandled: true, Source: "application.solid_queue", Fields: report.Fields{"operation": "schedule_tick"}})
			notify(err)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
	return nil
}
