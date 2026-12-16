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

func TestRailsReportBounds(t *testing.T) {
	type sample struct{ Zone, Date string }
	cases := []sample{{"Europe/Paris", "2025-01-01"}, {"UTC", "2024-02-29"}}
	for month := time.January; month <= time.December; month++ {
		last := time.Date(2024, month+1, 0, 0, 0, 0, 0, time.UTC)
		cases = append(cases, sample{"America/Toronto", last.Format(time.DateOnly)})
	}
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
    ranges = %i[sunday monday tuesday wednesday thursday friday saturday].map do |first|
      date.all_week(first)
    end
    (ranges + [date.all_month, date.all_quarter, date.all_year]).map do |period|
      [period.begin, period.end.next_day].map { |d| d.beginning_of_day.utc.iso8601 }
    end
  end
end)
`)
	var want [][2]string
	if err := json.Unmarshal(raw, &want); err != nil || len(want) != len(cases)*10 {
		t.Fatalf("Rails ranges %d: %v", len(want), err)
	}
	for _, tc := range cases {
		loc, err := time.LoadLocation(tc.Zone)
		if err != nil {
			t.Fatal(err)
		}
		d, err := time.Parse(time.DateOnly, tc.Date)
		if err != nil {
			t.Fatal(err)
		}
		index := 0
		check := func(start, end time.Time) {
			t.Helper()
			got := [2]string{start.UTC().Format(time.RFC3339), end.UTC().Format(time.RFC3339)}
			if start.Location() != loc || end.Location() != loc || got != want[0] {
				t.Errorf("%v range %d: %v, want %v", tc, index, got, want[0])
			}
			want = want[1:]
			index++
		}
		for first := time.Sunday; first <= time.Saturday; first++ {
			start, end, err := WeekBounds(d.Year(), d.Month(), d.Day(), first, loc)
			if err != nil {
				t.Fatal(err)
			}
			check(start, end)
		}
		check(MonthBounds(d.Year(), d.Month(), loc))
		check(QuarterBounds(d.Year(), d.Month(), loc))
		check(YearBounds(d.Year(), loc))
	}
}

// Walk one Gregorian cycle one day at a time, avoiding time.Date's
// month normalization when computing the reference endpoints.
func TestCalendarBounds(t *testing.T) {
	cursor := time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)
	for y := 2000; y < 2400; y++ {
		year := cursor
		for _, first := range []time.Month{time.January, time.April, time.July, time.October} {
			quarter := cursor
			for m := first; m < first+3; m++ {
				month := cursor
				for cursor.Month() == m {
					cursor = cursor.Add(24 * time.Hour)
				}
				if a, b := MonthBounds(y, m, time.UTC); a != month || b != cursor {
					t.Fatalf("%d %s: %v to %v", y, m, a, b)
				}
			}
			for m := first; m < first+3; m++ {
				if a, b := QuarterBounds(y, m, time.UTC); a != quarter || b != cursor {
					t.Fatalf("%d quarter containing %s: %v to %v", y, m, a, b)
				}
			}
		}
		if a, b := YearBounds(y, time.UTC); a != year || b != cursor {
			t.Fatalf("%d: %v to %v", y, a, b)
		}
	}
}
