package sqlitejob

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"grail/internal/jobrun"
	"grail/report"
	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

func openQueue(t testing.TB) (*sql.DB, *sql.DB) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "jobs.db")
	open := func() *sql.DB {
		t.Helper()
		db, err := sql.Open("sqlite", path+"?_pragma=journal_mode(WAL)&_pragma=busy_timeout(0)&_txlock=immediate")
		if err != nil {
			t.Fatal(err)
		}
		db.SetMaxOpenConns(1)
		t.Cleanup(func() { db.Close() })
		return db
	}
	a, b := open(), open()
	if _, err := a.ExecContext(t.Context(), Schema); err != nil {
		t.Fatal(err)
	}
	return a, b
}

func TestScheduledAttempts(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, other := openQueue(t)
	const queue Queue[string] = "q"
	due := time.Date(2050, 1, 1, 0, 0, 0, 1, time.UTC)
	if err := queue.EnqueueAt(ctx, db, "later", due); err != nil {
		t.Fatal(err)
	}
	if err := queue.EnqueueAt(ctx, db, "never", due.AddDate(8000, 0, 0)); !errors.Is(err, errSchedule) {
		t.Fatal(err)
	}
	if err := Enqueue(ctx, db, "q", []byte("now")); err != nil {
		t.Fatal(err)
	}
	r := Runner{Queue: "q", Attempts: 2, Wait: time.Hour + 1}
	failure := errors.New("offline")
	var id int64
	calls := 0
	run := func(want bool, wantErr error) {
		t.Helper()
		worked, err := r.PerformOne(ctx, db, func(ctx context.Context, key int64, payload []byte) error {
			if id == 0 {
				id = key
			}
			if id != key || string(payload) != "now" {
				t.Fatal(key, string(payload))
			}
			calls++
			switch calls {
			case 1:
				return failure
			case 2:
				panic("offline again")
			}
			return nil
		})
		if worked != want {
			t.Fatal(worked, err)
		}
		if calls == 2 && worked {
			if err == nil || !strings.Contains(err.Error(), "offline again") {
				t.Fatal(err)
			}
		} else if !errors.Is(err, wantErr) {
			t.Fatal(err)
		}
	}
	run(true, failure)
	run(false, nil)
	var at int64
	var last string
	var attempts int
	if err := db.QueryRowContext(ctx, "SELECT available_at-"+now+",attempts,last_error FROM grail_jobs_pending WHERE id=?", id).Scan(&at, &attempts, &last); err != nil || at <= 0 || at > 3600001 || attempts != 1 || last != "offline" {
		t.Fatal(at, attempts, last, err)
	}
	if _, err := other.ExecContext(ctx, "UPDATE grail_jobs_pending SET available_at=0 WHERE id=?", id); err != nil {
		t.Fatal(err)
	}
	run(true, nil)
	run(false, nil)
	if err := db.QueryRowContext(ctx, "SELECT attempts,last_error FROM grail_jobs_pending WHERE failed_at IS NOT NULL AND token IS NULL").Scan(&attempts, &last); err != nil || attempts != 2 || !strings.Contains(last, "offline again") {
		t.Fatal(attempts, last, err)
	}
	failures, err := queue.Failures(ctx, db, 0, 1)
	if err != nil || len(failures) != 1 || failures[0].JobID != id {
		t.Fatal(failures, err)
	}
	for _, want := range []bool{true, false} {
		if ok, err := queue.Retry(ctx, other, failures[0].FailureID); err != nil || ok != want {
			t.Fatal(ok, err)
		}
	}
	run(true, nil)
	run(false, nil)
	if calls != 3 {
		t.Fatal(calls)
	}
}

func TestLostFailure(t *testing.T) {
	for _, mode := range []string{"park", "retry", "invalid"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			db, other := openQueue(t)
			var events []report.Event
			ctx := report.WithSubscriber(t.Context(), "queue", func(_ context.Context, e report.Event) { events = append(events, e) })
			if err := Enqueue(ctx, db, "q", []byte("tea")); err != nil {
				t.Fatal(err)
			}
			var replacement Claim
			failure := errors.New("offline")
			r := Runner{Queue: "q"}
			switch mode {
			case "park":
				r.Attempts = 1
			case "invalid":
				failure = jobrun.ErrInvalidPayload
			}
			worked, err := r.PerformOne(ctx, db, func(ctx context.Context, _ int64, _ []byte) error {
				expire(t, other)
				var err error
				replacement, err = Take(ctx, other, "q")
				if err != nil {
					t.Fatal(err)
				}
				return failure
			})
			if !worked || !errors.Is(err, ErrLost) || !errors.Is(err, failure) {
				t.Fatal(worked, err)
			}
			if attempt := jobrun.Attempt(err); attempt == nil || attempt.Recorded {
				t.Fatal("stale failure counted as progress", err)
			}
			if len(events) != 1 || events[0].Source != "grail.job" || !errors.Is(events[0].Err, ErrLost) {
				t.Fatal("expected one lost claim report", len(events))
			}
			if err := replacement.Finish(ctx, other); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func expire(t *testing.T, db *sql.DB) {
	t.Helper()
	if _, err := db.ExecContext(t.Context(), "UPDATE grail_jobs_pending SET available_at=0"); err != nil {
		t.Fatal(err)
	}
}

func TestBusyAcknowledgement(t *testing.T) {
	t.Parallel()
	db, other := openQueue(t)
	ctx := t.Context()
	if err := Enqueue(ctx, db, "q", []byte("tea")); err != nil {
		t.Fatal(err)
	}
	r := Runner{Queue: "q", Attempts: 1}
	var lock *sql.Tx
	calls := 0
	handle := func(ctx context.Context, _ int64, _ []byte) error {
		calls++
		var err error
		lock, err = other.BeginTx(t.Context(), nil)
		if err != nil {
			t.Fatal(err)
		}
		return nil
	}
	for _, want := range []bool{true, false} {
		worked, err := r.PerformOne(ctx, db, handle)
		if busy, ok := errors.AsType[*sqlite.Error](err); !ok || busy.Code() != sqlite3.SQLITE_BUSY || worked != want {
			t.Fatal(worked, err)
		}
	}
	if err := lock.Rollback(); err != nil {
		t.Fatal(err)
	}
	expire(t, other)
	worked, err := r.PerformOne(ctx, db, handle)
	if !worked || !errors.Is(err, errExpired) || calls != 1 {
		t.Fatal(worked, err, calls)
	}
	if worked, err := r.PerformOne(ctx, db, handle); worked || err != nil {
		t.Fatal(worked, err)
	}
}

func TestRenewalCancelsStaleHandler(t *testing.T) {
	t.Parallel()
	db, other := openQueue(t)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err := Enqueue(ctx, db, "q", []byte("tea")); err != nil {
		t.Fatal(err)
	}
	c, err := Take(ctx, db, "q")
	if err != nil {
		t.Fatal(err)
	}
	expire(t, other)
	next, err := Take(ctx, other, "q")
	if err != nil {
		t.Fatal(err)
	}
	// Put the first tick due without sleeping through a lease interval.
	r := Runner{Attempts: 2}
	err = r.execute(ctx, db, c, time.Now().Add(-jobrun.Lease/3), func(work context.Context, _ int64, _ []byte) error {
		<-work.Done()
		return work.Err()
	})
	if !errors.Is(err, ErrLost) || !errors.Is(err, context.Canceled) || ctx.Err() != nil {
		t.Fatal(err, ctx.Err())
	}
	if err := next.Finish(ctx, other); err != nil {
		t.Fatal(err)
	}
}

func BenchmarkDelivery(b *testing.B) {
	for _, mode := range []string{"storage", "runner"} {
		b.Run(mode, func(b *testing.B) {
			db, _ := openQueue(b)
			ctx := b.Context()
			r := Runner{Queue: "labels"}
			payload := []byte(`{"product_id":7,"count":9,"revision":2}`)
			b.ReportAllocs()
			for b.Loop() {
				if err := Enqueue(ctx, db, r.Queue, payload); err != nil {
					b.Fatal(err)
				}
				if mode == "storage" {
					c, err := Take(ctx, db, r.Queue)
					if err != nil {
						b.Fatal(err)
					}
					if err := c.Finish(ctx, db); err != nil {
						b.Fatal(err)
					}
				} else if ok, err := r.PerformOne(ctx, db, func(context.Context, int64, []byte) error { return nil }); !ok || err != nil {
					b.Fatal(ok, err)
				}
			}
		})
	}
}

func TestFailureGeneration(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, other := openQueue(t)
	const queue Queue[int] = "labels"
	const wrong Queue[int] = "other"
	failure := errors.New("a\x00\xff" + strings.Repeat("🍵", 10000))
	want := "a��" + strings.Repeat("🍵", 8189)
	r := Runner{Queue: string(queue), Attempts: 2}
	park := func() {
		t.Helper()
		for i := 1; i <= 2; i++ {
			worked, err := r.PerformOne(ctx, db, func(context.Context, int64, []byte) error { return failure })
			if !worked || !errors.Is(err, failure) {
				t.Fatal(worked, err)
			}
			var last string
			if err := other.QueryRowContext(ctx, "SELECT last_error FROM grail_jobs_pending WHERE queue='labels' ORDER BY id DESC LIMIT 1").Scan(&last); err != nil || last != want {
				t.Fatal(err, len(last))
			}
			expire(t, other)
		}
	}
	for i := range 2 {
		if err := queue.Enqueue(ctx, db, i); err != nil {
			t.Fatal(err)
		}
		park()
	}
	page := func(after int64) Failure {
		t.Helper()
		a, err := queue.Failures(ctx, other, after, 1)
		if err != nil || len(a) != 1 || a[0].Attempts != 2 || a[0].LastError != want || a[0].FailedAt.IsZero() {
			t.Fatal(err, len(a))
		}
		return a[0]
	}
	if _, err := queue.Failures(ctx, db, 0, 0); err == nil {
		t.Fatal("accepted empty page")
	}
	if _, err := queue.Retry(ctx, db, FailureID{}); err == nil {
		t.Fatal("accepted empty failure ID")
	}
	if rows, err := wrong.Failures(ctx, db, 0, 1); err != nil || len(rows) != 0 {
		t.Fatal(err, len(rows))
	}
	first := page(0)
	second := page(first.JobID)
	if ok, err := wrong.Retry(ctx, other, second.FailureID); ok || err != nil {
		t.Fatal(ok, err)
	}
	if ok, err := queue.Retry(ctx, other, second.FailureID); !ok || err != nil {
		t.Fatal(ok, err)
	}
	park()
	if ok, err := queue.Retry(ctx, db, second.FailureID); ok || err != nil {
		t.Fatal(ok, err)
	}
	latest := page(first.JobID)
	if latest.JobID != second.JobID || latest.Generation != second.Generation+1 {
		t.Fatal(latest.FailureID)
	}
}
