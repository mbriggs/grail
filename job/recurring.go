package job

import (
	"context"
	"time"

	"github.com/mbriggs/grail/internal/jobrun"
)

// Task holds an immutable snapshot of the schedule and typed job arguments.
type Task struct {
	key, spec, queue string
	payload          []byte
	concurrency      Concurrency
	startWithin      time.Duration
	priority         int32
}

// Key is the name that identifies the task in the database.
func (t Task) Key() string { return t.key }

// Next returns the first scheduled instant strictly after the argument.
func (t Task) Next(after time.Time) (time.Time, error) { return jobrun.NextRun(t.spec, after) }

// Occurrence identifies the schedule being submitted. ScheduledAt is
// the original occurrence, even when the job is delayed by its hook.
type Occurrence struct {
	ScheduledAt time.Time
	TaskKey     string
	Queue       string
}

// CurrentOccurrence reports the recurring submission enclosing a hook.
func CurrentOccurrence(ctx context.Context) (Occurrence, bool) {
	o, ok := ctx.Value(jobrun.OccurrenceKey{}).(Occurrence)
	return o, ok
}

func (t Task) withZone(zone string) Task {
	t.spec = jobrun.WithZone(t.spec, zone)
	return t
}

// Expression returns the normalized cron expression including any explicit zone.
func (t Task) Expression() string { return t.spec }
