package job

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/mbriggs/grail/internal/assert"
	"github.com/mbriggs/grail/internal/errtree"
	"github.com/mbriggs/grail/internal/jobrun"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/sqlite"
)

type sqliteOccurrence struct {
	key, spec, queue string
	cutoff           int64
	id, at           int64
	due              int64 // The stored time, which is earlier than at if that run is too late.
	within           int64 // Milliseconds in which a run may start late, or 0.
	manual           bool  // Someone asked for it, outside the schedule.
}

// Tick tries each due task once. Each occurrence commits independently.
// A failed occurrence stays due and does not prevent later tasks running.
// With a managed transaction, each occurrence gets a savepoint and the count is provisional.
func (s Scheduler) sqliteTick(ctx context.Context, handle record.DB) (_ int, read bool, _ error) {
	var db sqlite.DB
	var err error
	if tx, ok := handle.(record.Tx); ok {
		db, err = sqliteWriterTx(tx)
	} else {
		db, err = sqlite.UnwrapPool(handle)
	}
	if err != nil {
		return 0, true, err
	}
	return s.sqliteTickPages(ctx, db, func(run func(*sqlite.Tx) (int64, error)) (int64, error) {
		return sqliteTransaction(ctx, db, run)
	})
}

type sqliteCommit func(func(*sqlite.Tx) (int64, error)) (int64, error)

func (s Scheduler) sqliteTickPages(ctx context.Context, db sqlite.DB, commit sqliteCommit) (_ int, read bool, _ error) {
	if err := s.sqliteValidate(); err != nil {
		return 0, true, err
	}
	size := s.BatchSize
	if size == 0 {
		size = DefaultBatchSize
	}
	var cutoff, end, after int64
	count := 0
	var failures []error
	for range jobrun.MaxPages {
		if err := ctx.Err(); err != nil {
			return count, true, errors.Join(append(failures, err)...)
		}
		page, err := s.sqlitePage(ctx, db, after, end, cutoff, size)
		if err != nil {
			return count, false, errors.Join(append(failures, err)...)
		}
		if after == 0 {
			cutoff, end = page.cutoff, page.end
		}
		pageStart := after
		for _, o := range page.tasks {
			if err := ctx.Err(); err != nil {
				return count, true, errors.Join(append(failures, err)...)
			}
			if !s.CatchUp {
				o.cutoff = cutoff
			}
			after = o.id
			queued, err := s.sqliteEnqueue(ctx, db, commit, o)
			if err != nil {
				failures = append(failures, err)
			}
			if queued {
				count++
			}
		}
		page.checkAdvance(pageStart, after)
		if len(page.tasks) < size || after >= end {
			return count, true, errors.Join(failures...)
		}
	}
	return count, true, errors.Join(append(failures, jobrun.ErrWorkLimit)...)
}

// sqliteEnqueue queues a run, unless its task failed and has to wait.
func (s Scheduler) sqliteEnqueue(ctx context.Context, db sqlite.DB, commit sqliteCommit, o sqliteOccurrence) (queued bool, err error) {
	run := taskRun{o.id, o.at}
	if s.waits.waiting(run) {
		return false, nil
	}
	id, err := o.enqueue(ctx, db, commit, s.sqliteProducerFor(o.queue))
	s.waits.tried(run, err != nil, s.Interval)
	if err != nil {
		err = fmt.Errorf("job: task %q: %w", o.key, err)
	}
	return id != 0, err
}

type sqliteTaskPage struct {
	tasks       []sqliteOccurrence
	cutoff, end int64
}

// Freeze both bounds on the first read. Close rows before waiting for
// the writer, even when the connection pool holds just one connection.
func (s Scheduler) sqlitePage(ctx context.Context, db sqlite.DB, after, end, cutoff int64, size int) (_ sqliteTaskPage, failure error) {
	var page sqliteTaskPage
	const first = `SELECT id,next_at,task_key,schedule,queue,coalesce(start_within_ms,0),` + sqliteNow + `,(SELECT max(id) FROM grail_jobs_recurring_tasks)
 FROM grail_jobs_recurring_tasks WHERE next_at<=` + sqliteNow + ` AND (? OR NOT dynamic) ORDER BY id LIMIT ?`
	const more = `SELECT id,next_at,task_key,schedule,queue,coalesce(start_within_ms,0),?,? FROM grail_jobs_recurring_tasks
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
		var o sqliteOccurrence
		if err := rows.Scan(&o.id, &o.at, &o.key, &o.spec, &o.queue, &o.within, &page.cutoff, &page.end); err != nil {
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

func (p sqliteTaskPage) checkAdvance(before, after int64) {
	if n := len(p.tasks); n > 0 {
		assert.That(after > before && after == p.tasks[n-1].id, "job: skipped recurring page tail")
	}
}

func (o sqliteOccurrence) enqueue(ctx context.Context, db sqlite.DB, commit sqliteCommit, producer ScheduledProducer) (id int64, err error) {
	if observe := observer(ctx); observe != nil {
		start := time.Now()
		_, nested := db.(*sqlite.Tx)
		defer func() {
			observe(ctx, Event{
				Kind: EnqueueRecurring, TaskKey: o.key,
				Execution:     Execution{Queue: o.queue, JobID: id, ScheduledAt: time.UnixMilli(o.at).UTC()},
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
	o.due = o.at
	if o.cutoff != 0 { // Catching up queues them all.
		fresh, freshErr := jobrun.FreshRun(o.spec, time.UnixMilli(o.at), time.UnixMilli(o.cutoff), time.Duration(o.within)*time.Millisecond)
		if freshErr != nil {
			return 0, freshErr
		}
		o.at = fresh.UnixMilli()
	}
	if producer.sqlite != nil {
		return producer.sqliteEnqueue(ctx, commit, o, next)
	}
	env, err := sqliteEnvironment(ctx)
	if err != nil {
		return 0, err
	}
	return commit(func(tx *sqlite.Tx) (int64, error) {
		// Recheck the observed schedule under the writer lock. Read payload
		// and limits from the current row so a same-time edit takes effect.
		changed, err := tx.ExecContext(ctx, `UPDATE grail_jobs_recurring_tasks SET next_at=?
 WHERE id=? AND next_at=? AND schedule=? AND queue=?`, next.UnixMilli(), o.id, o.due, o.spec, o.queue)
		if err != nil {
			return 0, err
		}
		if n, rowsAffectedErr := changed.RowsAffected(); rowsAffectedErr != nil || n == 0 {
			return 0, rowsAffectedErr
		}
		inserted, err := tx.ExecContext(ctx, `INSERT INTO grail_jobs_pending
 (task_id,queue,payload,priority,key_digest,capacity,duration_ms,discard_conflict,available_at,start_by,environment)
 SELECT id,queue,payload,priority,key_digest,capacity,duration_ms,discard_conflict,`+sqliteNow+`,?+start_within_ms,?
 FROM grail_jobs_recurring_tasks WHERE id=? AND NOT EXISTS
 (SELECT 1 FROM grail_jobs_recurring_executions WHERE task_key=? AND run_at=?)`, o.at, env, o.id, o.key, o.at)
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

func (o sqliteOccurrence) mark(ctx context.Context, tx *sqlite.Tx, id int64) (int64, error) {
	if o.manual {
		return admitted(ctx, tx, id)
	}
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

func (s Scheduler) sqliteService() jobrun.SQLiteService {
	apply, err := s.sqlitePrepare()
	return jobrun.SQLiteService{Validate: func() error { return err }, Sync: apply, Loop: s.sqliteLoop}
}

// Run syncs once and ticks immediately, then every Interval (default
// 250 ms). Tick errors go to the reporter and OnError. A nil
// OnError logs the error type and continues.
func (s Scheduler) sqliteRun(ctx context.Context, handle record.DB) error {
	db, poolErr := sqlite.UnwrapPool(handle)
	if poolErr != nil {
		return poolErr
	}
	return s.sqliteService().Run(ctx, db)
}

func (s Scheduler) sqliteLoop(ctx context.Context, db *sql.DB) error {
	if s.Interval == 0 {
		s.Interval = 250 * time.Millisecond
	}
	notify := jobrun.ErrorHandler("scheduler", s.OnError)
	s.waits = new(taskWaits)
	old := s.runClearer()
	return s.everyInterval(ctx, func() bool {
		_, read, err := s.sqliteTick(ctx, sqlite.Wrap(db))
		sqliteServiceError(ctx, "schedule_tick", err, notify)
		if read {
			sqliteServiceError(ctx, "schedule_clear", old.tick(ctx, sqlite.Wrap(db), time.Now()), notify)
		}
		return read
	})
}
