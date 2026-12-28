package job

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	driver "modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"

	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/sqlite"
)

const labels Queue[int] = "labels"

// claimedLabel claims a job with one attempt, whose handler counts its calls.
func claimedLabel(t *testing.T, external bool) (db, other *sql.DB, h sqliteClaimHandler, claim sqliteLease, calls *int) {
	t.Helper()
	db, other = openQueue(t)
	enqueue := func(tx record.Tx) error { return labels.Enqueue(t.Context(), tx, 2) }
	if err := sqlite.Wrap(db).Transaction(t.Context(), enqueue); err != nil {
		t.Fatal(err)
	}
	calls = new(int)
	h, err := Runner[int]{Queue: labels, Attempts: 1}.sqliteBind(!external, func(context.Context, record.Tx, int64, int) error { *calls++; return nil })
	if err != nil {
		t.Fatal(err)
	}
	if claim, err = sqliteSingle(string(labels)).take(t.Context(), db, nil); err != nil {
		t.Fatal(err)
	}
	return db, other, h, claim, calls
}

// deferredPool opens the same file the way an application's own pool may.
func deferredPool(t *testing.T, db *sql.DB) *sql.DB {
	t.Helper()
	var path string
	if err := db.QueryRowContext(t.Context(), "SELECT file FROM pragma_database_list WHERE name='main'").Scan(&path); err != nil {
		t.Fatal(err)
	}
	pool, err := sql.Open("sqlite", path+"?_pragma=busy_timeout(0)")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { testcases.Close(t, pool) })
	return pool
}

// A job waits for the only writer after its claim. The wait must not cost the attempt, or
// a job with one attempt left fails without running.
func TestWaitingForWriter(t *testing.T) {
	t.Parallel()
	const expired = "UPDATE grail_jobs_pending SET available_at=0"
	for name, test := range map[string]struct {
		during   string // Written by the connection that keeps the writer.
		busy     bool   // It still has the writer when the job wants it.
		deferred bool   // The pool begins transactions without the writer.
		external bool
	}{
		"busy":               {busy: true},
		"busy, deferred":     {busy: true, deferred: true},
		"busy until expired": {busy: true, during: expired},
		"expired":            {during: expired},
		"expired outside":    {during: expired, external: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			db, other, h, claim, calls := claimedLabel(t, test.external)
			if test.deferred {
				db = deferredPool(t, db)
			}
			writer, err := other.BeginTx(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			if _, err = writer.ExecContext(ctx, test.during); err != nil {
				t.Fatal(err)
			}
			if test.busy {
				// Let go once the job has met the lock, so that it can give the claim back.
				time.AfterFunc(100*time.Millisecond, func() { _ = writer.Commit() })
			} else if err = writer.Commit(); err != nil {
				t.Fatal(err)
			}
			if test.external {
				claim.granted = time.Now().Add(-2 * time.Minute)
			}
			err = h.Run(ctx, db, claim, claim.granted)
			locked, ok := errors.AsType[*driver.Error](err)
			if *calls != 0 || test.busy != (ok && locked.Code() == sqlite3.SQLITE_BUSY) || test.external != errors.Is(err, ErrClaimLost) {
				t.Fatal(err, *calls)
			}
			// The worker has to rest while another connection keeps the writer.
			if err != nil && recordedFailure(err) {
				t.Error("counts as a job that ran:", err)
			}
			if ran, pollErr := h.poll(ctx, db); !ran || pollErr != nil || *calls != 1 {
				t.Fatal("didn't run with its only attempt:", ran, pollErr, *calls)
			}
			var left int
			if err = db.QueryRowContext(ctx, "SELECT count(*) FROM grail_jobs_pending").Scan(&left); err != nil || left != 0 {
				t.Fatal(left, err)
			}
		})
	}
}

// A claim that expired while it waited gives way to what happened meanwhile.
func TestWaitedTooLong(t *testing.T) {
	t.Parallel()
	for name, test := range map[string]struct {
		change string
		lost   bool
	}{
		"paused": {change: "INSERT INTO grail_jobs_pauses(queue) VALUES('labels')"},
		"taken":  {change: "UPDATE grail_jobs_pending SET token='other', attempts=2, available_at=unixepoch('subsec')*1000+60000", lost: true},
		"failed": {change: "UPDATE grail_jobs_pending SET failed_at=1", lost: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			db, other, h, claim, calls := claimedLabel(t, false)
			expire(t, other)
			if _, err := other.ExecContext(ctx, test.change); err != nil {
				t.Fatal(err)
			}
			if err := h.Run(ctx, db, claim, time.Now()); test.lost != errors.Is(err, ErrClaimLost) {
				t.Fatal(err)
			}
			if ran, err := h.poll(ctx, db); ran || err != nil || *calls != 0 {
				t.Fatal("ran a job that it no longer has:", ran, err, *calls)
			}
		})
	}
}
