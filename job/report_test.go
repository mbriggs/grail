package job

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mbriggs/grail/internal/errtree"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/internal/testdb"
	jobadmin "github.com/mbriggs/grail/job/admin"
	"github.com/mbriggs/grail/record/pg"
	"github.com/mbriggs/grail/report"
)

func TestWorkerReports(t *testing.T) {
	t.Parallel()
	var got []report.Event
	ctx := report.WithSubscriber(t.Context(), "test", func(_ context.Context, e report.Event) { got = append(got, e) })
	sentinel := errors.New("offline")
	poll := func(ctx context.Context) (bool, error) { return false, sentinel }
	w := Worker{Queues: []Poll{poll}}
	for range 2 {
		if err := w.Drain(ctx); !errtree.Exact(err, sentinel) {
			t.Fatal(err)
		}
	}
	if len(got) != 2 || got[0].Source != "application.solid_queue" || got[0].Handled {
		t.Fatal(got)
	}
	got = nil
	for i := 1; i <= 3; i++ {
		w.Queues[0] = func(ctx context.Context) (bool, error) {
			work, a := beginAttempt(ctx, "mail", claim{id: 1, attempt: i})
			a.result.cause = sentinel
			a.result.action = reschedule
			var storage error
			switch i {
			case 2:
				a.result.action = park
			case 3:
				storage = errors.New("commit failed")
			}
			return true, fmt.Errorf("wrapped: %w", a.finish(work, storage))
		}
		if err := w.Drain(ctx); !errors.Is(err, sentinel) {
			t.Fatal(err)
		}
	}
	if len(got) != 2 || got[0].Source != "application.active_job" || got[0].Fields["attempt"] != "2" || got[1].Source != "grail.job" || got[1].Err.Error() != "commit failed" {
		t.Fatal(got)
	}
	got = nil
	w.Queues[0] = func(context.Context) (bool, error) { panic(sentinel) }
	if err := w.Run(ctx); err == nil || len(got) != 1 || errors.Is(got[0].Err, sentinel) || got[0].Message() != "job: panic during poll: offline" || !strings.Contains(string(got[0].Stack), "report_test.go") || got[0].Source != "application.solid_queue" {
		t.Fatal(err, got)
	}
}

func TestSolidQueueThreadError(t *testing.T) {
	t.Parallel()
	root := testcases.Reference(t, "GRAIL_SOLID_QUEUE_ROOT")
	out, err := testcases.Ruby(t.Context(), "-I"+filepath.Join(root, "lib"), "-e", `
require "solid_queue/app_executor"
module SolidQueue
 def self.instrument(name, error:)
   puts "#{name} #{error.message}"
 end
 def self.on_thread_error
   -> (error) { puts "report #{error.message}" }
 end
end
Object.new.extend(SolidQueue::AppExecutor).send(:handle_thread_error,RuntimeError.new("offline"))
`).CombinedOutput()
	if err != nil {
		t.Fatal(err, string(out))
	}
	var got strings.Builder
	ctx := WithObserver(t.Context(), func(_ context.Context, e Event) {
		if e.Kind == ThreadError {
			fmt.Fprintln(&got, e.Kind, e.Err)
		}
	})
	ctx = report.WithSubscriber(ctx, "capture", func(_ context.Context, e report.Event) { fmt.Fprintln(&got, "report", e.Err) })
	failure := errors.New("offline")
	worker := Worker{Queues: []Poll{func(context.Context) (bool, error) { return false, failure }}}
	if err := worker.Drain(ctx); !errtree.Exact(err, failure) || got.String() != string(out) {
		t.Fatalf("err %v, Grail %q, Solid Queue %q", err, got.String(), out)
	}
}

func TestSchedulerRunReports(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	_, err := db.Exec(ctx, "ALTER TABLE grail_jobs.recurring_tasks RENAME TO unavailable")
	check(t, err)
	var events []report.Event
	ctx = report.WithSubscriber(ctx, "test", func(_ context.Context, e report.Event) { events = append(events, e) })
	var callbacks int
	// Old runs aren't cleared while the schedule can't be read.
	operations := []string{"schedule_read", "schedule_read", "schedule_read", "schedule_read"}
	scheduler := Scheduler{Interval: time.Millisecond, OnError: func(err error) {
		callbacks++
		if len(events) != callbacks || events[callbacks-1].Fields["operation"] != operations[callbacks-1] || !errors.Is(err, events[callbacks-1].Err) {
			t.Fatal(callbacks, err, events)
		}
		if callbacks == len(operations) {
			cancel()
		}
	}}
	check(t, scheduler.Run(ctx, pg.Wrap(db)))
	if callbacks != len(operations) {
		t.Fatal(callbacks)
	}
	// Startup errors are returned to the caller before the poll loop starts.
	scheduler.Static = []Task{}
	ctx = report.WithSubscriber(t.Context(), "test", func(_ context.Context, e report.Event) { events = append(events, e) })
	if err := scheduler.Run(ctx, pg.Wrap(db)); err == nil || len(events) != 5 || events[4].Fields["operation"] != "schedule_sync" || callbacks != 4 {
		t.Fatal(err, events)
	}
}

// Clearing old runs can fail by itself. It then waits an hour, while the schedule goes on.
func TestSchedulerReportsFailedClear(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	_, err := db.Exec(t.Context(), "ALTER TABLE grail_jobs.recurring_executions RENAME TO unavailable")
	check(t, err)
	ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()
	var operations []string
	ctx = report.WithSubscriber(ctx, "test", func(_ context.Context, e report.Event) { operations = append(operations, e.Fields["operation"]) })
	check(t, Scheduler{Interval: time.Millisecond}.Run(ctx, pg.Wrap(db)))
	if len(operations) != 1 || operations[0] != "schedule_clear" {
		t.Fatal(operations)
	}
}

func TestPollShutdownQuiet(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	ctx = report.WithSubscriber(ctx, "test", func(_ context.Context, e report.Event) { t.Error(e.Err) })
	ctx = WithObserver(ctx, func(_ context.Context, e Event) {
		if e.Kind == ThreadError {
			t.Error(e.Err)
		}
	})
	w := Worker{Queues: []Poll{func(ctx context.Context) (bool, error) { cancel(); return false, fmt.Errorf("exiting: %w", ctx.Err()) }}}
	if err := w.Drain(ctx); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestSupervisorRegistrationReports(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	// Refuse the second registration. The first must roll back without starting.
	_, err := db.Exec(ctx, "ALTER TABLE grail_jobs.processes ADD CHECK (name <> 'reject')")
	check(t, err)
	var got []report.Event
	ctx = report.WithSubscriber(ctx, "test", func(_ context.Context, e report.Event) { got = append(got, e) })
	w := Worker{Queues: []Poll{func(context.Context) (bool, error) {
		t.Error("started on failed registration")
		cancel()
		return false, nil
	}}}
	err = (Supervisor{}).Run(ctx, pg.Wrap(db), w.Process("first"), w.Process("reject"))
	if err == nil || len(got) != 1 || got[0].Fields["operation"] != "startup" || !errors.Is(err, got[0].Err) {
		t.Fatal(err, got)
	}
	rows, err := jobadmin.Processes(ctx, pg.Wrap(db))
	check(t, err)
	if len(rows) != 0 {
		t.Fatal(rows)
	}
}

func TestWorkerErrorHandlerPanic(t *testing.T) {
	// Capture the process logger serially. Otherwise go test can attribute
	// the panic diagnostic to a parallel test, obscuring its skip reason.
	var log strings.Builder
	previous := slog.Default()
	t.Cleanup(func() { slog.SetDefault(previous) })
	slog.SetDefault(slog.New(slog.NewTextHandler(&log, nil)))
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	calls := 0
	w := Worker{Interval: time.Millisecond, OnError: func(error) { panic("unavailable") }, Queues: []Poll{func(context.Context) (bool, error) {
		calls++
		if calls == 1 {
			return false, errors.New("offline")
		}
		cancel()
		return false, nil
	}}}
	if err := w.Run(ctx); err != nil || calls != 2 {
		t.Fatal(err, calls)
	}
	if text := log.String(); !strings.Contains(text, "job error handler panicked") || !strings.Contains(text, "service=worker") || strings.Contains(text, "unavailable") {
		t.Fatalf("unexpected worker diagnostic %q", text)
	}
}

func TestPollShutdownFailure(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	cleanup := errors.New("cleanup failed")
	var got []error
	ctx = report.WithSubscriber(ctx, "test", func(_ context.Context, e report.Event) { got = append(got, e.Err) })
	w := Worker{Queues: []Poll{func(ctx context.Context) (bool, error) {
		cancel()
		return false, errors.Join(ctx.Err(), cleanup)
	}}}
	if err := w.Drain(ctx); !errors.Is(err, cleanup) || len(got) != 1 || !errors.Is(got[0], cleanup) {
		t.Fatalf("drain returned %v and reported %v", err, got)
	}
}

func TestConcurrentPollPanicsDuringDrain(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	entered := make(chan struct{}, 2)
	poll := func(name string) Poll {
		return func(work context.Context) (bool, error) {
			entered <- struct{}{}
			if len(entered) == 2 {
				cancel()
			}
			<-work.Done()
			panic(name)
		}
	}
	w := Worker{Concurrency: 2, Grace: time.Millisecond, Queues: []Poll{poll("first"), poll("second")}}
	err := w.Run(ctx)
	if err == nil || !strings.Contains(err.Error(), "panic: first") || !strings.Contains(err.Error(), "panic: second") {
		t.Fatalf("lost poll failure during drain: %v", err)
	}
}
