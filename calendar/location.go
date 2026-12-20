package calendar

import (
	"errors"
	"time"
)

func wall(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), t.Hour(), t.Minute(), t.Second(), t.Nanosecond(), time.UTC)
}

// StartOfDay resolves local midnight for a civil date. Missing midnights
// advance by the gap. Repeated midnights prefer daylight time, then the
// later occurrence. Resolve the next date separately for an exclusive end.
// As with time.Date, month and day may overflow and loc must be non-nil.
func StartOfDay(year int, month time.Month, day int, loc *time.Location) time.Time {
	return resolveLocal(time.Date(year, month, day, 0, 0, 0, 0, time.UTC), loc, nil)
}

// WeekBounds returns the start and exclusive end of the local week
// containing a civil date. first must be time.Sunday through time.Saturday.
// Month, day and loc follow StartOfDay.
func WeekBounds(year int, month time.Month, day int, first time.Weekday, loc *time.Location) (start, end time.Time, err error) {
	if first < time.Sunday || first > time.Saturday {
		return time.Time{}, time.Time{}, errors.New("calendar: invalid first weekday")
	}
	// Choose both dates before resolving either midnight. A zone may
	// skip the entire first date, as Apia did on Friday, 2011-12-30.
	date := time.Date(year, month, day, 0, 0, 0, 0, time.UTC)
	begin := date.AddDate(0, 0, -int((date.Weekday()-first+7)%7))
	return resolveLocal(begin, loc, nil), resolveLocal(begin.AddDate(0, 0, 7), loc, nil), nil
}

// MonthBounds returns the start and exclusive end of a local month.
// Month and loc follow StartOfDay.
func MonthBounds(year int, month time.Month, loc *time.Location) (start, end time.Time) {
	return StartOfDay(year, month, 1, loc), StartOfDay(year, month+1, 1, loc)
}

// QuarterBounds returns the start and exclusive end of the calendar
// quarter containing month. January starts the first quarter.
func QuarterBounds(year int, month time.Month, loc *time.Location) (start, end time.Time) {
	date := time.Date(year, month, 1, 0, 0, 0, 0, time.UTC)
	first := date.Month() - (date.Month()-1)%3
	return StartOfDay(date.Year(), first, 1, loc), StartOfDay(date.Year(), first+3, 1, loc)
}

// YearBounds returns the start and exclusive end of a local calendar year.
func YearBounds(year int, loc *time.Location) (start, end time.Time) {
	return StartOfDay(year, time.January, 1, loc), StartOfDay(year+1, time.January, 1, loc)
}

// resolve maps wall-clock fields to a real instant in the starting zone.
// time.Date can choose either side of an offset transition.
func resolve(target, origin time.Time) time.Time {
	return resolveLocal(target, origin.Location(), &origin)
}

func resolveLocal(target time.Time, loc *time.Location, origin *time.Time) time.Time {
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

	return resolveOverlap(target, guess, origin)
}

// In a repeated hour prefer the original period, then daylight time,
// then the later occurrence. Only adjacent periods can overlap here.
func resolveOverlap(target, guess time.Time, origin *time.Time) time.Time {
	loc := guess.Location()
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
		if origin != nil && samePeriod(*origin, guess) {
			return guess
		}
		if (origin != nil && samePeriod(*origin, other)) || preferLocal(other, guess) {
			return other
		}
	}
	return guess
}

// ZoneBounds splits extrapolated DST rules at UTC New Year. The final
// interval can end at day 365 even in leap years. Join only adjacent
// pieces of the same season, never two winters with the same offset.
func samePeriod(a, b time.Time) bool {
	if a.After(b) {
		a, b = b, a
	}
	start, _ := a.ZoneBounds()
	next, _ := b.ZoneBounds()
	if start.Equal(next) {
		return true
	}
	jan := time.Date(a.UTC().Year()+1, 1, 1, 0, 0, 0, 0, time.UTC)
	if !next.Equal(jan) {
		return false
	}
	// Compare starts on either side of midnight. A leap year's reported
	// end can already be in the past on December 31.
	last, _ := jan.Add(-1).In(a.Location()).ZoneBounds()
	if !last.Equal(start) {
		return false
	}
	nameA, offsetA := a.Zone()
	nameB, offsetB := b.Zone()
	return nameA == nameB && offsetA == offsetB && a.IsDST() == b.IsDST()
}

// NextOccurrence advances to the next civil date with the requested weekday,
// retaining the local clock where possible. Today is excluded.
func NextOccurrence(at time.Time, day time.Weekday) (time.Time, error) {
	return occurrence(at, day, 1)
}

// PreviousOccurrence moves to the previous civil date with the requested
// weekday. A skipped date resolves forward by the gap and may return at.
func PreviousOccurrence(at time.Time, day time.Weekday) (time.Time, error) {
	return occurrence(at, day, -1)
}

func occurrence(at time.Time, day time.Weekday, direction int) (time.Time, error) {
	if day < time.Sunday || day > time.Saturday {
		return time.Time{}, errors.New("calendar: invalid weekday")
	}
	days := direction * int(day-at.Weekday())
	if days <= 0 {
		days += 7
	}
	return Days(direction * days).Since(at)
}

// NextWeekday selects the next Monday through Friday at the same local
// clock time. It skips weekends before resolving zone gaps, ignoring holidays.
func NextWeekday(at time.Time) (time.Time, error) {
	if day := at.Weekday(); day == time.Friday || day == time.Saturday {
		return NextOccurrence(at, time.Monday)
	}
	return Days(1).Since(at)
}

// PreviousWeekday selects the preceding Monday through Friday, ignoring
// holidays. As with PreviousOccurrence, a skipped date can resolve to at.
func PreviousWeekday(at time.Time) (time.Time, error) {
	if day := at.Weekday(); day == time.Monday || day == time.Sunday {
		return PreviousOccurrence(at, time.Friday)
	}
	return Days(1).Ago(at)
}

func preferLocal(other, guess time.Time) bool {
	if other.IsDST() != guess.IsDST() {
		return other.IsDST()
	}
	return other.After(guess)
}

func inPeriod(origin *time.Time, start, end time.Time) bool {
	return origin != nil && (start.IsZero() || !origin.Before(start)) && (end.IsZero() || origin.Before(end))
}
