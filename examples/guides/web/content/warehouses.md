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

Two workers can count different warehouses at once. They should still take turns on the same physical printer. Give every queue that uses it a common concurrency group and key the limit by printer ID. Use a limit of one. A limit on each worker separately would allow two simultaneous prints.

[Inventory's printer policy](https://github.com/mbriggs/grail/blob/main/examples/sqlite/README.md#limit-work-per-printer) distinguishes waiting from discarding redundant work. If the printer accepted a label but the worker lost its reply, check the printer before [retrying the job](/guides/recovery). Serial execution cannot tell you whether a label came out.
