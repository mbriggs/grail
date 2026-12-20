package calendar

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
	"math"
	"math/big"
	"slices"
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
		want        string
		duration    Duration
	}{
		{zone: "UTC", stamp: "2024-01-31T12:34:56.123456789Z", duration: Months(1), want: "2024-02-29T12:34:56.123456789Z"},
		{zone: "UTC", stamp: "2024-02-29T12:00:00Z", duration: Years(-1), want: "2023-02-28T12:00:00Z"},
		{zone: "UTC", stamp: "2025-01-31T12:00:00Z", duration: Months(1).Add(Days(1)), want: "2025-03-01T12:00:00Z"},
		{zone: "UTC", stamp: "2025-01-30T12:00:00Z", duration: Days(1).Add(Months(1)), want: "2025-02-28T12:00:00Z"},
		{zone: "UTC", stamp: "2025-01-31T12:00:00Z", duration: Months(1).Add(Days(1)).Add(Months(1)), want: "2025-04-01T12:00:00Z"},
		{zone: toronto, stamp: "2025-03-08T02:15:00-05:00", duration: Days(1), want: "2025-03-09T03:15:00-04:00"},
		{zone: toronto, stamp: "2025-03-08T12:00:00-05:00", duration: Days(1), want: "2025-03-09T12:00:00-04:00"},
		{zone: toronto, stamp: "2025-03-08T12:00:00-05:00", duration: Elapsed(24 * time.Hour), want: "2025-03-09T13:00:00-04:00"},
		{zone: toronto, stamp: "2025-11-01T01:30:00-04:00", duration: Days(1), want: "2025-11-02T01:30:00-04:00"},
		{zone: toronto, stamp: "2025-11-03T01:30:00-05:00", duration: Days(-1), want: "2025-11-02T01:30:00-05:00"},
		{zone: toronto, stamp: "2025-11-02T01:30:00-04:00", duration: Hours(1), want: "2025-11-02T01:30:00-05:00"},
		{zone: "Australia/Lord_Howe", stamp: "2025-10-04T02:15:00+10:30", duration: Days(1), want: "2025-10-05T02:45:00+11:00"},
		{zone: "Pacific/Apia", stamp: "2011-12-29T10:00:00-10:00", duration: Days(1), want: "2011-12-31T10:00:00+14:00"},
	} {
		start := instant(t, tt.zone, tt.stamp)
		data, err := json.Marshal(tt.duration)
		if err != nil {
			t.Fatal(err)
		}
		var d Duration
		if decodeErr := json.Unmarshal(data, &d); decodeErr != nil {
			t.Fatal(decodeErr)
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
	f.Add(`[{"unit":"days","amount":1.25},{"unit":"hours","amount":-2.5}]`)
	f.Add(`[{"unit":"nanoseconds","amount":-9223372036854775808}]`)
	f.Add(`[{"unit":"days","amount":1},{"unit":"hours","amount":2}]`)
	f.Add(`[{"unit":"hours","amount":1},{"unit":"days","amount":-1}]`)
	zone, err := time.LoadLocation("America/Toronto")
	if err != nil {
		f.Fatal(err)
	}
	starts := []time.Time{
		time.Date(2024, 1, 31, 0, 0, 0, 0, time.UTC),
		time.Date(2025, 3, 8, 2, 30, 0, 0, zone),
		time.Date(2025, 11, 1, 1, 30, 0, 0, zone),
		time.Date(2025, 11, 3, 1, 30, 0, 0, zone),
	}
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
		if zero := d.Sub(restored); zero.overflow || len(zero.parts) != 0 {
			t.Fatal("did not cancel", s)
		}
		neg := restored.Neg()
		if neg.overflow != slices.Contains(d.parts, part{"nanoseconds", math.MinInt64}) {
			t.Fatal("negation overflow", s)
		}
		for _, at := range starts {
			if neg.overflow {
				break
			}
			backwards, err := d.Ago(at)
			forward, other := neg.Since(at)
			if (err == nil) != (other == nil) || backwards != forward {
				t.Fatal("negated duration", s, at, backwards, forward, err, other)
			}
		}
		// In UTC, resolving the zone once and after each step must agree.
		a, e := d.Since(starts[0])
		b, g := restored.Shift(starts[0])
		if (e == nil) != (g == nil) || a != b {
			t.Fatal(s, a, b, e, g)
		}
		for _, at := range starts[1:] {
			for _, apply := range []func(Duration, time.Time) (time.Time, error){Duration.Since, Duration.Ago, Duration.Shift, Duration.ShiftBack} {
				a, e := apply(d, at)
				b, g := apply(restored, at)
				if (e == nil) != (g == nil) || a != b {
					t.Fatal(s, at, a, b, e, g)
				}
			}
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
	if decodeErr := json.Unmarshal(raw, &restored); decodeErr != nil {
		t.Fatal(decodeErr)
	}
	got, err := restored.Since(at)
	if err != nil || got.Nanosecond() != 0 || got.Second() != 1 || got.Day() != 2 {
		t.Fatal(got, err)
	}
}

func TestDurationJSONExponents(t *testing.T) {
	for _, tc := range []struct{ unit, amount, want string }{
		{"hours", "1.0e-5", "0.00001"},
		{"minutes", "-0.00000000001E+2", "-0.000000001"},
		{"days", "125000000000e-11", "1.25"},
		{"months", "1E+2", "100"},
		{"years", "1e4", ""},
		{"days", "1e-10", ""},
		{"days", "1e2147483647", ""},
		{"days", "-1e-99999999999999", ""},
		{"days", `"1e2"`, ""},
		{"nanoseconds", "123.00", "123"},
		{"nanoseconds", "9.007199254740993e15", "9007199254740993"},
		{"nanoseconds", "-92233720368547758080e-1", "-9223372036854775808"},
		{"nanoseconds", "9223372036854775808e0", ""},
		{"nanoseconds", "1.23e1", ""},
	} {
		wire := func(n string) string { return `[{"unit":"` + tc.unit + `","amount":` + n + `}]` }
		var d Duration
		err := json.Unmarshal([]byte(wire(tc.amount)), &d)
		if tc.want == "" {
			if err == nil {
				t.Errorf("accepted %s", wire(tc.amount))
			}
			continue
		}
		if err != nil {
			t.Errorf("%s: %v", wire(tc.amount), err)
			continue
		}
		raw, err := json.Marshal(d)
		if err != nil || string(raw) != wire(tc.want) {
			t.Errorf("%s encoded as %s, want %s (%v)", tc.amount, raw, tc.want, err)
		}
	}
}

// Supply valid JSON numbers on every iteration. Bound the exponent for
// the independent rational oracle, which actually computes the power.
func FuzzDurationNumber(f *testing.F) {
	f.Add(int64(-1), uint32(1), int8(-5))
	f.Add(int64(math.MaxInt64), uint32(0), int8(0))
	f.Add(int64(math.MinInt64), uint32(0), int8(-9))
	f.Fuzz(func(t *testing.T, whole int64, fraction uint32, exponent int8) {
		text := fmt.Sprintf("%d.%09de%d", whole, fraction, exponent)
		value, ok := new(big.Rat).SetString(text)
		if !ok {
			t.Fatal(text)
		}
		for _, places := range []int64{0, 9} {
			if places == 9 {
				value.Mul(value, big.NewRat(scale, 1))
			}
			want := value.IsInt() && value.Num().IsInt64()
			got, err := parseDecimal(text, places, false)
			if (err == nil) != want || want && got != value.Num().Int64() {
				t.Fatalf("%s (%d places) got %d, %v, want %s", text, places, got, err, value)
			}
		}
	})
}

// This zone skips the last hour of year 9999. No host tzdata or clock
// assumptions are needed to exercise the year boundary after resolution.
func TestDurationFinalGap(t *testing.T) {
	transition := time.Date(9999, 12, 31, 23, 0, 0, 0, time.UTC)
	// The 32-bit section has only UTC. The 64-bit section adds UTC+1.
	data := append(zoneHeader(0, 1, 4), make([]byte, 6)...)
	data = append(data, "UTC\x00"...)
	data = append(data, zoneHeader(1, 2, 8)...)
	data, err := binary.Append(data, binary.BigEndian, transition.Unix())
	if err != nil {
		t.Fatal(err)
	}
	data = append(data, 1)
	data = append(data, make([]byte, 6)...)
	data = binary.BigEndian.AppendUint32(data, 3600)
	data = append(data, 1, 4)
	data = append(data, "UTC\x00DST\x00\n\n"...)
	loc, err := time.LoadLocationFromTZData("FinalGap", data)
	if err != nil {
		t.Fatal(err)
	}
	start := transition.Add(-24 * time.Hour).In(loc)
	if start.Hour() != 23 || transition.In(loc).Year() != 10000 {
		t.Fatal("missing transition")
	}
	d := Days(1)
	for _, fn := range []func(time.Time) (time.Time, error){d.Since, d.Shift, Days(-1).Ago, Days(-1).ShiftBack} {
		if got, err := fn(start); err == nil {
			t.Errorf("accepted %v", got)
		}
		if got, err := fn(start.Add(-1)); err != nil || !got.Equal(transition.Add(-1)) {
			t.Error(got, err)
		}
	}
}

func zoneHeader(changes, zones, chars byte) []byte {
	h := make([]byte, 44)
	copy(h, "TZif2")
	h[35], h[39], h[43] = changes, zones, chars
	return h
}

// Simulate one Gregorian cycle with a fixed rule, independent of host
// tzdata. At 02:00 on November's first Sunday the clock returns to 01:00.
func TestRepeatedHourAcrossYears(t *testing.T) {
	var data []byte
	for range 2 {
		data = append(data, zoneHeader(0, 1, 4)...)
		data = append(data, make([]byte, 6)...)
		data = append(data, "UTC\x00"...)
	}
	data = append(data, "\nEST5EDT,M3.2.0,M11.1.0\n"...)
	loc, err := time.LoadLocationFromTZData("Fold", data)
	if err != nil {
		t.Fatal(err)
	}
	for year := 2040; year < 2440; year++ {
		nov := time.Date(year, 11, 1, 0, 0, 0, 0, time.UTC)
		day := 1 + (7-int(nov.Weekday()))%7
		for _, minute := range []int{0, 30, 59} {
			first := time.Date(year, 11, day, 5, minute, 0, 123, time.UTC)
			second := first.Add(time.Hour)
			if first.In(loc).Hour() != 1 || second.In(loc).Hour() != 1 {
				t.Fatal("missing overlap", year)
			}
			for _, tc := range []struct {
				want  time.Time
				month time.Month
			}{
				// February belongs to a different winter. Matching the offset
				// alone would select the second occurrence here.
				{month: 2, want: first}, {month: 10, want: first}, {month: 12, want: second}, {month: 13, want: second}, {month: 14, want: second},
			} {
				from := time.Date(year, tc.month, day, 1, minute, 0, 123, loc)
				delta := int(time.November - tc.month)
				for _, apply := range []func(time.Time) (time.Time, error){Months(delta).Since, Months(delta).Shift, Months(-delta).Ago, Months(-delta).ShiftBack} {
					got, err := apply(from)
					if err != nil || !got.Equal(tc.want) || got.Location() != loc {
						t.Fatalf("%v + %d months = %v (%v), want %v", from, delta, got, err, tc.want)
					}
				}
			}
		}
	}
}

func TestDurationDifferences(t *testing.T) {
	// Include cancellation, exact endpoints and overflow on either side.
	limits := []int64{math.MinInt64, math.MinInt64 + 1, -2, -1, 0, 1, 2, math.MaxInt64 - 1, math.MaxInt64}
	for _, a := range limits {
		for _, b := range limits {
			x, y := Elapsed(time.Duration(a)), Elapsed(time.Duration(b))
			check := func(d Duration, want *big.Int) {
				t.Helper()
				got, err := d.Approximate()
				if want.IsInt64() {
					if err != nil || int64(got) != want.Int64() {
						t.Fatalf("inputs %d, %d: got %d (%v), want %v", a, b, got, err, want)
					}
				} else if _, encode := json.Marshal(d); err == nil || encode == nil {
					t.Fatalf("inputs %d, %d: accepted overflow %v", a, b, want)
				}
			}
			check(x.Add(y), new(big.Int).Add(big.NewInt(a), big.NewInt(b)))
			check(x.Sub(y), new(big.Int).Sub(big.NewInt(a), big.NewInt(b)))
			check(x.Scale(b), new(big.Int).Mul(big.NewInt(a), big.NewInt(b)))
			check(y.Neg(), new(big.Int).Neg(big.NewInt(b)))
		}
	}
	base := Months(2).Add(Days(1))
	delta := Months(1).Add(Hours(2))
	for _, tc := range []struct {
		want string
		d    Duration
	}{
		{d: base.Sub(delta), want: "P1M1DT-2H"},
		{d: base.Neg(), want: "P-2M-1D"},
		{d: base.Sub(base), want: "PT0S"},
		{d: base.Scale(-3), want: "P-6M-3D"},
		{d: base.Scale(0), want: "PT0S"},
		{d: base, want: "P2M1D"},
		{d: delta, want: "P1MT2H"},
	} {
		if got, err := tc.d.ISO8601(); err != nil || got != tc.want {
			t.Errorf("got %q (%v), want %q", got, err, tc.want)
		}
	}
}

func TestScaleReportPeriod(t *testing.T) {
	start := time.Date(2024, time.January, 31, 12, 0, 0, 0, time.UTC)
	month := Months(1)
	first, err := month.Since(start)
	if err != nil {
		t.Fatal(err)
	}
	repeated, err := month.Since(first)
	if err != nil || repeated != time.Date(2024, time.March, 29, 12, 0, 0, 0, time.UTC) {
		t.Fatalf("two monthly steps: %v (%v)", repeated, err)
	}
	scaled, err := month.Scale(2).Since(start)
	if err != nil || scaled != time.Date(2024, time.March, 31, 12, 0, 0, 0, time.UTC) {
		t.Fatalf("one two-month step: %v (%v)", scaled, err)
	}
	for _, invalid := range []Duration{
		Elapsed(1).Add(month).Scale(math.MaxInt64),
		Elapsed(math.MinInt64).Scale(-1).Scale(0),
		Years(5000).Scale(2),
	} {
		if _, err := json.Marshal(invalid); err == nil {
			t.Fatal("encoded out-of-range duration")
		}
		if _, err := invalid.Since(start); err == nil {
			t.Fatal("applied out-of-range duration")
		}
	}
}
