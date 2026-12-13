package calendar

import (
	"encoding/json"
	"math"
	"testing"
	"time"
)

func instant(t *testing.T, zone, stamp string) time.Time {
	t.Helper()
	loc, err := time.LoadLocation(zone)
	if err != nil {
		t.Fatal(err)
	}
	at, err := time.Parse(time.RFC3339Nano, stamp)
	if err != nil {
		t.Fatal(err)
	}
	return at.In(loc)
}

func TestCalendarArithmetic(t *testing.T) {
	const toronto = "America/Toronto"
	for _, tt := range []struct {
		zone, stamp string
		duration    Duration
		want        string
	}{
		{"UTC", "2024-01-31T12:34:56.123456789Z", Months(1), "2024-02-29T12:34:56.123456789Z"},
		{"UTC", "2024-02-29T12:00:00Z", Years(-1), "2023-02-28T12:00:00Z"},
		{"UTC", "2025-01-31T12:00:00Z", Months(1).Add(Days(1)), "2025-03-01T12:00:00Z"},
		{"UTC", "2025-01-30T12:00:00Z", Days(1).Add(Months(1)), "2025-02-28T12:00:00Z"},
		{"UTC", "2025-01-31T12:00:00Z", Months(1).Add(Days(1)).Add(Months(1)), "2025-04-01T12:00:00Z"},
		{toronto, "2025-03-08T02:15:00-05:00", Days(1), "2025-03-09T03:15:00-04:00"},
		{toronto, "2025-03-08T12:00:00-05:00", Days(1), "2025-03-09T12:00:00-04:00"},
		{toronto, "2025-03-08T12:00:00-05:00", Elapsed(24 * time.Hour), "2025-03-09T13:00:00-04:00"},
		{toronto, "2025-11-01T01:30:00-04:00", Days(1), "2025-11-02T01:30:00-04:00"},
		{toronto, "2025-11-03T01:30:00-05:00", Days(-1), "2025-11-02T01:30:00-05:00"},
		{toronto, "2025-11-02T01:30:00-04:00", Hours(1), "2025-11-02T01:30:00-05:00"},
		{"Australia/Lord_Howe", "2025-10-04T02:15:00+10:30", Days(1), "2025-10-05T02:45:00+11:00"},
		{"Pacific/Apia", "2011-12-29T10:00:00-10:00", Days(1), "2011-12-31T10:00:00+14:00"},
	} {
		start := instant(t, tt.zone, tt.stamp)
		data, err := json.Marshal(tt.duration)
		if err != nil {
			t.Fatal(err)
		}
		var d Duration
		if err := json.Unmarshal(data, &d); err != nil {
			t.Fatal(err)
		}
		got, err := d.Since(start)
		if err != nil || got.Format(time.RFC3339Nano) != tt.want || got.Location() != start.Location() {
			t.Errorf("%v + %s = %v (%v), want %s", start, data, got, err, tt.want)
		}
	}
}

func TestDurationLimits(t *testing.T) {
	start := instant(t, "UTC", "2000-01-01T00:00:00Z")
	for _, raw := range []string{`null`, `{}`, `[{}]`, `[{"unit":"days"}]`, `[{"unit":"days","amount":null}]`, `[{"unit":"centuries","amount":2}]`, `[{"unit":"months","amount":1},{"unit":"months","amount":2}]`, `[{"unit":"minutes","amount":9223372036854775807}]`} {
		d := Days(1)
		if err := json.Unmarshal([]byte(raw), &d); err == nil {
			t.Fatal(raw)
		}
		if got, err := d.Since(start); err != nil || !got.Equal(start.AddDate(0, 0, 1)) {
			t.Fatal(got, err)
		}
	}
	for _, d := range []Duration{Elapsed(math.MaxInt64).Add(Elapsed(1)), Elapsed(math.MinInt64).Add(Elapsed(-1)), Years(10000), Hours(3000000)} {
		if _, err := json.Marshal(d); err == nil {
			t.Fatal(d)
		}
		if _, err := d.Ago(start); err == nil {
			t.Fatal(d)
		}
	}
	if _, err := Years(8000).Since(start); err == nil {
		t.Fatal("year 10000")
	}
	if got, err := Elapsed(math.MinInt64).Ago(start); err != nil || !got.Equal(start.Add(math.MaxInt64).Add(1)) {
		t.Fatal(got, err)
	}
}

func TestMixedDuration(t *testing.T) {
	t0 := instant(t, "America/Toronto", "2025-03-08T01:30:00-05:00")
	day := Days(1)
	mixed := day.Add(Hours(2))
	for _, tt := range []struct {
		fn   func(time.Time) (time.Time, error)
		want time.Duration
	}{
		{day.Since, 24 * time.Hour}, {mixed.Since, 26 * time.Hour}, {mixed.Shift, 25 * time.Hour}, {Hours(2).Add(day).Since, 25 * time.Hour},
	} {
		got, err := tt.fn(t0)
		if err != nil || got.Sub(t0) != tt.want {
			t.Fatal(got, err, tt.want)
		}
	}
}

func FuzzDuration(f *testing.F) {
	f.Add(`[{"unit":"months","amount":1},{"unit":"days","amount":-1}]`)
	f.Add("[]")
	f.Fuzz(func(t *testing.T, s string) {
		var d Duration
		if json.Unmarshal([]byte(s), &d) != nil {
			return
		}
		raw, err := json.Marshal(d)
		if err != nil {
			t.Fatal(err)
		}
		var restored Duration
		if err := json.Unmarshal(raw, &restored); err != nil {
			t.Fatal(err)
		}
		at := time.Date(2024, 1, 31, 0, 0, 0, 0, time.UTC)
		a, e := d.Since(at)
		b, g := restored.Shift(at)
		if (e == nil) != (g == nil) || !a.Equal(b) {
			t.Fatal(s, a, b, e, g)
		}
	})
}

func TestComposition(t *testing.T) {
	base := Months(1).Add(Days(1))
	next := base.Add(Months(-1)).Add(Months(1))
	start := instant(t, "UTC", "2025-01-30T12:00:00Z")
	for _, tt := range []struct {
		d     Duration
		month time.Month
		day   int
	}{
		{base, time.March, 1}, {next, time.February, 28}, {Months(0).Add(Days(1)).Add(Months(1)), time.February, 28},
	} {
		got, err := tt.d.Since(start)
		if err != nil || got.Month() != tt.month || got.Day() != tt.day {
			t.Fatal(tt, got, err)
		}
	}
}

func TestDurationPrecision(t *testing.T) {
	at := instant(t, "UTC", "2025-01-01T00:00:00.999999999Z")
	d := Days(1).Add(Elapsed(time.Nanosecond))
	raw, err := json.Marshal(d)
	if err != nil || string(raw) != `[{"unit":"days","amount":1},{"unit":"nanoseconds","amount":1}]` {
		t.Fatal(string(raw), err)
	}
	var restored Duration
	if err := json.Unmarshal(raw, &restored); err != nil {
		t.Fatal(err)
	}
	got, err := restored.Since(at)
	if err != nil || got.Nanosecond() != 0 || got.Second() != 1 || got.Day() != 2 {
		t.Fatal(got, err)
	}
}
