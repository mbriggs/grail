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
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/sqlite"
)

// Query the generated timestamp columns on each engine. Use fixed UTC
// fixtures so the code computing the week cannot also label its rows.
func TestWeeklyProductReports(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	for _, engine := range []string{"PostgreSQL", "SQLite"} {
		t.Run(engine, func(t *testing.T) {
			var insert func(time.Time) int64
			var query func(time.Time, time.Time) []int64
			if engine == "SQLite" {
				db, err := shop.Open(ctx, filepath.Join(t.TempDir(), "reports.db"))
				check(t, err)
				defer db.Close()
				p := local.Products
				insert = func(at time.Time) int64 {
					row, err := p.Create(ctx, db, p.Name.Set("Tea"), p.InventoryCount.Set(1), p.CreatedAt.Set(at))
					check(t, err)
					return row.ID
				}
				query = func(start, end time.Time) []int64 {
					q := p.Where(p.CreatedAt.Gte(start), p.CreatedAt.Lt(end)).Order(p.ID.Asc())
					ids, err := sqlite.Pluck(ctx, db, p.ID.SelectFrom(q))
					check(t, err)
					return ids
				}
			} else {
				db := storeDB(t)
				p := inventory.Products
				insert = func(at time.Time) int64 {
					row, err := p.Create(ctx, db, p.Name.Set("Tea"), p.CreatedAt.Set(at))
					check(t, err)
					return row.ID
				}
				query = func(start, end time.Time) []int64 {
					q := p.Where(p.CreatedAt.Gte(start), p.CreatedAt.Lt(end)).Order(p.ID.Asc())
					ids, err := record.Pluck(ctx, db, p.ID.SelectFrom(q))
					check(t, err)
					return ids
				}
			}
			for _, tc := range []struct {
				zone, date string
				first      time.Weekday
				start, end string
			}{
				{"America/Sao_Paulo", "2018-11-07", time.Sunday, "2018-11-04T03:00:00Z", "2018-11-11T02:00:00Z"},
				{"America/Havana", "2020-11-04", time.Sunday, "2020-11-01T04:00:00Z", "2020-11-08T05:00:00Z"},
				{"Pacific/Apia", "2011-12-30", time.Friday, "2011-12-30T10:00:00Z", "2012-01-05T10:00:00Z"},
				{"Europe/Paris", "2025-01-01", time.Monday, "2024-12-29T23:00:00Z", "2025-01-05T23:00:00Z"},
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
}
