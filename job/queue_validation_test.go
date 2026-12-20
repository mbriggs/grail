//go:build !grail_sqlite

package job

import "testing"

func TestEnqueueRejectsInvalidQueueBeforeDatabase(t *testing.T) {
	for _, name := range []string{"", " spaced", "bad\x00queue", "*", "prefix*", "spaced ", "\xff"} {
		q := Queue[int](name)
		if err := q.Enqueue(t.Context(), nil, 1); err == nil {
			t.Fatal(name)
		}
		if err := q.EnqueueAll(t.Context(), nil, []int{1}); err == nil {
			t.Fatal(name)
		}
		if err := q.EnqueueBatch(t.Context(), nil, []Entry[int]{{Value: 1}}); err == nil {
			t.Fatal(name)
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
