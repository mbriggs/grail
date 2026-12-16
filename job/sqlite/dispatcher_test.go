package sqlitejob

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/record/sqlite"
)

func TestDispatchPages(t *testing.T) {
	ctx := t.Context()
	db, other := openQueue(t)
	const a Queue[int] = "report"
	const b Queue[int] = "print"
	opts := Options{At: time.Now().Add(time.Hour), Concurrency: job.Concurrency{Key: "printer", Group: "output"}}
	for i, q := range []Queue[int]{a, b, b, b, a} {
		opts.Priority = int32(-i)
		mustOK(t, q.EnqueueWith(ctx, db, i, opts))
	}
	_, err := db.ExecContext(ctx, "UPDATE grail_jobs_pending SET available_at=CASE WHEN id=2 THEN 1 ELSE 2 END WHERE id<5")
	mustOK(t, err)
	mustOK(t, b.Pause(ctx, db))
	if n, err := b.DispatchNext(ctx, other, 2); n != 2 || err != nil {
		t.Fatal(n, err)
	}
	checkCounts(t, db, b, job.Stats{Ready: 1, Blocked: 1, Scheduled: 1, Paused: true})
	checkCounts(t, db, a, job.Stats{Scheduled: 2})
	var id int
	mustOK(t, db.QueryRowContext(ctx, "SELECT id FROM grail_jobs_pending WHERE reserved_until IS NOT NULL").Scan(&id))
	if id != 4 {
		t.Fatal(id)
	}
	d := Dispatcher{BatchSize: 1}
	for _, want := range []int{1, 1, 0} {
		if n, err := d.DispatchNext(ctx, db); err != nil || n != want {
			t.Fatal(n, err)
		}
	}
	checkCounts(t, other, a, job.Stats{Blocked: 1, Scheduled: 1})
	_, err = db.ExecContext(ctx, "UPDATE grail_jobs_pending SET reserved_until=0 WHERE id=4")
	mustOK(t, err)
	if n, err := Queue[int]("unrelated").DispatchNext(ctx, other, 1); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	if n, err := a.DispatchNext(ctx, other, 1); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	mustOK(t, db.QueryRowContext(ctx, "SELECT id FROM grail_jobs_pending WHERE reserved_until IS NOT NULL").Scan(&id))
	if id != 3 {
		t.Fatal("expected highest priority shared waiter", id)
	}
}

func TestDispatchRecovery(t *testing.T) {
	ctx := t.Context()
	db, other := openQueue(t)
	const q Queue[int] = "labels"
	for _, key := range []string{"a", "b"} {
		for range 2 {
			mustOK(t, q.EnqueueWith(ctx, db, 1, Options{Concurrency: job.Concurrency{Key: key}}))
		}
	}
	_, err := db.ExecContext(ctx, "UPDATE grail_jobs_pending SET reserved_until=0 WHERE reserved_until IS NOT NULL")
	mustOK(t, err)
	for range 2 {
		mustOK(t, q.EnqueueWith(ctx, db, 2, Options{At: time.Now().Add(time.Hour), Concurrency: job.Concurrency{Key: "c"}}))
	}
	_, err = db.ExecContext(ctx, `UPDATE grail_jobs_pending SET available_at=1 WHERE admission='scheduled';
 CREATE TRIGGER refuse_last BEFORE UPDATE OF admission ON grail_jobs_pending
 WHEN new.id=6 AND new.admission='admit' BEGIN SELECT RAISE(ABORT,'refused'); END`)
	mustOK(t, err)
	if n, err := (Dispatcher{}).DispatchNext(ctx, other); n != 0 || err == nil || !strings.Contains(err.Error(), "refused") {
		t.Fatal(n, err)
	}
	checkCounts(t, db, q, job.Stats{Ready: 2, Blocked: 2, Scheduled: 2})
	for _, want := range []int64{1, 1, 0} {
		if n, err := SweepBlocked(ctx, other, 1); n != want || err != nil {
			t.Fatal(n, err)
		}
	}
	checkCounts(t, db, q, job.Stats{Ready: 2, Blocked: 2, Scheduled: 2})
}

func TestDispatcherRun(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	db, other := openQueue(t)
	const q Queue[int] = "print"
	opts := Options{At: time.Now().Add(time.Hour), Concurrency: job.Concurrency{Key: "printer"}}
	for range 3 {
		mustOK(t, q.EnqueueWith(ctx, db, 0, opts))
	}
	tx, err := db.BeginTx(ctx, nil)
	mustOK(t, err)
	defer tx.Rollback()
	d := Dispatcher{BatchSize: 1, Interval: time.Millisecond}
	if n, err := d.DispatchNext(ctx, other); err != nil || n != 0 {
		t.Fatal("idle poll used writer", n, err)
	}
	mustOK(t, tx.Rollback())
	_, err = db.ExecContext(ctx, "UPDATE grail_jobs_pending SET available_at=1")
	mustOK(t, err)
	writer, err := db.BeginTx(ctx, nil)
	mustOK(t, err)
	defer writer.Rollback()
	busy := make(chan error, 1)
	release := make(chan struct{})
	d.OnError = func(err error) {
		select {
		case busy <- err:
		case <-ctx.Done():
		}
		select {
		case <-release:
		case <-ctx.Done():
		}
	}
	done := make(chan error, 1)
	go func() { done <- d.Run(ctx, other) }()
	select {
	case err := <-busy:
		var code interface{ Code() int }
		if !errors.As(err, &code) || code.Code()&255 != 5 {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	mustOK(t, writer.Commit())
	close(release)
	for {
		stats, err := q.Stats(ctx, db)
		mustOK(t, err)
		if stats.Ready == 1 && stats.Blocked == 2 {
			break
		}
	}
	cancel()
	mustOK(t, <-done)
}

func TestDispatchConfiguration(t *testing.T) {
	ctx := t.Context()
	db, _ := openQueue(t)
	for _, d := range []Dispatcher{{BatchSize: -1}, {Interval: -1}, {MaintenanceInterval: -1}} {
		if _, err := d.DispatchNext(ctx, db); err == nil {
			t.Fatal(d)
		}
		if err := d.Run(ctx, db); err == nil {
			t.Fatal(d)
		}
	}
	if _, err := Queue[int]("").DispatchNext(ctx, db, 1); err == nil {
		t.Fatal("empty queue")
	}
	if _, err := SweepBlocked(ctx, db, 0); err == nil {
		t.Fatal("empty page")
	}
}

func TestDispatcherBatches(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	db, other := openQueue(t)
	const q Queue[int] = "reports"
	for _, name := range []Queue[job.BatchResult]{"broken", "audit"} {
		_, err := StartBatch(ctx, db, BatchOptions{OnFinish: BatchCallback{Queue: name}}, func(tx *sqlite.Tx, id job.BatchID) error {
			return q.EnqueueWith(ctx, tx, 1, Options{Batch: id})
		})
		mustOK(t, err)
	}
	if n, err := q.ClearReady(ctx, db); err != nil || n != 2 {
		t.Fatal(n, err)
	}
	_, err := db.ExecContext(ctx, `CREATE TRIGGER refuse_callback BEFORE INSERT ON grail_jobs_pending
 WHEN new.queue='broken' BEGIN SELECT RAISE(ABORT,'refused'); END`)
	mustOK(t, err)
	d := Dispatcher{BatchSize: 1, Interval: time.Hour, MaintenanceInterval: time.Hour}
	done := make(chan error, 1)
	go func() { done <- d.Run(ctx, other) }()
	for {
		stats, err := Queue[int]("audit").Stats(ctx, db)
		mustOK(t, err)
		if stats.Ready == 1 {
			break
		}
	}
	cancel()
	mustOK(t, <-done)
	b, err := BatchStatus(t.Context(), db, 1)
	if err != nil || b.CallbackError == "" || b.FinishedAt != nil {
		t.Fatal(b, err)
	}
}
