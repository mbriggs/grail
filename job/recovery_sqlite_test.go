package job

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/report"
)

func TestServiceFailureOrder(t *testing.T) {
	for _, op := range []string{"dispatch", "schedule_tick"} {
		t.Run(op, func(t *testing.T) {
			db, _ := openQueue(t)
			mustOK(t, db.Close())
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			var trace []string
			var observed, reported, caught error
			ctx = WithObserver(ctx, func(_ context.Context, e Event) {
				if e.Kind == ThreadError {
					trace = append(trace, "event "+e.Operation)
					observed = e.Err
				}
			})
			ctx = report.WithSubscriber(ctx, "test", func(_ context.Context, e report.Event) {
				trace = append(trace, "report "+e.Fields["operation"])
				reported = e.Err
			})
			stop := func(err error) { trace = append(trace, "stop"); caught = err; cancel() }
			var run func(context.Context, *sql.DB) error
			if op == "dispatch" {
				run = Dispatcher{BatchSize: 1, DisableBatchMaintenance: true, OnError: stop}.sqliteLoop
			} else {
				run = Scheduler{OnError: stop}.sqliteLoop
			}
			mustOK(t, run(ctx, db))
			if caught == nil || !errors.Is(observed, caught) || !errors.Is(reported, caught) || !slices.Equal(trace, []string{"event " + op, "report " + op, "stop"}) {
				t.Fatal(trace, observed, reported, caught)
			}
		})
	}
}

func TestParkedDiagnostics(t *testing.T) {
	t.Parallel()
	db, _ := openQueue(t)
	records := sqlite.Wrap(db)
	ctx := t.Context()
	const q Queue[int] = "print"
	mustOK(t, q.Submit(ctx, records, 1))
	r := Runner[int]{Queue: q, Attempts: 1}
	worked, err := r.Handle(func(context.Context, int64, int) error { panic("printer") }).mustPoll(t, db)(ctx)
	if !worked || err == nil || !strings.Contains(err.Error(), "TestParkedDiagnostics") {
		t.Errorf("panic missing stack: %v", err)
	}
	fs, err := q.Failures(ctx, records, 0, 1)
	if err != nil || len(fs) != 1 {
		t.Fatal(fs, err)
	}
	if !strings.Contains(fs[0].LastError, "TestParkedDiagnostics") {
		t.Errorf("missing parked stack: %s", fs[0].LastError)
	}
	_, err = db.ExecContext(ctx, "UPDATE grail_jobs_pending SET last_error=NULL WHERE id=?", fs[0].JobID)
	mustOK(t, err)
	got, err := q.Failures(ctx, records, 0, 1)
	if err != nil || len(got) != 1 || got[0].LastError != "" || got[0].ID != fs[0].ID {
		t.Fatal(got, err)
	}
	n, err := q.Retry(ctx, records, got[0].ID)
	if n != 1 || err != nil {
		t.Fatal(n, err)
	}
}
