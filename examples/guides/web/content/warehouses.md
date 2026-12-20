# Run stock checks across warehouses

A second warehouse needs a daily stock count and a queue of replacement labels. Decide what should happen when two people edit a placement, a printer stalls or a worker restarts.

## Give the aisle a home {#placement}

A mug sits in aisle 3 in one warehouse and aisle 7 in another. Store the aisle on a placement with a unique key for the product and warehouse together. The shop's single product count cannot tell a picker how many mugs are in each building. Decide whether the placement also owns a quantity before splitting the stock.

For a spreadsheet import, use the warehouse as the write scope and update only the columns the importer owns. The [inventory import](https://github.com/mbriggs/grail/blob/main/examples/sqlite/README.md#import-warehouse-aisles) uses a named conflict target. Running it twice preserves the placement IDs. Missing spreadsheet rows leave existing placements alone. A bad product on the final page rolls back the entire import.

Editing several placements in a form raises a different question. Does a missing row mean deletion, or did the browser omit it? Inventory uses [explicit nested edits](https://github.com/mbriggs/grail/blob/main/examples/sqlite/README.md#edit-stock-and-warehouse-aisles-together). The application decides what deletion means and checks the owner of every row before saving.

## Schedule a count {#schedule}

The north warehouse opens at 09:00 in Toronto, even on the Sunday when the clocks change. A scheduler puts a count on the queue at opening time. A worker picks it up. Starting another worker won’t help if the scheduler has stopped.

After [installing the job tables](/guides/restocks#install) in the SQLite shop, save this as `domain/opening_test.go`. Preview the next opening before you install the schedule.

```go
package domain

import (
	"testing"
	"time"

	"example.com/shop/db"
	"github.com/mbriggs/grail/job/sqlite"
	"github.com/mbriggs/grail/testdb"
	_ "modernc.org/sqlite"
)

func TestOpeningCount(t *testing.T) {
	const counts sqlitejob.Queue[string] = "stock.counts"
	task, err := sqlitejob.Recurring("north.opening", "CRON_TZ=America/Toronto 0 9 * * *",
		counts, "north", sqlitejob.Options{})
	if err != nil {
		t.Fatal(err)
	}
	saturday := time.Date(2025, time.March, 8, 14, 0, 0, 0, time.UTC)
	sunday, err := task.Next(saturday)
	if err != nil || !sunday.Equal(saturday.Add(23*time.Hour)) {
		t.Fatalf("next opening = %v, error = %v", sunday, err)
	}

	ctx := t.Context()
	db := testdb.SQLite(t, database.Migrations)
	scheduler := sqlitejob.Scheduler{Static: []sqlitejob.Task{task}}
	if err := scheduler.Sync(ctx, db); err != nil {
		t.Fatal(err)
	}
	tasks, err := sqlitejob.RecurringTasks(ctx, db)
	if err != nil || len(tasks) != 1 || tasks[0].Key != "north.opening" || tasks[0].LastRun != nil {
		t.Fatalf("schedule = %v, error = %v", tasks, err)
	}
}
```

```bash
go test -count=1 -v ./domain -run '^TestOpeningCount$'
```

Saturday’s opening is 14:00 UTC. Sunday’s is 13:00 UTC, [23 hours later](/guides/calendar#clock). Try `0 14 * * *` instead. That schedule stays at 14:00 UTC and misses Sunday’s opening by an hour. Restore the Toronto schedule.

`Sync` installs the list in the test database. It leaves `LastRun` empty because nothing has gone on the queue yet. In the [running scheduler](https://github.com/mbriggs/grail/blob/main/examples/sqlite/README.md#schedule-recurring-work), every replica must supply the same complete list. Keep the task key `north.opening` stable across restarts.

## Recover after a weekend offline {#downtime}

Friday’s count ran. The scheduler stopped before Saturday’s opening and came back on Monday at 10:00. Three openings have passed. How many counts should the team do?

One count tells you what’s on the shelves now. Leave `CatchUp` at its default. The first tick queues one count and sets the next opening to Tuesday at 09:00.

A daily sales report can use the ledger to reconstruct each missed day. For those reports, set `CatchUp: true` on the scheduler. It advances one opening per tick. The task still sends the same arguments each time. To give the worker a date, read [CurrentOccurrence](https://pkg.go.dev/github.com/mbriggs/grail/job#CurrentOccurrence) in a [scheduled enqueue hook](https://pkg.go.dev/github.com/mbriggs/grail/job/sqlite#Scheduled) and include the scheduled time in the job.

Check the last completed count in the warehouse records. `LastRun` tells you which scheduled time made it onto the queue, even if the worker later failed. PostgreSQL uses the same [scheduling rules](https://github.com/mbriggs/grail/blob/main/job/README.md#scheduling-a-backlog).

## Resume a shelf at a time {#resume}

A single transaction across a large building can block other writers. If completed shelves can become visible independently, commit one page at a time. Order by a stable, unique key and save the last completed key alongside the results. Decide how to handle items added during the count. A cursor alone gives no snapshot of yesterday's inventory.

The [SQLite continuation](https://github.com/mbriggs/grail/blob/main/examples/sqlite/README.md#resume-a-job) pauses after each page. A failure before commit leaves both progress and results unchanged. Preserve step names and cursor types while work is outstanding. Check the [resume budget](https://github.com/mbriggs/grail/blob/main/job/README.md#resumable-jobs) before choosing a page size.

## Share a printer {#printers}

The north printer has a count sheet waiting. Can a label worker print a mug label there? Can it print a tray label in the south warehouse?

Give the two queues a common `Group` and use the printer ID as the `Key`. The default limit is one job per key. A job reserves its place when it becomes ready, even before a worker picks it up.

Save this as `domain/printer_test.go` in the same shop. Each poll gives one worker a turn. The handler records what the printers would receive.

```go
package domain

import (
	"context"
	"slices"
	"testing"

	"example.com/shop/db"
	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/job/sqlite"
	"github.com/mbriggs/grail/testdb"
	_ "modernc.org/sqlite"
)

func TestPrinterOrder(t *testing.T) {
	ctx := t.Context()
	db := testdb.SQLite(t, database.Migrations)
	const counts sqlitejob.Queue[string] = "stock.counts"
	const labels sqlitejob.Queue[string] = "stock.labels"
	submit := func(q sqlitejob.Queue[string], printer, page string) {
		t.Helper()
		limit := job.Concurrency{Group: "printers", Key: printer}
		if err := q.EnqueueWith(ctx, db, page, sqlitejob.Options{Concurrency: limit}); err != nil {
			t.Fatal(err)
		}
	}
	submit(counts, "north", "Count sheet")
	submit(labels, "north", "Mug label")
	submit(labels, "south", "Tray label")

	var printed []string
	send := func(_ context.Context, _ int64, page string) error {
		printed = append(printed, page)
		return nil
	}
	check := func(poll job.Poll, wantWork bool) {
		t.Helper()
		if worked, err := poll(ctx); err != nil || worked != wantWork {
			t.Fatalf("worked = %v, want %v, error = %v", worked, wantWork, err)
		}
	}
	nextLabel, err := labels.Handle(send).Poll(db)
	if err != nil {
		t.Fatal(err)
	}
	nextCount, err := counts.Handle(send).Poll(db)
	if err != nil {
		t.Fatal(err)
	}
	check(nextLabel, true)  // South can print.
	check(nextLabel, false) // North is reserved.
	check(nextCount, true)
	check(nextLabel, true)
	if !slices.Equal(printed, []string{"Tray label", "Count sheet", "Mug label"}) {
		t.Fatal(printed)
	}
}
```

```bash
go test -count=1 -v ./domain -run '^TestPrinterOrder$'
```

Remove `Group: "printers",` and run the test again. The second label poll now finds work. Each queue has its own limit, so both can use the north printer at once. Restore the group before continuing.

[Inventory's printer policy](https://github.com/mbriggs/grail/blob/main/examples/sqlite/README.md#limit-work-per-printer) distinguishes waiting from discarding redundant work. If the printer accepted a label but the worker lost its reply, check the printer before [retrying the job](/guides/recovery). Serial execution cannot tell you whether a label came out.
