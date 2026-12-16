package calendar

import (
	"encoding/json"
	"testing"
	"time"
)

var midnights = []struct{ Zone, Date, UTC string }{
	{"America/Sao_Paulo", "2018-11-04", "2018-11-04T03:00:00Z"},
	{"America/Havana", "2020-11-01", "2020-11-01T04:00:00Z"},
	{"Pacific/Apia", "2011-12-30", "2011-12-30T10:00:00Z"},
	{"Pacific/Apia", "2011-12-31", "2011-12-30T10:00:00Z"},
	{"Antarctica/Casey", "2010-03-05", "2010-03-04T16:00:00Z"},
	{"Asia/Kathmandu", "1986-01-01", "1985-12-31T18:30:00Z"},
}

func checkMidnight(t *testing.T, zone, date, want string) {
	t.Helper()
	loc, err := time.LoadLocation(zone)
	if err != nil {
		t.Fatal(err)
	}
	d, err := time.Parse(time.DateOnly, date)
	if err != nil {
		t.Fatal(err)
	}
	got := StartOfDay(d.Year(), d.Month(), d.Day(), loc)
	if got.Location() != loc || got.UTC().Format(time.RFC3339Nano) != want {
		t.Errorf("%s %s: got %v (%v), want %s", zone, date, got, got.UTC(), want)
	}
}

func TestStartOfDay(t *testing.T) {
	for _, tc := range midnights {
		checkMidnight(t, tc.Zone, tc.Date, tc.UTC)
	}
}

func TestRailsStartOfDay(t *testing.T) {
	type sample struct{ Zone, Date string }
	var cases []sample
	for _, tc := range midnights {
		d, err := time.Parse(time.DateOnly, tc.Date)
		if err != nil {
			t.Fatal(err)
		}
		for i := -1; i <= 1; i++ {
			cases = append(cases, sample{tc.Zone, d.AddDate(0, 0, i).Format(time.DateOnly)})
		}
	}
	input, err := json.Marshal(cases)
	if err != nil {
		t.Fatal(err)
	}
	out := railsResults(t, input, `
puts JSON.generate(JSON.parse(STDIN.read).map do |row|
 Time.use_zone(row.fetch("Zone")) { Date.iso8601(row.fetch("Date")).beginning_of_day.utc.iso8601 }
end)
`)
	var got []string
	if err := json.Unmarshal(out, &got); err != nil || len(got) != len(cases) {
		t.Fatalf("%v: %s", err, out)
	}
	for i, tc := range cases {
		checkMidnight(t, tc.Zone, tc.Date, got[i])
	}
}

func TestWeekBounds(t *testing.T) {
	for _, first := range []time.Weekday{-1, 7} {
		if _, _, err := WeekBounds(2025, 1, 1, first, time.UTC); err == nil {
			t.Errorf("accepted weekday %d", first)
		}
	}
	// Walk backwards independently to the requested weekday across New Year.
	for first := time.Sunday; first <= time.Saturday; first++ {
		for day := -6; day <= 7; day++ {
			want := time.Date(2025, 1, day, 0, 0, 0, 0, time.UTC)
			for want.Weekday() != first {
				want = want.Add(-24 * time.Hour)
			}
			start, end, err := WeekBounds(2025, 1, day, first, time.UTC)
			if err != nil || start != want || end != want.Add(168*time.Hour) {
				t.Fatalf("January %d, %s: %v to %v (%v), want week from %v", day, first, start, end, err, want)
			}
		}
	}
}

func TestRailsWeekBounds(t *testing.T) {
	type sample struct{ Zone, Date string }
	cases := []sample{{"Europe/Paris", "2025-01-01"}, {"UTC", "2024-02-29"}}
	for _, tc := range midnights {
		date, err := time.Parse(time.DateOnly, tc.Date)
		if err != nil {
			t.Fatal(err)
		}
		for i := -7; i <= 7; i++ {
			cases = append(cases, sample{tc.Zone, date.AddDate(0, 0, i).Format(time.DateOnly)})
		}
	}
	data, err := json.Marshal(cases)
	if err != nil {
		t.Fatal(err)
	}
	raw := railsResults(t, data, `
puts JSON.generate(JSON.parse(STDIN.read).flat_map do |row|
  Time.use_zone(row.fetch("Zone")) do
    date = Date.iso8601(row.fetch("Date"))
    %i[sunday monday tuesday wednesday thursday friday saturday].map do |first|
      week = date.all_week(first)
      [week.begin, week.end.next_day].map { |d| d.beginning_of_day.utc.iso8601 }
    end
  end
end)
`)
	var want [][2]string
	if err := json.Unmarshal(raw, &want); err != nil || len(want) != len(cases)*7 {
		t.Fatalf("Rails weeks %d: %v", len(want), err)
	}
	for i, tc := range cases {
		loc, err := time.LoadLocation(tc.Zone)
		if err != nil {
			t.Fatal(err)
		}
		d, err := time.Parse(time.DateOnly, tc.Date)
		if err != nil {
			t.Fatal(err)
		}
		for first := time.Sunday; first <= time.Saturday; first++ {
			start, end, err := WeekBounds(d.Year(), d.Month(), d.Day(), first, loc)
			got := [2]string{start.UTC().Format(time.RFC3339), end.UTC().Format(time.RFC3339)}
			expected := want[i*7+int(first)]
			if err != nil || start.Location() != loc || end.Location() != loc || got != expected {
				t.Errorf("%v %s: %v (%v), want %v", tc, first, got, err, expected)
			}
		}
	}
}
