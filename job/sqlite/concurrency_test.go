package sqlitejob

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/record/sqlite"
)

func mustOK(t testing.TB, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func checkCounts[T any](t *testing.T, db *sql.DB, q Queue[T], want job.Stats) {
	t.Helper()
	checkCountsContext(t, t.Context(), db, q, want)
}

func checkCountsContext[T any](t *testing.T, ctx context.Context, db *sql.DB, q Queue[T], want job.Stats) {
	t.Helper()
	got, err := q.Stats(ctx, sqlite.Wrap(db))
	mustOK(t, err)
	got.Latency = 0
	if got != want {
		t.Fatalf("%s got %+v want %+v", q, got, want)
	}
}

func TestConcurrencyAdmission(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, other := openQueue(t)
	records := sqlite.Wrap(db)
	const q Queue[int] = "reports"
	opts := job.Options{At: time.UnixMilli(0), Concurrency: job.Concurrency{Key: "account-1", Limit: 2}}
	for _, v := range []int{1, 2, 3, 4, 5, 6, 7} {
		if v == 5 {
			opts.Priority = -1
		}
		opts.Concurrency.DiscardOnConflict = v >= 6
		mustOK(t, q.SubmitWith(ctx, records, v, opts))
	}
	if err := q.SubmitWith(ctx, records, 9, job.Options{Concurrency: job.Concurrency{Limit: 2}}); err == nil {
		t.Fatal("empty key accepted")
	}
	mustOK(t, q.SubmitWith(ctx, records, 8, job.Options{Concurrency: job.Concurrency{Key: "account-2"}}))
	checkCounts(t, other, q, job.Stats{Ready: 3, Blocked: 3})
	var got []int
	poll := q.Handle(func(ctx context.Context, _ int64, v int) error {
		e, _ := job.Current(ctx)
		if v != 8 && !e.ScheduledAt.Equal(opts.At) {
			t.Fatal("promotion changed schedule", e)
		}
		got = append(got, v)
		return nil
	}).mustPoll(t, other)
	for {
		worked, err := poll(ctx)
		mustOK(t, err)
		if !worked {
			break
		}
	}
	if !slices.Equal(got, []int{1, 5, 2, 3, 4, 8}) {
		t.Fatal(got)
	}
}

func TestConcurrencyClear(t *testing.T) {
	t.Parallel()
	for _, batch := range []bool{false, true} {
		ctx := t.Context()
		db, other := openQueue(t)
		const a Queue[int] = "a"
		const b Queue[string] = "b"
		opts := job.Options{Concurrency: job.Concurrency{Group: "shared", Key: "k"}}
		mustOK(t, a.SubmitWith(ctx, sqlite.Wrap(db), 1, opts))
		mustOK(t, a.SubmitWith(ctx, sqlite.Wrap(db), 2, opts))
		mustOK(t, b.SubmitWith(ctx, sqlite.Wrap(db), "three", opts))
		mustOK(t, a.Submit(ctx, sqlite.Wrap(db), 4))
		tx, err := db.BeginTx(ctx, nil)
		mustOK(t, err)
		n, err := a.clearReady(ctx, tx)
		mustOK(t, err)
		if n != 2 {
			t.Fatal(n)
		}
		mustOK(t, tx.Rollback())
		checkCounts(t, other, a, job.Stats{Ready: 2, Blocked: 1})
		if batch {
			n, err = a.ClearReadyInBatches(ctx, sqlite.Wrap(db), 1)
		} else {
			n, err = a.clearReady(ctx, db)
		}
		mustOK(t, err)
		if n != 2 {
			t.Fatal(n)
		}
		checkCounts(t, other, a, job.Stats{Ready: 1})
		checkCounts(t, other, b, job.Stats{Blocked: 1})
		n, err = a.clearReady(ctx, db)
		mustOK(t, err)
		if n != 1 {
			t.Fatal(n)
		}
		checkCounts(t, other, b, job.Stats{Ready: 1})
	}
}

func TestConcurrencyExpiry(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, other := openQueue(t)
	records := sqlite.Wrap(db)
	const a Queue[int] = "slow"
	const b Queue[string] = "fast"
	opts := job.Options{Concurrency: job.Concurrency{Key: "x", Group: "both"}}
	mustOK(t, a.SubmitWith(ctx, records, 1, opts))
	for _, v := range []string{"two", "three"} {
		mustOK(t, b.SubmitWith(ctx, records, v, opts))
	}
	mustOK(t, a.Pause(ctx, records))
	expireHolder := func() {
		_, err := db.ExecContext(ctx, "UPDATE grail_jobs_pending SET reserved_until=1 WHERE reserved_until IS NOT NULL")
		mustOK(t, err)
	}
	expireHolder()
	first, err := takeLease(ctx, other, string(b))
	mustOK(t, err)
	if string(first.Payload) != `"two"` {
		t.Fatal(first)
	}
	expireHolder()
	mustOK(t, a.Resume(ctx, records))
	if _, takeErr := takeLease(ctx, db, string(a)); !errors.Is(takeErr, sql.ErrNoRows) {
		t.Fatal("stole live lease", takeErr)
	}
	_, err = db.ExecContext(ctx, "UPDATE grail_jobs_pending SET available_at=1 WHERE id=?", first.ID)
	mustOK(t, err)
	second, err := takeLease(ctx, db, string(a))
	mustOK(t, err)
	if string(second.Payload) != "1" {
		t.Fatal(second)
	}
	for _, err := range []error{first.complete(ctx, other), first.renew(ctx, other), first.release(ctx, other)} {
		if !errors.Is(err, errLost) {
			t.Fatal("stale claim", err)
		}
	}
	checkCounts(t, other, b, job.Stats{Blocked: 2})
	mustOK(t, second.complete(ctx, db))
	checkCounts(t, other, b, job.Stats{Ready: 1, Blocked: 1})
}

func TestConcurrencyRetries(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, other := openQueue(t)
	records := sqlite.Wrap(db)
	const q Queue[int] = "reports"
	opts := job.Options{Concurrency: job.Concurrency{Key: "customer"}}
	for _, v := range []int{1, 2, 3} {
		mustOK(t, q.SubmitWith(ctx, records, v, opts))
	}
	var got []int
	run := func(want error) {
		t.Helper()
		worked, err := (Runner[int]{Queue: q, Attempts: 2, Wait: time.Hour}).Handle(func(_ context.Context, _ int64, v int) error { got = append(got, v); return want }).mustPoll(t, db)(ctx)
		if !worked || !errors.Is(err, want) {
			t.Fatal(worked, err)
		}
	}
	failure := errors.New("offline")
	run(failure)
	checkCounts(t, other, q, job.Stats{Ready: 1, Blocked: 1, Scheduled: 1})
	_, err := db.ExecContext(ctx, "UPDATE grail_jobs_pending SET available_at=1 WHERE attempts>0")
	mustOK(t, err)
	run(nil)
	checkCounts(t, other, q, job.Stats{Ready: 1, Blocked: 1})
	run(failure)
	checkCounts(t, other, q, job.Stats{Ready: 1, Failed: 1})
	page, err := q.Failures(ctx, records, 0, 10)
	mustOK(t, err)
	if len(page) != 1 {
		t.Fatal(page)
	}
	ok, err := q.Retry(ctx, records, page[0].FailureID)
	if !ok || err != nil {
		t.Fatal(ok, err)
	}
	checkCounts(t, other, q, job.Stats{Ready: 1, Blocked: 1})
	run(nil)
	run(nil)
	checkCounts(t, other, q, job.Stats{})
	if !slices.Equal(got, []int{1, 2, 1, 3, 1}) {
		t.Fatal(got)
	}
}

func TestConcurrencySchedules(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, other := openQueue(t)
	const q Queue[int] = "print"
	opts := job.Options{Concurrency: job.Concurrency{Key: "printer"}, At: time.Now().Add(time.Hour)}
	for _, n := range []int32{1, 2, 3} {
		opts.Priority = -n
		mustOK(t, q.SubmitWith(ctx, sqlite.Wrap(db), int(n), opts))
	}
	checkCounts(t, other, q, job.Stats{Scheduled: 3})
	_, err := db.ExecContext(ctx, "UPDATE grail_jobs_pending SET available_at=1")
	mustOK(t, err)
	checkCounts(t, other, q, job.Stats{Scheduled: 3})
	var got []int
	poll := q.Handle(func(_ context.Context, _ int64, v int) error { got = append(got, v); return nil }).mustPoll(t, other)
	for {
		worked, err := poll(ctx)
		mustOK(t, err)
		if !worked {
			break
		}
	}
	if !slices.Equal(got, []int{3, 2, 1}) {
		t.Fatal(got)
	}
}

// Hold a live external claim while a second worker tries to run another
// payload type for the same resource. The second worker must still be
// able to serve unrelated resources on that queue.
func TestConcurrencyWorkers(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	db, other := openQueue(t)
	const a Queue[int] = "labels"
	const b Queue[string] = "checks"
	opts := job.Options{Concurrency: job.Concurrency{Group: "printer", Key: "a"}}
	mustOK(t, a.SubmitWith(ctx, sqlite.Wrap(db), 1, opts))
	entered := make(chan struct{})
	release := make(chan struct{})
	done := make(chan error, 1)
	first := a.Handle(func(work context.Context, _ int64, _ int) error {
		close(entered)
		select {
		case <-work.Done():
			return work.Err()
		case <-release:
			return nil
		}
	}).mustPoll(t, db)
	go func() {
		worked, err := first(ctx)
		if err == nil && !worked {
			err = errors.New("first worker idle")
		}
		done <- err
	}()
	select {
	case <-entered:
	case err := <-done:
		t.Fatal("worker stopped", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	mustOK(t, b.SubmitWith(ctx, sqlite.Wrap(other), "same", opts))
	opts.Concurrency.Key = "b"
	mustOK(t, b.SubmitWith(ctx, sqlite.Wrap(other), "other", opts))
	var got []string
	poll := b.Handle(func(_ context.Context, _ int64, v string) error { got = append(got, v); return nil }).mustPoll(t, other)
	for _, want := range []bool{true, false} {
		if worked, err := poll(ctx); err != nil || worked != want {
			t.Fatal(worked, err)
		}
	}
	if !slices.Equal(got, []string{"other"}) {
		t.Fatal(got)
	}
	close(release)
	mustOK(t, <-done)
	if worked, err := poll(ctx); err != nil || !worked || !slices.Equal(got, []string{"other", "same"}) {
		t.Fatal(worked, err, got)
	}
}

// The first claim must outlast 501 writes, so other tests can't run beside it.
func TestScheduledConflictPage(t *testing.T) {
	ctx := t.Context()
	db, other := openQueue(t)
	const q Queue[int] = "print"
	opts := job.Options{Concurrency: job.Concurrency{Key: "printer"}}
	mustOK(t, q.SubmitWith(ctx, sqlite.Wrap(db), 1, opts))
	first, err := takeLease(ctx, other, string(q))
	mustOK(t, err)
	opts.At = time.Now().Add(time.Hour)
	opts.Concurrency.DiscardOnConflict = true
	mustOK(t, sqlite.TransactionFunc(ctx, db, func(tx *sqlite.Tx) error {
		for i := range 500 {
			if enqueueErr := q.EnqueueWith(ctx, tx, i, opts); enqueueErr != nil {
				return enqueueErr
			}
		}
		opts.Concurrency.Key = "other"
		return q.EnqueueWith(ctx, tx, 501, opts)
	}))
	checkCounts(t, other, q, job.Stats{Claimed: 1, Scheduled: 501})
	_, err = db.ExecContext(ctx, "UPDATE grail_jobs_pending SET available_at=1 WHERE token IS NULL")
	mustOK(t, err)
	next, err := takeLease(ctx, other, string(q))
	mustOK(t, err)
	if string(next.Payload) != "501" {
		t.Fatal(next)
	}
	checkCounts(t, db, q, job.Stats{Claimed: 2})
	mustOK(t, next.complete(ctx, db))
	mustOK(t, first.complete(ctx, db))
}

func TestConcurrencyCapacityChanges(t *testing.T) {
	t.Parallel()
	db, _ := openQueue(t)
	const q Queue[int] = "capacity"
	_, err := db.ExecContext(t.Context(), `CREATE TRIGGER reject_redundant_capacity BEFORE UPDATE OF capacity ON grail_jobs_pending
 WHEN old.capacity=new.capacity BEGIN SELECT RAISE(ABORT,'rewrote unchanged capacity'); END;`)
	mustOK(t, err)
	for _, limit := range []int32{2, 2, 1, 3, 3} {
		mustOK(t, q.SubmitWith(t.Context(), sqlite.Wrap(db), 1, job.Options{At: time.Now().Add(time.Hour), Concurrency: job.Concurrency{Key: "shared", Limit: limit}}))
		var mismatches int
		mustOK(t, db.QueryRowContext(t.Context(), "SELECT count(*) FROM grail_jobs_pending WHERE capacity<>?", limit).Scan(&mismatches))
		if mismatches != 0 {
			t.Fatal(mismatches)
		}
	}
}
