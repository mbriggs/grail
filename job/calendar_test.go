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
		Spec string
		Runs map[string]time.Time
	}
	check(t, json.Unmarshal(data, &cases))
	if len(cases) < 252 {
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

func TestRecurringHourWindows(t *testing.T) {
	t.Parallel()
	midnight := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for _, period := range []string{"hour", "15 minutes"} {
		for first := range 25 {
			for last := range 25 {
				spec := fmt.Sprintf("every %s from %02d:00 to %02d:00", period, first, last)
				task, err := Recurring("daily", spec, Queue[int]("reports"), 1, Options{})
				if period == "15 minutes" && last == 0 {
					if err == nil {
						t.Fatal(spec, "accepted a non-recurring Fugit phrase")
					}
					continue
				}
				check(t, err)
				step, span := time.Hour, last-first
				if period == "15 minutes" {
					step = 15 * time.Minute
					span--
				}
				if span < 0 {
					span += 24
				}
				// Walk the UTC clock through tomorrow's first match to
				// detect both missing and extra runs across midnight.
				after := midnight.Add(-time.Second)
				for want := midnight; ; want = want.Add(step) {
					if (want.Hour()-first+24)%24 > span {
						continue
					}
					got, err := task.Next(after)
					if err != nil || !got.Equal(want) {
						t.Fatalf("%s after %v got %v (%v), want %v", spec, after, got, err, want)
					}
					if want.Day() == 2 {
						break
					}
					after = got
				}
			}
		}
	}
}

func TestRecurringInvalidPhrases(t *testing.T) {
	t.Parallel()
	for _, spec := range []string{
		"@reboot", "@NOON", "@noon tomorrow", "TZ=UTC @noon America/Toronto",
		"every minute at second 60", "every minute at seconds 5 and -1", "every minute at sec",
		"every minute at seconds 1,,2", "every minute at minutes 5", "every hour at second 10",
		"every weekday every 30 seconds", "every 2 days every Monday", "every 3M every Saturday",
		"every 2 days from Mon to Fri", "every 5 seconds from Sat to Sun", "every weekday every hour from Tue to Wed",
		"every hour from Monday to noon", "every hour from 9am to Friday",
		"every weekday every hour every Monday", "every 15 minutes every 2 hours", "every weekday every Friday",
		"every day from 9:15 to 17:15", "every 2 hours from 9am to 5pm", "every day from 9am to 5pm at 2pm",
		"every second from 9am to 5pm", "every 0m", "every 13M", "every 61min", "every 90s", "every 25h", "every 32d", "every 2m from month 2", "every 2M from minute 2", "every 5ms", "every 5mins", "every 5mo", "once a year", "tomorrow", "every 0 minutes", "every day at 25", "every day at 12:60", "every day at 14pm", "every day at 0am", "every day at", "every day at 12:25 and", "at 5am", "every day at noon Local", "every hour at minute 60", "CRON_TZ=UTC every day Europe/Madrid", "TZ=Local every day", "every day at 9am Bad/Zone", "every day at 00:40 and 15:20",
		"every day in Japan at 9am UTC", "every day in Local at 9am", "every day at 9am in Bad/Zone",
		"every day in UnknownCity at noon", "TZ=UTC every day in Japan at noon", "0 9 * * * in GMT",
		"every day in", "every hour at minutes", "every hour at minutes 5 and 60", "every hour at minutes 5,,10",
		"every hour at minute 10 and minute 30", "every hour at minutes -0 or 15", "every hour at minutes 5 and +10",
		"every Mon-Fri and Sun", "every Thu to", "every Mon or", "every Fri,,Sat", "every Mon-Tues", "every Tue thru Thu", "every Monday or Tue-Wed",
		"every 1st and 15th of the month", "every month on day 0", "every month on day 32",
		"every month on day +1", "every month on days 5, 15,", "every 13 months on day 1",
		"every month on the the first", "every month on the 21th", "every month on the 2st", "every 30 of the month",
		"every month on the 31st and 32nd", "every 0 months on day 3",
		"every day from 1st to 32nd", "every month from last to 2nd", "every month from 3 to 5",
		"every day from 1st to 2nd and 7th", "every 2 days from 1st to 5th",
		"0 9 31 FEB MON", "0 9 30,31 FEB MON#1", "0 9 31 APR,JUN WED%2", "0 9 -32 * *", "0 9 -0 * *", "0 9 L, * *", "0 9 ,L * *", "0 9 -31 2 *", "0 9 L/2 * *", "0 9 L bad *", "every last day of the month",
		"0 9 * * MON#0", "0 9 * * MON#6", "0 9 * * MON#-6", "0 9 * * 8#1", "0 9 * * MON#", "0 9 * * #1", "0 9 * * MON#1,", "0 9 * * MON##1", "0 9 * * MON-FRI#2", "0 9 * * MON#1,bad", "every first Monday of the month",
		"0 9 & * MON", "0 9 1 * &", "0 9 1 * MON&&", "0 9 1&,15 * MON", "0 9 1 * MON#2&", "0 9 1 * MON&-FRI", "0 9 1 *& MON",
		"0 9 * * MON%0", "0 9 * * MON%2+", "0 9 * * MON%2-1", "0 9 * * MON%2#1", "0 9 * * XYZ%1", "0 9 * * 8%1", "0 9 * * 2%9223372036854775808", "0 9 * * 2%3+9223372036854775808", "0 9 1%2 * MON"} {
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
			resolved, err := (Scheduler{TimeZone: zone}).Resolve(base)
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
	morning := makeTask("morning", "every day at 9am")
	madrid := makeTask("explicit", "every day in Europe/Madrid at 9am")
	japan := makeTask("alias", "every day at 9am in Japan")
	offsets := makeTask("offsets", "every 2 hours at minutes 0, 15 and 45 UTC")
	business := makeTask("business", "every weekday every 15m from 9am to 5pm")
	seconds := makeTask("seconds", "every Sunday every minute at seconds 10 and 40")
	s := Scheduler{TimeZone: "Eastern Time (US & Canada)", Static: []Task{morning, madrid, offsets, japan, business, seconds}}
	check(t, s.Sync(ctx, db))
	dynamic, err := s.Resolve(makeTask("dynamic", "every day at 9am"))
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
	n, err := (Scheduler{Dynamic: true}).Tick(ctx, db)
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
		{"every 15 minutes from 1am to 4am America/Toronto", "2026-11-01T05:45:00Z", "2026-11-01T06:00:00Z"},
		{"every 15 minutes from 1am to 4am America/Toronto", "2026-03-08T06:45:00Z", "2026-03-08T07:00:00Z"},
		{"every Fri from 10pm to 2am", "2026-03-06T23:00:00Z", "2026-03-13T00:00:00Z"},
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
	task, err := Recurring("review", "every 5 minutes at seconds 10 and 40 every Sunday America/Toronto", Queue[int]("q"), 1, Options{})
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
	task, err := Recurring("repeat", "every Sat-Sun at 1:30am America/Toronto", Queue[int]("q"), 1, Options{})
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
	for _, s := range []string{"", "30 24-2/2 * * MON", "0 22-24/2 * * *", "0 9 -5-L/2 * *", "0 9 28-last * MON", "0 9 31 APR,MAY MON#1", "0 9 31 JAN-DEC MON", "CRON_TZ=", "TZ=UTC", "every week on Tuesday", "every Fri through Mon", "every 29th of the month", "every month on the last", "0 0 1,L * SUN", "0 9 * * MON#1,FRI#L", "0 9 L * MON-FRI&", "0 9 15 * MON#3&", "0 9 * * SUN%2,TUE%3+2", "every month on days 1, 15 and 31", "every Mon, Wed, or Sat", "every day at 5:00 and 6:00", "every 3 minutes", "* * * * *", "0 3 * * * Australia/Lord_Howe", "@every 1s"} {
		f.Add(s)
	}
	f.Add("0 9 * * MON%2 +05:45")
	f.Add("TZ=-00:30 @daily")
	f.Add("every day from the 28th to the 2nd at noon")
	f.Add("every 3M on the last at noon")
	f.Add("every 3m from minute 2")
	f.Add("every 15 minutes from 22:00 to 24:00")
	f.Add("every 2 hours from Fri to Mon at minutes 10 and 40")
	f.Add("every weekday every 15m from 9am to 5pm")
	f.Add("at 9am every 3M")
	f.Add("every day at nine am, noon or five pm")
	f.Add("every Thursday at 24:30")
	f.Add("every day at twelve fifty-nine pm")
	f.Add("every day in Japan at 9am")
	f.Add("at 9am in America/Toronto every day")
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

func TestOversizedCalendarStep(t *testing.T) {
	t.Parallel()
	for _, spec := range []string{"every 90 minutes", "every 61 seconds", "every 25 hours", "every 32 days", "every 13 months"} {
		if got, err := normalizeSchedule(spec); err == nil {
			t.Errorf("%s silently changed into %q", spec, got)
		}
	}
}

// Check every inclusive weekday range from each starting weekday. The
// reference scans calendar dates, independent of cron's field encoding.
func TestRecurringWeekdayRanges(t *testing.T) {
	t.Parallel()
	sunday := time.Date(2026, 1, 4, 9, 0, 0, 0, time.UTC)
	for first := time.Sunday; first <= time.Saturday; first++ {
		for last := time.Sunday; last <= time.Saturday; last++ {
			days := "every " + first.String() + "-" + last.String()[:3]
			open, err := Recurring("reports", days+" at 9am", Queue[int]("reports"), 1, Options{})
			check(t, err)
			from := fmt.Sprintf("every day from %s to %s at 9am", first, last)
			daily, err := Recurring("reports", from, Queue[int]("reports"), 1, Options{})
			check(t, err)
			if daily.Expression() != open.Expression() {
				t.Fatal(from, daily.Expression(), open.Expression())
			}
			window := "every 15m from 9am to 5pm"
			forward, err := Recurring("reports", days+" "+window, Queue[int]("reports"), 1, Options{})
			check(t, err)
			reverse, err := Recurring("reports", window+" "+days, Queue[int]("reports"), 1, Options{})
			check(t, err)
			if forward.Expression() != reverse.Expression() {
				t.Fatal(days, forward.Expression(), reverse.Expression())
			}
			for i := range 7 {
				after := sunday.AddDate(0, 0, i)
				for step := 1; step <= 7; step++ {
					want := after.AddDate(0, 0, step)
					day := want.Weekday()
					inside := first <= day && day <= last
					if first > last {
						inside = day >= first || day <= last
					}
					if !inside {
						continue
					}
					got, err := open.Next(after)
					if err != nil || !got.Equal(want) {
						t.Fatalf("%s after %s got %v (%v), want %s", days, after, got, err, want)
					}
					// After 16:45 the next run is the next selected day's opening.
					close := after.Add(7*time.Hour + 45*time.Minute)
					got, err = forward.Next(close)
					if err != nil || !got.Equal(want) {
						t.Fatalf("%s after %s got %v (%v), want %s", forward.Expression(), close, got, err, want)
					}
					break
				}
			}
		}
	}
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
	ordinal := func(day int) string {
		switch day {
		case 1, 21, 31:
			return strconv.Itoa(day) + "st"
		case 2, 22:
			return strconv.Itoa(day) + "nd"
		case 3, 23:
			return strconv.Itoa(day) + "rd"
		}
		return strconv.Itoa(day) + "th"
	}
	for first := 1; first <= 31; first++ {
		for last := 1; last <= 31; last++ {
			spec := "every day from the " + ordinal(first) + " to the " + ordinal(last) + " at noon"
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
		task, err := Recurring("monthly", "every month on day "+strconv.Itoa(day), Queue[int]("reports"), 1, Options{})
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

func TestRecurringMinuteOffsets(t *testing.T) {
	t.Parallel()
	hour := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for start := 0; start < 60; start++ {
		for step := 1; step <= 60; step++ {
			spec := fmt.Sprintf("every %d minutes from minute %d", step, start)
			task, err := Recurring("offset", spec, Queue[int]("q"), 1, Options{})
			check(t, err)
			// Include the rollover even when the step does not divide an hour.
			after := hour.Add(-time.Second)
			for minute := start; ; minute += step {
				if minute >= 60 {
					minute = 60 + start
				}
				got, err := task.Next(after)
				check(t, err)
				want := hour.Add(time.Duration(minute) * time.Minute)
				if !got.Equal(want) {
					t.Fatalf("%s after %v got %v want %v", spec, after, got, want)
				}
				if minute >= 60 {
					break
				}
				after = got
			}
		}
	}
}

func TestRecurringInvalidOffsets(t *testing.T) {
	t.Parallel()
	for _, spec := range []string{"every week from day 2", "every year from year 1", "every 5 minutes from second 3", "every minute from minute 60", "every hour from hour 24", "every month from month 0", "every day from day 32", "every day from day 0", "every second from second -1", "every 90 minutes starting at minute 2"} {
		if got, err := normalizeSchedule(spec); err == nil {
			t.Errorf("%s accepted as %q", spec, got)
		}
	}
}

// A single cron can express a set of clock readings exactly when swapping
// minutes between any two readings always yields another requested reading.
func TestRecurringClockLists(t *testing.T) {
	t.Parallel()
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	hours := []int{0, 1, 11}
	names := []string{"twelve", "one", "eleven"}
	minutes := []string{"o'clock", "fifteen", "thirty"}
	for mask := 1; mask < 1<<9; mask++ {
		var clocks []string
		var expected []time.Time
		closed := true
		for i := range 9 {
			if mask&(1<<i) == 0 {
				continue
			}
			clocks = append(clocks, names[i/3]+" "+minutes[i%3]+" am")
			expected = append(expected, base.Add(time.Duration(hours[i/3]*60+i%3*15)*time.Minute))
			for j := range 9 {
				if mask&(1<<j) != 0 && mask&(1<<(i/3*3+j%3)) == 0 {
					closed = false
				}
			}
		}
		spec := "every day at " + strings.Join(clocks, ", ")
		task, err := Recurring("reviews", spec, Queue[int]("store"), 1, Options{})
		if !closed {
			if err == nil {
				t.Fatalf("accepted extra runs for %q as %s", spec, task.Expression())
			}
			continue
		}
		check(t, err)
		after := base.Add(-time.Second)
		for _, want := range append(expected, expected[0].AddDate(0, 0, 1)) {
			next, err := task.Next(after)
			if err != nil || !next.Equal(want) {
				t.Fatalf("%q after %v: %v, %v, want %v", spec, after, next, err, want)
			}
			after = next
		}
	}
}

func TestRecurringClockWords(t *testing.T) {
	t.Parallel()
	for phrase, want := range map[string]string{
		"eleven fifty-nine pm":         "59 23 * * *",
		"twelve fourteen am":           "14 0 * * *",
		"one thirty-five":              "35 1 * * *",
		"oh dark thirty":               "30 0 * * *",
		"9am, nine am or nine o'clock": "0 9 * * *",
		"24:30 or midnight thirty":     "30 0 * * *",
	} {
		got, err := normalizeSchedule("every day at " + phrase)
		if err != nil || got != want {
			t.Errorf("%s: %s, %v, want %s", phrase, got, err, want)
		}
	}
	for _, phrase := range []string{"one,,two", "five or", "thirteen", "two sixty", "two thirty-zero", "five twenty-ten", "nine midnight", "noon pm", "oh pm", "24pm", "twelve am pm", "9:05, noon", "five and six thirty", "nine dark thirty", "ten thirty,", "five o'clock thirty"} {
		if got, err := normalizeSchedule("every day at " + phrase); err == nil {
			t.Errorf("accepted %q as %s", phrase, got)
		}
	}
}

// Walk a full day in twelve-hour notation. Keep the expected instant
// independent of the parser's word positions and am/pm conversion.
func TestRecurringEveryClockMinute(t *testing.T) {
	t.Parallel()
	midnight := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	hours := strings.Fields("twelve one two three four five six seven eight nine ten eleven")
	minutes := strings.Fields("zero one two three four five six seven eight nine ten eleven twelve thirteen fourteen fifteen sixteen seventeen eighteen nineteen")
	for _, tens := range []string{"twenty", "thirty", "forty", "fifty"} {
		minutes = append(minutes, tens)
		for _, unit := range minutes[1:10] {
			minutes = append(minutes, tens+"-"+unit)
		}
	}
	for i := range 1440 {
		spec := "every day at " + hours[i/60%12] + " " + minutes[i%60] + " " + []string{"am", "pm"}[i/720]
		task, err := Recurring("daily", spec, Queue[int]("reviews"), 1, Options{})
		check(t, err)
		got, err := task.Next(midnight.Add(-time.Second))
		want := midnight.Add(time.Duration(i) * time.Minute)
		if err != nil || !got.Equal(want) {
			t.Fatalf("%q: got %v, %v, want %v", spec, got, err, want)
		}
	}
}
