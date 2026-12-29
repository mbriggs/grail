package jobtest

import (
	"testing"
	"time"

	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/internal/jobrun"
	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/record"
)

// Job is one that waits on a queue. At is when it is due, which is in the past if it only
// waits for a worker.
type Job[T any] struct {
	Value    T
	At       time.Time
	ID       int64
	Priority int32
}

// Waiting returns the jobs on a queue that no worker has claimed, in the order in which they
// were enqueued. Those that are scheduled, will be tried again or wait for a concurrency
// limit are there too. Failed ones aren't, so use the queue's Failures for them.
func Waiting[T any](t testing.TB, db record.DB, queue job.Queue[T]) []Job[T] {
	t.Helper()
	check(t, db, string(queue))
	query := "SELECT id,payload,priority,available_at FROM grail_jobs.pending WHERE queue=$1 AND claim_token IS NULL AND failed_at IS NULL ORDER BY id"
	if db.Dialect() == arel.SQLite {
		query = "SELECT id,payload,priority,available_at FROM grail_jobs_pending WHERE queue=? AND token IS NULL AND failed_at IS NULL ORDER BY id"
	}
	rows, err := db.Query(t.Context(), query, string(queue))
	if err != nil {
		t.Fatalf("jobtest: queue %s: %v", queue, err)
	}
	defer func() { _ = rows.Close() }() // Err reports what matters.
	var jobs []Job[T]
	for rows.Next() {
		var j Job[T]
		var payload []byte
		var due int64
		at := any(&j.At)
		if db.Dialect() == arel.SQLite {
			at = &due
		}
		if err := rows.Scan(&j.ID, &payload, &j.Priority, at); err != nil {
			t.Fatalf("jobtest: queue %s: %v", queue, err)
		}
		if db.Dialect() == arel.SQLite {
			j.At = time.UnixMilli(due)
		}
		j.At = j.At.UTC()
		if err := jobrun.Decode(payload, &j.Value); err != nil {
			t.Fatalf("jobtest: job %d on queue %s: %v", j.ID, queue, err)
		}
		jobs = append(jobs, j)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("jobtest: queue %s: %v", queue, err)
	}
	return jobs
}

// Clear removes every job on a queue, whatever its state, so that a test can look at what
// comes next. It returns how many there were. A batch counts its removed jobs as completed,
// which can queue the batch's callbacks.
func Clear[Q ~string](t testing.TB, db record.DB, queue Q) int64 {
	t.Helper()
	return update(t, db, string(queue), "DELETE FROM grail_jobs.pending WHERE queue=$1", "DELETE FROM grail_jobs_pending WHERE queue=?")
}
