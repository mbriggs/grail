//go:build !grail_sqlite

package job

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/report"
)

func TestDispatcherGlobalOrder(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	now := time.Now().Add(time.Hour)
	check(t, pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		for i, priority := range []int32{2, 3, 1, 1, -10, 0} {
			at := now
			if i == 0 {
				at = now.Add(-time.Minute)
			}
			if i == 4 {
				at = now.Add(time.Minute)
			}
			if i == 5 {
				at = now.Add(3 * time.Hour)
			}
			q := Queue[int]("b")
			if i%2 == 1 {
				q = "a"
			}
			if err := q.EnqueueWith(ctx, tx, i, Options{At: at, Priority: priority, Concurrency: Concurrency{Key: fmt.Sprint(i)}}); err != nil {
				return err
			}
		}
		return nil
	}))
	_, err := db.Exec(ctx, "UPDATE grail_jobs.pending SET available_at=available_at-interval '2 hours'")
	check(t, err)
	tx, err := db.Begin(ctx)
	check(t, err)
	defer testdb.Rollback(t, tx)
	d := Dispatcher{BatchSize: 2}
	ready := func(conn queryRow) []int {
		var got []int
		check(t, conn.QueryRow(ctx, "SELECT array_agg(payload::int ORDER BY id) FROM grail_jobs.pending WHERE slot IS NOT NULL").Scan(&got))
		return got
	}
	n, err := d.DispatchNext(ctx, tx)
	if err != nil || n != 2 || !slices.Equal(ready(tx), []int{0, 2}) {
		t.Fatal(n, err, ready(tx))
	}
	// A second dispatcher can admit later rows while the first page is locked.
	n, err = d.DispatchNext(ctx, db)
	if err != nil || n != 2 || !slices.Equal(ready(db), []int{1, 3}) {
		t.Fatal(n, err, ready(db))
	}
	check(t, tx.Rollback(ctx))
	for _, want := range []int{2, 1, 0} {
		n, err = d.DispatchNext(ctx, db)
		if err != nil || n != want {
			t.Fatal(n, err)
		}
	}
	if got := ready(db); !slices.Equal(got, []int{0, 1, 2, 3, 4}) {
		t.Fatal(got)
	}
}

func TestDispatcherServices(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	const q Queue[int] = "reports"
	const pageSize, jobs = 2, 16
	batch := make([]Entry[int], jobs)
	for i := range batch {
		batch[i] = Entry[int]{Value: i, Options: Options{At: time.Now().Add(time.Hour), Concurrency: Concurrency{Key: fmt.Sprint(i)}}}
	}
	check(t, pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error { return q.EnqueueBatch(ctx, tx, batch) }))
	_, err := db.Exec(ctx, "UPDATE grail_jobs.pending SET available_at=now()")
	check(t, err)
	d := Dispatcher{BatchSize: pageSize, Interval: time.Hour, DisableBatchMaintenance: true}
	other := d
	other.DisableBatchMaintenance = false
	other.DisableConcurrencyMaintenance = true
	var admitted, blocks, batches, starts, exits atomic.Int64
	observed := WithObserver(ctx, func(service context.Context, e Event) {
		if e.Kind == DispatchScheduled {
			if e.Err != nil || e.Count != pageSize || e.Affected != pageSize || e.ProcessID == 0 {
				t.Error(e)
			}
			// Hold each dispatcher after its last committed page. Both must
			// participate, and shutdown cannot race a new idle transaction.
			if admitted.Add(e.Affected) >= jobs-pageSize {
				<-service.Done()
			}
		}
		if e.Kind == ReleaseManyBlocked {
			blocks.Add(1)
		}
		if e.Kind == SweepStalledBatches {
			batches.Add(1)
		}
	})
	hook := func(n *atomic.Int64) ProcessHook {
		return func(_ context.Context, p ProcessInfo) error {
			if p.Kind != "dispatcher" || p.ID == 0 || p.Concurrency != 1 || p.BatchSize != pageSize {
				t.Error(p)
			}
			n.Add(1)
			return nil
		}
	}
	d.Lifecycle = Lifecycle{Start: []ProcessHook{hook(&starts)}, Exit: []ProcessHook{hook(&exits)}}
	other.Lifecycle = d.Lifecycle
	done := make(chan error, 1)
	go func() { done <- (Supervisor{}).Run(observed, db, d.Process("one"), other.Process("two")) }()
	rows := waitProcesses(t, db, func(rows []ProcessStatus) bool {
		return len(rows) == 2 && admitted.Load() == jobs && blocks.Load() > 0 && batches.Load() > 0
	})
	for i, settings := range []DispatcherStatus{d.settings(), other.settings()} {
		if rows[i].Kind != "dispatcher" || rows[i].Dispatcher == nil || *rows[i].Dispatcher != settings {
			t.Fatal(rows[i])
		}
	}
	cancel()
	check(t, <-done)
	if starts.Load() != 2 || exits.Load() != 2 || blocks.Load() != 1 || batches.Load() != 1 {
		t.Fatal(starts.Load(), exits.Load(), blocks.Load(), batches.Load())
	}
	stats, err := q.Admin().Stats(t.Context(), db)
	check(t, err)
	if stats.Ready != jobs || stats.Scheduled != 0 {
		t.Fatal(stats)
	}
}

func TestDispatcherMaintenance(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	const q Queue[int] = "mail"
	check(t, pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		return q.EnqueueAllWith(ctx, tx, []int{1, 2}, Options{Concurrency: Concurrency{Key: "recipient"}})
	}))
	_, err := db.Exec(ctx, "UPDATE grail_jobs.pending SET reserved_until=now() WHERE slot IS NOT NULL")
	check(t, err)
	var released bool
	ctx = WithObserver(ctx, func(_ context.Context, e Event) {
		if e.Kind == ReleaseBlocked && e.Released {
			released = true
			cancel()
		}
	})
	check(t, (Dispatcher{Interval: time.Hour, DisableBatchMaintenance: true}).Run(ctx, db))
	if !released {
		t.Fatal("expired slot was not transferred")
	}
	var payload int
	check(t, db.QueryRow(t.Context(), "SELECT payload::int FROM grail_jobs.pending WHERE slot IS NOT NULL").Scan(&payload))
	if payload != 2 {
		t.Fatal(payload)
	}
}

func TestDispatcherFailure(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	_, err := db.Exec(ctx, "ALTER FUNCTION grail_jobs.dispatch_batch(integer) RENAME TO offline")
	check(t, err)
	var events []report.Event
	ctx = report.WithSubscriber(ctx, "capture", func(_ context.Context, e report.Event) { events = append(events, e) })
	var calls int
	d := Dispatcher{Interval: time.Millisecond, DisableBatchMaintenance: true, DisableConcurrencyMaintenance: true,
		OnError: func(err error) {
			calls++
			if len(events) != calls || events[calls-1].Fields["operation"] != "dispatch" || !errors.Is(err, events[calls-1].Err) {
				t.Error(err, events)
			}
			if calls == 2 {
				cancel()
			}
		}}
	check(t, d.Run(ctx, db))
	if calls != 2 {
		t.Fatal(calls)
	}
}

func TestDispatcherDowngrade(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	ctx := t.Context()
	s := Supervisor{Timeout: time.Minute}
	r, err := s.register(ctx, db, Dispatcher{}.Process("all"), "test", "host")
	check(t, err)
	refuseUninstall(t, db)
	_, err = db.Exec(ctx, "DELETE FROM grail_jobs.processes WHERE id=$1", r.id)
	check(t, err)
	upgradeCycle(t, db, nil)
	_, err = s.register(ctx, db, Scheduler{}.Process("schedule"), "test", "host")
	check(t, err)
	rows, err := Processes(ctx, db)
	if err != nil || len(rows) != 1 || rows[0].Dispatcher != nil {
		t.Fatal(rows, err)
	}
	_, err = (Dispatcher{}).DispatchNext(ctx, db)
	check(t, err)
}

func TestSolidQueueDispatcherDefaults(t *testing.T) {
	t.Parallel()
	rails, queue := testcases.Reference(t, "GRAIL_RAILS_ROOT"), testcases.Reference(t, "GRAIL_SOLID_QUEUE_ROOT")
	out, err := testcases.Ruby(t.Context(), "-I"+filepath.Join(rails, "activesupport/lib"), "-I"+filepath.Join(rails, "activemodel/lib"), "-I"+filepath.Join(queue, "lib"), "-e", `
require "active_model"
require "solid_queue/configuration"
puts SolidQueue::Configuration::DISPATCHER_DEFAULTS.values_at(:batch_size, :polling_interval,
  :concurrency_maintenance_interval, :concurrency_maintenance, :batch_maintenance).join(" ")
`).CombinedOutput()
	if err != nil {
		t.Fatal(err, string(out))
	}
	settings := (Dispatcher{}).settings()
	got := fmt.Sprintln(settings.BatchSize, settings.Interval.Seconds(), settings.MaintenanceInterval.Seconds(), settings.ConcurrencyMaintenance, settings.BatchMaintenance)
	if got != string(out) {
		t.Fatalf("Grail %q, Solid Queue %q", got, out)
	}
}

func TestDispatcherValidation(t *testing.T) {
	t.Parallel()
	for _, d := range []Dispatcher{{BatchSize: -1}, {Interval: -1}, {MaintenanceInterval: -1}} {
		if _, err := d.DispatchNext(t.Context(), nil); err == nil {
			t.Fatal(d)
		}
	}
	if err := (Dispatcher{}).Run(t.Context(), nil); err == nil {
		t.Fatal("accepted nil pool")
	}
}

func TestDispatcherStalledBatch(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	_, err := db.Exec(ctx, "ALTER TABLE grail_jobs.pending ADD CONSTRAINT stall CHECK (queue <> 'finish')")
	check(t, err)
	id, err := StartBatch(ctx, db, BatchOptions{OnFinish: BatchCallback{Queue: "finish"}}, nil)
	check(t, err)
	_, err = db.Exec(ctx, "ALTER TABLE grail_jobs.pending DROP CONSTRAINT stall")
	check(t, err)
	var completed bool
	observed := WithObserver(ctx, func(_ context.Context, e Event) {
		if e.Kind == FinishBatch && e.BatchID == id {
			completed = true
			cancel()
		}
		if e.Kind == ReleaseManyBlocked {
			t.Error("disabled maintenance ran")
		}
	})
	check(t, (Dispatcher{DisableConcurrencyMaintenance: true, Interval: time.Hour}).Run(observed, db))
	status, err := id.Status(t.Context(), db)
	check(t, err)
	if !completed || status.FinishedAt == nil || status.CallbackError != "" {
		t.Fatal(completed, status)
	}
}

func TestDispatcherMaintenanceDoesNotBlockAdmission(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	const q Queue[int] = "dispatch-during-maintenance"
	check(t, pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		return q.EnqueueWith(ctx, tx, 1, Options{At: time.Now().Add(time.Hour), Concurrency: Concurrency{Key: "one"}})
	}))
	started := make(chan struct{})
	finished := make(chan struct{})
	admitted := make(chan struct{})
	observed := WithObserver(ctx, func(ctx context.Context, e Event) {
		if e.Kind == SweepStalledBatches {
			// Keep the maintenance goroutine occupied until the service is stopped.
			close(started)
			<-ctx.Done()
			close(finished)
		}
		if e.Kind == DispatchScheduled && e.Affected == 1 {
			close(admitted)
		}
	})
	d := Dispatcher{Interval: time.Millisecond, DisableConcurrencyMaintenance: true}
	d.Lifecycle.Stop = []ProcessHook{func(context.Context, ProcessInfo) error {
		select {
		case <-finished:
		default:
			t.Error("stop ran before maintenance finished")
		}
		return nil
	}}
	done := make(chan error, 1)
	go func() { done <- d.Run(observed, db) }()
	defer func() { cancel(); check(t, <-done) }()
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal("maintenance did not start")
	}
	_, err := db.Exec(ctx, "UPDATE grail_jobs.pending SET available_at=now()")
	check(t, err)
	select {
	case <-admitted:
	case <-ctx.Done():
		t.Fatal("admission waited for maintenance")
	}
}

// Solid Queue walks stalled batches in pages. A full page of rejected
// callbacks must neither end the sweep nor be retried in a tight loop.
func TestDispatcherBatchPages(t *testing.T) {
	for _, observed := range []bool{false, true} {
		t.Run(fmt.Sprintf("observed=%t", observed), func(t *testing.T) {
			t.Parallel()
			db := testdb.Postgres(t, Migrations())
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			// A sequence counts attempts even when finish_batch rolls back
			// the failed insert and records the check violation.
			_, err := db.Exec(ctx, `
CREATE SEQUENCE attempts;
ALTER TABLE grail_jobs.pending ADD CONSTRAINT reject_broken
 CHECK (CASE WHEN queue='broken' THEN nextval('attempts') < 0 ELSE true END);
INSERT INTO grail_jobs.batches(description,metadata,started_at,on_finish)
 SELECT 'stalled','{}',now()-interval '1 day',
 jsonb_build_object('Queue', CASE WHEN n<=2 THEN 'broken' ELSE 'finish' END,'Priority',0,'Discard',false)
 FROM generate_series(1,5) n ORDER BY n`)
			check(t, err)
			var pages []int
			if observed {
				ctx = WithObserver(ctx, func(_ context.Context, e Event) {
					if e.Kind == SweepStalledBatches {
						pages = append(pages, e.Count)
					}
				})
			}
			d := Dispatcher{BatchSize: 2, DisableConcurrencyMaintenance: true, OnError: func(err error) { t.Error(err) }}
			d.sweep(ctx, db, d.settings())
			var attempts, failed, ready int
			check(t, db.QueryRow(ctx, `SELECT (SELECT last_value FROM attempts),
 (SELECT count(*) FROM grail_jobs.batches WHERE callback_error='23514'),
 (SELECT count(*) FROM grail_jobs.pending WHERE queue='finish')`).Scan(&attempts, &failed, &ready))
			if attempts != 2 || failed != 2 || ready != 3 || observed && !slices.Equal(pages, []int{2, 2, 1}) {
				t.Fatalf("attempts=%d stalled=%d ready=%d pages=%v", attempts, failed, ready, pages)
			}

			// A new cycle can retry both failures. Cancel after its first
			// commit, then resume without enqueuing the first callback twice.
			_, err = db.Exec(ctx, "ALTER TABLE grail_jobs.pending DROP CONSTRAINT reject_broken")
			check(t, err)
			once, stop := context.WithCancel(ctx)
			defer stop()
			d.BatchSize = 1
			d.sweep(WithObserver(once, func(_ context.Context, e Event) {
				if e.Kind == SweepStalledBatches {
					stop()
				}
			}), db, d.settings())
			for _, want := range []int{1, 2} {
				if want == 2 {
					d.sweep(ctx, db, d.settings())
				}
				check(t, db.QueryRow(ctx, "SELECT count(*) FROM grail_jobs.pending WHERE queue='broken'").Scan(&ready))
				if ready != want {
					t.Fatalf("got %d recovered callbacks, want %d", ready, want)
				}
			}
		})
	}
}
