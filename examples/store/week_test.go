package main

import (
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/mbriggs/grail/calendar"
	shop "github.com/mbriggs/grail/examples/sqlite"
	local "github.com/mbriggs/grail/examples/sqlite/inventory"
	"github.com/mbriggs/grail/examples/store/inventory"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/pg"
	"github.com/mbriggs/grail/record/sqlite"
)

func productReports(t *testing.T, run func(*testing.T, func(time.Time) int64, func(time.Time, time.Time) []int64)) {
	t.Helper()
	for _, engine := range []string{"PostgreSQL", "SQLite"} {
		t.Run(engine, func(t *testing.T) {
			ctx := t.Context()
			var insert func(time.Time) int64
			var query func(time.Time, time.Time) []int64
			if engine == "SQLite" {
				db, err := shop.Open(ctx, filepath.Join(t.TempDir(), "reports.db"))
				check(t, err)
				defer testcases.Close(t, db)
				records := sqlite.Wrap(db)
				p := local.Products
				insert = func(at time.Time) int64 {
					row, err := p.Create(ctx, records, p.Name.Set("Tea"), p.InventoryCount.Set(1), p.CreatedAt.Set(at))
					check(t, err)
					return row.ID
				}
				query = func(start, end time.Time) []int64 {
					q := p.Where(p.CreatedAt.Gte(start), p.CreatedAt.Lt(end)).Order(p.ID.Asc())
					ids, err := record.Pluck(ctx, records, p.ID.SelectFrom(q))
					check(t, err)
					return ids
				}
			} else {
				records := pg.Wrap(storeDB(t))
				p := inventory.Products
				insert = func(at time.Time) int64 {
					row, err := p.Create(ctx, records, p.Name.Set("Tea"), p.CreatedAt.Set(at))
					check(t, err)
					return row.ID
				}
				query = func(start, end time.Time) []int64 {
					q := p.Where(p.CreatedAt.Gte(start), p.CreatedAt.Lt(end)).Order(p.ID.Asc())
					ids, err := record.Pluck(ctx, records, p.ID.SelectFrom(q))
					check(t, err)
					return ids
				}
			}
			run(t, insert, query)
		})
	}
}

// Fixed UTC fixtures label rows independently of the calendar code.
func TestWeeklyProductReports(t *testing.T) {
	t.Parallel()
	productReports(t, func(t *testing.T, insert func(time.Time) int64, query func(time.Time, time.Time) []int64) {
		for _, tc := range []struct {
			zone, date string
			start, end string
			first      time.Weekday
		}{
			{zone: "America/Sao_Paulo", date: "2018-11-07", first: time.Sunday, start: "2018-11-04T03:00:00Z", end: "2018-11-11T02:00:00Z"},
			{zone: "America/Havana", date: "2020-11-04", first: time.Sunday, start: "2020-11-01T04:00:00Z", end: "2020-11-08T05:00:00Z"},
			{zone: "Pacific/Apia", date: "2011-12-30", first: time.Friday, start: "2011-12-30T10:00:00Z", end: "2012-01-05T10:00:00Z"},
			{zone: "Europe/Paris", date: "2025-01-01", first: time.Monday, start: "2024-12-29T23:00:00Z", end: "2025-01-05T23:00:00Z"},
		} {
			zone, err := time.LoadLocation(tc.zone)
			check(t, err)
			d, err := time.Parse(time.DateOnly, tc.date)
			check(t, err)
			a, err := time.Parse(time.RFC3339, tc.start)
			check(t, err)
			b, err := time.Parse(time.RFC3339, tc.end)
			check(t, err)
			want := [][]int64{
				{insert(a.Add(-time.Microsecond))},
				{insert(a), insert(a.Add(time.Hour)), insert(b.Add(-time.Microsecond))},
				{insert(b), insert(b.Add(time.Microsecond))},
			}
			for i, ids := range want {
				start, end, err := calendar.WeekBounds(d.Year(), d.Month(), d.Day()+7*(i-1), tc.first, zone)
				check(t, err)
				if got := query(start, end); !slices.Equal(got, ids) {
					t.Errorf("%s [%v, %v): got %v, want %v", tc.zone, start, end, got, ids)
				}
			}
		}
	})
}

func TestCalendarProductReports(t *testing.T) {
	t.Parallel()
	productReports(t, func(t *testing.T, insert func(time.Time) int64, query func(time.Time, time.Time) []int64) {
		for _, tc := range []struct {
			zone  string
			edges []string
			year  int
		}{
			{zone: "America/Toronto", year: 2024, edges: []string{
				"2024-01-01T05:00:00Z", "2024-02-01T05:00:00Z", "2024-02-29T05:00:00Z",
				"2024-03-01T05:00:00Z", "2024-04-01T04:00:00Z", "2024-07-01T04:00:00Z",
				"2024-10-01T04:00:00Z", "2025-01-01T05:00:00Z",
			}},
			{zone: "Asia/Kathmandu", year: 1986, edges: []string{
				"1985-12-31T18:30:00Z", "1986-01-31T18:15:00Z", "1986-03-31T18:15:00Z", "1986-12-31T18:15:00Z",
			}},
		} {
			loc, err := time.LoadLocation(tc.zone)
			check(t, err)
			// Assign each instant by its local year and month, without computing bounds.
			type product struct {
				id    int64
				year  int
				month time.Month
			}
			var products []product
			for _, stamp := range tc.edges {
				edge, err := time.Parse(time.RFC3339, stamp)
				check(t, err)
				for _, at := range []time.Time{edge.Add(-time.Microsecond), edge, edge.Add(time.Microsecond)} {
					id := insert(at)
					y, m, _ := at.In(loc).Date()
					products = append(products, product{id, y, m})
				}
			}
			for y := tc.year - 1; y <= tc.year+1; y++ {
				verify := func(first, last time.Month, start, end time.Time) {
					t.Helper()
					var want []int64
					for _, row := range products {
						if row.year == y && first <= row.month && row.month <= last {
							want = append(want, row.id)
						}
					}
					if got := query(start, end); !slices.Equal(got, want) {
						t.Errorf("%s [%v, %v): got %v, want %v", tc.zone, start, end, got, want)
					}
				}
				start, end := calendar.YearBounds(y, loc)
				verify(time.January, time.December, start, end)
				for m := time.January; m <= time.December; m++ {
					start, end := calendar.MonthBounds(y, m, loc)
					verify(m, m, start, end)
				}
				for m := time.March; m <= time.December; m += 3 {
					start, end := calendar.QuarterBounds(y, m, loc)
					verify(m-2, m, start, end)
				}
			}
		}
	})
}

// A Wednesday stock check reports arrivals between consecutive Friday
// handoffs. The local closing hour stays fixed across the clock change.
func TestFridayHandoff(t *testing.T) {
	t.Parallel()
	zone, err := time.LoadLocation("America/Toronto")
	check(t, err)
	checkAt := time.Date(2025, 3, 12, 17, 0, 0, 0, zone)
	start, err := calendar.PreviousOccurrence(checkAt, time.Friday)
	check(t, err)
	end, err := calendar.NextOccurrence(checkAt, time.Friday)
	check(t, err)
	open := time.Date(2025, 3, 7, 22, 0, 0, 0, time.UTC)
	closeAt := time.Date(2025, 3, 14, 21, 0, 0, 0, time.UTC)
	productReports(t, func(t *testing.T, insert func(time.Time) int64, query func(time.Time, time.Time) []int64) {
		insert(open.Add(-time.Microsecond))
		want := []int64{insert(open), insert(closeAt.Add(-time.Microsecond))}
		insert(closeAt)
		if got := query(start, end); !slices.Equal(got, want) {
			t.Fatalf("[%v,%v): got %v want %v", start, end, got, want)
		}
	})
}

// A Monday close includes weekend arrivals since the previous weekday's
// handoff. The repeated hour in Toronto belongs to the same report twice
// at two distinct instants.
func TestWeekendArrivals(t *testing.T) {
	t.Parallel()
	zone, err := time.LoadLocation("America/Toronto")
	check(t, err)
	closeAt := time.Date(2025, 11, 3, 17, 0, 0, 0, zone)
	start, err := calendar.PreviousWeekday(closeAt)
	check(t, err)
	end, err := calendar.NextWeekday(start)
	check(t, err)
	if !end.Equal(closeAt) {
		t.Fatalf("unexpected handoff %v", end)
	}
	productReports(t, func(t *testing.T, insert func(time.Time) int64, query func(time.Time, time.Time) []int64) {
		friday := time.Date(2025, 10, 31, 21, 0, 0, 0, time.UTC)
		first := time.Date(2025, 11, 2, 5, 30, 0, 0, time.UTC)
		insert(friday.Add(-time.Microsecond))
		want := []int64{insert(friday), insert(first), insert(first.Add(time.Hour)), insert(closeAt.Add(-time.Microsecond))}
		insert(closeAt)
		if got := query(start, end); !slices.Equal(got, want) {
			t.Fatalf("[%v,%v): got %v want %v", start, end, got, want)
		}
	})
}
