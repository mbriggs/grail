// Package jobtest runs queued jobs in an application's tests without waiting
// for a schedule, a retry delay or a lease.
package jobtest

import (
	"testing"

	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/record"
)

// Work polls once. It fails the test unless a job ran and succeeded. Check what
// the job did yourself. Call poll directly to inspect an expected error.
func Work(t testing.TB, poll job.Poll) {
	t.Helper()
	if worked, err := poll(t.Context()); err != nil {
		t.Fatalf("jobtest: job failed: %v", err)
	} else if !worked {
		t.Fatal("jobtest: no job was ready")
	}
}

// Idle polls once and fails the test if a job was ready.
func Idle(t testing.TB, poll job.Poll) {
	t.Helper()
	if worked, err := poll(t.Context()); err != nil {
		t.Fatalf("jobtest: poll failed: %v", err)
	} else if worked {
		t.Fatal("jobtest: a job was ready")
	}
}

// MakeDue makes every waiting job on a queue eligible now, whether it was
// scheduled or is backing off after a failure. It returns how many jobs were
// waiting, including any already due. Claimed and parked jobs stay as
// they are, and a paused queue stays paused. If a worker lost its acknowledgement, the job is still claimed. Use
// ExpireLeases for that.
//
// Jobs waiting for another job to release a concurrency limit are not counted,
// since time alone can't start them. Call the queue's poller next.
func MakeDue[Q ~string](t testing.TB, db record.DB, queue Q) int64 {
	t.Helper()
	return update(t, db, string(queue),
		"UPDATE grail_jobs.pending SET available_at=least(available_at,statement_timestamp()) WHERE queue=$1 AND claim_token IS NULL AND failed_at IS NULL AND NOT blocked",
		"UPDATE grail_jobs_pending SET available_at=min(available_at,"+sqliteNow+") WHERE queue=? AND token IS NULL AND failed_at IS NULL AND admission<>'blocked'")
}

// ExpireLeases ends the lease on every claimed job in a queue, as if its worker
// had died. It returns how many jobs were claimed. A later poll can claim them
// again, which counts another attempt. A handler that is still running keeps
// running and then loses its claim, so its external effects can happen twice.
func ExpireLeases[Q ~string](t testing.TB, db record.DB, queue Q) int64 {
	t.Helper()
	return update(t, db, string(queue),
		"UPDATE grail_jobs.pending SET available_at=least(available_at,statement_timestamp()) WHERE queue=$1 AND claim_token IS NOT NULL AND failed_at IS NULL",
		"UPDATE grail_jobs_pending SET available_at=min(available_at,"+sqliteNow+") WHERE queue=? AND token IS NOT NULL AND failed_at IS NULL")
}

// MissStart lets the job.Options.StartWithin of every waiting job on a queue run out. It
// returns how many jobs had one. The next poll drops such a job, or fails it in a batch.
func MissStart[Q ~string](t testing.TB, db record.DB, queue Q) int64 {
	t.Helper()
	return update(t, db, string(queue),
		"UPDATE grail_jobs.pending SET start_by=least(start_by,statement_timestamp()-interval '1 millisecond') WHERE queue=$1 AND claim_token IS NULL AND failed_at IS NULL AND start_by IS NOT NULL",
		"UPDATE grail_jobs_pending SET start_by=min(start_by,"+sqliteNow+"-1) WHERE queue=? AND token IS NULL AND failed_at IS NULL AND start_by IS NOT NULL")
}

// Refill makes room in a rate again, as if nothing had been taken. Use MakeDue as well to run
// the jobs that wait for it.
func Refill(t testing.TB, db record.DB, rate job.Rate) {
	t.Helper()
	if rate.Name == "" {
		t.Fatal("jobtest: a rate needs a name")
	}
	query := "UPDATE grail_jobs.rates SET full_us=0,retry_us=0 WHERE name=$1"
	if db.Dialect() == arel.SQLite {
		query = "UPDATE grail_jobs_rates SET full_us=0,retry_us=0 WHERE name=?1"
	}
	if _, err := db.Exec(t.Context(), query, rate.Name); err != nil {
		t.Fatal(err)
	}
}

const sqliteNow = "CAST(unixepoch('subsec')*1000 AS INTEGER)"

func check(t testing.TB, db record.DB, queue string) {
	t.Helper()
	if queue == "" {
		t.Fatal("jobtest: missing queue name")
	}
	if db == nil {
		t.Fatal("jobtest: missing database")
	}
}

func update(t testing.TB, db record.DB, queue, postgres, sqlite string) int64 {
	t.Helper()
	check(t, db, queue)
	query := postgres
	if db.Dialect() == arel.SQLite {
		query = sqlite
	}
	n, err := db.Exec(t.Context(), query, queue)
	if err != nil {
		t.Fatalf("jobtest: queue %s: %v", queue, err)
	}
	return n
}
