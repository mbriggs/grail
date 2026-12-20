# Run stock checks across warehouses

A second warehouse needs a daily stock count and a queue of replacement labels. Decide what should happen when two people edit a placement, a printer stalls or a worker restarts.

## Give the aisle a home {#placement}

A mug sits in aisle 3 in one warehouse and aisle 7 in another. Store the aisle on a placement with a unique key for the product and warehouse together. The shop's single product count cannot tell a picker how many mugs are in each building. Decide whether the placement also owns a quantity before splitting the stock.

For a spreadsheet import, use the warehouse as the write scope and update only the columns the importer owns. The [inventory import](https://github.com/mbriggs/grail/blob/main/examples/sqlite/README.md#import-warehouse-aisles) uses a named conflict target. Running it twice preserves the placement IDs. Missing spreadsheet rows leave existing placements alone. A bad product on the final page rolls back the entire import.

Editing several placements in a form raises a different question. Does a missing row mean deletion, or did the browser omit it? Inventory uses [explicit nested edits](https://github.com/mbriggs/grail/blob/main/examples/sqlite/README.md#edit-stock-and-warehouse-aisles-together). The application decides what deletion means and checks the owner of every row before saving.

## Schedule a count {#schedule}

Choose a stable task name per warehouse. Set a local time and zone if the shift always starts at nine. Compare [the two ways to measure a day](/guides/calendar) before using a fixed interval.

A scheduler enqueues each occurrence. A worker runs the count. Starting another worker cannot fix a stopped scheduler. In the [SQLite schedule](https://github.com/mbriggs/grail/blob/main/examples/sqlite/README.md#schedule-recurring-work), replicas share the same static list. Each tick attempts one due occurrence per task. After downtime, decide whether older counts are still useful before processing the backlog.

For PostgreSQL, see [recurring tasks](https://github.com/mbriggs/grail/blob/main/job/README.md#recurring-tasks) and [supervision](https://github.com/mbriggs/grail/blob/main/job/README.md#supervising-workers-and-schedulers). Monitor the time of the last completed count as well as process health.

## Resume a shelf at a time {#resume}

A single transaction across a large building can block other writers. If completed shelves can become visible independently, commit one page at a time. Order by a stable, unique key and save the last completed key alongside the results. Decide how to handle items added during the count. A cursor alone gives no snapshot of yesterday's inventory.

The [SQLite continuation](https://github.com/mbriggs/grail/blob/main/examples/sqlite/README.md#resume-a-job) pauses after each page. A failure before commit leaves both progress and results unchanged. Preserve step names and cursor types while work is outstanding. Check the [resume budget](https://github.com/mbriggs/grail/blob/main/job/README.md#resumable-jobs) before choosing a page size.

## Share a printer {#printers}

The north printer has a count sheet waiting. Can a label worker print a mug label there? Can it print a tray label in the south warehouse?

Give the two queues a common `Group` and use the printer ID as the `Key`. The default limit is one job per key. A job reserves its place when it becomes ready, even before a worker picks it up.

After [installing the job tables](/guides/restocks#install) in the SQLite shop, save this as `domain/printer_test.go`. Each poll gives one worker a turn. The handler records what the printers would receive.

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
	nextLabel := labels.Poll(db, send)
	check(nextLabel, true)  // South can print.
	check(nextLabel, false) // North is reserved.
	check(counts.Poll(db, send), true)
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
