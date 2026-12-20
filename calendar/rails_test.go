package calendar

import (
	"bytes"
	"encoding/json"
	"testing"
	"time"

	"github.com/mbriggs/grail/internal/testcases"
)

func railsResults(t *testing.T, input []byte, script string) []byte {
	t.Helper()
	return testcases.RailsFixture(t, []string{"activesupport", "activejob"}, bytes.NewReader(input), "-e", `
require "active_job"
require "active_job/arguments"
require "globalid"
require "active_support/time"
require "json"
`+script)
}

// Compare both Duration#since and TimeWithZone#+ after the corresponding
// job argument has crossed a JSON boundary on each side.
func TestRailsDurations(t *testing.T) {
	type example struct {
		Zone     string
		Start    string
		Duration Duration
	}
	var cases []example
	for _, start := range [][2]string{
		{"America/Toronto", "2024-01-30T12:00:00.123456789-05:00"},
		{"America/Toronto", "2025-11-02T00:00:00-04:00"},
		{"UTC", "2024-01-31T14:05:00.123456789Z"},
		{"UTC", "2024-02-29T00:00:00Z"},
		{"America/Toronto", "2025-03-08T01:30:00-05:00"},
		{"America/Toronto", "2025-03-08T02:30:00-05:00"},
		{"America/Toronto", "2025-03-10T02:30:00-04:00"},
		{"America/Toronto", "2025-11-01T01:30:00-04:00"},
		{"America/Toronto", "2025-11-03T01:30:00-05:00"},
		{"America/Toronto", "2025-11-02T01:30:00-04:00"},
		{"Australia/Lord_Howe", "2025-10-04T02:15:00+10:30"},
		{"Pacific/Apia", "2011-12-29T10:00:00-10:00"},
		{"Europe/Berlin", "2025-10-27T02:30:00+01:00"},
		{"America/Toronto", "2049-01-01T01:30:00-05:00"},
		{"America/Toronto", "2048-12-31T01:30:00-05:00"},
		{"America/Toronto", "2051-01-06T01:30:00-05:00"},
		{"Australia/Sydney", "2040-12-07T02:30:00+11:00"},
		{"Pacific/Auckland", "2025-04-06T02:30:00+13:00"},
		{"Pacific/Auckland", "2025-04-06T02:30:00+12:00"},
		{"Pacific/Auckland", "2025-09-27T02:30:00+12:00"},
		{"America/New_York", "2025-11-02T01:30:00-04:00"},
		{"America/New_York", "2025-11-02T01:30:00-05:00"},
		{"America/Sao_Paulo", "2018-11-03T00:30:00-03:00"},
		{"UTC", "2000-02-29T00:00:00Z"},
		{"UTC", "2100-02-28T00:00:00Z"},
	} {
		for _, d := range []Duration{
			{}, Months(2), Months(-2), Months(4), Days(60), Years(1), Years(-1).Add(Months(1)), Months(1), Months(-1), Months(1).Add(Days(1)), Days(1).Add(Months(1)), Months(1).Add(Days(1)).Add(Months(1)), Weeks(1), Days(1), Days(-1), Days(1).Add(Hours(2)), Hours(2).Add(Days(1)), Days(1).Add(Hours(-24)), Hours(24), Minutes(-90), Elapsed(2 * time.Second), Weeks(1).Add(Days(-6)).Add(Minutes(37)),
		} {
			cases = append(cases, example{start[0], start[1], d})
		}
	}
	input, err := json.Marshal(cases)
	if err != nil {
		t.Fatal(err)
	}
	output := railsResults(t, input, `
results = JSON.parse(STDIN.read).map do |item|
  t = Time.iso8601(item.fetch("Start")).in_time_zone(item.fetch("Zone"))
  parts = item.fetch("Duration").map do |p|
    n = p.fetch("amount")
    case p.fetch("unit")
    when "years" then n.years
    when "months" then n.months
    when "weeks" then n.weeks
    when "days" then n.days
    when "hours" then n.hours
    when "minutes" then n.minutes
    when "nanoseconds" then n.fdiv(1_000_000_000).seconds
    else raise "unexpected duration part"
    end
  end
  args = ActiveJob::Arguments.serialize([t, parts.reduce(:+) || 0.seconds])
  original = t
  t, d = ActiveJob::Arguments.deserialize(JSON.parse(JSON.generate(args)))
  raise "lost reporting start" unless t == original && t.time_zone.tzinfo.name == original.time_zone.tzinfo.name
  [d.since(t), d.ago(t), t + d, t - d].map { |result| result.iso8601(9) }
end
puts JSON.generate(results)
`)
	var want [][4]string
	if err := json.Unmarshal(output, &want); err != nil || len(want) != len(cases) {
		t.Fatal(err, len(want))
	}
	var restored []example
	if err := json.Unmarshal(input, &restored); err != nil {
		t.Fatal(err)
	}
	for i, c := range restored {
		at := instant(t, c.Zone, c.Start)
		d := c.Duration
		for j, fn := range []func(time.Time) (time.Time, error){d.Since, d.Ago, d.Shift, d.ShiftBack} {
			got, err := fn(at)
			if err != nil || got.Format("2006-01-02T15:04:05.000000000Z07:00") != want[i][j] {
				t.Errorf("%s %s %v %s = %v (%v) want %s", c.Zone, c.Start, d.parts, []string{"since", "ago", "+", "-"}[j], got, err, want[i][j])
			}
		}
	}
	t.Run("fractional job JSON", testRailsFractionalJobJSON)
	t.Run("signed windows", testRailsSignedWindows)
}

func TestRailsISO8601(t *testing.T) {
	inputs := []string{
		"P0.5Y", "P0,5Y", "P1Y0.5M", "P-0.55Y", "P-1.5M", "P1Y2M3DT4H5M6.125S", "P1.5W", "P-0.5W", "P1.5D", "P1W", "P1DT0,5H", "PT-0.5M", "PT0.00001H", "PT0.00005S", "PT0S", "-P1Y-2M3DT-4H5M-6S", "P1.5DT0S", "P1D1Y", "PT1S1H", "PT-0.00001S",
		"P", "PT", "P2DT", "P1Y2W", "P1.5MT0.5H", "P-0.5W2D", "P0.5DT1H", "P1.5Y1D", "P0.5MT1S", "P1S",
	}
	data, err := json.Marshal(inputs)
	if err != nil {
		t.Fatal(err)
	}
	output := railsResults(t, data, `
results = JSON.parse(STDIN.read).map do |text|
  begin
    value = ActiveSupport::Duration.parse(text)
  rescue ActiveSupport::Duration::ISO8601Parser::ParsingError
    next nil
  end
  args = ActiveJob::Arguments.serialize([value])
  d = ActiveJob::Arguments.deserialize(JSON.parse(JSON.generate(args))).first
  starts = ["2025-03-08T01:30:00-05:00", "2025-11-01T13:00:00-04:00", "2024-01-31T12:00:00-05:00"]
  times = starts.map do |s|
    t=Time.iso8601(s).in_time_zone("America/Toronto")
    # Duration.parse uses Float. Round its sub-nanosecond residue before
    # iso8601 truncates the result (e.g. subtracting 0.00001 hours).
    [d.since(t), d.ago(t), t+d, t-d].map { |r| r.round(9).iso8601(9) }
  end
  [d.iso8601, *times.flatten, d.iso8601(precision: 0), d.iso8601(precision: 3)]
end
puts JSON.generate(results)
`)
	var want [][]string
	if err := json.Unmarshal(output, &want); err != nil || len(want) != len(inputs) {
		t.Fatal(err, string(output))
	}
	for i, s := range inputs {
		d, err := ParseISO8601(s)
		if want[i] == nil {
			if err == nil {
				t.Errorf("accepted %s", s)
			}
			continue
		}
		if err != nil || len(want[i]) != 15 {
			t.Fatal(s, err, want[i])
		}
		data, err := json.Marshal(d)
		if err != nil {
			t.Fatal(err)
		}
		var value Duration
		if decodeErr := json.Unmarshal(data, &value); decodeErr != nil {
			t.Fatal(decodeErr)
		}
		iso, err := value.ISO8601()
		if err != nil || iso != want[i][0] {
			t.Errorf("%s formatted %s, want %s (%v)", s, iso, want[i][0], err)
		}
		for k, places := range []int{0, 3} {
			got, err := value.ISO8601Precision(places)
			if err != nil || got != want[i][13+k] {
				t.Errorf("%s at precision %d got %s, want %s (%v)", s, places, got, want[i][13+k], err)
			}
		}
		for j, stamp := range []string{"2025-03-08T01:30:00-05:00", "2025-11-01T13:00:00-04:00", "2024-01-31T12:00:00-05:00"} {
			start := instant(t, "America/Toronto", stamp)
			for k, fn := range []func(time.Time) (time.Time, error){value.Since, value.Ago, value.Shift, value.ShiftBack} {
				got, err := fn(start)
				expected := want[i][1+j*4+k]
				if err != nil || got.Format("2006-01-02T15:04:05.000000000Z07:00") != expected {
					t.Errorf("%s %s %d got %v, want %s (%v)", stamp, s, k, got, expected, err)
				}
			}
		}
	}
}

// Check small fractional units across a Ruby JSON boundary. Keep the order
// from Active Job and translate only the envelope around each number.
func testRailsFractionalJobJSON(t *testing.T) {
	raw := railsResults(t, nil, `
args = ActiveJob::Arguments.serialize([1.0e-5.hours + 1.day])
d = ActiveJob::Arguments.deserialize(JSON.parse(JSON.generate(args))).first
puts JSON.generate(d.parts.map { |unit, n| {unit: unit, amount: n} })
`)
	var d Duration
	if err := json.Unmarshal(raw, &d); err != nil {
		t.Fatal(string(raw), err)
	}
	encoded, err := json.Marshal(d)
	if err != nil || string(encoded) != `[{"unit":"hours","amount":0.00001},{"unit":"days","amount":1}]` {
		t.Fatal(string(raw), string(encoded), err)
	}
}

// Construct both operand lists independently so an encoder that reorders
// components cannot change the Ruby expectations.
func testRailsSignedWindows(t *testing.T) {
	starts := []string{"2024-01-30T12:00:00-05:00", "2024-03-31T12:00:00-04:00", "2025-03-08T01:30:00-05:00", "2025-11-02T00:00:00-04:00"}
	input, err := json.Marshal(starts)
	if err != nil {
		t.Fatal(err)
	}
	raw := railsResults(t, input, `
day, month, hours = 1.day, 1.month, 2.hours
values = [day, month, hours, 24.hours, day + month, month + day, hours + day, day + hours]
windows = values.map { |d| -d } + values.product(values).map { |a,b| a - b }
windows.concat((values + [1.5.days, ActiveSupport::Duration.parse("P0.5M")]).product([-2, 0, 2, 3]).map { |d,n| d * n })
puts JSON.generate(JSON.parse(STDIN.read).flat_map do |stamp|
  start = Time.iso8601(stamp).in_time_zone("America/Toronto")
  windows.map do |window|
    args = ActiveJob::Arguments.serialize([start, window])
    t, d = ActiveJob::Arguments.deserialize(JSON.parse(JSON.generate(args)))
    [d.since(t), t + d].map(&:iso8601)
  end
end)
`)
	var want [][2]string
	if decodeErr := json.Unmarshal(raw, &want); decodeErr != nil {
		t.Fatal(decodeErr, string(raw))
	}
	day, month, hours := Days(1), Months(1), Hours(2)
	values := []Duration{day, month, hours, Hours(24), day.Add(month), month.Add(day), hours.Add(day), day.Add(hours)}
	var windows []Duration
	for _, d := range values {
		windows = append(windows, d.Neg())
	}
	for _, a := range values {
		for _, b := range values {
			windows = append(windows, a.Sub(b))
		}
	}
	scaled := values
	for _, spec := range []string{"P1.5D", "P0.5M"} {
		d, parseISO8601Err := ParseISO8601(spec)
		if parseISO8601Err != nil {
			t.Fatal(parseISO8601Err)
		}
		scaled = append(scaled, d)
	}
	for _, d := range scaled {
		for _, n := range []int64{-2, 0, 2, 3} {
			windows = append(windows, d.Scale(n))
		}
	}
	if len(want) != len(starts)*len(windows) {
		t.Fatal("Rails windows", len(want))
	}
	data, err := json.Marshal(windows)
	if err != nil {
		t.Fatal(err)
	}
	var restored []Duration
	if err := json.Unmarshal(data, &restored); err != nil || len(restored) != len(windows) {
		t.Fatal(len(restored), err)
	}
	for i, stamp := range starts {
		start := instant(t, "America/Toronto", stamp)
		for j, d := range restored {
			for k, apply := range []func(time.Time) (time.Time, error){d.Since, d.Shift} {
				got, err := apply(start)
				expected := want[i*len(windows)+j][k]
				if err != nil || got.Format(time.RFC3339) != expected {
					t.Errorf("%s window %d %v mode %d: got %v (%v), want %s", stamp, j, d.parts, k, got, err, expected)
				}
			}
		}
	}
}

func TestRailsDurationComparison(t *testing.T) {
	t.Parallel()
	out := railsResults(t, nil, `
parts = [0.seconds, 1.minute, 60.seconds, 1.day, 24.hours, 1.day - 24.hours,
         1.month, 30.days, 1.year, 12.months, 1000.years, 12000.months,
         1000.years + Rational(1, 1_000_000_000).seconds, -1.week, -7.days]
puts JSON.generate(parts.product(parts).map do |a,b|
  order = a <=> b
  raise "inconsistent equality" unless (a == b) == order.zero?
  order
end)
`)
	parts := []Duration{{}, Minutes(1), Elapsed(time.Minute), Days(1), Hours(24), Days(1).Sub(Hours(24)),
		Months(1), Days(30), Years(1), Months(12), Years(1000), Months(12000),
		Years(1000).Add(Elapsed(time.Nanosecond)), Weeks(-1), Days(-7)}
	var want []int
	if err := json.Unmarshal(out, &want); err != nil || len(want) != len(parts)*len(parts) {
		t.Fatal(err, string(out))
	}
	for i, a := range parts {
		for j, b := range parts {
			order := want[i*len(parts)+j]
			if got, err := a.Compare(b); err != nil || got != order {
				t.Errorf("%v vs %v got %d, %v want %d", a, b, got, err, order)
			}
		}
	}
}

func TestRailsZoneNames(t *testing.T) {
	var zones map[string]string
	data := railsResults(t, nil, `puts JSON.generate(ActiveSupport::TimeZone::MAPPING.keys.to_h { |name| [name, ActiveSupport::TimeZone[name].tzinfo.identifier] })`)
	if err := json.Unmarshal(data, &zones); err != nil {
		t.Fatal(err)
	}
	if len(zones) != len(railsZones) || len(zones) == 0 {
		t.Fatalf("Rails has %d names, Grail has %d", len(zones), len(railsZones))
	}
	for name, want := range zones {
		loc, err := LoadLocation(name)
		if name == "UTC" {
			want = "UTC"
		}
		if err != nil || loc.String() != want {
			t.Errorf("%q: got %v, %v, want %s", name, loc, err, want)
		}
	}
}
