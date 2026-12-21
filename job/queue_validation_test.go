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

func (foreignTx) Dialect() arel.Dialect { return arel.SQLite }

func TestPostgresQueueRejectsForeignHandle(t *testing.T) {
	ctx := t.Context()
	foreign := foreignTx{}
	q := Queue[int]("orders")
	_, handlerErr := q.HandleTx(func(context.Context, record.Tx, int64, int) error { return nil }).Poll(foreign)
	_, batchErr := StartBatch(ctx, foreign, BatchOptions{}, nil)
	for name, err := range map[string]error{
		"batch":      batchErr,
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
	if id, batched, keyed := batchOptions([]Entry[int]{first, second}); id != 17 || !batched || !keyed {
		t.Fatalf("shared batch: %d %t %t", id, batched, keyed)
	}
	if id, batched, keyed := batchOptions([]Entry[int]{first, second, {}}); id != 0 || !batched || !keyed {
		t.Fatalf("mixed batches: %d %t %t", id, batched, keyed)
	}
}
