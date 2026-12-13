package calendar

import (
	"encoding/json"
	"math"
	"testing"
	"time"
)

func TestHumanDuration(t *testing.T) {
	for _, tc := range []struct {
		d    Duration
		want string
	}{
		{Duration{}, "0 seconds"},
		{Elapsed(time.Nanosecond), "0.000000001 seconds"},
		{Elapsed(-time.Second), "-1 seconds"},
		{Days(1).Add(Months(2)).Add(Years(10)), "10 years, 2 months, and 1 day"},
		{Months(6).Add(Days(-2)), "6 months and -2 days"},
		{Days(7), "7 days"},
		{Decompose(7 * 24 * time.Hour), "1 week"},
		{Decompose(2716146 * time.Second), "1 month and 1 day"},
		{Decompose(31556952 * time.Second), "1 year"},
		{Decompose(25*time.Hour + time.Minute + 500*time.Millisecond), "1 day, 1 hour, 1 minute, and 0.5 seconds"},
		{Decompose(-61 * time.Second), "-1 minutes and -1 seconds"},
	} {
		if got := tc.d.String(); got != tc.want {
			t.Errorf("got %q want %q", got, tc.want)
		}
	}
}

func TestApproximateDuration(t *testing.T) {
	for _, tc := range []struct {
		s    string
		want time.Duration
	}{
		{"P1Y", 31556952 * time.Second}, {"P12M", 31556952 * time.Second},
		{"P0.5M", 1314873 * time.Second}, {"P1.5W", 252 * time.Hour},
		{"P-0.000000001Y", -31556952 * time.Nanosecond},
		{"P1000Y-12000MT0.000000001S", time.Nanosecond},
		{"P1DT-24H", 0}, {"PT0.25H", 15 * time.Minute},
	} {
		d, err := ParseISO8601(tc.s)
		if err != nil {
			t.Fatal(err)
		}
		if got, err := d.Approximate(); err != nil || got != tc.want {
			t.Error(tc.s, got, err)
		}
	}
	for _, d := range []Duration{
		Years(300), Years(-300), Elapsed(math.MaxInt64).Add(Elapsed(1)), Elapsed(math.MinInt64).Add(Days(-1)), Hours(3000000),
	} {
		if _, err := d.Approximate(); err == nil {
			t.Error(d)
		}
	}
}

func FuzzDecompose(f *testing.F) {
	for _, n := range []int64{0, 1, -1, math.MaxInt64, math.MinInt64, 31556952000000000, -2716146000000000} {
		f.Add(n)
	}
	f.Fuzz(func(t *testing.T, n int64) {
		elapsed := time.Duration(n)
		d := Decompose(elapsed)
		data, err := json.Marshal(d)
		if err != nil {
			t.Fatal(err)
		}
		var restored Duration
		if err := json.Unmarshal(data, &restored); err != nil {
			t.Fatal(err)
		}
		if got, err := restored.Approximate(); err != nil || got != elapsed {
			t.Fatal(elapsed, string(data), got, err)
		}
	})
}
