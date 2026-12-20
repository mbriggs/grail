package job_test

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/job"
)

func TestDrain(t *testing.T) {
	t.Parallel()
	var order []int
	poll := func(n int) job.Poll {
		return func(context.Context) (bool, error) {
			order = append(order, n)
			return len(order) < 4, nil
		}
	}
	w := job.Worker{Queues: []job.Poll{poll(1), poll(2)}}
	if err := w.Drain(t.Context()); err != nil || !slices.Equal(order, []int{1, 2, 1, 2, 1}) {
		t.Fatal(order, err)
	}
}

func TestWorkerShutdown(t *testing.T) {
	t.Parallel()
	for _, force := range []bool{false, true} {
		ctx, cancel := context.WithCancel(t.Context())
		started := make(chan struct{}, 2)
		release := make(chan struct{})
		ended := make(chan error, 2)
		poll := func(ctx context.Context) (bool, error) {
			started <- struct{}{}
			select {
			case <-ctx.Done():
			case <-release:
			}
			ended <- ctx.Err()
			return true, nil
		}
		w := job.Worker{Queues: []job.Poll{poll}, Concurrency: 2}
		if force {
			w.Grace = time.Millisecond
		}
		done := make(chan error, 1)
		go func() { done <- w.Run(ctx) }()
		for range 2 {
			select {
			case <-started:
			case <-time.After(3 * time.Second):
				cancel()
				t.Fatal("worker failed to start")
			}
		}
		cancel()
		if !force {
			close(release)
		}
		select {
		case err := <-done:
			if err != nil {
				t.Fatal(err)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("worker failed to stop")
		}
		if len(ended) != 2 {
			t.Fatal("returned before handlers completed")
		}
		for range 2 {
			if err := <-ended; errors.Is(err, context.Canceled) != force {
				t.Fatal(force, err)
			}
		}
	}
}

// A completed retry or park frees the worker to claim the next job.
// Use an idle interval longer than the test deadline to make a sleep visible.
func TestWorkerContinuesAfterRecordedFailures(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, job.Migrations())
	retry, park := errors.New("later"), errors.New("permanent")
	q := job.Queue[int]("mail")
	r := job.Runner[int]{Queue: q, Rules: []job.Rule[int]{
		{Name: "permanent", Match: func(err error) bool { return errors.Is(err, park) }, Attempts: 1},
		{Name: "later", Match: func(err error) bool { return errors.Is(err, retry) }, Wait: job.Fixed(time.Hour, 0)},
	}}
	if err := pgx.BeginFunc(t.Context(), db, func(tx pgx.Tx) error {
		return q.EnqueueAll(t.Context(), tx, []int{1, 2, 3})
	}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	var calls []int
	poll, err := job.Select(db, nil, r.HandleTx(func(_ context.Context, _ pgx.Tx, _ int64, n int) error {
		calls = append(calls, n)
		switch n {
		case 1:
			return retry
		case 2:
			return park
		default:
			cancel()
			return nil
		}
	}))
	if err != nil {
		t.Fatal(err)
	}
	var failures []error
	w := job.Worker{Queues: []job.Poll{poll}, Interval: time.Hour, OnError: func(err error) { failures = append(failures, err) }}
	if runErr := w.Run(ctx); runErr != nil {
		t.Fatal(runErr)
	}
	if !slices.Equal(calls, []int{1, 2, 3}) || len(failures) != 2 || !errors.Is(failures[0], retry) || !errors.Is(failures[1], park) {
		t.Fatal(calls, failures)
	}
	stats, err := q.Admin().Stats(t.Context(), db)
	if err != nil || stats != (job.Stats{Failed: 1, Scheduled: 1}) {
		t.Fatal(stats, err)
	}
}
