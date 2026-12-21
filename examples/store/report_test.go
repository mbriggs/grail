package main

import (
	"context"
	"encoding/json"
	"slices"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/mbriggs/grail/calendar"
	inv "github.com/mbriggs/grail/examples/store/inventory"
	"github.com/mbriggs/grail/job"
	jobadmin "github.com/mbriggs/grail/job/admin"
	"github.com/mbriggs/grail/record/pg"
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
		_, createErr := inv.Products.Create(ctx, pg.Wrap(db), p.Name.Set("Tea"), p.CreatedAt.Set(start.Add(time.Duration(hours)*time.Hour)))
		check(t, createErr)
	}
	type report struct {
		Start  calendar.ZonedTime
		Period calendar.Duration
	}
	// An imported reporting window uses JSON exponents. Preserve the
	// operation order through the same COPY and JSONB path as local jobs.
	var imported report
	check(t, json.Unmarshal([]byte(`{"Start":{"value":"2025-11-02T04:00:00Z","time_zone":"America/Toronto"},"Period":[{"unit":"hours","amount":2e0},{"unit":"days","amount":10e-1}]}`), &imported))
	const reports job.Queue[report] = "stockroom.daily_products"
	day := calendar.ZonedTime{Time: start}
	period, err := calendar.ParseISO8601("P1.0625D")
	check(t, err)
	check(t, pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		return reports.EnqueueAll(ctx, pg.WrapTx(tx), []report{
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
		n, err := p.Where(p.CreatedAt.Gte(r.Start.Time), p.CreatedAt.Lt(end)).Count(ctx, pg.Wrap(tx))
		if err == nil {
			counts = append(counts, n)
		}
		return err
	}
	for range 6 {
		poll, pollErr := reports.HandleTx(run).Poll(db)
		if pollErr != nil {
			t.Fatal(pollErr)
		}
		worked, err := poll(worker)
		check(t, err)
		if !worked {
			t.Fatal("missing report")
		}
	}
	if !slices.Equal(counts, []int64{2, 1, 3, 4, 4, 3}) {
		t.Fatalf("calendar day, 24 hours, hours then day, day then hours, fractional day, imported period counted %v", counts)
	}
}

// A second scheduler only has the effective schedule stored by the first.
func TestRecurringInventory(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		spec string
		runs []string
	}{
		{"0 9,12,17 * * *", []string{"2024-03-09T17:00:00Z", "2024-03-09T22:00:00Z", "2024-03-10T13:00:00Z", "2024-03-10T16:00:00Z"}},
		{"0 9 1 */3 *", []string{"2024-01-01T14:00:00Z", "2024-04-01T13:00:00Z", "2024-07-01T13:00:00Z", "2024-10-01T13:00:00Z"}},
		{"*/3 * * * *", []string{"2024-03-10T06:54:00Z", "2024-03-10T06:57:00Z", "2024-03-10T07:00:00Z", "2024-03-10T07:03:00Z"}},
		{"0 21 L * *", []string{"2024-02-01T02:00:00Z", "2024-03-01T02:00:00Z", "2024-04-01T01:00:00Z", "2024-05-01T01:00:00Z"}},
		{"0 17 1-7 * MON&", []string{"2024-01-01T22:00:00Z", "2024-02-05T22:00:00Z", "2024-03-04T22:00:00Z", "2024-04-01T21:00:00Z"}},
		{"50-10/7 23-2 * NOV-FEB *", []string{"2024-01-01T04:50:00Z", "2024-01-01T04:57:00Z", "2024-01-01T05:04:00Z", "2024-01-01T05:50:00Z"}},
		{"0 9 * * FRI-MON/2", []string{"2024-03-08T14:00:00Z", "2024-03-10T13:00:00Z", "2024-03-15T13:00:00Z", "2024-03-17T13:00:00Z"}},
		{"0 9 * * * -03:30", []string{"2024-03-09T12:30:00Z", "2024-03-10T12:30:00Z", "2024-03-11T12:30:00Z", "2024-03-12T12:30:00Z"}},
		{"0 9 * * MON%2", []string{"2024-03-04T14:00:00Z", "2024-03-18T13:00:00Z", "2024-04-01T13:00:00Z", "2024-04-15T13:00:00Z"}},
		{"0 17 * * FRI#L", []string{"2024-01-26T22:00:00Z", "2024-02-23T22:00:00Z", "2024-03-29T21:00:00Z", "2024-04-26T21:00:00Z"}},
	} {
		t.Run(tc.spec, func(t *testing.T) {
			checkInventoryReviews(t, tc.spec, tc.runs)
		})
	}
}

func checkInventoryReviews(t *testing.T, spec string, runs []string) {
	t.Helper()
	ctx, db := t.Context(), storeDB(t)
	const reviews job.Queue[int32] = "stockroom.low_stock"
	task, err := job.Recurring("low_stock", spec, reviews, 3, job.Options{})
	check(t, err)
	s := job.Scheduler{TimeZone: "America/Toronto", Static: []job.Task{task}}
	check(t, s.Sync(ctx, db))
	first, err := time.Parse(time.RFC3339, runs[0])
	check(t, err)
	_, err = db.Exec(ctx, "UPDATE grail_jobs.recurring_tasks SET next_at=$1 WHERE task_key='low_stock'", first)
	check(t, err)
	p := inv.Products
	var totals []int64
	for i, stock := range []int32{1, 3, 2} {
		_, err := p.Create(ctx, pg.Wrap(db), p.Name.Set(runs[i]), p.InventoryCount.Set(stock))
		check(t, err)
		n, err := (job.Scheduler{CatchUp: true}).Tick(ctx, db)
		check(t, err)
		tasks, err := jobadmin.RecurringTasks(ctx, pg.Wrap(db))
		check(t, err)
		if n != 1 || len(tasks) != 1 || tasks[0].LastRun == nil || tasks[0].LastRun.UTC().Format(time.RFC3339) != runs[i] || tasks[0].NextRun.UTC().Format(time.RFC3339) != runs[i+1] {
			t.Fatalf("review %d: %d enqueues, tasks %v", i, n, tasks)
		}
		poll, pollErr := reviews.HandleTx(func(ctx context.Context, tx pgx.Tx, _ int64, threshold int32) error {
			total, countErr := p.Where(p.InventoryCount.Lt(threshold)).Count(ctx, pg.Wrap(tx))
			totals = append(totals, total)
			return countErr
		}).Poll(db)
		if pollErr != nil {
			t.Fatal(pollErr)
		}
		worked, err := poll(ctx)
		check(t, err)
		if !worked {
			t.Fatal("missing review")
		}
	}
	if !slices.Equal(totals, []int64{1, 1, 2}) {
		t.Fatal(totals)
	}
}

// A January retrospective starts at the second 01:30 in Toronto.
// Products from the first occurrence must stay outside the window.
func TestRetrospectiveReport(t *testing.T) {
	t.Parallel()
	ctx, db := t.Context(), storeDB(t)
	zone, err := time.LoadLocation("America/Toronto")
	check(t, err)
	type window struct {
		End      calendar.ZonedTime
		Lookback calendar.Duration
	}
	const reports job.Queue[window] = "stockroom.retrospective"
	end := time.Date(2049, 1, 1, 1, 30, 0, 0, zone)
	first := time.Date(2048, 11, 1, 5, 30, 0, 0, time.UTC)
	p := inv.Products
	check(t, pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		for _, stamp := range []time.Time{first, first.Add(time.Hour), end} {
			if _, createErr := p.Create(ctx, pg.Wrap(tx), p.Name.Set("Tea"), p.CreatedAt.Set(stamp)); createErr != nil {
				return createErr
			}
		}
		return reports.Enqueue(ctx, pg.WrapTx(tx), window{calendar.ZonedTime{Time: end}, calendar.Months(2)})
	}))
	var count int64
	poll, pollErr := reports.HandleTx(func(ctx context.Context, tx pgx.Tx, _ int64, w window) error {
		start, agoErr := w.Lookback.Ago(w.End.Time)
		if agoErr != nil {
			return agoErr
		}
		var countErr error
		count, countErr = p.Where(p.CreatedAt.Gte(start), p.CreatedAt.Lt(w.End.Time)).Count(ctx, pg.Wrap(tx))
		return countErr
	}).Poll(db)
	if pollErr != nil {
		t.Fatal(pollErr)
	}
	worked, err := poll(ctx)
	check(t, err)
	if !worked || count != 1 {
		t.Fatalf("processed=%t, counted %d products, want 1", worked, count)
	}
}

// Resolve each date independently. Starting the next report a day after
// a missing midnight would count its first hour twice.
func TestAdjacentReports(t *testing.T) {
	t.Parallel()
	ctx, db := t.Context(), storeDB(t)
	worker, err := job.WithEnvironment(ctx, job.Environment{TimeZone: "Asia/Tokyo"})
	check(t, err)
	const reports job.Queue[string] = "stockroom.business_day"
	for _, tc := range []struct{ zone, date, first, next string }{
		{"America/Sao_Paulo", "2018-11-04", "2018-11-04T03:00:00Z", "2018-11-05T02:00:00Z"},
		{"America/Havana", "2020-11-01", "2020-11-01T04:00:00Z", "2020-11-02T05:00:00Z"},
		{"Pacific/Apia", "2011-12-30", "2011-12-30T10:00:00Z", "2011-12-30T10:00:00Z"},
	} {
		t.Run(tc.zone, func(t *testing.T) {
			local, err := job.WithEnvironment(ctx, job.Environment{TimeZone: tc.zone})
			check(t, err)
			date, err := time.Parse(time.DateOnly, tc.date)
			check(t, err)
			first, err := time.Parse(time.RFC3339, tc.first)
			check(t, err)
			next, err := time.Parse(time.RFC3339, tc.next)
			check(t, err)
			p := inv.Products
			// The oracle labels each instant independently using its local date.
			want := map[string][]int64{}
			for _, at := range []time.Time{first.Add(-time.Microsecond), first, first.Add(time.Hour), next.Add(-time.Microsecond), next, next.Add(time.Microsecond)} {
				row, err := p.Create(ctx, pg.Wrap(db), p.Name.Set("Tea"), p.CreatedAt.Set(at))
				check(t, err)
				key := at.In(job.Location(local)).Format(time.DateOnly)
				want[key] = append(want[key], row.ID)
			}
			dates := []string{date.AddDate(0, 0, -1).Format(time.DateOnly), tc.date, date.AddDate(0, 0, 1).Format(time.DateOnly)}
			check(t, pgx.BeginFunc(local, db, func(tx pgx.Tx) error { return reports.EnqueueAll(local, pg.WrapTx(tx), dates) }))
			for _, key := range dates {
				var got []int64
				poll, pollErr := reports.HandleTx(func(ctx context.Context, tx pgx.Tx, _ int64, s string) error {
					d, err := time.Parse(time.DateOnly, s)
					if err != nil {
						return err
					}
					y, m, day := d.Date()
					start := calendar.StartOfDay(y, m, day, job.Location(ctx))
					end := calendar.StartOfDay(y, m, day+1, job.Location(ctx))
					rows, err := p.Where(p.CreatedAt.Gte(start), p.CreatedAt.Lt(end)).Order(p.ID.Asc()).All(ctx, pg.Wrap(tx))
					for _, row := range rows {
						got = append(got, row.ID)
					}
					return err
				}).Poll(db)
				if pollErr != nil {
					t.Fatal(pollErr)
				}
				worked, err := poll(worker)
				check(t, err)
				if !worked || !slices.Equal(got, want[key]) {
					t.Fatalf("%s: worked %v, got %v, want %v", key, worked, got, want[key])
				}
			}
		})
	}
}
