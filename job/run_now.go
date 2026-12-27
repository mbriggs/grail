package job

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/sqlite"
)

// RunNow queues a recurring task once, outside its schedule, with the payload,
// priority and concurrency that the task has in the database. It leaves the next run
// as it was. The scheduler here needs only its Producers, which run as they do for a
// scheduled job.
//
// It isn't admitted if the task discards conflicts and one is in the way, or if a
// producer's hook skips it. The job ID is then 0. A task without that option waits
// behind the other job. An unknown key is sql.ErrNoRows.
func (s Scheduler) RunNow(ctx context.Context, db record.DB, key string) (id int64, admitted bool, err error) {
	s.Concurrency = 0 // One task needs no pool, so any transaction will do.
	if isSQLite(db) {
		id, err = s.sqliteRunNow(ctx, db, key)
		return id, id != 0, err
	}
	producers, err := s.validateRunner(db)
	if err != nil {
		return 0, false, err
	}
	start := time.Now()
	_, nested := db.(record.Tx)
	var t occurrence
	id, err = promotionTransaction(ctx, db, func(tx record.Tx) (int64, error) {
		entry := scheduledEntry{occurrence: occurrence{manual: true}}
		// The lock keeps Sync from changing the task between here and the insertion.
		if scanErr := record.ScanRow(ctx, tx, `SELECT id,task_key,queue,schedule,payload,priority,statement_timestamp()
 FROM grail_jobs.recurring_tasks WHERE task_key=$1 FOR SHARE`, []any{key}, &entry.id, &entry.key, &entry.queue, &entry.spec, &entry.payload, &entry.priority, &entry.at); scanErr != nil {
			return 0, scanErr
		}
		t = entry.occurrence
		run := producers[t.queue].run
		if run == nil {
			return entry.insert(ctx, tx, entry.payload, Options{Priority: entry.priority})
		}
		runErr := tx.Transaction(ctx, func(work record.Tx) error { return run(ctx, work, &entry) })
		if hookSkipped(runErr) {
			return 0, nil
		}
		return entry.inserted, runErr
	})
	if err != nil {
		id = 0
	}
	if t.id != 0 || !errors.Is(err, sql.ErrNoRows) { // A hook can fail with ErrNoRows too.
		observer(ctx).emit(ctx, Event{
			Kind: EnqueueRecurring, TaskKey: key, Execution: Execution{JobID: id, Queue: t.queue, ScheduledAt: t.at},
			InTransaction: nested, Skipped: id == 0 && err == nil, Err: err, Duration: time.Since(start),
		})
	}
	return id, id != 0, err
}

func (s Scheduler) sqliteRunNow(ctx context.Context, handle record.DB, key string) (int64, error) {
	if err := s.sqliteValidate(); err != nil {
		return 0, err
	}
	var db sqlite.DB
	var err error
	tx, nested := handle.(record.Tx)
	if nested {
		db, err = sqliteWriterTx(tx)
	} else {
		db, err = sqlite.UnwrapPool(handle)
	}
	if err != nil {
		return 0, err
	}
	start := time.Now()
	entry := sqliteScheduledEntry{sqliteOccurrence: sqliteOccurrence{manual: true}}
	id, err := sqliteTransaction(ctx, db, func(tx *sqlite.Tx) (int64, error) {
		if scanErr := tx.QueryRowContext(ctx, `SELECT id,task_key,queue,schedule,payload,priority,`+sqliteNow+`
 FROM grail_jobs_recurring_tasks WHERE task_key=?`, key).Scan(&entry.id, &entry.key, &entry.queue, &entry.spec, &entry.payload, &entry.priority, &entry.at); scanErr != nil {
			return 0, scanErr
		}
		run := s.sqliteProducerFor(entry.queue).sqlite
		if run == nil {
			return entry.insert(ctx, tx, entry.payload, Options{Priority: entry.priority})
		}
		runErr := sqliteTransactionFunc(ctx, tx, func(work *sqlite.Tx) error { return run(ctx, work, &entry) })
		if hookSkipped(runErr) {
			return 0, nil
		}
		return entry.inserted, runErr
	})
	if err != nil {
		id = 0
	}
	if observe := observer(ctx); observe != nil && (entry.id != 0 || !errors.Is(err, sql.ErrNoRows)) {
		var at time.Time
		if entry.id != 0 {
			at = time.UnixMilli(entry.at).UTC()
		}
		observe(ctx, Event{
			Kind: EnqueueRecurring, TaskKey: key, Execution: Execution{JobID: id, Queue: entry.queue, ScheduledAt: at},
			InTransaction: nested, Skipped: id == 0 && err == nil, Err: err, Duration: time.Since(start),
		})
	}
	return id, err
}

// admitted returns the ID of a job that is still there, or 0. The database removes a
// job that conflicts as soon as it is inserted.
func admitted(ctx context.Context, tx record.Tx, id int64) (int64, error) {
	table, param := "grail_jobs.pending", "$1"
	if tx.Dialect() == arel.SQLite {
		table, param = "grail_jobs_pending", "?"
	}
	var present bool
	if err := record.ScanRow(ctx, tx, "SELECT EXISTS(SELECT 1 FROM "+table+" WHERE id="+param+")", []any{id}, &present); err != nil || !present {
		return 0, err
	}
	return id, nil
}
