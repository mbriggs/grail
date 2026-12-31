package jobrun

import (
	"testing"
	"time"
)

// The run must be one that the schedule would have had, or two servers could disagree on it.
func TestFreshRun(t *testing.T) {
	clock := func(s string) time.Time {
		at, err := time.Parse(time.DateTime, "2026-01-0"+s)
		if err != nil {
			t.Fatal(err)
		}
		return at
	}
	for _, tc := range []struct {
		spec, at, now string
		within        time.Duration
		want          string
	}{
		{"@every 1h", "2 00:00:07", "2 05:15:00", 30 * time.Minute, "2 05:00:07"},
		{"@every 1h", "2 00:00:07", "2 05:40:00", 90 * time.Minute, "2 05:00:07"},
		{"@every 1h", "2 00:00:07", "2 05:40:00", time.Hour, "2 05:00:07"},
		{"@every 1h", "2 00:00:07", "2 05:40:00", 30 * time.Minute, "2 00:00:07"}, // Too late for all.
		{"@every 1h", "2 00:00:07", "2 05:40:00", 0, "2 00:00:07"},
		{"0 * * * *", "2 00:00:00", "2 05:15:00", 30 * time.Minute, "2 05:00:00"},
		{"0 * * * *", "2 00:00:00", "2 05:40:00", 5 * time.Hour, "2 05:00:00"},
		{"0 * * * *", "2 00:00:00", "2 05:40:00", 30 * time.Minute, "2 00:00:00"},
		{"0 * * * *", "2 00:00:00", "2 05:30:00", 30 * time.Minute, "2 05:00:00"},
		{"0 9,17 * * *", "2 09:00:00", "5 16:30:00", 8 * time.Hour, "5 09:00:00"},
	} {
		got, err := FreshRun(tc.spec, clock(tc.at), clock(tc.now), tc.within)
		if err != nil || !got.Equal(clock(tc.want)) {
			t.Errorf("%s within %v at %s: got %v, %v, want %s", tc.spec, tc.within, tc.now, got, err, tc.want)
		}
	}
}
