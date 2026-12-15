package sqlitejob

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
)

func TestTypedQueue(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, other := openQueue(t)
	const q Queue[string] = "labels"
	if err := Queue[string]("").Enqueue(ctx, db, ""); !errors.Is(err, errSchedule) {
		t.Fatal(err)
	}
	if _, ok := errors.AsType[*json.UnsupportedTypeError](Queue[chan int](q).Enqueue(ctx, db, make(chan int))); !ok {
		t.Fatal("expected serialization error")
	}
	const label = "Tea\x00Coffee"
	if err := q.Enqueue(ctx, db, label); err != nil {
		t.Fatal(err)
	}
	first, err := Take(ctx, db, string(q))
	if err != nil || first.Attempt != 1 {
		t.Fatal(first, err)
	}
	calls := 0
	handle := func(_ context.Context, id int64, got string) error {
		calls++
		if id != first.ID || got != label {
			t.Errorf("got job %d, label %q", id, got)
		}
		return nil
	}
	if q.Poll(db, nil) != nil || q.Poll(nil, handle) != nil || Queue[string]("").Poll(db, handle) != nil {
		t.Fatal("invalid poller accepted")
	}
	poll := q.Poll(other, handle)
	if worked, err := poll(ctx); worked || err != nil {
		t.Fatal(worked, err)
	}
	if _, err := db.ExecContext(ctx, "UPDATE grail_jobs_pending SET available_at=0 WHERE id=?", first.ID); err != nil {
		t.Fatal(err)
	}
	if worked, err := poll(ctx); !worked || err != nil || calls != 1 {
		t.Fatal(worked, err, calls)
	}
	if err := first.Finish(ctx, db); !errors.Is(err, ErrLost) {
		t.Fatal(err)
	}
}
