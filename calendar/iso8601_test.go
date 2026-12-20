package calendar

import (
	"encoding/json"
	"math"
	"slices"
	"testing"
	"time"

	"github.com/mbriggs/grail/internal/errtree"
)

func TestISO8601(t *testing.T) {
	for input, want := range map[string]string{
		"PT0S": "PT0S", "P0D": "PT0S", "P3W": "P3W", "P1WT3H": "P1WT3H",
		"P2Y3M4DT5H6M7.123456789S": "P2Y3M4DT5H6M7.123456789S",
		"-P4Y-5M6DT-7H8M-0.9S":     "P-4Y5M-6DT7H-8M0.9S",
		"+P0,125Y":                 "P0.125Y", "P1.50DT0S": "P1.5D", "PT1.0000000000S": "PT1S",
		"PT0.000000001S": "PT0.000000001S", "PT0.00001H": "PT0.00001H",
		"PT9223372036.854775807S":  "PT9223372036.854775807S",
		"-PT9223372036.854775808S": "PT-9223372036.854775808S",
	} {
		d, err := ParseISO8601(input)
		if err != nil {
			t.Fatal(input, err)
		}
		raw, err := json.Marshal(d)
		if err != nil {
			t.Fatal(input, err)
		}
		var restored Duration
		if err := json.Unmarshal(raw, &restored); err != nil {
			t.Fatal(string(raw), err)
		}
		if got, err := restored.ISO8601(); err != nil || got != want {
			t.Errorf("%s -> %s -> %s, want %s (%v)", input, raw, got, want, err)
		}
	}
	for _, c := range []struct {
		want string
		d    Duration
	}{
		{d: Weeks(2).Add(Months(1)).Add(Days(-3)), want: "P1M11D"},
		{d: Weeks(1).Add(Days(-7)), want: "PT0S"},
		{d: Elapsed(math.MinInt64), want: "PT-9223372036.854775808S"},
		{d: Elapsed(125 * time.Millisecond), want: "PT0.125S"},
	} {
		if got, err := c.d.ISO8601(); err != nil || got != c.want {
			t.Error(got, c.want, err)
		}
	}
}

func TestInvalidISO8601(t *testing.T) {
	for _, s := range []string{"", "P", "T", "PT", "P2DT", "P2YT", "P1W2D", "P1Y0W", "P1.5Y1D", "P0.5DT1.5H", "P1.2.3D", "P1S", "PT3W", "P1D1D", "PT-1S-2S", "P+1Y", "PT.1H", "P1.D", "P1e2Y", "p1d", "P-0.1Y-0.1M", "P1Y ", "PT1H\n", "PT0.0000000001S", "PT9223372036.854775808S", "-PT-9223372036.854775808S", "P10000Y", "PT2562047.789H"} {
		if got, err := ParseISO8601(s); err == nil {
			t.Errorf("accepted %q as %v", s, got)
		}
	}
	for _, s := range []string{`[{"unit":"days","amount":0.0000000001}]`, `[{"unit":"days","amount":"1.5"}]`, `[{"unit":"nanoseconds","amount":1.2}]`} {
		var d Duration
		if err := json.Unmarshal([]byte(s), &d); err == nil {
			t.Fatal(s)
		}
	}
	half, err := ParseISO8601("P0.5D")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := half.Add(Minutes(1)).ISO8601(); err == nil {
		t.Error("fractional non-final part")
	}
	if _, err := Elapsed(math.MaxInt64).Add(Elapsed(1)).ISO8601(); err == nil {
		t.Error("overflow")
	}
}

func TestFractionalSubtraction(t *testing.T) {
	at := time.Unix(0, 0).UTC()
	for input, elapsed := range map[string]time.Duration{"PT0.00001H": 36 * time.Millisecond, "PT0.00005S": 50 * time.Microsecond, "PT0.000000001S": time.Nanosecond} {
		d, err := ParseISO8601(input)
		if err != nil {
			t.Fatal(err)
		}
		got, err := d.Ago(at)
		if err != nil || at.Sub(got) != elapsed {
			t.Error(input, got, err)
		}
	}
}

func TestISO8601Precision(t *testing.T) {
	d, err := ParseISO8601("P1Y1MT8.55S")
	if err != nil {
		t.Fatal(err)
	}
	for digits, want := range []string{"P1Y1MT9S", "P1Y1MT8.6S", "P1Y1MT8.55S", "P1Y1MT8.550S"} {
		if got, err := d.ISO8601Precision(digits); err != nil || got != want {
			t.Error(digits, got, want, err)
		}
	}
	if _, err := Elapsed(math.MaxInt64).ISO8601Precision(0); err == nil {
		t.Fatal("rounded past maximum duration")
	}
	for _, n := range []int{-1, 10} {
		if _, err := d.ISO8601Precision(n); err == nil {
			t.Fatal(n)
		}
	}
	for n, want := range map[time.Duration]string{1250 * time.Millisecond: "PT1.2S", -1350 * time.Millisecond: "PT-1.4S", 999 * time.Millisecond: "PT1.0S"} {
		if got, err := Elapsed(n).ISO8601Precision(1); err != nil || got != want {
			t.Error(got, err)
		}
	}
}

func TestFractionalCalendar(t *testing.T) {
	start := instant(t, "America/Toronto", "2025-03-08T01:30:00-05:00")
	for s, want := range map[string]string{
		"P1.5D": "2025-03-09T13:30:00-04:00", "P1.5W": "2025-03-18T13:30:00-04:00",
		"P0.5Y": "2025-09-08T01:30:00-04:00", "P-0.55Y": "2024-08-08T01:30:00-04:00",
		"P-1.5M": "2025-01-08T01:30:00-05:00", "P1.5M": "2025-04-08T01:30:00-04:00",
		"PT0.000000001H": "2025-03-08T01:30:00.0000036-05:00", "PT-0.5M": "2025-03-08T01:29:30-05:00",
	} {
		d, err := ParseISO8601(s)
		if err != nil {
			t.Fatal(err)
		}
		got, err := d.Since(start)
		if err != nil || got.Format(time.RFC3339Nano) != want {
			t.Error(s, got, want, err)
		}
	}
}

func FuzzISO8601(f *testing.F) {
	for _, s := range []string{"P0.5Y", "-PT9223372036.854775808S", "P1M2DT3H4M5.006S", "P-1W", "PT0S", "P2DT", "P1D1.5Y", "PT1S1.5H"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		d, err := ParseISO8601(s)
		if err != nil {
			return
		}
		raw, err := json.Marshal(d)
		if err != nil {
			t.Fatal(err)
		}
		var q Duration
		if decodeErr := json.Unmarshal(raw, &q); decodeErr != nil {
			t.Fatal(decodeErr)
		}
		v, err := q.ISO8601()
		// A fraction that was last on input can move before another
		// component when formatting in standard order.
		rank := []string{"years", "months", "weeks", "days", "hours", "minutes", "nanoseconds"}
		last := -1
		for _, p := range d.parts {
			i := slices.Index(rank, p.unit)
			if p.amount%scale != 0 && i < last {
				if !errtree.Exact(err, errFraction) {
					t.Fatalf("%s reordered a fraction: %s, %v", s, v, err)
				}
				return
			}
			last = max(last, i)
		}
		if err != nil {
			t.Fatal(s, err)
		}
		r, err := ParseISO8601(v)
		if err != nil {
			t.Fatal(v, err)
		}
		if got, err := r.ISO8601(); err != nil || got != v {
			t.Fatal(v, got, err)
		}
	})
}

// time.Duration.Round uses ties away from zero and saturates at the
// integer limits. Adjust exact halfway cases to Grail's even-digit rule.
func FuzzISO8601Precision(f *testing.F) {
	for _, n := range []int64{0, 1, -1, 1250000000, -1350000000, math.MaxInt64, math.MinInt64} {
		f.Add(n)
	}
	f.Fuzz(func(t *testing.T, n int64) {
		elapsed := time.Duration(n)
		for places, quantum := 0, time.Second; places <= 9; places, quantum = places+1, quantum/10 {
			text, err := Elapsed(elapsed).ISO8601Precision(places)
			want := elapsed.Round(quantum)
			if quantum > 1 && (elapsed%quantum).Abs() == quantum/2 && (elapsed/quantum)%2 == 0 {
				want = elapsed.Truncate(quantum)
			}
			if want%quantum != 0 {
				if err == nil {
					t.Fatalf("%d at %d places rounded past limit: %s", n, places, text)
				}
				continue
			}
			if err != nil {
				t.Fatal(n, places, err)
			}
			d, err := ParseISO8601(text)
			if err != nil {
				t.Fatal(text, err)
			}
			got, err := d.Approximate()
			if err != nil || got != want {
				t.Fatal(n, places, text, got, want, err)
			}
		}
	})
}
