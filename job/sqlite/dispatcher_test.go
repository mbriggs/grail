package sqlitejob

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/job"
	jobadmin "github.com/mbriggs/grail/job/admin"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/sqlite"
)

func TestDispatchPages(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, other := openQueue(t)
	records := sqlite.Wrap(db)
	const a Queue[int] = "report"
	const b Queue[int] = "print"
	opts := job.Options{At: time.Now().Add(time.Hour), Concurrency: job.Concurrency{Key: "printer", Group: "output"}}
	for i, q := range []Queue[int]{a, b, b, b, a} {
		opts.Priority = int32(-i)
		mustOK(t, q.SubmitWith(ctx, records, i, opts))
	}
	_, err := db.ExecContext(ctx, "UPDATE grail_jobs_pending SET available_at=CASE WHEN id=2 THEN 1 ELSE 2 END WHERE id<5")
	mustOK(t, err)
	mustOK(t, b.Pause(ctx, records))
	var events []job.Event
	ctx = job.WithObserver(ctx, func(_ context.Context, e job.Event) { events = append(events, e) })
	if n, dispatchNextErr := b.DispatchNext(ctx, sqlite.Wrap(other), 2); n != 2 || dispatchNextErr != nil {
		t.Fatal(n, dispatchNextErr)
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
		if n, dispatchNextErr := d.DispatchNext(ctx, records); dispatchNextErr != nil || n != want {
			t.Fatal(n, dispatchNextErr)
		}
	}
	checkCounts(t, other, a, job.Stats{Blocked: 1, Scheduled: 1})
	_, err = db.ExecContext(ctx, "UPDATE grail_jobs_pending SET reserved_until=0 WHERE id=4")
	mustOK(t, err)
	if n, err := Queue[int]("unrelated").DispatchNext(ctx, sqlite.Wrap(other), 1); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	if n, err := a.DispatchNext(ctx, sqlite.Wrap(other), 1); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	mustOK(t, db.QueryRowContext(ctx, "SELECT id FROM grail_jobs_pending WHERE reserved_until IS NOT NULL").Scan(&id))
	if id != 3 {
		t.Fatal("expected highest priority shared waiter", id)
	}
	if len(events) != 4 || events[0].Queue != string(b) {
		t.Fatal(events)
	}
	for i, want := range []int{2, 1, 1} {
		e := events[i]
		if e.Kind != job.DispatchScheduled || e.Count != want || e.Affected != int64(want) || e.Err != nil {
			t.Fatal(e)
		}
	}
	e := events[3]
	if e.Kind != job.ReleaseBlocked || e.JobID != int64(id) || e.Queue != string(b) || !e.Released || len(e.ConcurrencyDigest) != 64 {
		t.Fatal(e)
	}

}

func TestDispatchRecovery(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, other := openQueue(t)
	const q Queue[int] = "labels"
	for _, key := range []string{"a", "b"} {
		for range 2 {
			mustOK(t, q.SubmitWith(ctx, sqlite.Wrap(db), 1, job.Options{Concurrency: job.Concurrency{Key: key}}))
		}
	}
	_, err := db.ExecContext(ctx, "UPDATE grail_jobs_pending SET reserved_until=0 WHERE reserved_until IS NOT NULL")
	mustOK(t, err)
	for range 2 {
		mustOK(t, q.SubmitWith(ctx, sqlite.Wrap(db), 2, job.Options{At: time.Now().Add(time.Hour), Concurrency: job.Concurrency{Key: "c"}}))
	}
	_, err = db.ExecContext(ctx, `UPDATE grail_jobs_pending SET available_at=1 WHERE admission='scheduled';
 CREATE TRIGGER refuse_last BEFORE UPDATE OF admission ON grail_jobs_pending
 WHEN new.id=6 AND new.admission='admit' BEGIN SELECT RAISE(ABORT,'refused'); END`)
	mustOK(t, err)
	var events []job.Event
	ctx = job.WithObserver(ctx, func(_ context.Context, e job.Event) { events = append(events, e) })
	if n, err := (Dispatcher{}).DispatchNext(ctx, sqlite.Wrap(other)); n != 0 || err == nil || !strings.Contains(err.Error(), "refused") {
		t.Fatal(n, err)
	}
	checkCounts(t, db, q, job.Stats{Ready: 2, Blocked: 2, Scheduled: 2})
	if len(events) != 1 || events[0].Kind != job.DispatchScheduled || events[0].Affected != 0 || events[0].Err == nil {
		t.Fatal(events)
	}
	for _, want := range []int64{1, 1, 0} {
		events = nil
		if n, err := (Dispatcher{BatchSize: 1}).SweepBlocked(ctx, sqlite.Wrap(other)); n != want || err != nil {
			t.Fatal(n, err)
		}
		if len(events) != int(want)+1 {
			t.Fatal(events)
		}
		if want == 1 && (events[0].Kind != job.ReleaseBlocked || !events[0].Released || events[0].JobID%2 != 0) {
			t.Fatal(events)
		}
		if e := events[want]; e.Kind != job.ReleaseManyBlocked || e.Affected != want || e.Count != 1 || e.Err != nil {
			t.Fatal(e)
		}
		var leftovers int
		mustOK(t, other.QueryRowContext(t.Context(), "SELECT count(*) FROM sqlite_temp_schema WHERE name LIKE 'grail_job_promot%'").Scan(&leftovers))
		if leftovers != 0 {
			t.Fatal("leaked capture objects", leftovers)
		}
	}
	checkCounts(t, db, q, job.Stats{Ready: 2, Blocked: 2, Scheduled: 2})
}

func TestDispatcherRun(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	db, other := openQueue(t)
	const q Queue[int] = "print"
	opts := job.Options{At: time.Now().Add(time.Hour), Concurrency: job.Concurrency{Key: "printer"}}
	for range 3 {
		mustOK(t, q.SubmitWith(ctx, sqlite.Wrap(db), 0, opts))
	}
	tx, err := db.BeginTx(ctx, nil)
	mustOK(t, err)
	defer testcases.Rollback(t, tx)
	d := Dispatcher{BatchSize: 1, Interval: time.Millisecond}
	if n, dispatchNextErr := d.DispatchNext(ctx, sqlite.Wrap(other)); dispatchNextErr != nil || n != 0 {
		t.Fatal("idle poll used writer", n, dispatchNextErr)
	}
	mustOK(t, tx.Rollback())
	_, err = db.ExecContext(ctx, "UPDATE grail_jobs_pending SET available_at=1")
	mustOK(t, err)
	writer, err := db.BeginTx(ctx, nil)
	mustOK(t, err)
	defer testcases.Rollback(t, writer)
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
	go func() { done <- d.Run(ctx, sqlite.Wrap(other)) }()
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
		stats, err := q.Stats(ctx, sqlite.Wrap(db))
		mustOK(t, err)
		if stats.Ready == 1 && stats.Blocked == 2 {
			break
		}
	}
	cancel()
	mustOK(t, <-done)
}

func TestDispatchConfiguration(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, _ := openQueue(t)
	records := sqlite.Wrap(db)
	for _, d := range []Dispatcher{{BatchSize: -1}, {Interval: -1}, {MaintenanceInterval: -1}} {
		if _, err := d.DispatchNext(ctx, records); err == nil {
			t.Fatal(d)
		}
		if err := d.Run(ctx, records); err == nil {
			t.Fatal(d)
		}
	}
	if _, err := Queue[int]("").DispatchNext(ctx, records, 1); err == nil {
		t.Fatal("empty queue")
	}
	if _, err := (Dispatcher{BatchSize: -1}).SweepBlocked(ctx, records); err == nil {
		t.Fatal("empty page")
	}
}

func TestDispatcherBatches(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	db, other := openQueue(t)
	records := sqlite.Wrap(db)
	const q Queue[int] = "reports"
	for _, name := range []Queue[job.BatchResult]{"broken", "audit"} {
		_, err := StartBatch(ctx, records, BatchOptions{OnFinish: BatchCallback{Queue: name}}, func(tx record.Tx, id job.BatchID) error {
			return q.EnqueueWith(ctx, tx, 1, job.Options{Batch: id})
		})
		mustOK(t, err)
	}
	if n, err := q.clearReady(ctx, db); err != nil || n != 2 {
		t.Fatal(n, err)
	}
	_, err := db.ExecContext(ctx, `CREATE TRIGGER refuse_callback BEFORE INSERT ON grail_jobs_pending
 WHEN new.queue='broken' BEGIN SELECT RAISE(ABORT,'refused'); END`)
	mustOK(t, err)
	d := Dispatcher{BatchSize: 1, Interval: time.Hour, MaintenanceInterval: time.Hour}
	done := make(chan error, 1)
	go func() { done <- d.Run(ctx, sqlite.Wrap(other)) }()
	for {
		stats, statsErr := Queue[int]("audit").Stats(ctx, records)
		mustOK(t, statsErr)
		if stats.Ready == 1 {
			break
		}
	}
	cancel()
	mustOK(t, <-done)
	b, err := jobadmin.Batch(t.Context(), records, 1)
	if err != nil || b.CallbackError == "" || b.FinishedAt != nil {
		t.Fatal(b, err)
	}
}

func TestPromotionCommit(t *testing.T) {
	t.Parallel()
	db, other := openQueue(t)
	records := sqlite.Wrap(db)
	const q Queue[string] = "labels"
	const key = "private-printer"
	const value = "confidential-label"
	var buf bytes.Buffer
	log := job.LogEvents(slog.New(slog.NewJSONHandler(&buf, nil)))
	var events []job.Event
	ctx := job.WithObserver(t.Context(), func(ctx context.Context, e job.Event) { events = append(events, e); log(ctx, e) })
	task, err := Recurring("daily", "@daily", q, value, job.Options{Concurrency: job.Concurrency{Key: key}})
	mustOK(t, err)
	s := Scheduler{CatchUp: true, Static: []Task{task}}
	mustOK(t, s.Sync(ctx, records))
	setDue(t, db, time.Unix(0, 0))
	for range 2 {
		if n, tickErr := s.Tick(ctx, records); n != 1 || tickErr != nil {
			t.Fatal(n, tickErr)
		}
	}
	if len(events) != 2 || events[1].JobID == 0 {
		t.Fatal(events)
	}
	waiter := events[1].JobID
	checkCounts(t, other, q, job.Stats{Ready: 1, Blocked: 1})
	_, err = db.ExecContext(t.Context(), `PRAGMA foreign_keys=ON;
 CREATE TABLE parent(id INTEGER PRIMARY KEY);
 CREATE TABLE child(id REFERENCES parent DEFERRABLE INITIALLY DEFERRED);
 UPDATE grail_jobs_pending SET reserved_until=0 WHERE reserved_until IS NOT NULL;
 CREATE TRIGGER reject_promotion AFTER UPDATE OF admission ON grail_jobs_pending
 WHEN old.admission='blocked' AND new.admission='ready'
 BEGIN INSERT INTO child VALUES (1); END`)
	mustOK(t, err)
	events = nil
	if n, sweepBlockedErr := (Dispatcher{BatchSize: 1}).SweepBlocked(ctx, records); n != 0 || sweepBlockedErr == nil || !strings.Contains(sweepBlockedErr.Error(), "FOREIGN KEY") {
		t.Fatal(n, sweepBlockedErr)
	}
	if len(events) != 1 || events[0].Kind != job.ReleaseManyBlocked || events[0].Err == nil || events[0].Affected != 0 {
		t.Fatal(events)
	}
	var state string
	mustOK(t, other.QueryRowContext(t.Context(), "SELECT admission FROM grail_jobs_pending WHERE id=?", waiter).Scan(&state))
	if state != "blocked" {
		t.Fatal(state)
	}
	_, err = db.ExecContext(t.Context(), "DROP TRIGGER reject_promotion")
	mustOK(t, err)
	if n, err := (Dispatcher{BatchSize: 1}).SweepBlocked(ctx, records); n != 1 || err != nil {
		t.Fatal(n, err)
	}
	if len(events) != 3 || events[1].Kind != job.ReleaseBlocked || events[1].JobID != waiter || events[2].Affected != 1 {
		t.Fatal(events)
	}
	for _, secret := range []string{value, key, events[1].ConcurrencyDigest, "FOREIGN KEY"} {
		if strings.Contains(buf.String(), secret) {
			t.Fatal("sensitive dispatch log")
		}
	}
}

func TestDispatcherStartup(t *testing.T) {
	t.Parallel()
	if err := (Dispatcher{}).Check(); err != nil {
		t.Fatal(err)
	}
	if err := (Dispatcher{BatchSize: -1}).Check(); !errors.Is(err, errDispatcher) {
		t.Fatal(err)
	}
}
