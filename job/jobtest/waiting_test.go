package jobtest_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/job/jobtest"
	"github.com/mbriggs/grail/record"
)

func TestWaiting(t *testing.T) {
	type letter struct{ To string }
	engines(t, func(t *testing.T, db record.DB) {
		ctx := t.Context()
		const letters, others job.Queue[letter] = "letters", "others"
		submit := func(q job.Queue[letter], to string, opts job.Options) {
			t.Helper()
			if err := q.SubmitWith(ctx, db, letter{to}, opts); err != nil {
				t.Fatal(err)
			}
		}
		if found := jobtest.Waiting(t, db, letters); len(found) != 0 {
			t.Fatal(found)
		}
		// One fails for good and one stays claimed.
		submit(letters, "failed", job.Options{})
		poll, err := job.Runner[letter]{Queue: letters, Attempts: 1}.Handle(func(context.Context, int64, letter) error { return errors.New("no paper") }).Poll(db)
		if err != nil {
			t.Fatal(err)
		}
		if worked, pollErr := poll(ctx); !worked || pollErr == nil {
			t.Fatal(worked, pollErr)
		}
		submit(letters, "claimed", job.Options{})
		var during []jobtest.Job[letter]
		later := time.Date(2090, 1, 2, 3, 4, 5, 0, time.UTC)
		poll, err = letters.Handle(func(context.Context, int64, letter) error {
			submit(letters, "ada", job.Options{Priority: 3, Concurrency: job.Concurrency{Key: "one"}})
			submit(letters, "bob", job.Options{Concurrency: job.Concurrency{Key: "one"}}) // Blocked by the first.
			submit(letters, "cy", job.Options{At: later})
			submit(others, "dee", job.Options{})
			during = jobtest.Waiting(t, db, letters)
			return nil
		}).Poll(db)
		if err != nil {
			t.Fatal(err)
		}
		jobtest.Work(t, poll)
		if len(during) != 3 || during[0].Value.To != "ada" || during[1].Value.To != "bob" || during[2].Value.To != "cy" {
			t.Fatalf("%+v", during)
		}
		if ada, cy := during[0], during[2]; ada.ID == 0 || ada.Priority != 3 || ada.At.Year() < 2020 || ada.At.After(later) || !cy.At.Equal(later) || cy.At.Location() != time.UTC {
			t.Errorf("%+v", during)
		}
		if n := jobtest.Clear(t, db, letters); n != 4 {
			t.Errorf("cleared %d", n)
		}
		if left := jobtest.Waiting(t, db, others); len(jobtest.Waiting(t, db, letters)) != 0 || len(left) != 1 || left[0].Value.To != "dee" {
			t.Error(left)
		}
	})
}
