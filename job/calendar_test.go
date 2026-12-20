package job

import (
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/mbriggs/grail/internal/testdb"
)

func TestRecurringFugit(t *testing.T) {
	t.Parallel()
	data, err := os.ReadFile("testdata/calendar.json")
	check(t, err)
	var cases []struct {
		Runs map[string]time.Time
		Spec string
	}
	check(t, json.Unmarshal(data, &cases))
	if len(cases) < 123 {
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

func TestRecurringInvalidSchedules(t *testing.T) {
	t.Parallel()
	for _, spec := range []string{
		"@reboot", "@noon", "every Tuesday at 4pm", "at noon every day", "0 9 * * * in GMT",
		"0 9 31 FEB MON", "0 9 30,31 FEB MON#1", "0 9 31 APR,JUN WED%2", "0 9 -32 * *", "0 9 -0 * *", "0 9 L, * *", "0 9 ,L * *", "0 9 -31 2 *", "0 9 L/2 * *", "0 9 L bad *", "every last day of the month",
		"0 9 * * MON#0", "0 9 * * MON#6", "0 9 * * MON#-6", "0 9 * * 8#1", "0 9 * * MON#", "0 9 * * #1", "0 9 * * MON#1,", "0 9 * * MON##1", "0 9 * * MON-FRI#2", "0 9 * * MON#1,bad", "every first Monday of the month",
		"0 9 & * MON", "0 9 1 * &", "0 9 1 * MON&&", "0 9 1&,15 * MON", "0 9 1 * MON#2&", "0 9 1 * MON&-FRI", "0 9 1 *& MON",
		"0 9 * * MON%0", "0 9 * * MON%2+", "0 9 * * MON%2-1", "0 9 * * MON%2#1", "0 9 * * XYZ%1", "0 9 * * 8%1", "0 9 * * 2%9223372036854775808", "0 9 * * 2%3+9223372036854775808", "0 9 1%2 * MON"} {
		_, err := Recurring("x", spec, Queue[int]("a"), 0, Options{})
		if err == nil {
			t.Errorf("accepted %q", spec)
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
	task, err := Recurring("morning", "0 9 * * *", Queue[int]("a"), 1, Options{})
	check(t, err)
	for _, zone := range []string{"Eastern Time (US & Canada)", "America/New_York"} {
		s := Scheduler{CatchUp: true, TimeZone: zone}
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
		if _, err := (Scheduler{CatchUp: true, TimeZone: zone}).Resolve(task); err == nil {
			t.Fatal(zone)
		}
	}
}

func TestRecurringFixedOffsets(t *testing.T) {
	t.Parallel()
	const queue Queue[int] = "reports"
	base, err := Recurring("daily", "@daily", queue, 1, Options{})
	check(t, err)
	// Every local midnight repeats in exactly 24 hours, even across a
	// named zone's spring transition. Use UTC arithmetic as the oracle.
	day := time.Date(2026, 3, 8, 0, 0, 0, 0, time.UTC)
	for minutes := 0; minutes <= 14*60; minutes += 15 {
		for _, sign := range []int{-1, 1} {
			prefix := "+"
			if sign < 0 {
				prefix = "-"
			}
			zone := fmt.Sprintf("%s%02d:%02d", prefix, minutes/60, minutes%60)
			compact := strings.ReplaceAll(zone, ":", "")
			midnight := day.Add(-time.Duration(sign*minutes) * time.Minute)
			resolved, err := (Scheduler{CatchUp: true, TimeZone: zone}).Resolve(base)
			check(t, err)
			for _, spec := range []string{"0 0 * * * " + compact, "TZ=" + zone + " @daily", resolved.Expression()} {
				task, err := Recurring("daily", spec, queue, 1, Options{})
				check(t, err)
				for _, at := range []time.Time{midnight, midnight.Add(24 * time.Hour)} {
					next, err := task.Next(at.Add(-time.Nanosecond))
					if err != nil || !next.Equal(at) {
						t.Fatal(spec, next, at, err)
					}
					next, err = task.Next(at)
					if err != nil || !next.Equal(at.Add(24*time.Hour)) {
						t.Fatal(spec, next, at, err)
					}
				}
			}
		}
	}
	for _, spec := range []string{"0 9 * * * +0001", "0 9 * * * +14:15", "0 9 * * * -15:00", "0 9 * * * +01:60", "every day +05:40", "TZ=UTC @daily +0000", "TZ=+0530 TZ=UTC @daily"} {
		if _, err := Recurring("daily", spec, queue, 1, Options{}); err == nil {
			t.Errorf("accepted %q", spec)
		}
	}
}

func TestRecurringWeekdayBeforeZone(t *testing.T) {
	t.Parallel()
	for _, weekday := range []string{"+0", "-0", "+0001", "1,+0"} {
		if _, err := ParseSchedule("0 0 1 1 "+weekday+" +0015", ""); err == nil {
			t.Errorf("accepted signed weekday %q", weekday)
		}
	}
	schedule, err := ParseSchedule("0 0 * * 0 +0015", "")
	check(t, err)
	restored, err := ParseSchedule(schedule.Expression(), "")
	check(t, err)
	// Sunday midnight at UTC+00:15 is Saturday at 23:45 UTC.
	next, err := restored.Next(time.Date(2026, 3, 7, 0, 0, 0, 0, time.UTC))
	check(t, err)
	if !next.Equal(time.Date(2026, 3, 7, 23, 45, 0, 0, time.UTC)) {
		t.Fatal(next)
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
	morning := makeTask("morning", "0 9 * * *")
	madrid := makeTask("explicit", "0 9 * * * Europe/Madrid")
	japan := makeTask("alias", "0 9 * * * Japan")
	offsets := makeTask("offsets", "0,15,45 */2 * * * UTC")
	business := makeTask("business", "*/15 9-16 * * MON-FRI")
	seconds := makeTask("seconds", "10,40 * * * * SUN")
	s := Scheduler{CatchUp: true, TimeZone: "Eastern Time (US & Canada)", Static: []Task{morning, madrid, offsets, japan, business, seconds}}
	check(t, s.Sync(ctx, db))
	dynamic, err := s.Resolve(makeTask("dynamic", "0 9 * * *"))
	check(t, err)
	check(t, pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error { return dynamic.Schedule(ctx, tx) }))
	// A replica without the registering scheduler's configuration must still
	// advance each calendar in the right zone across the spring DST gap.
	_, err = db.Exec(ctx, "UPDATE grail_jobs.recurring_tasks SET next_at='2024-03-09 14:00Z'")
	check(t, err)
	_, err = db.Exec(ctx, "UPDATE grail_jobs.recurring_tasks SET next_at='2024-03-10 06:59:40Z' WHERE task_key='seconds'")
	check(t, err)
	s.Static[0] = makeTask("morning", "0 9 * * *")
	s.Static[1] = makeTask("explicit", "0 9 * * * Europe/Madrid")
	check(t, s.Sync(ctx, db))
	n, err := (Scheduler{CatchUp: true, Dynamic: true}).Tick(ctx, db)
	check(t, err)
	if n != 7 {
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
	if got := read("seconds"); !got.Equal(time.Date(2024, 3, 10, 7, 0, 10, 0, time.UTC)) {
		t.Fatal("expected 03:00:10 after the spring gap", got)
	}
	if got := read("offsets"); !got.Equal(time.Date(2024, 3, 9, 14, 15, 0, 0, time.UTC)) {
		t.Fatal(got)
	}
	if got := read("business"); !got.Equal(time.Date(2024, 3, 11, 13, 0, 0, 0, time.UTC)) {
		t.Fatal("expected Monday opening after DST transition", got)
	}
	verify("morning", 13)
	verify("dynamic", 13)
	verify("explicit", 8)
	verify("alias", 0)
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
	verify("alias", 0)
}

func TestRecurringClockTransitions(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ spec, after, want string }{
		{"*/15 1-3 * * * America/Toronto", "2026-11-01T05:45:00Z", "2026-11-01T06:00:00Z"},
		{"*/15 1-3 * * * America/Toronto", "2026-03-08T06:45:00Z", "2026-03-08T07:00:00Z"},
		{"0 22-2 * * FRI", "2026-03-06T23:00:00Z", "2026-03-13T00:00:00Z"},
		{"30 2 L * * Europe/Berlin", "2024-03-01T00:00:00Z", "2024-04-30T00:30:00Z"},
		{"30 2 last * * Europe/Berlin", "2021-10-31T00:30:00Z", "2021-10-31T01:30:00Z"},
		{"0 0 -29 2 *", "2096-03-01T00:00:00Z", "2104-02-01T00:00:00Z"},
		{"15 0 0 L * *", "2024-02-29T00:00:14Z", "2024-02-29T00:00:15Z"},
		{"0 0 * * * Pacific/Apia", "2011-12-29T10:00:00Z", "2011-12-30T10:00:00Z"},
		{"0 0 * * * America/Sao_Paulo", "2018-11-03T03:00:00Z", "2018-11-05T02:00:00Z"},
		{"30 2 * * * Australia/Lord_Howe", "2026-10-03T15:29:59Z", "2026-10-03T15:30:00Z"},
		{"0 1 * * * America/Toronto", "2026-11-01T05:59:59Z", "2026-11-01T06:00:00Z"},
		{"0 3 * * * Australia/Lord_Howe", "2026-10-03T15:20:00Z", "2026-10-03T16:00:00Z"},
		{"0 2 * * * Australia/Lord_Howe", "2026-04-04T14:00:00Z", "2026-04-04T15:30:00Z"},
		{"0 1 * * * America/Havana", "2020-11-01T04:30:00Z", "2020-11-01T06:00:00Z"},
		{"30 1 * * * America/Toronto", "2026-11-01T06:15:00Z", "2026-11-01T06:30:00Z"},
		// Opposite sides of UTC New Year. A July run must use the offset
		// after the next DST transition in each hemisphere.
		{"0 9 1 7 * America/Toronto", "2040-12-31T18:30:00-05:00", "2041-07-01T13:00:00Z"},
		{"0 9 1 7 * America/Toronto", "2040-12-31T19:30:00-05:00", "2041-07-01T13:00:00Z"},
		{"0 9 1 7 * Australia/Sydney", "2041-01-01T10:30:00+11:00", "2041-06-30T23:00:00Z"},
		{"30 2 * * * Pacific/Auckland", "2025-04-05T13:30:00Z", "2025-04-05T14:30:00Z"},
		{"30 2 * * * Pacific/Auckland", "2025-09-27T13:59:59Z", "2025-09-28T13:30:00Z"},
		{"30 1 * * * America/New_York", "2025-11-02T05:30:00Z", "2025-11-02T06:30:00Z"},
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

// Walk UTC instants independently of cron. Toronto's spring Sunday lasts
// 23 hours and its autumn Sunday lasts 25. Check both local day boundaries.
func TestRecurringSecondsAcrossDST(t *testing.T) {
	t.Parallel()
	loc, err := time.LoadLocation("America/Toronto")
	check(t, err)
	task, err := Recurring("review", "10,40 */5 * * * SUN America/Toronto", Queue[int]("q"), 1, Options{})
	check(t, err)
	for _, date := range []time.Time{
		time.Date(2026, 3, 8, 0, 0, 0, 0, loc),
		time.Date(2026, 11, 1, 0, 0, 0, 0, loc),
	} {
		after := date.UTC().Add(-time.Minute)
		end := date.AddDate(0, 0, 1)
		for minute := date.UTC(); minute.Before(end); minute = minute.Add(5 * time.Minute) {
			for _, second := range []int{10, 40} {
				want := minute.Add(time.Duration(second) * time.Second)
				got, err := task.Next(after)
				if err != nil || !got.Equal(want) {
					t.Fatalf("after %v got %v (%v), want %v", after, got, err, want)
				}
				after = got
			}
		}
		got, err := task.Next(after)
		want := date.AddDate(0, 0, 7).Add(10 * time.Second)
		if err != nil || !got.Equal(want) {
			t.Fatalf("after %v got %v (%v), want next Sunday %v", after, got, err, want)
		}
	}
}

func TestRecurringRepeatedHour(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := testdb.Postgres(t, Migrations())
	task, err := Recurring("repeat", "30 1 * * SAT-SUN America/Toronto", Queue[int]("q"), 1, Options{})
	check(t, err)
	s := Scheduler{CatchUp: true, Static: []Task{task}}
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
	first := time.Date(2024, 11, 3, 5, 30, 0, 0, time.UTC)
	if len(runs) != 2 || !runs[0].Equal(first) || !runs[1].Equal(first.Add(time.Hour)) {
		t.Fatal(runs)
	}
	var next time.Time
	check(t, db.QueryRow(ctx, "SELECT next_at FROM grail_jobs.recurring_tasks WHERE task_key='repeat'").Scan(&next))
	if !next.Equal(time.Date(2024, 11, 9, 6, 30, 0, 0, time.UTC)) {
		t.Fatalf("next weekend: %v", next)
	}
}

func FuzzRecurring(f *testing.F) {
	for _, s := range []string{"", "30 24-2/2 * * MON", "0 22-24/2 * * *", "0 9 -5-L/2 * *", "0 9 28-last * MON", "0 9 31 APR,MAY MON#1", "0 9 31 JAN-DEC MON", "CRON_TZ=", "TZ=UTC", "0 0 1,L * SUN", "0 9 * * MON#1,FRI#L", "0 9 L * MON-FRI&", "0 9 15 * MON#3&", "0 9 * * SUN%2,TUE%3+2", "* * * * *", "0 3 * * * Australia/Lord_Howe", "@every 1s"} {
		f.Add(s)
	}
	f.Add("0 9 * * MON%2 +05:45")
	f.Add("TZ=-00:30 @daily")
	f.Add("0 9 * * MON NZ")
	f.Add("59-2/2 58-3/3 22-3/3 -3--1 12-2 FRI-MON")
	f.Add("0 9 * * FRI-MON/2,7,WED#1")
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

// The next matching date depends on its distance from the start of
// the range. Sunday 0 through Sunday 7 spans a week, but 7 through 0
// and a range with equal endpoints each span just one weekday.
func TestRecurringCronWeekdays(t *testing.T) {
	t.Parallel()
	sunday := time.Date(2026, 1, 4, 9, 0, 0, 0, time.UTC)
	for first := range 8 {
		for last := range 8 {
			span := (last - first + 7) % 7
			if first == 0 && last == 7 {
				span = 7
			}
			for step := 1; step <= 8; step++ {
				spec := fmt.Sprintf("0 9 * * %d-%d/%d", first, last, step)
				task, err := Recurring("reports", spec, Queue[int]("reports"), 1, Options{})
				check(t, err)
				for pivot := range 7 {
					after := sunday.AddDate(0, 0, pivot)
					want := after
					for {
						want = want.AddDate(0, 0, 1)
						distance := (int(want.Weekday()) - first + 7) % 7
						if distance <= span && distance%step == 0 {
							break
						}
					}
					got, err := task.Next(after)
					if err != nil || !got.Equal(want) {
						t.Fatalf("%s after %v got %v (%v), want %v", spec, after, got, err, want)
					}
				}
			}
		}
	}
	for spec, want := range map[string]string{
		"0 9 * * 7":                 "0 9 * * 0",
		"0 9 * * FRI-MON/2,7#L":     "0 9 * * 5,0,7#L",
		"TZ=UTC 0 9 1-7 * SAT-TUE&": "CRON_TZ=UTC 0 9 1-7 * 6,0,1,2&",
		"0 9 * * MON/2":             "0 9 * * MON/2",
	} {
		task, err := Recurring("x", spec, Queue[int]("q"), 1, Options{})
		if err != nil || task.Expression() != want {
			t.Fatal(spec, task.Expression(), want, err)
		}
	}
	for _, spec := range []string{"0 9 * * 7-8", "0 9 * * FRI-MON/0", "0 9 * * 7/0", "0 9 * * BAD-7", "0 9 * * 7,,5-2"} {
		if _, err := Recurring("x", spec, Queue[int]("q"), 1, Options{}); err == nil {
			t.Fatal("accepted", spec)
		}
	}
}

// Use actual dates to check inclusive windows across February. A wrapping
// window selects dates on either side of the month boundary.
func TestRecurringDateWindows(t *testing.T) {
	t.Parallel()
	for first := 1; first <= 31; first++ {
		for last := 1; last <= 31; last++ {
			spec := fmt.Sprintf("0 12 %d-%d * *", first, last)
			task, err := Recurring("monthly", spec, Queue[int]("reports"), 1, Options{})
			check(t, err)
			for _, year := range []int{2024, 2100} {
				after := time.Date(year, time.January, 31, 12, 0, 0, 0, time.UTC)
				for want := after.AddDate(0, 0, 1); want.Month() <= time.March; want = want.AddDate(0, 0, 1) {
					day := want.Day()
					match := first <= day && day <= last
					if first > last {
						match = day >= first || day <= last
					}
					if !match {
						continue
					}
					got, err := task.Next(after)
					if err != nil || !got.Equal(want) {
						t.Fatalf("%s after %v got %v, want %v (%v)", spec, after, got, want, err)
					}
					after = got
				}
			}
		}
	}
}

// Walk each numbered date through an ordinary leap year and a century
// without February 29. A short month must be skipped, never clamped.
func TestRecurringMonthDays(t *testing.T) {
	t.Parallel()
	for day := 1; day <= 31; day++ {
		task, err := Recurring("monthly", "0 0 "+strconv.Itoa(day)+" * *", Queue[int]("reports"), 1, Options{})
		check(t, err)
		for _, year := range []int{2024, 2100} {
			after := time.Date(year, 1, 1, 0, 0, 0, 0, time.UTC).Add(-1)
			for month := time.January; month <= time.December; month++ {
				want := time.Date(year, month, day, 0, 0, 0, 0, time.UTC)
				if want.Month() != month {
					continue
				}
				got, err := task.Next(after)
				if err != nil || !got.Equal(want) {
					t.Fatalf("day %d after %v got %v (%v), want %v", day, after, got, err, want)
				}
				after = got
			}
		}
	}
}

// Walk forward one day at a time. A date is the nth from the end if
// advancing n days lands on the first day of the following month.
func TestRecurringRelativeDays(t *testing.T) {
	t.Parallel()
	for n := 1; n <= 31; n++ {
		task, err := Recurring("monthly", "0 9 -"+strconv.Itoa(n)+" * *", Queue[int]("reports"), 1, Options{})
		check(t, err)
		for _, year := range []int{2024, 2100} {
			after := time.Date(year, 1, 1, 9, 0, 0, 0, time.UTC).Add(-time.Second)
			for day := after.Add(time.Second); day.Year() == year; day = day.AddDate(0, 0, 1) {
				next := day.AddDate(0, 0, n)
				if next.Day() != 1 || next.Month() != day.Month()%12+1 {
					continue
				}
				got, err := task.Next(after)
				if err != nil || !got.Equal(day) {
					t.Fatalf("day -%d after %v got %v (%v), want %v", n, after, got, err, day)
				}
				after = got
			}
		}
	}
}

// Count forward from each starting date, even if it falls before the
// first of a short month. Clipping before stepping would shift the phase.
func TestRecurringMonthEndRanges(t *testing.T) {
	t.Parallel()
	for _, spec := range []string{
		"0 9 L-3 * *", "0 9 -32-last * *", "0 9 0-L * *", "0 9 32-L * *",
		"0 9 L--32 * *", "0 9 -5-L/0 * *", "0 9 1--32 * *",
		"0 9 * JAN-L *", "0 9 * * MON-last", "0 1-L * * *",
	} {
		if _, err := Recurring("reports", spec, Queue[int]("reports"), 1, Options{}); err == nil {
			t.Error("accepted", spec)
		}
	}
	for start := -31; start <= 31; start++ {
		if start == 0 {
			continue
		}
		for _, step := range []int{1, 2, 7} {
			spec := fmt.Sprintf("0 9 %d-L/%d * *", start, step)
			task, err := Recurring("reports", spec, Queue[int]("reports"), 1, Options{})
			check(t, err)
			for _, month := range []time.Time{
				time.Date(2100, 2, 1, 0, 0, 0, 0, time.UTC),
				time.Date(2024, 2, 1, 0, 0, 0, 0, time.UTC),
				time.Date(2024, 4, 1, 0, 0, 0, 0, time.UTC),
				time.Date(2024, 5, 1, 0, 0, 0, 0, time.UTC),
			} {
				end := month.AddDate(0, 1, 0)
				first := month.AddDate(0, 0, start-1)
				if start < 0 {
					first = end.AddDate(0, 0, start)
				}
				got, err := task.Next(month)
				check(t, err)
				for want := first.Add(9 * time.Hour); want.Before(end); want = want.AddDate(0, 0, step) {
					if want.Before(month) {
						continue
					}
					if !got.Equal(want) {
						t.Fatalf("%s in %v got %v, want %v", spec, month, got, want)
					}
					got, err = task.Next(got)
					check(t, err)
				}
				if got.Before(end) {
					t.Fatalf("%s in %v extra run at %v", spec, month, got)
				}
			}
		}
	}
}

// A restricted month qualifies if any requested date exists in any
// Gregorian year. Once admitted, Mondays apply even in a common February.
func TestRecurringRestrictedMonths(t *testing.T) {
	t.Parallel()
	for month := time.January; month <= time.December; month++ {
		for day := 28; day <= 31; day++ {
			spec := fmt.Sprintf("0 9 %d %d MON", day, month)
			task, err := Recurring("reports", spec, Queue[int]("reports"), 1, Options{})
			if day > time.Date(2024, month+1, 0, 0, 0, 0, 0, time.UTC).Day() {
				if err == nil {
					t.Errorf("accepted impossible date in %s", spec)
				}
				continue
			}
			check(t, err)
			for _, year := range []int{2024, 2025, 2100} {
				start := time.Date(year, month, 1, 0, 0, 0, 0, time.UTC)
				want := start.Add(9 * time.Hour)
				for want.Weekday() != time.Monday {
					want = want.AddDate(0, 0, 1)
				}
				got, err := task.Next(start)
				check(t, err)
				if !got.Equal(want) {
					t.Errorf("%s after %v got %v, want %v", spec, start, got, want)
				}
			}
		}
	}
}

func TestRecurringStoredFullMonth(t *testing.T) {
	t.Parallel()
	// Older schedulers stored the range verbatim. Tick reads it directly.
	after := time.Date(2026, 3, 7, 14, 0, 0, 0, time.UTC)
	for spec, want := range map[string]time.Time{
		"0 9 1-31 * MON#1":    time.Date(2026, 4, 6, 9, 0, 0, 0, time.UTC),
		"0 9 1-30,31 * MON#1": time.Date(2026, 3, 8, 9, 0, 0, 0, time.UTC),
	} {
		got, err := nextRun(spec, after)
		check(t, err)
		if !got.Equal(want) {
			t.Errorf("%s after %v got %v, want %v", spec, after, got, want)
		}
	}
}

// Enumerate matching dates in calendar order and index the list from
// either end, independently of the scheduler's weekday arithmetic.
func TestRecurringMonthlyWeekdays(t *testing.T) {
	t.Parallel()
	for weekday := time.Sunday; weekday <= time.Saturday; weekday++ {
		for n := -5; n <= 5; n++ {
			if n == 0 {
				continue
			}
			spec := "0 9 * * " + weekday.String()[:3] + "#" + strconv.Itoa(n)
			task, err := Recurring("review", spec, Queue[int]("reviews"), 1, Options{})
			check(t, err)
			after := time.Date(2023, 12, 31, 23, 59, 59, 0, time.UTC)
			for year := 2024; year <= 2026; year++ {
				for month := time.January; month <= time.December; month++ {
					var days []time.Time
					for d := time.Date(year, month, 1, 9, 0, 0, 0, time.UTC); d.Month() == month; d = d.AddDate(0, 0, 1) {
						if d.Weekday() == weekday {
							days = append(days, d)
						}
					}
					i := n - 1
					if n < 0 {
						i = len(days) + n
					}
					if i < 0 || i >= len(days) {
						continue
					}
					got, err := task.Next(after)
					if err != nil || !got.Equal(days[i]) {
						t.Fatalf("%s after %v got %v (%v), want %v", spec, after, got, err, days[i])
					}
					after = got
				}
			}
		}
	}
}

// Compare the scheduler's monthly masks with a day-by-day scan. A month
// lacking a fifth occurrence must not turn that restriction into a wildcard.
func TestRecurringDayIntersection(t *testing.T) {
	t.Parallel()
	for _, suffix := range []string{"", "&"} {
		for wd := time.Sunday; wd <= time.Saturday; wd++ {
			spec := "0 9 1,15,L * " + wd.String()[:3] + "#5," + strconv.Itoa(int((wd+1)%7)) + suffix
			task, err := Recurring("review", spec, Queue[int]("reviews"), 1, Options{})
			check(t, err)
			start := time.Date(2023, 1, 1, 9, 0, 0, 0, time.UTC)
			after := start.Add(-time.Second)
			for day := start; day.Year() < 2026; day = day.AddDate(0, 0, 1) {
				date := day.Day() == 1 || day.Day() == 15 || day.AddDate(0, 0, 1).Day() == 1
				weekday := day.Weekday() == wd && day.Day() > 28 || day.Weekday() == (wd+1)%7
				match := date || weekday
				if suffix == "&" {
					match = date && weekday
				}
				if !match {
					continue
				}
				got, err := task.Next(after)
				if err != nil || !got.Equal(day) {
					t.Fatalf("%s after %v got %v (%v), want %v", spec, after, got, err, day)
				}
				after = got
			}
		}
	}
}

// Construct expected occurrences by stepping whole calendar weeks in
// the local zone. This never divides an elapsed interval to count weeks.
func TestRecurringWeekCycles(t *testing.T) {
	t.Parallel()
	for _, zone := range []string{"America/Toronto", "Pacific/Auckland"} {
		loc, err := time.LoadLocation(zone)
		check(t, err)
		monday := time.Date(2018, 12, 31, 9, 0, 0, 0, loc)
		for day := range 7 {
			for period := 1; period <= 5; period++ {
				for phase := range period {
					first := monday.AddDate(0, 0, day+7*(phase-12*period))
					spec := "0 9 * * " + first.Weekday().String()[:3] + "%" + strconv.Itoa(period) + "+" + strconv.Itoa(phase) + " " + zone
					task, err := Recurring("review", spec, Queue[int]("reviews"), 1, Options{})
					check(t, err)
					after := first
					for range 25 {
						want := after.AddDate(0, 0, 7*period)
						got, err := task.Next(after)
						if err != nil || !got.Equal(want) {
							t.Fatalf("%s after %v got %v (%v), want %v", spec, after, got, err, want)
						}
						after = want
					}
				}
			}
		}
	}
}

func TestRecurringWeekHorizon(t *testing.T) {
	anchor := time.Date(2018, 12, 31, 9, 0, 0, 0, time.UTC)
	// Four Gregorian centuries contain exactly 20,871 weeks.
	got, err := nextRun("0 9 * * MON%20871", anchor)
	if err != nil || !got.Equal(anchor.AddDate(400, 0, 0)) {
		t.Fatal(got, err)
	}
	if _, err := nextRun("0 9 * * MON%21000", anchor); err == nil {
		t.Fatal("accepted a date beyond the search horizon")
	}
}

// Enumerate the literal endpoint sequence before selecting every nth
// element. Check a full week for missing or extra runs.
func TestRecurringMidnightRanges(t *testing.T) {
	t.Parallel()
	for _, spec := range []string{"0 24/0 * * *", "0 24-25 * * *", "0 24--0 * * *", "0 24-1/0 * * *", "0 24:00 * * *", "0 9 * * 24", "0 9 * 24 *", "every day at 24:60"} {
		if _, err := Recurring("reports", spec, Queue[int]("reports"), 1, Options{}); err == nil {
			t.Error("accepted", spec)
		}
	}
	monday := time.Date(2026, 1, 5, 0, 0, 0, 0, time.UTC)
	for first := range 25 {
		for last := range 25 {
			if first != 24 && last != 24 {
				continue
			}
			var sequence []int
			for h := first; ; h = (h + 1) % 25 {
				sequence = append(sequence, h%24)
				if h == last {
					break
				}
			}
			for step := 1; step <= 25; step++ {
				spec := fmt.Sprintf("0 %d-%d/%d * * MON", first, last, step)
				task, err := Recurring("reports", spec, Queue[int]("reports"), 1, Options{})
				check(t, err)
				var selected [24]bool
				for i := 0; i < len(sequence); i += step {
					selected[sequence[i]] = true
				}
				after := monday.Add(-time.Second)
				for hour, due := range selected {
					if !due {
						continue
					}
					want := monday.Add(time.Duration(hour) * time.Hour)
					got, err := task.Next(after)
					if err != nil || !got.Equal(want) {
						t.Fatalf("%s after %v got %v (%v), want %v", spec, after, got, err, want)
					}
					after = got
				}
				if got, err := task.Next(after); err != nil || got.Before(monday.AddDate(0, 0, 7)) {
					t.Fatalf("%s after %v got %v (%v), want next week", spec, after, got, err)
				}
			}
		}
	}
}

// Count positions from the first endpoint through the field boundary.
// Compare sets, allowing the stored list to use any ordering.
func TestRecurringWrappedFields(t *testing.T) {
	t.Parallel()
	for _, field := range []struct{ index, min, max int }{
		{0, 0, 59}, {1, 0, 59}, {2, 0, 23}, {3, 1, 31}, {3, -31, -1}, {4, 1, 12},
	} {
		for first := field.min + 1; first <= field.max; first++ {
			for last := field.min; last < first; last++ {
				for _, step := range []int{1, 2, 7, 61} {
					fields := strings.Fields("0 0 0 * * *")
					fields[field.index] = fmt.Sprintf("%d-%d/%d", first, last, step)
					spec := strings.Join(fields, " ")
					got, err := normalizeSchedule(spec)
					check(t, err)
					var mask, want uint64
					for _, part := range strings.Split(strings.Fields(got)[field.index], ",") {
						n, err := strconv.Atoi(part)
						check(t, err)
						if n < field.min || n > field.max {
							t.Fatal(spec, got)
						}
						mask |= 1 << (n - field.min)
					}
					for n := field.min; n <= field.max; n++ {
						distance := n - first
						if n <= last {
							distance = field.max - first + 1 + n - field.min
						}
						if distance >= 0 && distance%step == 0 {
							want |= 1 << (n - field.min)
						}
					}
					if mask != want {
						t.Fatalf("%s became %s, mask %b want %b", spec, got, mask, want)
					}
				}
			}
		}
	}
	for _, spec := range []string{"60-1 * * * *", "0 25-1 * * *", "0 9 31-0 * *", "0 9 -3-1 * *", "0 9 -32--1 * *", "0 9 * 13-2 *", "0 9 * DEC-FEB/0 *", "0 9 * MON-JAN *"} {
		if _, err := Recurring("x", spec, Queue[int]("q"), 1, Options{}); err == nil {
			t.Fatal("accepted", spec)
		}
	}
}
