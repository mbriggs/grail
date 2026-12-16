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
