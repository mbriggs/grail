package calendar

import (
	"encoding/json"
	"math"
	"testing"
	"time"
)

func TestHumanDuration(t *testing.T) {
	for _, tc := range []struct {
		want string
		d    Duration
	}{
		{d: Duration{}, want: "0 seconds"},
		{d: Elapsed(time.Nanosecond), want: "0.000000001 seconds"},
		{d: Elapsed(-time.Second), want: "-1 seconds"},
		{d: Days(1).Add(Months(2)).Add(Years(10)), want: "10 years, 2 months, and 1 day"},
		{d: Months(6).Add(Days(-2)), want: "6 months and -2 days"},
		{d: Days(7), want: "7 days"},
		{d: Decompose(7 * 24 * time.Hour), want: "1 week"},
		{d: Decompose(2716146 * time.Second), want: "1 month and 1 day"},
		{d: Decompose(31556952 * time.Second), want: "1 year"},
		{d: Decompose(25*time.Hour + time.Minute + 500*time.Millisecond), want: "1 day, 1 hour, 1 minute, and 0.5 seconds"},
		{d: Decompose(-61 * time.Second), want: "-1 minutes and -1 seconds"},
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

func TestCompareDurations(t *testing.T) {
	t.Parallel()
	huge := Years(1000)
	tiny := Elapsed(time.Nanosecond)
	zero := Duration{}
	for _, pair := range [][2]Duration{
		{zero, Days(1).Sub(Hours(24))},
		{Months(12), Years(1)},
		{huge, Months(12000)},
		{huge.Sub(Months(12000)).Add(tiny), tiny},
		{Months(1).Add(Days(1)), Days(1).Add(Months(1))},
	} {
		a, b := pair[0], pair[1]
		for delta := -1; delta <= 1; delta++ {
			shifted := a.Add(tiny.Scale(int64(delta)))
			got, err := shifted.Compare(b)
			if err != nil || got != delta {
				t.Errorf("%v vs %v: got %d, %v want %d", shifted, b, got, err, delta)
			}
		}
	}
	for _, bad := range []Duration{Years(10000), Elapsed(math.MinInt64).Neg()} {
		if _, err := zero.Compare(bad); err == nil {
			t.Errorf("accepted right %v", bad)
		}
		if _, err := bad.Compare(zero); err == nil {
			t.Errorf("accepted left %v", bad)
		}
	}
	// Nominal equality cannot be used to drop parts from queued reports.
	d := Days(1).Sub(Hours(24))
	wire, err := json.Marshal(struct {
		Window Duration `json:"window,omitzero"`
	}{d})
	if err != nil || string(wire) == "{}" {
		t.Fatal(string(wire), err)
	}
	for _, tc := range []struct {
		start string
		delta time.Duration
	}{
		{"2025-03-08T12:00:00-05:00", -time.Hour},
		{"2025-11-01T12:00:00-04:00", time.Hour},
	} {
		start := instant(t, "America/Toronto", tc.start)
		end, err := d.Since(start)
		if err != nil || end.Sub(start) != tc.delta {
			t.Error(start, end, err)
		}
	}
}

func TestEmptyDurationJSON(t *testing.T) {
	parsed, err := ParseISO8601("PT0S")
	if err != nil {
		t.Fatal(err)
	}
	var decoded Duration
	if err := json.Unmarshal([]byte(`[{"unit":"days","amount":0}]`), &decoded); err != nil {
		t.Fatal(err)
	}
	for name, d := range map[string]Duration{"zero": {}, "sub": Days(1).Sub(Days(1)), "add": Months(1).Add(Months(-1)), "iso": parsed, "json": decoded} {
		wire, err := json.Marshal(struct {
			Window Duration `json:"window,omitzero"`
		}{d})
		if err != nil || string(wire) != "{}" {
			t.Errorf("%s: %s, %v", name, wire, err)
		}
	}
}
