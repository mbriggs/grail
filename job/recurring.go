package job

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/mbriggs/grail/internal/jobrun"
	"github.com/robfig/cron/v3"
)

var cronParser = cron.NewParser(cron.SecondOptional | cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow | cron.Descriptor)

func nextRun(spec string, after time.Time) (time.Time, error) {
	spec, zone, err := scheduleZone(spec)
	if err != nil {
		return time.Time{}, fmt.Errorf("job: invalid schedule: %w", err)
	}
	if strings.Contains(spec, "@every") {
		_, d, _ := strings.Cut(spec, "@every ")
		duration, parseDurationErr := time.ParseDuration(d)
		if parseDurationErr != nil || duration < time.Second || duration%time.Second != 0 {
			return time.Time{}, errors.New("job: @every requires a positive whole number of seconds")
		}
	}
	schedule, rules, err := parseCron(spec)
	if err != nil {
		return time.Time{}, fmt.Errorf("job: invalid schedule: %w", err)
	}
	next := nextInstant(schedule, rules, zone, after.UTC())
	if next.IsZero() || !next.After(after) {
		return time.Time{}, fmt.Errorf("job: no next occurrence for %q", spec)
	}
	return next.UTC(), nil
}

// Schedule is a normalized recurring expression, independent of a database.
type Schedule struct{ spec string }

// ParseSchedule accepts cron expressions. A zone in
// the expression takes precedence over zoneName. Empty means UTC.
func ParseSchedule(expression, zoneName string) (Schedule, error) {
	spec, err := normalizeSchedule(expression)
	if err != nil {
		return Schedule{}, err
	}
	zone, err := defaultZone(zoneName)
	if err != nil {
		return Schedule{}, err
	}
	task := (Task{spec: spec}).withZone(zone)
	if _, err := task.Next(time.Now()); err != nil {
		return Schedule{}, err
	}
	return Schedule{task.spec}, nil
}

// Expression returns the normalized schedule including its effective zone.
func (s Schedule) Expression() string { return s.spec }

// Next returns the first scheduled instant strictly after the argument.
func (s Schedule) Next(after time.Time) (time.Time, error) { return nextRun(s.spec, after) }

// Task holds an immutable snapshot of the schedule and typed job arguments.
type Task struct {
	key, spec, queue string
	payload          []byte
	priority         int32
	limit            []any
}

// Next returns the first scheduled instant strictly after the argument.
func (t Task) Next(after time.Time) (time.Time, error) { return nextRun(t.spec, after) }

// Occurrence identifies the schedule being submitted. ScheduledAt is
// the original occurrence, even when the job is delayed by its hook.
type Occurrence struct {
	TaskKey     string
	Queue       string
	ScheduledAt time.Time
}

// CurrentOccurrence reports the recurring submission enclosing a hook.
func CurrentOccurrence(ctx context.Context) (Occurrence, bool) {
	o, ok := ctx.Value(jobrun.OccurrenceKey{}).(Occurrence)
	return o, ok
}
