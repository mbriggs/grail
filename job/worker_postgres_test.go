//go:build !grail_sqlite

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
	jobadmin "github.com/mbriggs/grail/job/admin"
	"github.com/mbriggs/grail/record/pg"
)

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
		return q.EnqueueAll(t.Context(), pg.WrapTx(tx), []int{1, 2, 3})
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
	stats, err := q.Stats(t.Context(), pg.Wrap(db))
	if err != nil || stats != (jobadmin.Stats{Failed: 1, Scheduled: 1}) {
		t.Fatal(stats, err)
	}
}
