# Dates and time zones

Store a moment once, and show it in the right zone.

The examples use events that start at a certain time and belong to a certain day.

## Choose what to store {#store}

```bash
grail generate scaffold Event name:string starts_at:datetime on_day:date
grail db:migrate
```

| You have | Use | For example |
| --- | --- | --- |
| A moment, the same for everybody | `:datetime` | When a comment was written |
| A day on the calendar | `:date` | A birthday |
| A local time in the future | `:datetime`, and the name of its zone in a `:string` | A concert next year |

Both arrive in Go as a `time.Time`. Moments come back in UTC, whatever zone you saved them with. A date has no zone, so don’t convert it. In another zone it can turn into the day before.

The last row matters when a country changes its clocks. The concert still starts at eight, but that’s a different moment now. With the name of the zone you can work it out again.

## Show a time {#show}

If all your readers live in one place, name its zone once. Save this as `domain/zone.go`.

```go
package domain

import (
	"time"
	_ "time/tzdata" // The server may not have a list of zones.

	"github.com/mbriggs/grail/calendar"
)

// Zone is where the events take place.
var Zone = zone("America/Toronto")

func zone(name string) *time.Location {
	location, err := calendar.LoadLocation(name)
	if err != nil {
		panic(err)
	}
	return location
}

// Local is when the event starts, on the clocks there.
func (e Event) Local() time.Time { return e.StartsAt.In(Zone) }
```

Use a name like `America/Toronto`, not an offset like `-05:00`. Only the name knows about summer time.

`TimeTag` writes the time for people, and the exact moment for programs. You describe the format with Go’s [example time](https://pkg.go.dev/time#Layout), which is 15:04 on Monday, January 2, 2006.

```grail
<p>{{ TimeTag(data.Local(), format: "Monday, January 2 at 15:04 MST") }}</p>
<p>{{ data.OnDay.Format("January 2, 2006") }}</p>
<p>{{ RelativeTimeInWords(data.StartsAt) }}</p>
```

The last one gives “in 3 days” or “2 hours ago”, and doesn’t need a zone. `TimeAgoInWords` leaves out the “ago”. If you [cache the page](/guides/caching), such words grow old with it.

## Ask for a time {#ask}

`f.DateField` and `f.DatetimeLocalField` show the browser’s own pickers, and `f.Rows()` uses them for these columns. A browser sends the time without a zone, and Grail reads it as UTC. That’s why the generated label says so. To let people type their local time, convert it both ways. Add this to `domain/zone.go`.

```go
// Clock is what a form shows for a moment: the time in Zone, marked as UTC.
func Clock(at time.Time) time.Time {
	at = at.In(Zone)
	return time.Date(at.Year(), at.Month(), at.Day(), at.Hour(), at.Minute(), at.Second(), 0, time.UTC)
}

// Moment is the other way round.
func Moment(clock time.Time) time.Time {
	return time.Date(clock.Year(), clock.Month(), clock.Day(), clock.Hour(), clock.Minute(), clock.Second(), 0, Zone)
}
```

Take the time from the form in `domain/event/input.go`, in `apply`, and change the label.

```go
row.StartsAt = domain.Moment(in.StartsAt)
```

The edit form gets its event from a method of the controller. Give it one of its own.

```go
var eventForms = web.FormPages("events", (*EventsController).editable, eventFields)

func (c *EventsController) editable(ctx context.Context, id int64) (domain.Event, error) {
	event, err := c.find(ctx, id)
	event.StartsAt = domain.Clock(event.StartsAt)
	return event, err
}
```

Twice a year this can’t be exact. When the clocks go forward, 2:30 doesn’t exist, and Go picks a time next to it. When they go back, 1:30 happens twice, and the form can’t say which one. If that matters, check the time in `Validate` and ask.

## Give each reader their own zone {#readers}

Add a `time_zone:string` column to users, and let them choose one in their settings. Check it with `calendar.LoadLocation` before you save it. Then pass the location to functions like `Local` instead of using `Zone`.

For a page that’s the same for everybody, such as a cached one, leave it to the browser. `TimeTag` already writes the exact moment into the `datetime` attribute, so a few lines of [JavaScript](/guides/assets#stimulus) can replace the text.

## Calculate with dates {#calculate}

A day isn’t always 24 hours long. Use Go’s `time.Duration` for an amount of time, and [calendar.Duration](https://pkg.go.dev/github.com/mbriggs/grail/calendar#Duration) for steps on the calendar.

| From Saturday, November 1, 2025, 9:00 in Toronto | Result |
| --- | --- |
| `start.Add(24 * time.Hour)` | Sunday, 8:00 |
| `calendar.Days(1).Since(start)` | Sunday, 9:00 |
| `calendar.Months(1).Since(start)` | December 1, 9:00 |

`Since` goes forward from the time you give it, and `Ago` goes back. Both use the zone of that time, so convert it first. A month after January 31 is the last day of February.

Steps can be combined, and they’re taken in order.

```go
reminder, err := calendar.Weeks(1).Add(calendar.Hours(2)).Ago(event.Local())
```

## Find a day’s records {#day}

What happened “today” depends on the zone. Get the two ends of the day and compare with both.

```go
func EventsOn(year int, month time.Month, day int) record.Collection[Event] {
	from := calendar.StartOfDay(year, month, day, Zone)
	until := calendar.StartOfDay(year, month, day+1, Zone)
	return Events.Where(Events.StartsAt.Gte(from), Events.StartsAt.Lt(until))
}
```

Leave out the second end with `Lt`, since it belongs to the next day. Don’t add 24 hours to the first one. `MonthBounds`, `QuarterBounds`, `YearBounds` and `WeekBounds` give you both ends of longer periods. For a week, you say which day it starts on.

`date(starts_at)` in SQL counts days in UTC, so an evening in Toronto lands on the next day. If a report groups by day, ask for each day’s bounds as above.

## Do something at a time {#jobs}

A job takes the moment in its options.

```go
return ReminderQueue.EnqueueWith(ctx, tx, ReminderArgs{EventID: event.ID}, job.Options{At: reminder})
```

If the event moves, this job still runs at the old time. So let it look up the event, and stop if it’s not due. For something that repeats, [a recurring job](/guides/jobs#schedule) takes a zone along with its times.

A `time.Time` in a job’s arguments keeps the moment but loses the name of its zone. If the job has to calculate further, use `calendar.ZonedTime`.

## Test it {#test}

Code that calls `time.Now` gives another answer tomorrow. Pass the time in, and try the days when the clocks change.

```go
func TestDayWithSummerTime(t *testing.T) {
	ctx, db := t.Context(), testapp.Records(t)
	e := domain.Events
	// The clocks go back on November 2, so this day has 25 hours.
	late := time.Date(2025, time.November, 2, 23, 30, 0, 0, domain.Zone)
	if _, err := e.Create(ctx, db, e.Name.Set("Concert"), e.StartsAt.Set(late), e.OnDay.Set(late)); err != nil {
		t.Fatal(err)
	}
	for day, want := range map[int]int64{1: 0, 2: 1, 3: 0} {
		if n, err := domain.EventsOn(2025, time.November, day).Count(ctx, db); err != nil || n != want {
			t.Errorf("November %d has %d events, want %d, %v", day, n, want, err)
		}
	}
}
```

Your computer’s own zone can hide a mistake. Run the tests in another one too.

```bash
TZ=Asia/Tokyo go test -count=1 ./domain
```
