package sqlitejob

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/sqlite"
)

func TestAttemptEvents(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		mode string
		want job.EventKind
	}{
		{"delete", job.Interrupted}, {"commit", job.Interrupted}, {"retry", job.Interrupted}, {"park", job.Failed}, {"discard", job.Discarded}, {"callback", job.Completed}, {"stop callback", job.Failed},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			db, other := openQueue(t)
			const q Queue[int] = "labels"
			var events []job.Event
			ctx := job.WithObserver(scoped(t, eastern), func(ctx context.Context, e job.Event) {
				current, ok := job.Current(ctx)
				if !ok || current != e.Execution || current.Queue != string(q) || current.Attempt != 1 || current.Priority != -3 || current.JobID == 0 || e.InTransaction {
					t.Errorf("current %+v event %+v", current, e)
				}
				events = append(events, e)
			})
			mustOK(t, q.SubmitWith(job.WithObserver(ctx, nil), sqlite.Wrap(db), 1, job.Options{Priority: -3}))
			var setup string
			switch tc.mode {
			case "delete":
				setup = "CREATE TRIGGER reject BEFORE DELETE ON grail_jobs_pending BEGIN SELECT RAISE(ABORT,'delete failed'); END"
			case "retry":
				setup = "CREATE TRIGGER reject BEFORE UPDATE OF last_error ON grail_jobs_pending BEGIN SELECT RAISE(ABORT,'retry failed'); END"
			case "commit":
				setup = "PRAGMA foreign_keys=ON; CREATE TABLE parent(id INTEGER PRIMARY KEY); CREATE TABLE child(id REFERENCES parent DEFERRABLE INITIALLY DEFERRED)"
			}
			if setup != "" {
				_, err := db.ExecContext(t.Context(), setup)
				mustOK(t, err)
			}
			cause := errors.New("printer")
			r := Runner[int]{Queue: q, Attempts: 1}
			if tc.mode == "discard" {
				r.Rules = []Rule[int]{{Match: func(error) bool { return true }, Discard: true}}
			}
			if tc.mode == "retry" {
				r.Attempts = 2
			}
			if tc.mode == "stop callback" {
				r.OnStop = func(_ context.Context, tx record.Tx, _ job.Stop) error {
					return record.AfterCommit(tx, func() { panic("after commit") })
				}
			}
			poll, err := Select(sqlite.Wrap(db), nil, r.HandleTx(func(ctx context.Context, tx record.Tx, _ int64, _ int) error {
				switch tc.mode {
				case "commit":
					_, err := tx.Exec(ctx, "INSERT INTO child VALUES(1)")
					return err
				case "callback":
					return record.AfterCommit(tx, func() { panic("after commit") })
				case "delete":
					return nil
				default:
					return cause
				}
			}), Runner[int]{Queue: "other"}.Handle(func(context.Context, int64, int) error { t.Fatal("wrong queue"); return nil }))
			mustOK(t, err)
			if strings.HasSuffix(tc.mode, "callback") {
				func() {
					defer func() {
						if recover() != "after commit" {
							t.Fatal("lost panic")
						}
					}()
					worked, err := poll(ctx)
					t.Errorf("callback did not panic: worked=%t, err=%v", worked, err)
				}()
			} else if worked, err := poll(ctx); !worked || (err == nil) != (tc.want == job.Discarded) {
				t.Fatal(worked, err)
			}
			if len(events) != 3 || events[0].Kind != job.Claim || events[0].Count != 1 || events[1].Kind != job.Started || events[2].Kind != tc.want {
				t.Fatalf("%+v", events)
			}
			last := events[2]
			if (last.Err != nil) != (tc.want == job.Interrupted) || errors.Is(last.Cause, cause) != (tc.mode == "retry" || tc.want == job.Failed || tc.mode == "discard") {
				t.Fatal(last)
			}
			var pending, failed int
			mustOK(t, other.QueryRowContext(t.Context(), "SELECT count(*),count(failed_at) FROM grail_jobs_pending").Scan(&pending, &failed))
			if (pending == 0) != (tc.want == job.Completed || tc.want == job.Discarded) || (failed == 1) != (tc.want == job.Failed) {
				t.Fatal(pending, failed)
			}
		})
	}
}

func TestQueueObservation(t *testing.T) {
	t.Parallel()
	db, _ := openQueue(t)
	const q Queue[int] = "print"
	var events []job.Event
	ctx := job.WithObserver(t.Context(), func(_ context.Context, e job.Event) { events = append(events, e); panic("private") })
	poll := q.Handle(func(context.Context, int64, int) error { return nil }).mustPoll(t, db)
	if worked, err := poll(ctx); worked || err != nil || len(events) != 0 {
		t.Fatal(worked, err, events)
	}
	at := time.Now().Add(-time.Minute)
	mustOK(t, q.SubmitWith(ctx, sqlite.Wrap(db), 1, job.Options{At: at}))
	if worked, err := poll(ctx); !worked || err != nil {
		t.Fatal(worked, err)
	}
	mustOK(t, db.Close())
	if _, err := poll(ctx); err == nil {
		t.Fatal("claim succeeded")
	}
	if err := q.Submit(ctx, sqlite.Wrap(db), 2); err == nil {
		t.Fatal("enqueue succeeded")
	}
	var kinds []job.EventKind
	for _, e := range events {
		kinds = append(kinds, e.Kind)
	}
	if !slices.Equal(kinds, []job.EventKind{job.EnqueueAt, job.Claim, job.Started, job.Completed, job.Claim, job.Enqueue}) || events[0].ScheduledAt != at || events[4].Err == nil || events[5].Err == nil {
		t.Fatal(events)
	}
}

func TestJobEvents(t *testing.T) {
	t.Parallel()
	const want = "enqueue\nstarted 1\nretry_scheduled 1\nstarted 2\ncompleted 2\n"
	if got := retryEvents(t); got != want {
		t.Fatalf("event history %q, want %q", got, want)
	}
}

func TestRailsJobEvents(t *testing.T) {
	root := testcases.Reference(t, "GRAIL_RAILS_ROOT")
	cmd := testcases.Ruby(t.Context(), "-I"+filepath.Join(root, "activesupport/lib"), "-I"+filepath.Join(root, "activejob/lib"), "-e", `
require "active_job"
require "globalid"
ActiveJob::Base.logger = nil
class Printer < ActiveJob::Base
 self.queue_adapter = :test
 retry_on RuntimeError, wait: 0, attempts: 2
 def perform
   raise "offline" if executions == 1
 end
end
ActiveSupport::Notifications.subscribe(/\.active_job$/) do |event|
 job = event.payload.fetch(:job)
 case event.name
 when "enqueue.active_job" then puts "enqueue" if job.executions.zero?
 when "perform_start.active_job" then puts "started #{job.executions}"
 when "enqueue_retry.active_job" then puts "retry_scheduled #{job.executions}"
 when "perform.active_job" then puts "completed #{job.executions}" if job.executions == 2 && !event.payload[:exception]
 end
end
Printer.perform_later
2.times { ActiveJob::Base.execute(Printer.queue_adapter.enqueued_jobs.shift) }
`)
	data, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatal(err, string(data))
	}
	if got := retryEvents(t); got != string(data) {
		t.Fatalf("Rails %s\nSQLite %s", data, got)
	}
}

func retryEvents(t *testing.T) string {
	t.Helper()
	var trace strings.Builder
	ctx := job.WithObserver(t.Context(), func(_ context.Context, e job.Event) {
		if e.Kind == job.Claim {
			return
		}
		if e.Kind == job.Enqueue {
			fmt.Fprintln(&trace, e.Kind)
		} else {
			fmt.Fprintln(&trace, e.Kind, e.Attempt)
		}
	})
	db, _ := openQueue(t)
	r := Runner[int]{Queue: "printer", Rules: []Rule[int]{{Name: "offline", Match: func(error) bool { return true }, Attempts: 2, Wait: job.Fixed(0, 0)}}}
	mustOK(t, r.Queue.Submit(ctx, sqlite.Wrap(db), 1))
	offline := errors.New("offline")
	poll := r.Handle(func(ctx context.Context, _ int64, _ int) error {
		if e, _ := job.Current(ctx); e.Attempt == 1 {
			return offline
		}
		return nil
	}).mustPoll(t, db)
	if worked, err := poll(ctx); !worked || !errors.Is(err, offline) {
		t.Fatal(worked, err)
	}
	if worked, err := poll(ctx); !worked || err != nil {
		t.Fatal(worked, err)
	}
	return trace.String()
}
