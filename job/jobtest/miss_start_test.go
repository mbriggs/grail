package jobtest_test

import (
	"context"
	"testing"
	"time"

	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/job/jobtest"
	"github.com/mbriggs/grail/record"
)

func TestMissStart(t *testing.T) {
	engines(t, func(t *testing.T, db record.DB) {
		const queue job.Queue[int] = "print"
		if err := queue.SubmitWith(t.Context(), db, 1, job.Options{StartWithin: time.Hour}); err != nil {
			t.Fatal(err)
		}
		if err := queue.Submit(t.Context(), db, 2); err != nil {
			t.Fatal(err)
		}
		var ran []int
		poll := handler(t, db, queue, func(_ context.Context, _ int64, n int) error { ran = append(ran, n); return nil })
		if n := jobtest.MissStart(t, db, queue); n != 1 {
			t.Fatalf("%d jobs with a limit, want 1", n)
		}
		for range 2 {
			if worked, err := poll(t.Context()); !worked || err != nil {
				t.Fatal(worked, err)
			}
		}
		jobtest.Idle(t, poll)
		if len(ran) != 1 || ran[0] != 2 {
			t.Fatal(ran)
		}
	})
}
