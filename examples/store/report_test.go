package main

import (
	"context"
	"encoding/json"
	"slices"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"grail/calendar"
	inv "grail/examples/store/inventory"
	"grail/job"
)

// The store's reporting zone travels with the job even when the worker
// runs in another zone. Fall-back Sunday includes the final local hour.
func TestDailyProductReport(t *testing.T) {
	t.Parallel()
	ctx, db := t.Context(), storeDB(t)
	zone, err := time.LoadLocation("America/Toronto")
	check(t, err)
	start := time.Date(2025, 11, 2, 0, 0, 0, 0, zone)
	p := inv.Products
	for _, hours := range []int{-1, 0, 24, 25, 26} {
		_, err := inv.Products.Create(ctx, db, p.Name.Set("Tea"), p.CreatedAt.Set(start.Add(time.Duration(hours)*time.Hour)))
		check(t, err)
	}
	type report struct {
		Start  job.ZonedTime
		Period calendar.Duration
	}
	// An imported reporting window uses JSON exponents. Preserve the
	// operation order through the same COPY and JSONB path as local jobs.
	var imported report
	check(t, json.Unmarshal([]byte(`{"Start":{"value":"2025-11-02T04:00:00Z","time_zone":"America/Toronto"},"Period":[{"unit":"hours","amount":2e0},{"unit":"days","amount":10e-1}]}`), &imported))
	const reports job.Queue[report] = "stockroom.daily_products"
	day := job.ZonedTime{Time: start}
	period, err := calendar.ParseISO8601("P1.0625D")
	check(t, err)
	check(t, pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		return reports.EnqueueAll(ctx, tx, []report{
			{day, calendar.Days(1)},
			{day, calendar.Hours(24)},
			// Two elapsed hours land at 01:00 on the second occurrence.
			{day, calendar.Hours(2).Add(calendar.Days(1))},
			{day, calendar.Days(1).Add(calendar.Hours(2))},
			// A day and 90 local minutes ends at 01:30 on Monday.
			{day, period},
			imported,
		})
	}))
	worker, err := job.WithEnvironment(ctx, job.Environment{TimeZone: "Asia/Tokyo"})
	check(t, err)
	var counts []int64
	run := func(ctx context.Context, tx pgx.Tx, _ int64, r report) error {
		end, err := r.Period.Since(r.Start.Time)
		if err != nil {
			return err
		}
		n, err := p.Where(p.CreatedAt.Gte(r.Start.Time), p.CreatedAt.Lt(end)).Count(ctx, tx)
		if err == nil {
			counts = append(counts, n)
		}
		return err
	}
	for range 6 {
		worked, err := reports.WorkOneTx(worker, db, run)
		check(t, err)
		if !worked {
			t.Fatal("missing report")
		}
	}
	if !slices.Equal(counts, []int64{2, 1, 3, 4, 4, 3}) {
		t.Fatalf("calendar day, 24 hours, hours then day, day then hours, fractional day, imported period counted %v", counts)
	}
}
