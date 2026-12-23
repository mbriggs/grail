package sqlitejob

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mbriggs/grail/job"
	jobadmin "github.com/mbriggs/grail/job/admin"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/sqlite"
)

func TestCallbackProducerPair(t *testing.T) {
	t.Parallel()
	db, other := openQueue(t)
	ctx, err := job.WithEnvironment(t.Context(), job.Environment{Locale: "fr"})
	mustOK(t, err)
	const q Queue[job.BatchNotification[string]] = "finish"
	cb, err := Callback(q, "original", job.Options{Concurrency: job.Concurrency{Key: "printer", Limit: 2}})
	mustOK(t, err)
	cb.RequireProducer = true
	id, err := StartBatch(ctx, sqlite.Wrap(db), BatchOptions{OnSuccess: BatchCallback{Queue: "success"}, OnFinish: cb}, nil)
	mustOK(t, err)
	if n, sweepBatchesErr := (Dispatcher{BatchSize: 1}).SweepBatches(ctx, sqlite.Wrap(other)); n != 0 || sweepBatchesErr != nil {
		t.Fatal(n, sweepBatchesErr)
	}
	page, err := jobadmin.Batches(ctx, sqlite.Wrap(other), 0, 1)
	mustOK(t, err)
	if len(page) != 1 || !page[0].AwaitingProducer {
		t.Fatal(page)
	}
	_, err = db.ExecContext(t.Context(), "CREATE TABLE audit(id INTEGER)")
	mustOK(t, err)
	commits := 0
	cause := errors.New("private")
	at := time.Now().Add(time.Hour).Truncate(time.Millisecond)
	fail := true
	p := ForCallbacks(q.WithEnqueueHook(func(ctx context.Context, tx record.Tx, e *job.Entry[job.BatchNotification[string]], next job.Next) error {
		if job.CurrentEnvironment(ctx).Locale != "fr" || e.Value.ID != id || e.Value.Arguments != "original" || e.Value.FinishedAt.IsZero() {
			t.Fatal(e)
		}
		mustOK(t, record.AfterCommit(tx, func() { commits++ }))
		if _, execErr := tx.Exec(ctx, "INSERT INTO audit VALUES(?)", id); execErr != nil {
			return execErr
		}
		e.Value.Arguments = "updated"
		e.Value.ID = 999
		e.Options.Priority = -3
		e.Options.At = at
		if nextErr := next(ctx); nextErr != nil {
			return nextErr
		}
		if fail {
			return cause
		}
		return nil
	}))
	poll := mustBatchCallbacks(t, db, p)
	for i, try := range []job.Poll{mustBatchCallbacks(t, other), poll} {
		worked, tryErr := try(t.Context())
		if !worked || tryErr == nil || i == 0 && !strings.Contains(tryErr.Error(), "missing") || i == 1 && !errors.Is(tryErr, cause) {
			t.Fatal(worked, tryErr)
		}
		status, statusErr := jobadmin.Batch(ctx, sqlite.Wrap(other), id)
		mustOK(t, statusErr)
		if !status.AwaitingProducer || status.CallbackError != "enqueue failed" || status.FinishedAt != nil || commits != 0 {
			t.Fatal(status, commits)
		}
		var n int
		mustOK(t, other.QueryRowContext(t.Context(), "SELECT (SELECT count(*) FROM grail_jobs_pending)+(SELECT count(*) FROM audit)").Scan(&n))
		if n != 0 {
			t.Fatal(n)
		}
		_, retryErr := db.ExecContext(t.Context(), "UPDATE grail_jobs_batches SET retry_at=0")
		mustOK(t, retryErr)
	}
	fail = false
	if ok, pollErr := poll(t.Context()); !ok || pollErr != nil || commits != 1 {
		t.Fatal(ok, pollErr, commits)
	}
	var data []byte
	mustOK(t, other.QueryRowContext(t.Context(), `SELECT payload FROM grail_jobs_pending WHERE queue='finish' AND priority=-3 AND available_at=? AND key_digest IS NOT NULL AND capacity=2 AND batch_id IS NULL`, at.UnixMilli()).Scan(&data))
	var got job.BatchNotification[string]
	mustOK(t, json.Unmarshal(data, &got))
	if got.ID != id || got.Arguments != "updated" {
		t.Fatal(got)
	}
	checkCounts(t, other, Queue[int]("success"), job.Stats{Ready: 1})
	b, err := jobadmin.Batch(ctx, sqlite.Wrap(other), id)
	if err != nil || b.AwaitingProducer || b.CallbackError != "" || b.FinishedAt == nil {
		t.Fatal(b, err)
	}
}

func TestCallbackProducerVeto(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, other := openQueue(t)
	_, err := db.ExecContext(t.Context(), "CREATE TABLE audit(id INTEGER)")
	mustOK(t, err)
	const q Queue[job.BatchResult] = "maybe"
	id, err := StartBatch(ctx, sqlite.Wrap(db), BatchOptions{OnSuccess: BatchCallback{Queue: q, RequireProducer: true}, OnFinish: BatchCallback{Queue: "always"}}, nil)
	mustOK(t, err)
	p := ForCallbacks(q.WithEnqueueHook(func(ctx context.Context, tx record.Tx, e *job.Entry[job.BatchResult], next job.Next) error {
		_, execErr := tx.Exec(ctx, "INSERT INTO audit VALUES(?)", e.Value.ID)
		return execErr
	}))
	if ok, batchCallbacksErr := mustBatchCallbacks(t, db, p)(ctx); !ok || batchCallbacksErr != nil {
		t.Fatal(ok, batchCallbacksErr)
	}
	var n int
	mustOK(t, other.QueryRowContext(t.Context(), "SELECT count(*) FROM audit").Scan(&n))
	b, err := jobadmin.Batch(ctx, sqlite.Wrap(other), id)
	if err != nil || b.FinishedAt == nil || n != 0 {
		t.Fatal(n, b, err)
	}
	checkCounts(t, other, q, job.Stats{})
	checkCounts(t, other, Queue[int]("always"), job.Stats{Ready: 1})
	// A producer on the unused outcome must never delay a successful batch.
	id, err = StartBatch(ctx, sqlite.Wrap(db), BatchOptions{OnFailure: BatchCallback{Queue: q, RequireProducer: true}}, nil)
	mustOK(t, err)
	b, err = jobadmin.Batch(ctx, sqlite.Wrap(other), id)
	if err != nil || b.FinishedAt == nil || b.AwaitingProducer {
		t.Fatal(b, err)
	}
}

func TestCallbackProducerRecovery(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, other := openQueue(t)
	const q Queue[job.BatchResult] = "finish"
	id, err := StartBatch(ctx, sqlite.Wrap(db), BatchOptions{OnFinish: BatchCallback{Queue: q, RequireProducer: true}}, nil)
	mustOK(t, err)
	var calls atomic.Int32
	p := ForCallbacks(q.WithEnqueueHook(func(ctx context.Context, tx record.Tx, e *job.Entry[job.BatchResult], next job.Next) error {
		if calls.Add(1) == 1 {
			panic("broken")
		}
		return next(ctx)
	}))
	if ok, batchCallbacksErr := mustBatchCallbacks(t, db, p)(ctx); !ok || batchCallbacksErr == nil {
		t.Fatal(ok, batchCallbacksErr)
	}
	_, err = db.ExecContext(t.Context(), "UPDATE grail_jobs_batches SET retry_at=0")
	mustOK(t, err)
	results := make(chan bool, 2)
	for _, pool := range []*sql.DB{db, other} {
		_, execErr := pool.ExecContext(ctx, "PRAGMA busy_timeout=5000")
		mustOK(t, execErr)
		poll := mustBatchCallbacks(t, pool, p)
		go func() {
			worked, opErr := poll(ctx)
			if opErr != nil {
				t.Error(opErr)
			}
			results <- worked
		}()
	}
	first, second := <-results, <-results
	if first == second || calls.Load() != 2 {
		t.Fatal(calls.Load())
	}
	b, err := jobadmin.Batch(ctx, sqlite.Wrap(other), id)
	if err != nil || b.FinishedAt == nil || b.CallbackError != "" {
		t.Fatal(b, err)
	}
	checkCounts(t, other, q, job.Stats{Ready: 1})
}

func TestCallbackProducerArguments(t *testing.T) {
	t.Parallel()
	db, _ := openQueue(t)
	ctx := t.Context()
	const q Queue[job.BatchNotification[*int]] = "notify"
	cb, err := Callback(q, nil, job.Options{At: time.Unix(0, 0)})
	mustOK(t, err)
	cb.RequireProducer = true
	id, err := StartBatch(ctx, sqlite.Wrap(db), BatchOptions{OnSuccess: cb, OnFinish: BatchCallback{Queue: "finish"}}, nil)
	mustOK(t, err)
	wrong := ForCallbacks(Queue[job.BatchResult](q).WithEnqueueHook(func(context.Context, record.Tx, *job.Entry[job.BatchResult], job.Next) error {
		t.Fatal("mismatched producer ran")
		return nil
	}))
	if ok, batchCallbacksErr := mustBatchCallbacks(t, db, wrong)(ctx); !ok || batchCallbacksErr == nil {
		t.Fatal(ok, batchCallbacksErr)
	}
	p := ForCallbacks(q.WithEnqueueHook(func(ctx context.Context, tx record.Tx, e *job.Entry[job.BatchNotification[*int]], next job.Next) error {
		if e.Value.Arguments != nil || e.Value.ID != id || !e.Options.At.Equal(time.Unix(0, 0)) {
			t.Fatal(e)
		}
		e.Options.Concurrency = job.Concurrency{Key: "printer"}
		return next(ctx)
	}))
	for _, ps := range [][]CallbackProducer{{p, p}, {{}}, {ForCallbacks(q.WithEnqueueHook(nil))}} {
		if poll, batchCallbacksErr := BatchCallbacks(sqlite.Wrap(db), ps...); poll != nil || batchCallbacksErr == nil {
			t.Fatal("accepted invalid callback producer", batchCallbacksErr)
		}
	}
	_, err = db.ExecContext(t.Context(), "UPDATE grail_jobs_batches SET retry_at=0")
	mustOK(t, err)
	if ok, err := mustBatchCallbacks(t, db, p)(ctx); !ok || err != nil {
		t.Fatal(ok, err)
	}
	var n int
	mustOK(t, db.QueryRowContext(t.Context(), `SELECT count(*) FROM grail_jobs_pending WHERE queue='notify' AND json_type(CAST(payload AS TEXT),'$.Arguments')='null' AND scheduled_at=0 AND key_digest IS NOT NULL`).Scan(&n))
	if n != 1 {
		t.Fatal(n)
	}
}

func mustBatchCallbacks(t testing.TB, db *sql.DB, producers ...CallbackProducer) job.Poll {
	t.Helper()
	poll, err := BatchCallbacks(sqlite.Wrap(db), producers...)
	if err != nil {
		t.Fatal(err)
	}
	return poll
}
