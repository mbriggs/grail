package job

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/mbriggs/grail/record"
)

// After an outage the first missed run is too late, but the newest may not be.
func TestStartWithinAfterOutage(t *testing.T) {
	t.Parallel()
	const lane Queue[int] = "lane"
	eachEngine(t, func(t *testing.T, e engine, db record.DB) {
		ctx := t.Context()
		for i, tc := range []struct {
			within  time.Duration
			produce bool
			catchUp bool
			want    string // Age of the queued run in whole hours, and whether it ran.
		}{
			{0, false, false, "5 true"},
			{90 * time.Minute, false, false, "0 true"},
			{90 * time.Minute, true, false, "0 true"},
			{time.Second, false, false, "5 false"},
			{90 * time.Minute, false, true, "5 false"},
		} {
			task, err := Recurring(fmt.Sprint("report", i), "@every 1h", lane, 1, Options{StartWithin: tc.within})
			check(t, err)
			s := Scheduler{Static: []Task{task}, CatchUp: tc.catchUp}
			if tc.produce {
				s.Producers = []ScheduledProducer{lane.WithEnqueueHook(func(ctx context.Context, _ record.Tx, _ *Entry[int], next Next) error { return next(ctx) }).Scheduled()}
			}
			check(t, s.Sync(ctx, db))
			// Overdue by five hours and a half, and the runs are an hour apart.
			overdue := "UPDATE grail_jobs.recurring_tasks SET next_at=now()-interval '330 minutes'"
			if e.name == "sqlite" {
				overdue = "UPDATE grail_jobs_recurring_tasks SET next_at=(unixepoch()-330*60)*1000"
			}
			_, err = db.Exec(ctx, overdue)
			check(t, err)
			var at time.Time
			_, err = s.Tick(WithObserver(ctx, func(_ context.Context, e Event) {
				if e.Kind == EnqueueRecurring {
					at = e.ScheduledAt
				}
			}), db)
			check(t, err)
			ran := false
			_, _ = pollRecord(ctx, db, lane.Handle(func(context.Context, int64, int) error { ran = true; return nil }))
			if got := fmt.Sprint(int(time.Since(at).Hours()), " ", ran); got != tc.want {
				t.Errorf("%+v: got %s", tc, got)
			}
			if n, again := s.Tick(ctx, db); (n != 0 || again != nil) && !tc.catchUp {
				t.Errorf("%+v: a second tick queued %d, %v", tc, n, again)
			}
			table := "grail_jobs.pending"
			if e.name == "sqlite" {
				table = "grail_jobs_pending"
			}
			_, err = db.Exec(ctx, "DELETE FROM "+table)
			check(t, err)
		}
	})
}

// A failed hook must leave the schedule as it was, so that the run is tried again.
func TestFailedRunAfterOutage(t *testing.T) {
	t.Parallel()
	const lane Queue[int] = "lane"
	eachEngine(t, func(t *testing.T, e engine, db record.DB) {
		ctx := t.Context()
		task, err := Recurring("report", "@every 1h", lane, 1, Options{StartWithin: 90 * time.Minute})
		check(t, err)
		refused := errors.New("no")
		s := Scheduler{Static: []Task{task}, Producers: []ScheduledProducer{lane.WithEnqueueHook(func(context.Context, record.Tx, *Entry[int], Next) error { return refused }).Scheduled()}}
		check(t, s.Sync(ctx, db))
		overdue, next := "UPDATE grail_jobs.recurring_tasks SET next_at=date_trunc('second',now())-interval '330 minutes'", "SELECT extract(epoch FROM next_at)::bigint FROM grail_jobs.recurring_tasks"
		if e.name == "sqlite" {
			overdue, next = "UPDATE grail_jobs_recurring_tasks SET next_at=(unixepoch()-330*60)*1000", "SELECT next_at/1000 FROM grail_jobs_recurring_tasks"
		}
		_, err = db.Exec(ctx, overdue)
		check(t, err)
		var before, after int64
		check(t, record.ScanRow(ctx, db, next, nil, &before))
		if _, tickErr := s.Tick(ctx, db); !errors.Is(tickErr, refused) {
			t.Error(tickErr)
		}
		check(t, record.ScanRow(ctx, db, next, nil, &after))
		if before != after {
			t.Errorf("the schedule moved by %ds", after-before)
		}
	})
}
