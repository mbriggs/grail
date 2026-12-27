package jobrun

import (
	"context"
	"time"

	"github.com/mbriggs/grail/record"
)

// RunMark is a place in the records of scheduled runs, ordered by time and then by task.
type RunMark struct {
	At  time.Time
	Key string
}

// ClearRuns looks at one page of the records after a mark and before the cutoff, and
// removes those that nothing needs. It returns the mark to go on from, or false after the
// last page. It leaves runs whose job hasn't finished, and the newest of each task that
// still exists, because the task's last run is read from it. A page is bounded by what it
// looks at, so records that stay can't make it search further.
func ClearRuns(ctx context.Context, db record.DB, after RunMark, cutoff time.Time, size int) (next RunMark, more bool, err error) {
	page, err := record.Collect(ctx, db, `SELECT run_at,task_key FROM grail_jobs.recurring_executions
 WHERE (run_at,task_key)>($1,$2) AND run_at<$3 ORDER BY run_at,task_key LIMIT 1 OFFSET $4`,
		[]any{after.At, after.Key, cutoff, size - 1}, func(row record.Scanner) (m RunMark, err error) {
			err = row.Scan(&m.At, &m.Key)
			return m, err
		})
	if err != nil {
		return after, false, err
	}
	// No key is empty, so this leaves out runs at the cutoff.
	last := RunMark{At: cutoff}
	if more = len(page) > 0; more {
		last = page[0]
	}
	_, err = db.Exec(ctx, `DELETE FROM grail_jobs.recurring_executions WHERE (task_key,run_at) IN (
 SELECT e.task_key,e.run_at FROM grail_jobs.recurring_executions e
 WHERE (e.run_at,e.task_key)>($1,$2) AND (e.run_at,e.task_key)<=($3,$4)
 AND NOT EXISTS (SELECT FROM grail_jobs.pending p WHERE p.id=e.job_id)
 AND (NOT EXISTS (SELECT FROM grail_jobs.recurring_tasks t WHERE t.task_key=e.task_key)
  OR EXISTS (SELECT FROM grail_jobs.recurring_executions n WHERE n.task_key=e.task_key AND n.run_at>e.run_at))
 FOR UPDATE OF e SKIP LOCKED)`, after.At, after.Key, last.At, last.Key)
	return last, more, err
}

// SQLiteClearRuns is ClearRuns for SQLite. It finds the page before it takes the writer.
func SQLiteClearRuns(ctx context.Context, db record.DB, after RunMark, cutoff time.Time, size int) (next RunMark, more bool, err error) {
	page, err := record.Collect(ctx, db, `SELECT run_at,task_key FROM grail_jobs_recurring_executions
 WHERE (run_at,task_key)>(?,?) AND run_at<? ORDER BY run_at,task_key LIMIT 1 OFFSET ?`,
		[]any{after.At.UnixMilli(), after.Key, cutoff.UnixMilli(), size - 1}, func(row record.Scanner) (RunMark, error) {
			var at int64
			var m RunMark
			scanErr := row.Scan(&at, &m.Key)
			m.At = time.UnixMilli(at)
			return m, scanErr
		})
	if err != nil {
		return after, false, err
	}
	last := RunMark{At: cutoff}
	if more = len(page) > 0; more {
		last = page[0]
	}
	_, err = db.Exec(ctx, `DELETE FROM grail_jobs_recurring_executions AS e
 WHERE (run_at,task_key)>(?,?) AND (run_at,task_key)<=(?,?)
 AND NOT EXISTS (SELECT 1 FROM grail_jobs_pending WHERE id=e.job_id)
 AND (NOT EXISTS (SELECT 1 FROM grail_jobs_recurring_tasks t WHERE t.task_key=e.task_key)
  OR EXISTS (SELECT 1 FROM grail_jobs_recurring_executions n WHERE n.task_key=e.task_key AND n.run_at>e.run_at))`,
		after.At.UnixMilli(), after.Key, last.At.UnixMilli(), last.Key)
	return last, more, err
}
