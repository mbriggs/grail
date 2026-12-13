package calendar

import "time"

func wall(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), t.Hour(), t.Minute(), t.Second(), t.Nanosecond(), time.UTC)
}

// resolve maps wall-clock fields to a real instant in the starting zone.
// time.Date can choose either side of an offset transition.
func resolve(target, origin time.Time) time.Time {
	loc := origin.Location()
	if loc == time.UTC {
		return target
	}
	guess := time.Date(target.Year(), target.Month(), target.Day(), target.Hour(), target.Minute(), target.Second(), target.Nanosecond(), loc)
	if delta := target.Sub(wall(guess)); delta != 0 {
		// A nonexistent local time advances by the actual gap, including
		// half-hour transitions and skipped dates.
		if delta > 0 {
			return guess.Add(delta)
		}
		return guess
	}

	// In a repeated hour prefer the original period, then daylight time,
	// then the later occurrence. Only adjacent periods can overlap here.
	start, end := guess.ZoneBounds()
	if inPeriod(origin, start, end) {
		return guess
	}
	for _, adjacent := range []time.Time{start.Add(-1), end} {
		if adjacent.Location() != loc || adjacent.IsZero() {
			continue
		}
		_, offset := adjacent.Zone()
		other := target.Add(-time.Duration(offset) * time.Second).In(loc)
		if other.Equal(guess) || !wall(other).Equal(target) {
			continue
		}
		a, b := other.ZoneBounds()
		if inPeriod(origin, a, b) || (other.IsDST() && !guess.IsDST()) || (other.IsDST() == guess.IsDST() && other.After(guess)) {
			return other
		}
	}
	return guess
}

func inPeriod(t, start, end time.Time) bool {
	return (start.IsZero() || !t.Before(start)) && (end.IsZero() || t.Before(end))
}
