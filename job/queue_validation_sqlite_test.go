package job

import (
	"errors"
	"testing"

	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/sqlite"
)

func TestSQLiteEnqueueRejectsInvalidQueueBeforeDatabase(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"", " spaced", "bad\x00queue", "*", "prefix*", "spaced ", "\xff"} {
		q := Queue[int](name)
		if err := q.Enqueue(t.Context(), closedSQLite{}, 1); !errors.Is(err, errSQLiteSchedule) {
			t.Fatalf("queue %q: got %v", name, err)
		}
		if err := q.EnqueueAll(t.Context(), closedSQLite{}, []int{1}); !errors.Is(err, errSQLiteSchedule) {
			t.Fatalf("queue %q: got %v", name, err)
		}
		if err := q.EnqueueBatch(t.Context(), closedSQLite{}, []Entry[int]{{Value: 1}}); !errors.Is(err, errSQLiteSchedule) {
			t.Fatalf("queue %q: got %v", name, err)
		}
		if _, err := Recurring("daily", "@daily", q, 1, Options{}); err == nil {
			t.Errorf("recurring queue %q accepted", name)
		}
		if _, err := Callback(Queue[BatchNotification[int]](name), 1, Options{}); err == nil {
			t.Errorf("callback queue %q accepted", name)
		}
		if name != "" {
			if _, err := (BatchCallback{Queue: Queue[BatchResult](name)}).sqliteSpec(); err == nil {
				t.Errorf("direct batch callback queue %q accepted", name)
			}
		}
	}
}

// The embedded nil handle panics if the queue attempts SQL or opens a transaction.
type closedSQLite struct{ record.Tx }

func (closedSQLite) Dialect() arel.Dialect { return arel.SQLite }

func TestProducerDatabaseBoundary(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	const q Queue[int] = "labels"
	db, _ := openQueue(t)
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := tx.Rollback(); err != nil {
			t.Error(err)
		}
	}()
	for _, tc := range []struct {
		tx   record.Tx
		want error
	}{
		{foreignTx{}, record.ErrDialectMismatch},
		{sqlite.Wrap(tx).(record.Tx), record.ErrUnmanagedTransaction},
	} {
		_, batchErr := StartBatch(ctx, tc.tx, BatchOptions{}, nil)
		for _, err := range []error{
			batchErr,
			q.Submit(ctx, tc.tx, 1),
			q.Enqueue(ctx, tc.tx, 1),
			q.EnqueueAll(ctx, tc.tx, []int{1}),
			q.EnqueueBatch(ctx, tc.tx, []Entry[int]{{Value: 1}}),
		} {
			if !errors.Is(err, tc.want) {
				t.Fatalf("%T: got %v, want %v", tc.tx, err, tc.want)
			}
		}
	}
}
