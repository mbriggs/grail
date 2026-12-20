package sqlitejob

import (
	"errors"
	"testing"

	engine "github.com/mbriggs/grail/internal/sqlitejob"
	"github.com/mbriggs/grail/job"
)

func TestEnqueueRejectsInvalidQueueBeforeDatabase(t *testing.T) {
	for _, name := range []string{"", " spaced", "bad\x00queue", "*", "prefix*", "spaced ", "\xff"} {
		q := Queue[int](name)
		if err := q.Enqueue(t.Context(), nil, 1); !errors.Is(err, engine.ErrSchedule) {
			t.Fatalf("queue %q: got %v", name, err)
		}
		if err := q.EnqueueAll(t.Context(), nil, []int{1}); !errors.Is(err, engine.ErrSchedule) {
			t.Fatalf("queue %q: got %v", name, err)
		}
		if err := q.EnqueueBatch(t.Context(), nil, []Entry[int]{{Value: 1}}); !errors.Is(err, engine.ErrSchedule) {
			t.Fatalf("queue %q: got %v", name, err)
		}
		if _, err := Recurring("daily", "@daily", q, 1, Options{}); err == nil {
			t.Errorf("recurring queue %q accepted", name)
		}
		if _, err := Callback(Queue[job.BatchNotification[int]](name), 1, Options{}); err == nil {
			t.Errorf("callback queue %q accepted", name)
		}
		if name != "" {
			if _, err := (BatchCallback{Queue: Queue[job.BatchResult](name)}).spec(); err == nil {
				t.Errorf("direct batch callback queue %q accepted", name)
			}
		}
	}
}
