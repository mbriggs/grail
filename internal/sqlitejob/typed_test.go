package sqlitejob

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"grail/internal/jobrun"
	"grail/report"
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

type brokenLabel struct{}

func (*brokenLabel) UnmarshalJSON([]byte) error { panic("private decoder detail") }

// A syntax error in a printer response can be transient. Only errors
// decoding the persisted job arguments should bypass normal retries.
func TestTypedFailureBudget(t *testing.T) {
	for _, kind := range []string{"type", "panic", "printer"} {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			var events []report.Event
			ctx := report.WithSubscriber(t.Context(), "labels", func(_ context.Context, e report.Event) {
				events = append(events, e)
			})
			db, other := openQueue(t)
			const q Queue[string] = "labels"
			payload := []byte(`"tea"`)
			if kind == "type" {
				payload = []byte("42")
			}
			if err := Enqueue(ctx, db, string(q), payload); err != nil {
				t.Fatal(err)
			}
			calls := 0
			poll := q.Poll(db, func(context.Context, int64, string) error {
				calls++
				return json.Unmarshal([]byte("{"), new(any))
			})
			budget, wantCalls := 1, 0
			if kind == "panic" {
				poll = Queue[brokenLabel](q).Poll(db, func(context.Context, int64, brokenLabel) error {
					t.Fatal("handler received undecodable label")
					return nil
				})
			} else if kind == "printer" {
				budget, wantCalls = 5, 5
			}
			for attempt := 1; attempt <= budget; attempt++ {
				worked, err := poll(ctx)
				if !worked || err == nil || strings.Contains(err.Error(), "private decoder detail") {
					t.Fatal(worked, err)
				}
				if errors.Is(err, jobrun.ErrInvalidPayload) != (kind != "printer") {
					t.Fatal("wrong failure classification", err)
				}
				var attempts int
				var parked bool
				var last string
				row := other.QueryRowContext(ctx, "SELECT attempts,failed_at IS NOT NULL,last_error FROM grail_jobs_pending WHERE token IS NULL")
				if scanErr := row.Scan(&attempts, &parked, &last); scanErr != nil {
					t.Fatal(scanErr)
				}
				if attempts != attempt || parked != (attempt == budget) || last != err.Error() || (!parked && len(events) != 0) {
					t.Fatal(attempts, parked, last, err, len(events))
				}
				expire(t, other)
			}
			if worked, err := poll(ctx); worked || err != nil || calls != wantCalls || len(events) != 1 {
				t.Fatal(worked, err, calls, len(events))
			}
		})
	}
}
