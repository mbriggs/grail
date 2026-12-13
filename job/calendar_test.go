package job

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"grail/internal/testdb"
)

func TestRecurringFugit(t *testing.T) {
	t.Parallel()
	data, err := os.ReadFile("testdata/calendar.json")
	check(t, err)
	var cases []struct {
		Spec string
		Runs map[string]time.Time
	}
	check(t, json.Unmarshal(data, &cases))
	if len(cases) < 24 {
		t.Fatal("missing schedule fixtures")
	}
	for _, tc := range cases {
		t.Run(tc.Spec, func(t *testing.T) {
			task, err := Recurring("daily", tc.Spec, Queue[int]("reports"), 1, Options{})
			check(t, err)
			if len(tc.Runs) != 4 {
				t.Fatal(tc.Runs)
			}
			for instant, want := range tc.Runs {
				after, err := time.Parse(time.RFC3339, instant)
				check(t, err)
				next, err := task.Next(after)
				check(t, err)
				if !next.Equal(want) {
					t.Errorf("%s after %s got %v, Fugit gave %v", task.Expression(), instant, next, want)
				}
			}
		})
	}
}

func TestRecurringInvalidPhrases(t *testing.T) {
	t.Parallel()
	for _, spec := range []string{"once a year", "tomorrow", "every 0 minutes", "every day at 25", "every day at 12:60", "every day at 14pm", "every day at 0am", "every day at", "every day at 12:25 and", "at 5am", "every day at noon Local", "every hour at minute 60", "CRON_TZ=UTC every day Europe/Madrid", "TZ=Local every day", "every day at 9am Bad/Zone", "every day at 00:40 and 15:20"} {
		_, err := Recurring("x", spec, Queue[int]("a"), 0, Options{})
		if err == nil {
			t.Errorf("accepted %q", spec)
		} else if strings.Contains(spec, "15:20") && !strings.Contains(err.Error(), "multiple cron schedules") {
			t.Error(err)
		}
	}
	for _, spec := range []string{"TZ=Asia/Tokyo 0 0 * * MON-FRI/2", "0  0 * * *", "@every 3s"} {
		task, err := Recurring("x", spec, Queue[int]("a"), 0, Options{})
		check(t, err)
		if task.Expression() != spec {
			t.Fatal(task.Expression())
		}
	}
}

func TestRecurringZone(t *testing.T) {
	t.Parallel()
	task, err := Recurring("morning", "every day at 9am", Queue[int]("a"), 1, Options{})
	check(t, err)
	for _, zone := range []string{"Eastern Time (US & Canada)", "America/New_York"} {
		s := Scheduler{TimeZone: zone}
		resolved, err := s.Resolve(task)
		check(t, err)
		if task.Expression() != "0 9 * * *" || resolved.Expression() != "CRON_TZ=America/New_York 0 9 * * *" {
			t.Fatal(task.Expression(), resolved.Expression())
		}
		at := time.Date(2026, 3, 7, 14, 0, 0, 0, time.UTC)
		next, err := resolved.Next(at)
		check(t, err)
		if !next.Equal(at.Add(23 * time.Hour)) {
			t.Fatal(next)
		}
	}
	for _, zone := range []string{"Local", "Invalid/Zone"} {
		if _, err := (Scheduler{TimeZone: zone}).Resolve(task); err == nil {
			t.Fatal(zone)
		}
	}
}

func TestRecurringPersistedZone(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := testdb.Postgres(t, Migrations())
	makeTask := func(key, spec string) Task {
		task, err := Recurring(key, spec, Queue[int]("reports"), 1, Options{})
		check(t, err)
		return task
	}
	morning := makeTask("morning", "every day at 9am")
	madrid := makeTask("explicit", "0 9 * * * Europe/Madrid")
	s := Scheduler{TimeZone: "Eastern Time (US & Canada)", Static: []Task{morning, madrid}}
	check(t, s.Sync(ctx, db))
	dynamic, err := s.Resolve(makeTask("dynamic", "every day at 9am"))
	check(t, err)
	check(t, pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error { return dynamic.Schedule(ctx, tx) }))
	// A replica without the registering scheduler's configuration must still
	// advance each calendar in the right zone across the spring DST gap.
	_, err = db.Exec(ctx, "UPDATE grail_jobs.recurring_tasks SET next_at='2024-03-09 14:00Z'")
	check(t, err)
	s.Static[0] = makeTask("morning", "0 9 * * *")
	check(t, s.Sync(ctx, db))
	n, err := (Scheduler{Dynamic: true}).Tick(ctx, db)
	check(t, err)
	if n != 3 {
		t.Fatal(n)
	}
	read := func(key string) time.Time {
		var at time.Time
		check(t, db.QueryRow(ctx, "SELECT next_at FROM grail_jobs.recurring_tasks WHERE task_key=$1", key).Scan(&at))
		return at.UTC()
	}
	verify := func(key string, hour int) {
		if got := read(key); !got.Equal(time.Date(2024, 3, 10, hour, 0, 0, 0, time.UTC)) {
			t.Fatal(key, got)
		}
	}
	verify("morning", 13)
	verify("dynamic", 13)
	verify("explicit", 8)
	s.TimeZone = "Bad/Zone"
	if err := s.Sync(ctx, db); err == nil {
		t.Fatal("invalid default")
	}
	verify("morning", 13)
	s.TimeZone = "Asia/Tokyo"
	check(t, s.Sync(ctx, db))
	if got := read("morning"); got.Year() == 2024 || got.Hour() != 0 {
		t.Fatal(got)
	}
	verify("dynamic", 13)
	verify("explicit", 8)
}

func TestRecurringClockTransitions(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ spec, after, want string }{
		{"0 0 * * * Pacific/Apia", "2011-12-29T10:00:00Z", "2011-12-30T10:00:00Z"},
		{"0 0 * * * America/Sao_Paulo", "2018-11-03T03:00:00Z", "2018-11-05T02:00:00Z"},
		{"30 2 * * * Australia/Lord_Howe", "2026-10-03T15:29:59Z", "2026-10-03T15:30:00Z"},
		{"0 1 * * * America/Toronto", "2026-11-01T05:59:59Z", "2026-11-01T06:00:00Z"},
		{"0 3 * * * Australia/Lord_Howe", "2026-10-03T15:20:00Z", "2026-10-03T16:00:00Z"},
		{"0 2 * * * Australia/Lord_Howe", "2026-04-04T14:00:00Z", "2026-04-04T15:30:00Z"},
		{"0 1 * * * America/Havana", "2020-11-01T04:30:00Z", "2020-11-01T06:00:00Z"},
		{"30 1 * * * America/Toronto", "2026-11-01T06:15:00Z", "2026-11-01T06:30:00Z"},
		{"0 0 29 2 * America/New_York", "2096-03-01T00:00:00Z", "2104-02-29T05:00:00Z"},
		{"0 0 29 2 *", "2096-03-01T00:00:00Z", "2104-02-29T00:00:00Z"},
	} {
		task, err := Recurring("x", tc.spec, Queue[int]("a"), 0, Options{})
		check(t, err)
		after, err := time.Parse(time.RFC3339, tc.after)
		check(t, err)
		got, err := task.Next(after)
		if err != nil || got.Format(time.RFC3339) != tc.want {
			t.Errorf("%s after %s got %v (%v), want %s", tc.spec, tc.after, got, err, tc.want)
		}
	}
}

func TestRecurringRepeatedHour(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := testdb.Postgres(t, Migrations())
	task, err := Recurring("repeat", "every day at 1:30am America/Toronto", Queue[int]("q"), 1, Options{})
	check(t, err)
	s := Scheduler{Static: []Task{task}}
	check(t, s.Sync(ctx, db))
	_, err = db.Exec(ctx, "UPDATE grail_jobs.recurring_tasks SET next_at='2024-11-03 05:30Z'")
	check(t, err)
	for range 2 {
		n, err := s.Tick(ctx, db)
		check(t, err)
		if n != 1 {
			t.Fatal(n)
		}
	}
	var runs []time.Time
	check(t, db.QueryRow(ctx, "SELECT array_agg(run_at ORDER BY run_at) FROM grail_jobs.recurring_executions").Scan(&runs))
	if len(runs) != 2 || runs[1].Sub(runs[0]) != time.Hour {
		t.Fatal(runs)
	}
}

func FuzzRecurring(f *testing.F) {
	for _, s := range []string{"", "CRON_TZ=", "TZ=UTC", "every week on Tuesday", "every day at 5:00 and 6:00", "every 3 minutes", "* * * * *", "0 3 * * * Australia/Lord_Howe", "@every 1s"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		if len(s) > 256 {
			return
		}
		task, err := Recurring("fuzz", s, Queue[int]("q"), 1, Options{})
		if err != nil {
			return
		}
		again, err := Recurring("fuzz", task.Expression(), Queue[int]("q"), 1, Options{})
		check(t, err)
		if again.Expression() != task.Expression() {
			t.Fatal(s, task.Expression(), again.Expression())
		}
	})
}

func TestOversizedCalendarStep(t *testing.T) {
	t.Parallel()
	for _, spec := range []string{"every 90 minutes", "every 61 seconds", "every 25 hours", "every 32 days", "every 13 months"} {
		if got, err := normalizeSchedule(spec); err == nil {
			t.Errorf("%s silently changed into %q", spec, got)
		}
	}
}
