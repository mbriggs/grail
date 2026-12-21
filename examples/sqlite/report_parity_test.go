package sqlite

import (
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/mbriggs/grail/examples/sqlite/inventory"
	"github.com/mbriggs/grail/internal/reporttest"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/job/sqlite"
	"github.com/mbriggs/grail/record"
)

func productReports(t *testing.T) reporttest.Products {
	t.Helper()
	ctx := t.Context()
	db, err := Open(ctx, filepath.Join(t.TempDir(), "reports.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { testcases.Close(t, db) })

	p := inventory.Products
	return reporttest.Products{
		Insert: func(at time.Time) int64 {
			row, err := p.Create(ctx, db, p.Name.Set("Tea"), p.InventoryCount.Set(1), p.CreatedAt.Set(at))
			if err != nil {
				t.Fatal(err)
			}
			return row.ID
		},
		Query: func(start, end time.Time) []int64 {
			q := p.Where(p.CreatedAt.Gte(start), p.CreatedAt.Lt(end)).Order(p.ID.Asc())
			ids, err := record.Pluck(ctx, db, p.ID.SelectFrom(q))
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

func TestReportWindows(t *testing.T) {
	t.Parallel()
	reporttest.Windows(t, func(handle reporttest.Handler) reporttest.Queue {
		ctx := t.Context()
		path := filepath.Join(t.TempDir(), "shop.db")
		open := func() record.DB {
			db, err := Open(ctx, path)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { testcases.Close(t, db) })
			return db
		}
		writer, reader := open(), open()
		const q sqlitejob.Queue[reporttest.Window] = "stockroom.daily_products"
		if err := sqlitejob.Queue[json.RawMessage](q).Submit(ctx, writer, json.RawMessage(reporttest.Stored)); err != nil {
			t.Fatal(err)
		}
		poll, err := q.Handle(handle).Poll(reader)
		if err != nil {
			t.Fatal(err)
		}
		return reporttest.Queue{Enqueue: func(r reporttest.Window) error { return q.Submit(ctx, writer, r) }, Poll: poll}
	})
}
