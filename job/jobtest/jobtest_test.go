package jobtest_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/mbriggs/grail/internal/testcases"
	pgtest "github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/job/jobtest"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/pg"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/testdb"
	_ "modernc.org/sqlite"
)

func engines(t *testing.T, check func(*testing.T, record.DB)) {
	testcases.RunEngines(t,
		func(t *testing.T) { check(t, pg.Wrap(pgtest.Postgres(t, job.Migrations()))) },
		func(t *testing.T) { check(t, sqlite.Wrap(testdb.SQLite(t, job.SQLiteMigrations()))) })
}

func TestMakeDue(t *testing.T) {
	engines(t, func(t *testing.T, db record.DB) {
		ctx := t.Context()
		const queue job.Queue[int] = "print"
		const other job.Queue[int] = "mail"
		later := job.Options{At: time.Now().Add(time.Hour)}
		for _, q := range []job.Queue[int]{queue, other} {
			if err := q.SubmitWith(ctx, db, 1, later); err != nil {
				t.Fatal(err)
			}
		}
		fail := errors.New("offline")
		var result error
		var attempt int
		poll := handler(t, db, queue, func(ctx context.Context, _ int64, _ int) error {
			if e, ok := job.Current(ctx); ok {
				attempt = e.Attempt
			}
			return result
		})
		jobtest.Idle(t, poll)
		if n := jobtest.MakeDue(t, db, queue); n != 1 {
			t.Fatalf("%d waiting jobs, want 1", n)
		}
		result = fail
		expect(t, poll, true, fail)
		jobtest.Idle(t, poll)
		// A retry backs off. Making it due must keep the attempt it used.
		if n := jobtest.MakeDue(t, db, "print"); n != 1 {
			t.Fatalf("%d retries, want 1", n)
		}
		result = nil
		jobtest.Work(t, poll)
		if attempt != 2 {
			t.Fatalf("attempt %d, want 2", attempt)
		}
		if n := jobtest.MakeDue(t, db, queue); n != 0 {
			t.Fatalf("%d jobs survived", n)
		}
		if stats, err := other.Stats(ctx, db); err != nil || stats.Scheduled != 1 {
			t.Fatal("another queue advanced", stats, err)
		}
	})
}

// The poll dispatches a limited job itself once it is due.
func TestMakeDueLimited(t *testing.T) {
	engines(t, func(t *testing.T, db record.DB) {
		ctx := t.Context()
		const queue job.Queue[int] = "print"
		options := job.Options{At: time.Now().Add(time.Hour), Concurrency: job.Concurrency{Key: "printer"}}
		if err := queue.SubmitWith(ctx, db, 1, options); err != nil {
			t.Fatal(err)
		}
		poll := handler(t, db, queue, func(context.Context, int64, int) error { return nil })
		if n := jobtest.MakeDue(t, db, queue); n != 1 {
			t.Fatal(n)
		}
		jobtest.Work(t, poll)
	})
}

func TestExpireLeases(t *testing.T) {
	engines(t, func(t *testing.T, db record.DB) {
		const queue job.Queue[int] = "print"
		if err := queue.Submit(t.Context(), db, 1); err != nil {
			t.Fatal(err)
		}
		started, release := make(chan struct{}, 2), make(chan struct{})
		stop := sync.OnceFunc(func() { close(release) })
		defer stop()
		var calls int
		first := make(chan error, 1)
		poll := handler(t, db, queue, func(context.Context, int64, int) error {
			calls++
			if calls == 1 {
				started <- struct{}{}
				<-release
			}
			return nil
		})
		go func() { _, err := poll(t.Context()); first <- err }()
		<-started
		if n := jobtest.MakeDue(t, db, queue); n != 0 {
			t.Fatalf("changed %d claimed jobs", n)
		}
		jobtest.Idle(t, poll)
		if n := jobtest.ExpireLeases(t, db, queue); n != 1 {
			t.Fatalf("%d leases, want 1", n)
		}
		jobtest.Work(t, poll)
		stop()
		if err := <-first; !errors.Is(err, job.ErrClaimLost) {
			t.Fatalf("stale worker: %v", err)
		}
	})
}

// A parked failure and a paused queue wait for an operator, not for time.
func TestMakeDueLeavesOperatorState(t *testing.T) {
	engines(t, func(t *testing.T, db record.DB) {
		ctx := t.Context()
		const queue job.Queue[int] = "print"
		fail := errors.New("offline")
		if err := queue.Submit(ctx, db, 1); err != nil {
			t.Fatal(err)
		}
		runner := job.Runner[int]{Queue: queue, Attempts: 1}
		poll, err := runner.Handle(func(_ context.Context, _ int64, n int) error {
			if n == 1 {
				return fail
			}
			return nil
		}).Poll(db)
		if err != nil {
			t.Fatal(err)
		}
		expect(t, poll, true, fail)
		if n := jobtest.MakeDue(t, db, queue) + jobtest.ExpireLeases(t, db, queue); n != 0 {
			t.Fatalf("advanced %d parked jobs", n)
		}
		jobtest.Idle(t, poll)
		if rows, err := queue.Failures(ctx, db, 0, 10); err != nil || len(rows) != 1 || rows[0].Attempts != 1 {
			t.Fatal(rows, err)
		}
		if err := queue.Pause(ctx, db); err != nil {
			t.Fatal(err)
		}
		if err := queue.SubmitWith(ctx, db, 2, job.Options{At: time.Now().Add(time.Hour)}); err != nil {
			t.Fatal(err)
		}
		if n := jobtest.MakeDue(t, db, queue); n != 1 {
			t.Fatal(n)
		}
		jobtest.Idle(t, poll)
		if err := queue.Resume(ctx, db); err != nil {
			t.Fatal(err)
		}
		jobtest.Work(t, poll)
	})
}

// Advancing a waiting job must not take capacity from the one that holds it.
func TestMakeDueKeepsReservation(t *testing.T) {
	engines(t, func(t *testing.T, db record.DB) {
		const queue job.Queue[int] = "print"
		options := job.Options{Concurrency: job.Concurrency{Key: "printer"}}
		for i := range 2 {
			if err := queue.SubmitWith(t.Context(), db, i, options); err != nil {
				t.Fatal(err)
			}
		}
		var seen []int
		var poll job.Poll
		poll = handler(t, db, queue, func(_ context.Context, _ int64, n int) error {
			seen = append(seen, n)
			if n == 0 {
				if waiting := jobtest.MakeDue(t, db, queue); waiting != 0 {
					t.Errorf("counted %d blocked jobs", waiting)
				}
				jobtest.Idle(t, poll)
			}
			return nil
		})
		jobtest.Work(t, poll)
		jobtest.Work(t, poll)
		if len(seen) != 2 || seen[1] != 1 {
			t.Fatal(seen)
		}
	})
}

func handler(t *testing.T, db record.DB, q job.Queue[int], run func(context.Context, int64, int) error) job.Poll {
	t.Helper()
	poll, err := q.Handle(run).Poll(db)
	if err != nil {
		t.Fatal(err)
	}
	return poll
}

func expect(t *testing.T, poll job.Poll, want bool, wantErr error) {
	t.Helper()
	if ok, err := poll(t.Context()); ok != want || !errors.Is(err, wantErr) {
		t.Fatalf("worked %v, error %v; want %v, %v", ok, err, want, wantErr)
	}
}
