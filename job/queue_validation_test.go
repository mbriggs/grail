//go:build !grail_sqlite

package job

import "testing"

func TestEnqueueRejectsInvalidQueueBeforeDatabase(t *testing.T) {
	for _, name := range []string{"", " spaced", "bad\x00queue", "*"} {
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
	}
}
