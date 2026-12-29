package job

import (
	"testing"
	"time"

	"github.com/mbriggs/grail/record"
)

func TestQueueRecurring(t *testing.T) {
	t.Parallel()
	const q Queue[string] = "adoption"
	half := 30 * time.Minute
	for name, tt := range map[string]struct {
		opts Options
		want Concurrency
	}{
		"plain":     {Options{}, Concurrency{Key: "adoption", OnConflict: Discard}},
		"longer":    {Options{Priority: 4, Concurrency: Concurrency{Duration: half}}, Concurrency{Key: "adoption", Duration: half, OnConflict: Discard}},
		"changes":   {Options{Concurrency: Concurrency{OnConflict: DiscardIfWaiting}}, Concurrency{Key: "adoption", OnConflict: DiscardIfWaiting}},
		"shares it": {Options{Concurrency: Concurrency{Key: "shop"}}, Concurrency{Key: "shop"}},
	} {
		want, err := tt.want.normalized()
		check(t, err)
		task, err := q.Recurring("@daily", "all", tt.opts)
		check(t, err)
		if task.key != "adoption" || task.queue != "adoption" || string(task.payload) != `"all"` || task.priority != tt.opts.Priority || task.concurrency != want {
			t.Errorf("%s: %+v", name, task)
		}
	}
	if _, err := q.Recurring("sometimes", "all", Options{}); err == nil {
		t.Error("took a bad schedule")
	}
	bothEngines(t, func(t *testing.T, db record.DB) {
		task, err := q.Recurring("@daily", "all", Options{})
		check(t, err)
		s := Scheduler{Static: []Task{task}}
		check(t, s.Sync(t.Context(), db))
		for first := range 2 {
			_, admitted, runErr := s.RunNow(t.Context(), db, "adoption")
			if runErr != nil || admitted != (first == 0) {
				t.Error(admitted, runErr)
			}
		}
		stats, err := q.Stats(t.Context(), db)
		check(t, err)
		if stats.Ready != 1 {
			t.Errorf("runs overlap: %+v", stats)
		}
	})
}
