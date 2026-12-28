package job

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/mbriggs/grail/internal/errtree"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/pg"
	"github.com/mbriggs/grail/report"
)

func captureEvents(t *testing.T) (context.Context, *[]Event) {
	t.Helper()
	return observeEvents(t, t.Context())
}

func observeEvents(t *testing.T, parent context.Context) (context.Context, *[]Event) {
	t.Helper()
	var events []Event
	ctx := WithObserver(parent, func(ctx context.Context, e Event) {
		if e.Attempt > 0 {
			if current, ok := Current(ctx); !ok || current != e.Execution {
				t.Errorf("current=%v, event=%v", current, e)
			}
		}
		events = append(events, e)
	})
	return ctx, &events
}

func checkKinds(t *testing.T, events []Event, want ...EventKind) {
	t.Helper()
	kinds := make([]EventKind, len(events))
	for i, e := range events {
		kinds[i] = e.Kind
	}
	if !slices.Equal(kinds, want) {
		t.Fatalf("events %v, want %v", events, want)
	}
}

func TestJobObserverScopesAndLogging(t *testing.T) {
	t.Parallel()
	ctx, events := captureEvents(t)
	nested := WithObserver(ctx, nil)
	observer(nested).emit(nested, Event{Kind: Started})
	if len(*events) != 0 {
		t.Fatal(*events)
	}
	var buf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&buf, nil))
	log := LogEvents(logger)
	log(ctx, Event{Kind: RetryScheduled, Execution: Execution{JobID: 12, Queue: "tasks", Attempt: 3, Priority: -2, EnqueuedAt: time.Unix(10, 0), ScheduledAt: time.Unix(11, 0)}, Rule: "busy", RetryQueue: "slow", Wait: time.Minute, Cause: errors.New("sensitive payload")})
	log(ctx, Event{Kind: Interrupted, Err: errors.New("sensitive token")})
	log(ctx, Event{Kind: BatchProgressError, BatchID: 14, TotalJobs: 5, CompletedJobs: 3, FailedJobs: 2, CallbackError: "23514"})
	if strings.Contains(buf.String(), "sensitive") {
		t.Fatal(buf.String())
	}
	for _, key := range []string{`"batch_id":14`, `"completed_jobs":3`, `"failed_jobs":2`, `"callback_error":"23514"`, `"retry_queue":"slow"`, `"job_id":12`, `"attempt":3`, `"priority":-2`, `"enqueued_at":`, `"scheduled_at":`, `"rule":"busy"`, `"level":"WARN"`, `"level":"ERROR"`} {
		if !strings.Contains(buf.String(), key) {
			t.Fatal(key, buf.String())
		}
	}
}

func TestJobEnqueueEvents(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	ctx, events := captureEvents(t)
	const q Queue[int] = "mail"
	at := time.Now().Add(time.Hour)
	tx, err := db.Begin(ctx)
	check(t, err)
	defer testdb.Rollback(t, tx)
	check(t, q.Enqueue(ctx, pg.WrapTx(tx), 1))
	check(t, q.EnqueueWith(ctx, pg.WrapTx(tx), 2, Options{At: at}))
	check(t, q.EnqueueAll(ctx, pg.WrapTx(tx), []int{3, 4}))
	check(t, q.EnqueueBatch(ctx, pg.WrapTx(tx), []Entry[int]{{Value: 5}}))
	check(t, q.EnqueueAll(ctx, pg.WrapTx(tx), nil))
	_, err = StartBatch(ctx, pg.Wrap(tx), BatchOptions{}, func(tx record.Tx, id BatchID) error {
		return q.EnqueueWith(ctx, tx, 6, Options{Batch: id})
	})
	check(t, err)
	err = Queue[chan int]("bad").Enqueue(ctx, pg.WrapTx(tx), make(chan int))
	if err == nil {
		t.Fatal("expected marshal error")
	}
	check(t, tx.Rollback(ctx))
	checkKinds(t, *events, Enqueue, EnqueueAt, EnqueueAll, EnqueueAll, Enqueue, Enqueue)
	for _, e := range *events {
		if !e.InTransaction {
			t.Fatal(e)
		}
	}
	if (*events)[1].ScheduledAt != at || (*events)[2].Count != 2 || !errors.Is((*events)[5].Err, err) {
		t.Fatal(*events)
	}
	task, err := Recurring("digest", "@daily", q, 7, Options{})
	check(t, err)
	s := Scheduler{Static: []Task{task}}
	check(t, s.Sync(ctx, pg.Wrap(db)))
	_, err = db.Exec(ctx, "UPDATE grail_jobs.recurring_tasks SET next_at=now()")
	check(t, err)
	n, err := s.Tick(ctx, pg.Wrap(db))
	check(t, err)
	e := (*events)[6]
	if n != 1 || e.Kind != EnqueueRecurring || e.TaskKey != "digest" || e.JobID == 0 || e.Skipped || e.InTransaction {
		t.Fatal(n, e)
	}
}

func TestJobRetryAndDiscardEvents(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	ctx, events := captureEvents(t)
	const q Queue[int] = "primary"
	cause := errors.New("retry")
	check(t, pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error { return q.Enqueue(ctx, pg.WrapTx(tx), 42) }))
	retry := Runner[int]{Queue: q, Rules: []Rule[int]{{Name: "busy", Queue: "backup", Wait: Fixed(time.Minute, 0), Match: func(error) bool { return true }}}}
	discard := Runner[int]{Queue: "backup", Rules: []Rule[int]{{Discard: true, Match: func(error) bool { return true }}}}
	poll, err := Select(pg.Wrap(db), nil, retry.HandleTx(func(ctx context.Context, tx record.Tx, id int64, v int) error {
		current, ok := Current(ctx)
		if !ok || current.JobID != id || current.Queue != "primary" || current.Attempt != 1 {
			t.Fatal(current)
		}
		return cause
	}), discard.Handle(func(ctx context.Context, id int64, v int) error {
		if current, ok := Current(ctx); !ok || current.JobID != id || current.Attempt != 2 {
			t.Fatal(current)
		}
		return cause
	}))
	check(t, err)
	if worked, pollErr := poll(ctx); !worked || !errors.Is(pollErr, cause) {
		t.Fatal(worked, pollErr)
	}
	checkKinds(t, *events, Enqueue, Claim, Started, RetryScheduled)
	retryEvent := (*events)[3]
	if retryEvent.Rule != "busy" || retryEvent.Wait != time.Minute || retryEvent.RetryQueue != "backup" || !errtree.Exact(retryEvent.Cause, cause) || retryEvent.Err != nil || retryEvent.Duration <= 0 {
		t.Fatal(retryEvent)
	}
	_, err = db.Exec(ctx, "UPDATE grail_jobs.pending SET available_at=now()")
	check(t, err)
	if worked, err := poll(ctx); !worked || err != nil {
		t.Fatal(worked, err)
	}
	if worked, err := poll(ctx); worked || err != nil {
		t.Fatal(worked, err)
	}
	checkKinds(t, *events, Enqueue, Claim, Started, RetryScheduled, Claim, Started, Discarded)
	for _, i := range []int{1, 4} {
		e := (*events)[i]
		if e.Err != nil || e.Count != 1 || e.Duration <= 0 || e.InTransaction != (i == 1) || e.Execution != (*events)[i+1].Execution {
			t.Fatal(e)
		}
	}
	last := (*events)[6]
	if last.JobID != retryEvent.JobID || last.Queue != "backup" || !errtree.Exact(last.Cause, cause) {
		t.Fatal(last)
	}
	if _, ok := Current(ctx); ok {
		t.Fatal("job context escaped handler")
	}
}

func TestJobInterruptedEvents(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	ctx, events := captureEvents(t)
	const q Queue[int] = "commit"
	_, err := db.Exec(ctx, `CREATE TABLE parent(id int primary key);
 CREATE TABLE child(parent_id int references parent(id) deferrable initially deferred)`)
	check(t, err)
	_, err = StartBatch(ctx, pg.Wrap(db), BatchOptions{}, func(tx record.Tx, id BatchID) error {
		return q.EnqueueWith(ctx, tx, 42, Options{Batch: id})
	})
	check(t, err)
	worked, err := pollOne(ctx, db, q.HandleTx(func(ctx context.Context, tx record.Tx, id int64, v int) error {
		_, execErr := tx.Exec(ctx, "INSERT INTO child VALUES(1)")
		return execErr
	}))
	if worked || err == nil {
		t.Fatal(worked, err)
	}
	checkKinds(t, *events, Enqueue, Claim, Started, Interrupted)
	if (*events)[3].Cause != nil || (*events)[3].Err == nil {
		t.Fatal(*events)
	}
	worked, err = pollOne(ctx, db, q.Handle(func(ctx context.Context, id int64, v int) error {
		_, execErr := db.Exec(ctx, "UPDATE grail_jobs.pending SET claim_token='different' WHERE id=$1", id)
		return execErr
	}))
	if !worked || !errors.Is(err, ErrClaimLost) {
		t.Fatal(worked, err)
	}
	checkKinds(t, *events, Enqueue, Claim, Started, Interrupted, Claim, Started, Interrupted)
	if !errors.Is((*events)[6].Err, ErrClaimLost) {
		t.Fatal(*events)
	}
}

func TestJobStopEventsAndObserverPanic(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	ctx, events := captureEvents(t)
	const q Queue[int] = "terminal"
	stopErr := errors.New("stop failed")
	runner := Runner[int]{Queue: q, Rules: []Rule[int]{{Discard: true, Match: func(error) bool { return true }}}, OnStop: func(ctx context.Context, tx record.Tx, _ *int, s Stop) error {
		if e, ok := Current(ctx); !ok || e.JobID != s.JobID {
			t.Fatal(e)
		}
		return stopErr
	}}
	check(t, pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error { return q.EnqueueAll(ctx, pg.WrapTx(tx), []int{1, 2}) }))
	worked, err := pollOne(ctx, db, runner.Handle(func(context.Context, int64, int) error { panic("handler failure") }))
	if !worked || !errors.Is(err, stopErr) {
		t.Fatal(worked, err)
	}
	checkKinds(t, *events, EnqueueAll, Claim, Started, Failed)
	if !errors.Is((*events)[3].Cause, stopErr) {
		t.Fatal(*events)
	}
	panics := 0
	broken := WithObserver(ctx, func(context.Context, Event) { panics++; panic("observer failure") })
	worked, err = pollOne(broken, db, q.HandleTx(func(context.Context, record.Tx, int64, int) error { return nil }))
	if !worked || err != nil || panics != 3 {
		t.Fatal(worked, err, panics)
	}
	stats, err := q.Stats(ctx, pg.Wrap(db))
	check(t, err)
	if stats.Failed != 1 || stats.Ready != 0 {
		t.Fatal(stats)
	}
}

type invalidJSON struct{}

func (invalidJSON) MarshalJSON() ([]byte, error) { panic("encode") }

func TestObserverPreservesEnqueuePanic(t *testing.T) {
	t.Parallel()
	ctx, events := captureEvents(t)
	defer func() {
		if v := recover(); v != "encode" {
			t.Fatalf("wrong panic %v", v)
		}
		checkKinds(t, *events, Enqueue)
		if (*events)[0].Err == nil {
			t.Fatal("reported a panic as success")
		}
	}()
	_ = Queue[invalidJSON]("panic").Enqueue(ctx, pg.WrapTx(struct{ pgx.Tx }{}), invalidJSON{})
}

func TestNestedJobEvents(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	ctx, events := captureEvents(t)
	const q Queue[int] = "nested"
	check(t, pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error { return q.EnqueueAll(ctx, pg.WrapTx(tx), []int{1, 2}) }))
	tx, err := db.Begin(ctx)
	check(t, err)
	defer testdb.Rollback(t, tx)
	worked, err := pollOne(ctx, tx, q.HandleTx(func(ctx context.Context, tx record.Tx, id int64, v int) error {
		nested, workOneTxErr := pollRecord(ctx, tx, q.HandleTx(func(inner context.Context, _ record.Tx, child int64, _ int) error {
			current, ok := Current(inner)
			if !ok || current.JobID != child || child == id {
				t.Fatal(current)
			}
			return nil
		}))
		if !nested || workOneTxErr != nil {
			t.Fatal(nested, workOneTxErr)
		}
		if e, _ := Current(ctx); e.JobID != id {
			t.Fatal(e)
		}
		return nil
	}))
	check(t, err)
	if !worked {
		t.Fatal("idle")
	}
	checkKinds(t, *events, EnqueueAll, Claim, Started, Claim, Started, Completed, Completed)
	if !(*events)[5].InTransaction || !(*events)[6].InTransaction {
		t.Fatal(*events)
	}
	check(t, tx.Rollback(ctx))
	stats, err := q.Stats(ctx, pg.Wrap(db))
	check(t, err)
	if stats.Ready != 2 {
		t.Fatal(stats)
	}
}

func TestClaimStorageFailure(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, Migrations())
	const q Queue[int] = "primary"
	ctx, events := captureEvents(t)
	check(t, pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error { return q.Enqueue(ctx, pg.WrapTx(tx), 7) }))
	// Fail at commit after poll_selected has already returned an ID. External
	// work must never start before the lease is durable.
	_, err := db.Exec(ctx, `CREATE FUNCTION reject_claim() RETURNS trigger LANGUAGE plpgsql AS $$
	BEGIN RAISE EXCEPTION 'claim failed'; END $$;
	CREATE CONSTRAINT TRIGGER reject_claim AFTER UPDATE ON grail_jobs.pending
	DEFERRABLE INITIALLY DEFERRED FOR EACH ROW WHEN (NEW.claim_token IS NOT NULL)
	EXECUTE FUNCTION reject_claim()`)
	check(t, err)
	handler := func(context.Context, int64, int) error { t.Fatal("executed without a claim"); return nil }
	poll, err := Select(pg.Wrap(db), nil, Runner[int]{Queue: q}.Handle(handler))
	check(t, err)
	for _, run := range []Poll{poll, func(ctx context.Context) (bool, error) { return pollOne(ctx, db, q.Handle(handler)) }} {
		*events = nil
		worked, runErr := run(ctx)
		if worked || runErr == nil {
			t.Fatal(worked, runErr)
		}
		checkKinds(t, *events, Claim)
		e := (*events)[0]
		if e.Queue != "primary" || e.Count != 0 || e.JobID != 0 || e.Attempt != 0 || e.Duration <= 0 || !errors.Is(e.Err, runErr) {
			t.Fatal(e, runErr)
		}
	}
	*events = nil
	tx, err := db.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly})
	check(t, err)
	defer testdb.Rollback(t, tx)
	worked, err := pollOne(ctx, tx, q.HandleTx(func(context.Context, record.Tx, int64, int) error { t.Fatal("unexpected handler"); return nil }))
	if worked || err == nil {
		t.Fatal(worked, err)
	}
	checkKinds(t, *events, Claim)
	if e := (*events)[0]; e.Err == nil || !e.InTransaction || e.JobID != 0 || e.Count != 0 || e.Queue != "primary" {
		t.Fatal(e)
	}
}

func TestWorkerPollingEvents(t *testing.T) {
	t.Parallel()
	ctx, events := captureEvents(t)
	calls := 0
	w := Worker{Queues: []Poll{func(context.Context) (bool, error) { calls++; return calls == 1, nil }}}
	check(t, w.Drain(ctx))
	checkKinds(t, *events, Polling, Polling)
	if (*events)[0].Count != 1 || (*events)[1].Count != 0 {
		t.Fatal(*events)
	}
	var buf bytes.Buffer
	log := LogEvents(slog.New(slog.NewJSONHandler(&buf, nil)))
	log(ctx, (*events)[1])
	if buf.Len() != 0 {
		t.Fatal("idle poll logged at info")
	}
	*events = nil
	w.Queues[0] = func(context.Context) (bool, error) { panic("private") }
	if err := w.Run(ctx); err == nil || !strings.Contains(err.Error(), "private") {
		t.Fatal(err)
	}
	checkKinds(t, *events, Polling, ThreadError)
	e := (*events)[0]
	if e.Err == nil || strings.Contains(e.Err.Error(), "private") {
		t.Fatal(e)
	}
	log(ctx, e)
	if buf.Len() != 0 {
		t.Fatal("a failed poll is logged beside its thread_error")
	}
	log(ctx, (*events)[1])
	if !strings.Contains(buf.String(), `"level":"ERROR"`) || strings.Contains(buf.String(), "private") {
		t.Fatal(buf.String())
	}
}

func TestNestedRequestIDs(t *testing.T) {
	t.Parallel()
	var logs bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logs, nil))
	ctx := WithObserver(t.Context(), LogEvents(logger))
	ctx = report.WithSubscriber(ctx, "test", report.Log(logger, "request_id"))
	outerCtx, outer := beginAttempt(ctx, "outer", claim{id: 1, attempt: 1, environment: []byte(`{"request_id":"origin"}`)})
	logs.Reset()
	child := claim{id: 2, attempt: 1, environment: []byte("{}")}
	observeClaim(outerCtx)("inner", child, true, nil)
	innerCtx, inner := beginAttempt(outerCtx, "inner", child)
	report.Send(innerCtx, errors.New("inner error"), report.Options{})
	check(t, inner.finish(innerCtx, nil))
	if strings.Contains(logs.String(), "origin") {
		t.Errorf("unrelated claim or report inherited request ID: %s", logs.String())
	}
	logs.Reset()
	check(t, outer.finish(outerCtx, nil))
	if !strings.Contains(logs.String(), `"request_id":"origin"`) {
		t.Fatal("outer request ID was lost")
	}
}

func TestWithLogging(t *testing.T) {
	t.Parallel()
	var logs bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logs, nil))
	var reports int
	ctx := report.WithSubscriber(t.Context(), "metrics", func(context.Context, report.Event) { reports++ })
	ctx = WithLogging(ctx, logger, "receipt_id", "queue", "job_id")
	ctx = WithLogging(ctx, logger, "receipt_id", "queue", "job_id")
	observer(ctx).emit(ctx, Event{Kind: ThreadError, Err: errors.New("private event")})
	report.Send(ctx, errors.New("private error"), report.Options{Fields: report.Fields{
		"queue": "mail", "attempt": "1", "job_id": "2", "operation": "send", "process_id": "3",
		"request_id": "4", "receipt_id": "5", "payload": "private payload", "process": "orders", "task": "nightly",
	}})
	got := logs.String()
	for _, key := range []string{"event", "queue", "attempt", "job_id", "operation", "process_id", "request_id", "receipt_id", "process", "task"} {
		if strings.Count(got, `"`+key+`":`) != 1 {
			t.Errorf("expected one %s in %s", key, got)
		}
	}
	for _, field := range []string{`"attempt":1`, `"job_id":2`, `"process_id":3`, `"request_id":"4"`, `"receipt_id":"5"`} {
		if !strings.Contains(got, field) {
			t.Errorf("missing typed field %s in %s", field, got)
		}
	}
	if reports != 1 || strings.Contains(got, "private") {
		t.Fatalf("reports %d, logs %s", reports, got)
	}
}
