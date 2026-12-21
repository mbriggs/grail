package main

import (
	"testing"
	"time"

	"github.com/mbriggs/grail/examples/store/inventory"
	"github.com/mbriggs/grail/internal/reporttest"
	"github.com/mbriggs/grail/record"
)

func productReports(t *testing.T) reporttest.Products {
	t.Helper()
	ctx := t.Context()
	records := storeDB(t)

	p := inventory.Products
	return reporttest.Products{
		Insert: func(at time.Time) int64 {
			row, err := p.Create(ctx, records, p.Name.Set("Tea"), p.CreatedAt.Set(at))
			if err != nil {
				t.Fatal(err)
			}
			return row.ID
		},
		Query: func(start, end time.Time) []int64 {
			q := p.Where(p.CreatedAt.Gte(start), p.CreatedAt.Lt(end)).Order(p.ID.Asc())
			ids, err := record.Pluck(ctx, records, p.ID.SelectFrom(q))
			if err != nil {
				t.Fatal(err)
			}
			return ids
		},
	}
}

func TestWeeklyProductReports(t *testing.T) {
	t.Parallel()
	productReports(t).WeeklyProductReports(t)
}

func TestCalendarProductReports(t *testing.T) {
	t.Parallel()
	productReports(t).CalendarProductReports(t)
}

func TestFridayHandoff(t *testing.T) {
	t.Parallel()
	productReports(t).FridayHandoff(t)
}

func TestWeekendArrivals(t *testing.T) {
	t.Parallel()
	productReports(t).WeekendArrivals(t)
}
