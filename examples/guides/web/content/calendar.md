# Schedule a review for tomorrow

A Toronto buyer asks for a reminder tomorrow at the same local time. A supplier asks you to wait exactly 24 hours. Sometimes those requests are an hour apart.

## Choose the clock {#clock}

Start with the [SQLite shop](/guides/getting-started). Save this test in `domain/calendar_test.go`. The weekend the clocks go back, a buyer who opens the shop at 09:00 on Saturday expects the reminder at 09:00 on Sunday.

```go
package domain

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/mbriggs/grail/calendar"
)

func TestReviewTime(t *testing.T) {
	zone, err := time.LoadLocation("America/Toronto")
	if err != nil {
		t.Fatal(err)
	}
	open := time.Date(2025, time.November, 1, 9, 0, 0, 0, zone)
	review, err := calendar.Days(1).Since(open)
	if err != nil {
		t.Fatal(err)
	}
	supplier := open.Add(24 * time.Hour)
	if review.Hour() != 9 || supplier.Hour() != 8 || review.Sub(open) != 25*time.Hour {
		t.Fatalf("buyer %v, supplier %v", review, supplier)
	}

	data, err := json.Marshal(calendar.ZonedTime{Time: review})
	if err != nil {
		t.Fatal(err)
	}
	var reminder calendar.ZonedTime
	if err := json.Unmarshal(data, &reminder); err != nil {
		t.Fatal(err)
	}
	if !reminder.Equal(review) || reminder.Location().String() != "America/Toronto" {
		t.Fatalf("restored %v", reminder)
	}
}
```

```bash
go test -count=1 -v ./domain -run '^TestReviewTime$'
```

The buyer waits 25 hours. The supplier's timer expires at 08:00. In spring the local day can be shorter. Use the buyer's named location even on a server configured to run in UTC. A fixed offset cannot tell you when the clocks will change.

## Pass the time to a worker {#worker}

For a [restock review](/guides/restocks), use the calculated `review` as the final argument to `Restocks.EnqueueAt` in place of the immediate enqueue. The queue needs an instant. The worker can start once that instant arrives and the queue dispatches the job.

If the worker also needs to calculate the **next** local reminder, carry the zone in its arguments. The second half of the test shows how `calendar.ZonedTime` preserves the name through JSON. An ordinary JSON timestamp only gives you the offset at that instant. Install time zone data on each host or import `time/tzdata` in the executable to embed it.

## Count a week's sales {#week}

When the buyer asks for the previous week's figures, use local dates to choose the boundaries. Add this second test to the same file. The shop starts its trading week on Monday.

```go
func TestTradingWeek(t *testing.T) {
	zone, err := time.LoadLocation("America/Toronto")
	if err != nil {
		t.Fatal(err)
	}
	start, end, err := calendar.WeekBounds(2025, time.November, 2, time.Monday, zone)
	if err != nil {
		t.Fatal(err)
	}
	if start.Format(time.DateOnly) != "2025-10-27" ||
		end.Format(time.DateOnly) != "2025-11-03" ||
		end.Sub(start) != 169*time.Hour {
		t.Fatalf("week from %v to %v", start, end)
	}
}
```

```bash
go test -count=1 -v ./domain -run '^TestTradingWeek$'
```

Include sales at or after `start` and strictly before `end`. A sale exactly at midnight on November 3 belongs to the following week. Multiplying seven by 24 hours would lose the last hour of Sunday.
