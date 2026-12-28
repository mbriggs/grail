package job

import (
	"context"
	"errors"
	"testing"

	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/record"
)

func TestEnqueueRejectsInvalidQueueBeforeDatabase(t *testing.T) {
	for _, name := range []string{"", " spaced", "bad\x00queue", "*", "prefix*", "spaced ", "\xff"} {
		q := Queue[int](name)
		if err := q.Enqueue(t.Context(), nil, 1); err == nil || errors.Is(err, record.ErrDialectMismatch) {
			t.Fatal(name, err)
		}
		if err := q.EnqueueAll(t.Context(), nil, []int{1}); err == nil || errors.Is(err, record.ErrDialectMismatch) {
			t.Fatal(name, err)
		}
		if err := q.EnqueueBatch(t.Context(), nil, []Entry[int]{{Value: 1}}); err == nil || errors.Is(err, record.ErrDialectMismatch) {
			t.Fatal(name, err)
		}
		if _, err := Recurring("daily", "@daily", q, 1, Options{}); err == nil {
			t.Errorf("recurring queue %q accepted", name)
		}
		if _, err := Callback(Queue[BatchNotification[int]](name), 1, Options{}); err == nil {
			t.Errorf("callback queue %q accepted", name)
		}
		if name != "" {
			if _, err := (BatchCallback{Queue: Queue[BatchResult](name)}).spec(); err == nil {
				t.Errorf("direct batch callback queue %q accepted", name)
			}
		}
	}
}

// No SQL may run on a handle supplied by another adapter.
type foreignTx struct{ record.Tx }

func (foreignTx) Dialect() arel.Dialect { return ^arel.Dialect(0) }

func TestQueueRejectsForeignHandle(t *testing.T) {
	ctx := t.Context()
	foreign := foreignTx{}
	q := Queue[int]("orders")
	_, handlerErr := q.HandleTx(func(context.Context, record.Tx, int64, int) error { return nil }).Poll(foreign)
	_, batchErr := StartBatch(ctx, foreign, BatchOptions{}, nil)
	_, statsErr := q.Stats(ctx, foreign)
	_, failuresErr := q.Failures(ctx, foreign, 0, 1)
	_, retryErr := q.Retry(ctx, foreign, FailureID{ID: 1})
	_, dispatchErr := q.DispatchNext(ctx, foreign, 1)
	_, clearErr := q.ClearReadyInBatches(ctx, foreign, 1)
	_, globalErr := (Dispatcher{}).DispatchNext(ctx, foreign)
	_, blockedErr := (Dispatcher{}).SweepBlocked(ctx, foreign)
	_, batchesErr := (Dispatcher{}).SweepBatches(ctx, foreign)
	_, maintenanceErr := (Dispatcher{}).BatchMaintenance(foreign)(ctx)
	_, tickErr := (Scheduler{}).Tick(ctx, foreign)
	_, producerErr := BatchCallbacks(foreign)
	for name, err := range map[string]error{
		"batch":      batchErr,
		"stats":      statsErr,
		"failures":   failuresErr,
		"retry":      retryErr,
		"dispatch":   dispatchErr,
		"clear":      clearErr,
		"global":     globalErr,
		"blocked":    blockedErr,
		"batches":    batchesErr,
		"maintain":   maintenanceErr,
		"tick":       tickErr,
		"callbacks":  producerErr,
		"sync":       (Scheduler{}).Sync(ctx, foreign),
		"unschedule": Unschedule(ctx, foreign, "daily"),
		"runtime":    (Runtime{}).Check(foreign),
		"supervisor": (Supervisor{}).Run(ctx, foreign, Dispatcher{}.Process("dispatcher")),
		"handler":    handlerErr,
		"pause":      q.Pause(ctx, foreign),
		"resume":     q.Resume(ctx, foreign),
		"dispatcher": (Dispatcher{}).Run(ctx, foreign),
		"submit":     q.Submit(ctx, foreign, 1),
		"enqueue":    q.Enqueue(ctx, foreign, 1),
		"bulk":       q.EnqueueAll(ctx, foreign, []int{1}),
		"entries":    q.EnqueueBatch(ctx, foreign, []Entry[int]{{Value: 1}}),
	} {
		if !errors.Is(err, record.ErrDialectMismatch) {
			t.Errorf("%s returned %v", name, err)
		}
	}
}

func TestBatchSubmissionOptions(t *testing.T) {
	q := Queue[int]("orders")
	if err := q.EnqueueBatch(t.Context(), nil, nil); err != nil {
		t.Fatalf("empty submission required a transaction: %v", err)
	}
	first := Entry[int]{Options: Options{Batch: 17, Concurrency: Concurrency{Key: "a"}}}
	second := Entry[int]{Options: Options{Batch: 17}}
	if id, uses := batchOptions([]Entry[int]{first, second}); id != 17 || uses != (optionalColumns{batch: true, key: true}) {
		t.Fatalf("shared batch: %d %+v", id, uses)
	}
	if id, uses := batchOptions([]Entry[int]{first, second, {}, {Options: Options{StartWithin: 1}}}); id != 0 || uses != (optionalColumns{batch: true, key: true, limit: true}) {
		t.Fatalf("mixed batches: %d %+v", id, uses)
	}
}
