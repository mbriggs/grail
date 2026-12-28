package jobtest_test

import (
	"context"
	"testing"
	"time"

	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/job/jobtest"
	"github.com/mbriggs/grail/record"
)

func TestRefill(t *testing.T) {
	engines(t, func(t *testing.T, db record.DB) {
		const queue job.Queue[int] = "print"
		shop := job.Rate{Name: "shop", Max: 1, Per: time.Hour}
		jobtest.Refill(t, db, shop) // Nothing taken yet.
		for n := range 2 {
			if err := queue.Submit(t.Context(), db, n); err != nil {
				t.Fatal(err)
			}
		}
		calls := 0
		poll := handler(t, db, queue, func(ctx context.Context, _ int64, _ int) error {
			if err := shop.Take(ctx, db); err != nil {
				return err
			}
			calls++
			return nil
		})
		jobtest.Work(t, poll)
		jobtest.Work(t, poll)
		jobtest.Idle(t, poll)
		jobtest.Refill(t, db, shop)
		if n := jobtest.MakeDue(t, db, queue); n != 1 || calls != 1 {
			t.Fatal(n, calls)
		}
		jobtest.Work(t, poll)
		if calls != 2 {
			t.Fatal(calls)
		}
	})
}
