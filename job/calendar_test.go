package job

import (
	"testing"
	"time"

	"github.com/mbriggs/grail/internal/jobrun"
)

func TestRecurringWeekdayBeforeZone(t *testing.T) {
	t.Parallel()
	for _, weekday := range []string{"+0", "-0", "+0001", "1,+0"} {
		if _, err := jobrun.ParseSchedule("0 0 1 1 "+weekday+" +0015", ""); err == nil {
			t.Errorf("accepted signed weekday %q", weekday)
		}
	}
	schedule, err := jobrun.ParseSchedule("0 0 * * 0 +0015", "")
	check(t, err)
	restored, err := jobrun.ParseSchedule(schedule.Expression(), "")
	check(t, err)
	// Sunday midnight at UTC+00:15 is Saturday at 23:45 UTC.
	next, err := restored.Next(time.Date(2026, 3, 7, 0, 0, 0, 0, time.UTC))
	check(t, err)
	if !next.Equal(time.Date(2026, 3, 7, 23, 45, 0, 0, time.UTC)) {
		t.Fatal(next)
	}
}

func TestRecurringStoredFullMonth(t *testing.T) {
	t.Parallel()
	// Older schedulers stored the range verbatim. Tick reads it directly.
	after := time.Date(2026, 3, 7, 14, 0, 0, 0, time.UTC)
	for spec, want := range map[string]time.Time{
		"0 9 1-31 * MON#1":    time.Date(2026, 4, 6, 9, 0, 0, 0, time.UTC),
		"0 9 1-30,31 * MON#1": time.Date(2026, 3, 8, 9, 0, 0, 0, time.UTC),
	} {
		got, err := jobrun.NextRun(spec, after)
		check(t, err)
		if !got.Equal(want) {
			t.Errorf("%s after %v got %v, want %v", spec, after, got, want)
		}
	}
}

func TestRecurringWeekHorizon(t *testing.T) {
	anchor := time.Date(2018, 12, 31, 9, 0, 0, 0, time.UTC)
	// Four Gregorian centuries contain exactly 20,871 weeks.
	got, err := jobrun.NextRun("0 9 * * MON%20871", anchor)
	if err != nil || !got.Equal(anchor.AddDate(400, 0, 0)) {
		t.Fatal(got, err)
	}
	if _, err := jobrun.NextRun("0 9 * * MON%21000", anchor); err == nil {
		t.Fatal("accepted a date beyond the search horizon")
	}
}
