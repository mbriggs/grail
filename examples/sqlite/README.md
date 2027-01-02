# SQLite inventory

This [module](go.mod) generates its [inventory package](inventory/records.gen.go) from a SQLite file using `modernc.org/sqlite`. The app embeds its [migrations](db/migrate) and checks for pending changes when it opens the file. It needs no PostgreSQL server or `DATABASE_URL`.

## Generate and test

From this directory, create a disposable database, generate records and check for drift.

```sh
db=$(mktemp)
go run ../../cmd/grail db:migrate --sqlite "$db"
go run ../../cmd/grail db:check --sqlite "$db"
go run ../../cmd/grail db:inspect --sqlite "$db"
go run ../../cmd/grail db:generate --sqlite "$db"
go run ../../cmd/grail db:generate --sqlite "$db" --check
go test -race -count=1 ./...
```

From the repository root, run `go test ./examples/sqlite/...`. The tests compare the checked-in source against the embedded driver's catalog, including the exact order of scan destinations.

## Use the generated API

```go
p := inventory.Products
mugs, err := p.Where(p.Name.Glob("Mug*")).Order(p.Name.Asc()).All(ctx, db)
```

The photo workflows use [checked SQL](inventory/queries.sql) for operations
that span two kinds of attachment. For example, `inventory.GallerySources`
loads the metadata for a slice of signed and verified references in one
database snapshot. `inventory.PhotoAttached(ctx, tx, key)` checks both
tables while the disk sweep holds the writer lock. Regenerate after editing
the SQL alongside the table definitions.

[Open](products.go) migrates the inventory file and returns a [SQLite pool](../../record/sqlite/db.go). Pass it directly to finders, writes and relations as a `record.DB`. Inside a transaction, pass the callback’s `record.Tx` to every participating operation. Close the pool when the application stops.

Grail configures foreign keys, WAL, a five-second busy timeout and immediate writes on each connection. Each pool starts with a one-connection limit.

Pass [ProductInput.Update](inventory/product.go) a clean product loaded from
the database. Put the proposed name and count in ProductInput. This keeps
the original count available for stock notifications. The operation rejects
drafts, untracked values and rows with pending edits. Generated Save matches
the original key and lock version even if a caller changes either public field.
A successful change increments the version. Stale writes return `record.ErrStale`.
Keep the row's original version when editing from a [printer snapshot](snapshot_test.go).
Re-reading the current row before applying an old edit loses that protection.

[File tests](products_test.go) exercise two independent handles, stale writes, rollback and reopening. [Catalog tests](catalog_test.go) also exercise STRICT tables, WITHOUT ROWID, generated columns, ordered composite keys, partial expression indexes, views and schema drift.

[Find or create](https://github.com/mbriggs/grail/blob/1e16ea5d/docs/archive/AREL.md#find-or-create) uses SQLite conflict handling. The [lookup tests](lookup_test.go) cover concurrent category creation on separate connections and placement lookups by a composite warehouse key.

## Edit one warehouse slot

For a single product, open the slot in an authorized warehouse. The
suggested aisle applies only when the warehouse has no placement yet.

```go
row, err := warehouse.PlacementFor(ctx, db, product.ID, suggested)
if err != nil {
    return err
}
// After the operator accepts an aisle, save through the same owner.
row.Aisle = chosen
saved, err := inventory.Warehouses.Placements.For(warehouse).Save(ctx, db, row)
```

[PlacementFor](inventory/placement.go) runs one read. A new draft
doesn't reserve the slot. If another operator inserts first, the unique
index rejects the later insert. Reload the slot for review before retrying.
Existing placements have no lock version. For a full product edit, keep
the locations form's single warehouse join and its stale input checks.

### Signed warehouse and product selectors

[PlacementLinks](placement_links.go) lets an operator choose a warehouse
and product independently. Construct the links once with
`NewPlacementLinks(previousKey, activeKey)`. Give the picker loaded rows
and a deadline. The generated Original values supply the keys even after
a form edits the public fields.

```go
ids, err := links.Sign(warehouse, product, time.Now().Add(time.Hour))
if err != nil {
    return err
}
```

When the operator opens a slot, build both scopes from the current
operator's permissions. For example, a regional produce manager might use
the following scopes inside a read transaction.

```go
warehouses := inventory.Warehouses
products := inventory.Products
row, refresh, err := links.Open(ctx, tx, ids,
    warehouses.Where(warehouses.Region.Eq(region)),
    products.Where(products.CategoryID.Eq(categoryID)))
```

An invalid selector returns `signed.ErrInvalid`. A deleted or excluded
selection returns `sql.ErrNoRows`. A missing placement opens a draft.
Refresh the two selectors after a successful fallback key match.
Check permissions again in the write transaction. Use a single signed
pair instead if the operator may choose only specific combinations.
These selectors do not bind a revision or prevent replay.

## Load related records

The [second migration](db/migrate/002_add_inventory_associations.sql) gives products an optional category and places them in warehouses identified by region and code. A category can itself have a parent. [grail.json](grail.json) opts into the two directions through placements. Only the product side allows link writes.

```go
p, w := inventory.Products, inventory.Warehouses
warehouses := p.WarehousesThroughPlacements.
    WhereThrough(inventory.Placements.Aisle.Eq("7")).
    Order(w.Region.Asc(), w.Code.Asc())
products, err := p.Order(p.ID.Asc()).Preload(
    p.Category.Preload(inventory.Categories.Parent),
    warehouses,
).All(ctx, db)
```

To see all warehouses reached from each category, nest the existing
two-step path under products. This loads the inventory in three queries
for a small page. The products retain their individual destinations.

```go
c := inventory.Categories
path := p.WarehousesThroughPlacements.Order(w.Region.Asc(), w.Code.Asc())
items := c.Products.Order(p.ID.Asc()).Preload(path)
categories, err := c.Order(c.ID.Asc()).Preload(items).All(ctx, db)
```

Two products in Tea can share a warehouse. Calling `Distinct` on the
inner path still yields that warehouse once per product. For just the
unique destinations of one category, [the delivery report query](associations_test.go)
joins the path to the category's products and selects distinct region
and code pairs in a single statement.

For an existing slice, call `record.Preload(ctx, db, products, p.Placements)` from `github.com/mbriggs/grail/record`. Loading placements attaches each placement's Product pointer. Use `First` and `For` to keep the same root address. Use a transaction for a consistent snapshot across queries.

```go
link, err := p.WarehousesThroughPlacements.CreateLink(
    ctx, tx, product, warehouse, inventory.Placements.Aisle.Set("7"),
)
```

The [association tests](associations_test.go) cover filtered and nested loading, collations, the 900-value batch budget, and safe deletion after dropping the unique index. Reverse queries and link deletes resolve the referenced parent and use its comparison rules. Matching declared affinities are still recommended because SQLite can coerce values on insert. Regenerate records after upgrading so reverse paths include parent metadata. For rollback past the second migration, use `--dump=false` until the through declarations and schema agree again.

## Import warehouse aisles

[AssignAisles](aisles.go) takes a warehouse and a map from product IDs to aisles. The [creation scope](https://github.com/mbriggs/grail/blob/1e16ea5d/docs/archive/AREL.md#creation-attributes-from-a-scope) `Warehouses.Placements.For(warehouse)` supplies both region and warehouse_code for every row. The generated store resolves the [named index](https://github.com/mbriggs/grail/blob/1e16ea5d/docs/archive/AREL.md#named-conflict-targets) `product_at_warehouse`. Existing placements keep their IDs and stored region spelling under the NOCASE key. Only the aisle changes. New placements are inserted and unlisted products keep their existing assignments. The import uses Placements.BuildUpsert and record.Exec to write up to 449 products per statement (two warehouse parameters and two per product) inside one transaction without fetching the placements. Each page must affect one row per product, including unchanged assignments on replay. The [bulk tests](bulk_test.go) verify rollback across pages for a missing product or a trigger silently skipping an insert or update. If a placement moved to another warehouse, importing that product creates a separate placement here and leaves the moved one alone.

## Live stock displays

[UpdateStock](stock.go) writes a product edit and a retained stock notification in one SQLite transaction. The generated `Products.Diff` compares the loaded and returned rows. A name-only edit advances the lock version without publishing a stock notification. A stale edit or failed broadcast rolls back the transaction. Use `stock.Update(ctx, db, product, count)` on a pool or pass the enclosing transaction in place of `db`. A failed publication rolls back its savepoint so the caller can continue. A later outer rollback discards both the successful edit and its notification.

For a relative change use `stock.Adjust(ctx, db, productID, delta)`. A sale supplies a negative delta and a shipment supplies a positive one. The [adjustment test](counters_test.go) checks the resulting counts, stale form rejection and rollback when broadcasting fails. The database enforces stock bounds. Zero is rejected by the application.

Set `Stock.OnChange` to refresh an in-process display synchronously after commit. This [transaction callback](https://github.com/mbriggs/grail/blob/1e16ea5d/docs/archive/ACTIVE_RECORD.md#transaction-callbacks) can read the saved stock through the same single-connection pool. It runs once for a changed count and never on a stale edit, failed broadcast or unchanged count. Use the retained feed for recovery across restarts.

The [two-store test](stock_test.go) uses [AfterAllTransactionsCommit](../../record/) to refresh one display after separate inventory files both commit. If only one succeeds, its change persists and the combined refresh is skipped.

Create one `StockFeed(db)` per process and call `feed.Subscribe(ctx, StockTopic)` for each display. Subscribe before loading the initial inventory and ignore revisions already rendered. Each Next returns a JSON `StockChange` and a stream position. Save the position after applying the change and pass it to `feed.Resume` to reconnect. Close subscriptions when displays disconnect. The [two-display test](stock_test.go) uses a second database handle and verifies rollback on publication failure.

For a live Action Cable display, return `actioncable.Forward[json.RawMessage](ctx, feed, StockTopic, checkAccess)` from the subscription. The [channel test](stock_test.go) revokes access between two stock updates. Refresh inventory after confirmation and on reconnect because the channel starts at the current position.

For [encrypted retained messages](../../cable/README.md#encrypted-retained-messages), construct `stock := Stock{Encryption: &config}` and use `stock.Feed(db)` and `stock.Update(ctx, db, product, count)` together. The standalone helpers use plaintext. The [encrypted replay test](stock_test.go) reads across a key rotation, then verifies that a failed encryption rolls back the stock edit. Encryption covers the notification payload only. Inventory rows remain readable in the same file.

The application owns retention. Use [bounded trimming](../../cable/README.md#batching-and-retention) to keep the log within budget and reload inventory after a gap.

## Queue a label after a stock edit

The [staff editor](locations.go) binds the permitted count and checks the
product version. [Stock.publish](stock.go) constructs a `StockChange` from
the saved product inside that transaction. A printer retry gets the same
product ID, count and revision even if stock has changed again. Keep
request fields such as CSRF tokens and credentials out of job arguments.
The [retry test](label_parameters_test.go) checks the stored JSON as
well as both deliveries.

Install the queue in an existing SQLite application with
`grail generate install --sqlite job` and `grail db:migrate --sqlite FILE`.
Repeat both commands for an existing installation to add
[queue pauses](db/migrate/20261215232014_pause_sqlite_jobs.job.sql),
[batched clearing](db/migrate/20261215232507_clear_sqlite_jobs.job.sql) and
[priority](db/migrate/20261215232925_prioritize_sqlite_jobs.job.sql).
Upgrade all workers before relying on pauses. Older workers ignore them.
Upgrade before submitting priority jobs too. Existing jobs start at zero.
Rollback refuses to erase nonzero priorities. Finish any batched clears
before a schema downgrade. Resume all paused queues before
rolling back the pause table. Dropping the original queue table also
requires an empty queue, including scheduled and failed jobs.

Apply the [submission migration](db/migrate/20261216021711_stamp_sqlite_jobs.job.sql)
before starting updated workers. Read `job.Current(ctx)` in a handler
for the [submission and due times](../../job/README.md#submission-times-and-priority).
A promoted label keeps its original schedule even if another printer
held the same concurrency key. Older jobs can have unknown times.

The [environment migration](db/migrate/20261216022434_scope_sqlite_jobs.job.sql)
lets a label carry the editor’s [locale and time zone](../../job/README.md#locale-and-time-zone)
and [request ID](../../job/README.md#request-correlation). Pass the scoped
context to `Labels.Enqueue` and read `job.CurrentEnvironment(ctx)` in
the printer. Pass that context to a child job to keep those settings.

The [shop](stock.go) declares one queue for the producer and consumer.
Use the same `record.DB` for the worker and queue calls below.

```go
const Labels job.Queue[StockChange] = "inventory.labels"

// Inside the transaction that updates stock
if err := Labels.Enqueue(ctx, tx, change); err != nil {
    return err
}

// In a worker process
poll, err := Labels.Handle(printLabel).Poll(db)
if err != nil {
    return err
}
worker := job.Worker{Queues: []job.Poll{poll}}
return (job.Supervisor{}).Run(ctx, db, worker.Process("labels"))
```

For a dedicated Unix printer command, use
`(job.ExecSupervisor{}).Run(ctx, db, worker.Process("labels"))`.
Open the same shop file on every invocation and exit when the call
returns. Each worker gets a distinct PID. A replacement can print a
label again if the previous process stopped after printing and before
acknowledgement. Deduplicate by job ID at the printer. See
[separate worker processes](../../job/README.md#separate-worker-processes).

With the [registration](db/migrate/20261216030000_register_sqlite_jobs.job.sql)
and [dispatcher](db/migrate/20261216031000_describe_sqlite_jobs.job.sql)
migrations installed, set `GRAIL_SQLITE_PATH` to the shop file and run
`grail jobs:processes` during printing. Heartbeats continue while a
stopping printer finishes its current job. After a crash,
`grail jobs:prune-processes` removes expired registrations. The job
becomes eligible when its own lease expires. Use `worker.Run(ctx)`
to poll without registering.

Set `stock := Stock{LabelAt: &due}` to schedule printing on each
change. Nil disables printing. Zero time means immediate. The shop uses
`Labels.EnqueueWith(ctx, tx, change, job.Options{At: due})` alongside the edit and broadcast.
A second connection cannot see the job until commit. [A rejected label](queue_test.go)
rolls both earlier writes back even when the caller commits the outer transaction.

The printer receives `(ctx context.Context, id int64, change StockChange)`
and returns an error. Use the stable job ID to deduplicate sends. To
override retries only on this consumer, call `runner.Handle(printLabel).Poll(db)`
with `runner := job.Runner[StockChange]{Queue: Labels, Attempts: 3, Wait: time.Minute}`.
Use `worker.Drain(ctx)` to process available work until idle or the first error.

Use `Labels.EnqueueWith(ctx, tx, change, job.Options{Priority: -5})`
for urgent work. Set `At` in the same options for delayed printing.
Lower numbers run first among due jobs on that queue. Equal priorities
use ascending job ID. Retries retain both priority and ID. An ongoing
stream of urgent work can starve ordinary jobs.

An atomic `UPDATE … RETURNING` takes the first eligible job on one queue
and assigns a random token and a one-minute lease. SQLite serializes writers.
Use `Handle` for an external printer. It releases the writer before processing
and can print twice after a crash. For a short database effect,
`Labels.HandleTx(recordLabel).Poll(db)` passes a transaction to
`recordLabel(ctx, tx, id, change)`. It checks ownership after acquiring
the writer, then commits the label and the job deletion together. The
handler must finish within the renewed lease. Expiry rolls both writes back.

Run `go test -race -run 'TestStockJob|TestLabelWorker' .` here.
A subprocess exits after a durable claim. The test moves the deadline
into the past and checks redelivery. The [lease test](../../job/lease_sqlite_test.go)
races independent connections for the same row. The shutdown
test uses `job.Worker` to finish, release or park a label depending on
how the handler responds to cancellation.

By default a malformed label parks on the first attempt. The worker reports the
decode failure once with the queue, job ID and attempt, then immediately
runs the next ready job. The printer never receives malformed arguments.
A JSON error while processing a printer response gets ordinary retries.
Inspect failures with `Labels.Failures(ctx, db, 0, 50)`. Pass the last
failure's `Cursor()` for the next page. Restart at zero to see older jobs that
failed since the last pass. After repairing the cause, call
`Labels.Retry(ctx, db, failure.ID)`. Check both the error and the
returned count. A stale selection returns zero. Each terminal failure increments a generation on the job. An
old retry cannot restart a newer failure, even in the same millisecond.
Use `Labels.Discard(ctx, db, failure.ID)` to delete a parked job
permanently with the same checks.

### Select across queues

Use one poller when the worker should compare jobs across queues.
For example, an external label printer and a short transactional stock
check can share one worker. Each handler keeps its own decoder and
attempt budget.

```go
poll, err := job.Select(db, nil,
    job.Runner[StockChange]{Queue: Labels}.Handle(printLabel),
    job.Runner[int64]{Queue: "inventory.check", Attempts: 2}.HandleTx(checkStock),
)
if err != nil {
    return err
}
worker := job.Worker{Queues: []job.Poll{poll}}
return worker.Run(ctx)
```

Here `checkStock(ctx, tx, jobID, productID)` receives a `record.Tx`.
With nil patterns or `"*"`, the lowest priority number across registered,
unpaused queues wins, then the lowest job ID. Pass
`[]string{"inventory.labels", "inventory.*"}` to run labels first regardless
of other priorities. Prefix matches expand in lexical order. Each queue
appears once, at its first match. A pattern matching no registered queue
returns an error. Unregistered jobs stay in the database.

### Limit work per printer

Use the same `job.Concurrency` on every queue sharing a printer.

```go
limit := job.Concurrency{Group: "printers", Key: printerID}
return Labels.EnqueueWith(ctx, tx, change, job.Options{Concurrency: limit})
```

This reserves one slot per printer as soon as a label becomes ready.
Omit `Group` to scope keys to one queue. Set `Limit` for more slots.
All outstanding jobs sharing a key must agree on the limit, including
parked failures. A full printer blocks later jobs. Use
`OnConflict: job.Discard` only for redundant work that can disappear
on successful enqueue or when a scheduled job becomes due.

The next waiter wins by priority then job ID. A paused queue can hold a
slot. After `Duration` (default three minutes), a waiter can replace a
ready holder. Once claimed, the renewable lease takes precedence. SQLite
rounds reservation durations up to milliseconds. A retry competes for a
slot again. Polling advances keyed schedules across the database, including
paused queues, in pages of 500. Only registered, unpaused queues can run.

Drain old workers before installing the limit migration. Older readers
cannot distinguish blocked jobs. Run `grail g install --sqlite job` and
migrate before restarting workers. Rollback refuses outstanding keyed work.

### Dispatch scheduled jobs

Worker polls already advance due jobs. To keep admitting work and
recovering expired reservations while consumers are offline, run
`(job.Dispatcher{BatchSize: 100}).Run(ctx, db)`. It also sweeps
drained batches at startup and every ten minutes, for apps whose workers are away. Set
`DisableBatchMaintenance` if another service owns that work.

Pass `job.WithObserver(ctx, job.LogEvents(nil))` to the dispatcher and
scheduler to follow recurring work. A scheduled label can join the
blocked queue. Look for `release_blocked` with its job ID when dispatch,
a worker or a queue clear promotes it. Pass the observed context to each
service. The log omits printer keys and arguments.

For a single page, set `GRAIL_SQLITE_PATH` and run one of these commands.

```sh
grail jobs:dispatch labels 100
grail jobs:dispatch-all 100
grail jobs:release-blocked 100
```

The first two print how many keyed schedules they processed, including
jobs that blocked or were discarded. Each can also recover up to 100
expired reservations on distinct keys. The queue argument limits the
schedules and selects keys with a waiter in that queue. A higher priority
waiter from another queue sharing the key can still win. The last command
only recovers expired reservations and prints the number promoted.

### Resume a job

Apply the [continuation migration](db/migrate/20261216001752_continue_sqlite_jobs.job.sql)
before starting the new workers. Upgrade every consumer of the queue
before saving a cursor. Downgrading the schema requires finishing or
discarding all jobs with saved progress, including parked jobs.

```go
runner := job.Runner[int64]{
    Queue: "inventory.stocktake",
    Resume: &job.ResumePolicy[int64]{Wait: job.Fixed(0, 0)},
}
poll, err := runner.HandleTx(func(ctx context.Context, tx record.Tx, id, warehouse int64) error {
    return job.RunCursor(ctx, job.Step{Name: "count"}, int64(0), func(c *job.Cursor[int64]) error {
        next, more, err := countPage(ctx, tx, warehouse, c.Value())
        if err != nil || !more {
            return err
        }
        return c.Pause(next)
    })
}).Poll(db)
if err != nil {
    return err
}
```

Each page commits its writes and cursor together. The final page returns
nil. An error rolls the page back even when joined with a pause.
External handlers using `Handle` may resume after an error if they advanced
the cursor. Set `DisableResumeOnError` to use the usual error rules instead.
Pauses have their own `MaxResumptions` budget. A manual retry resets the
budgets and retains the cursor. Keep names and types stable across
deployments. See [steps, isolation and shutdown](../../job/README.md#resumable-jobs).

## Finish a batch of labels

Install the [batch migration](db/migrate/20261216000621_batch_sqlite_jobs.job.sql)
and upgrade workers before submitting members. The reverse migration
requires empty batch history.

```go
const audit job.Queue[job.BatchResult] = "inventory.audit"
id, err := job.StartBatch(ctx, db, job.BatchOptions{
    OnFinish: job.BatchCallback{Queue: audit},
}, func(tx record.Tx, id job.BatchID) error {
    return Labels.EnqueueAllWith(ctx, tx, changes, job.Options{Batch: id})
})
```

For a staff reprint, [ReprintLabels](stock.go) looks up all selected IDs
in the same transaction. Repeated IDs print once. A missing product
rejects the run. The [printer test](label_run_test.go) shows how a
printer reservation, an urgent request and a future delivery interact.
The printed count comes from the selected product revision.

Pass the stock transaction to `StartBatch`. Register `Labels.Handle(printLabel)`
and `audit.Handle(recordAudit)`. Check the error from `Poll(db)` on each, then
run both alongside `(job.Dispatcher{}).BatchMaintenance(db)`. A `job.Runtime` adds that poll to
its worker. A drained batch waits for maintenance unless it drained during creation. The worker enqueues `OnSuccess` or
`OnFailure` first, then `OnFinish`. Delivery order depends on priorities
and available workers. Use `job.Callback` for extra typed arguments.

Check `admin.Batch(ctx, db, id)` or run `grail jobs:batches`.
Retries keep one member. Discards count as completed. A terminal failure
remains in the counts after a manual retry. Failed callback insertion
rolls back both inserts and sets `CallbackError`. Maintenance or
`grail jobs:sweep-batches` can retry after three seconds.
`admin.ClearBatches(ctx, db, cutoff, 100)` removes up to 100 successful
batches. Each callback carries its own copy of the final counts.

Pass `job.WithObserver(ctx, job.LogEvents(nil))` to the worker to follow
label progress. A `batch_progress` event with zero pending labels means
maintenance can try the callbacks. Wait for `finish_batch` to confirm
that enqueue committed. A `batch_progress_error` with `enqueue failed`
means both callback inserts rolled back. Delivery has its own job events.

### Apply a policy to a batch report

[Inventory](stock.go) skips empty print runs and moves reports of failed
labels ahead of routine confirmations. Supply the callback when starting
the batch and register the poller alongside ordinary maintenance and the
report delivery handler.

```go
opts := job.BatchOptions{
    OnFinish: job.BatchCallback{Queue: LabelReports, RequireProducer: true},
}
poll, err := job.BatchCallbacks(db, LabelReportProducer())
if err != nil {
    return err
}
```

Run `CaptureLabelReports(pool, staff)` to archive the resulting notices
with their job acknowledgments. Inspect them with
[`deliveries.WriteMailbox`](../../mailer/README.md#local-sqlite-capture).

Upgrade every worker and maintenance CLI before writing
`RequireProducer`. Older binaries ignore this flag. Register the same
producers on every callback poller. If the selected outcome or finish
requires a producer, even an empty batch waits for this poller.
`grail jobs:batches` shows `AwaitingProducer`. Ordinary maintenance and
`grail jobs:sweep-batches` skip the pair.

Use `job.ForCallbacks(queue.WithEnqueueHook(hook))` with a plain `job.BatchResult`
or a `job.BatchNotification[T]` carrying custom arguments. Call
`next(ctx)` once to enqueue. Only arguments and scheduling options can
change. Returning nil without calling next rolls back that hook's writes
and omits just its delivery. A missing producer, panic or error rolls
back both deliveries and the poller returns an error. Fix the registration
or hook and let the poller retry after three seconds.

## Schedule recurring work

Use a separate scheduler to enqueue work. Workers still own delivery,
pauses and retries. For example, schedule a daily inventory check.

```go
checks := job.Queue[int64]("inventory.check")
daily, err := job.Recurring("check.daily", "0 9 * * *",
    checks, productID, job.Options{Priority: -2})
if err != nil {
    return err
}
scheduler := job.Scheduler{
    Static: []job.Task{daily},
    TimeZone: "America/Toronto",
}
dispatch := job.Dispatcher{BatchSize: 100}
return (job.Supervisor{}).Run(ctx, db,
    scheduler.Process("reports"), dispatch.Process("dispatch"))
```

Run `grail jobs:recurring` to inspect the schedule, next occurrence and
latest retained enqueue time. Arguments and concurrency keys stay private.
[Calendar syntax](../../job/README.md#recurring-tasks) is shared across
engines. The scheduler default applies only to static tasks without an
explicit zone. An empty default uses UTC.

`Run` calls `Sync` once and polls every 250 milliseconds by default.
Use the same static list on all replicas. Sync keeps overdue occurrences
when the expression is unchanged. A nil list leaves the database alone.
An empty non-nil list removes all static tasks. To register dynamic work,
call `daily.Schedule(ctx, tx)` in a managed SQLite transaction and set
`Dynamic: true` on the scheduler. Call `scheduler.Resolve(daily)` first
to apply its zone. `job.Unschedule(ctx, tx, key)` removes a dynamic
registration and leaves jobs already queued intact.

After downtime the scheduler queues one overdue check and resumes at
the next opening. Set `CatchUp: true` to replay one missed run per task
per tick, as in the [shelf label test](label_run_test.go).

Each task uses a separate writer transaction. When passed an application transaction,
`Tick` uses one savepoint per occurrence. Set a busy timeout appropriate for your other
writers. A failed write leaves that occurrence due. `Run` reports tick
errors and continues. Set `OnError` for application-specific handling.

### Separate printer database

Use `Stock.LabelAt` to store labels atomically with edits. For a printer
with its own file, `Stock.OnChange` can call `Labels.Enqueue` on the
printer pool after the shop commits. The [printer test](stock_test.go)
handles a read-only destination by retrying the saved change without
repeating the stock edit. This in-memory handoff can be lost on process
exit. See [enqueue after commit](../../job/README.md#enqueue-after-commit).

### Print a sheet with current counts

A stock change captures the count at submission. For a sheet that
should reflect stock when the printer recovers, enqueue product keys.
Repeat a key to print another copy.

```go
tea := job.Ref[inventory.Product](int64(1))
err := Sheets.Submit(ctx, db, SheetOrder{tea, tea})
```

Register `SheetPrinter(db).Handle(printSheet).Poll(db)` and check the error. The handler receives
the job ID and an ordered `SheetOrder`. Read each item's `Record` and
use the job ID to deduplicate deliveries at the printer. The runner
loads distinct products in one query on each attempt. A missing product
discards the entire order. A lookup outage leaves it eligible for retry.

After a stock change, call [ReprintSheet](stock.go) in the same transaction:

```go
err := db.Transaction(ctx, func(tx record.Tx) error {
    if _, err := stock.Adjust(ctx, tx, product.ID, -1); err != nil {
        return err
    }
    return ReprintSheet(ctx, tx, "tea", SheetOrder{tea})
})
```

It uses `OnConflict: job.DiscardIfWaiting`. If a sheet of that shelf still waits, it will show
the new count, so no second one is queued. If one is printing, another follows. The shelf
names the order: use another key for another list of products.
[TestReprintSheet](sheet_job_test.go) shows both.

### Reprint the label on screen

Pass the product ID and displayed revision to [PrintRequest](stock.go).
The producer reads the count from inventory and queues a snapshot in
the same transaction. A stale revision or sold-out shelf returns
`job.ErrAborted`. Refresh the product before offering another print.

```go
err := PrintRequest().Submit(ctx, db, StockChange{
    ProductID: product.ID, Revision: product.LockVersion,
})
```

### Refresh a recurring label

Register [ShelfLabels](stock.go) on each scheduler that reads this
database. The hook reads the current count in the writer transaction.
A sold-out shelf skips the day. A database error leaves the run due.

```go
daily, err := job.Recurring("mugs", "@daily", Labels,
    StockChange{ProductID: 3}, job.Options{})
if err != nil {
    return err
}
scheduler := job.Scheduler{
    Static: []job.Task{daily},
    Producers: []job.ScheduledProducer{ShelfLabels()},
}
return scheduler.Run(ctx, db)
```

Use `queue.WithEnqueueHook(hook).Scheduled()` for your own typed hook.
Call `next(ctx)` once to submit the edited entry. Returning nil without
calling it rolls back the hook's writes and advances the schedule.
Read the original instant with `job.CurrentOccurrence(ctx)`.
Keep network calls out of the hook because SQLite holds the writer lock.
See [recurring enqueue hooks](../../job/README.md#recurring-enqueue-hooks)
for delay, concurrency, replay and commit behavior.

The database remembers each enqueued task key and UTC instant even
after the job finishes. `admin.ClearRecurring(ctx, db, before, 500)`
removes up to 500 markers older than the cutoff whose jobs are gone.
The scheduler does this itself after 30 days, or `Scheduler.KeepRuns`, but leaves the
newest of each task so that the admin page still knows its last run.
Keep markers throughout any replay window. Removing them permits a
replayed occurrence to enqueue again. Handlers still need to tolerate
redelivery after a crash.

### Inspect and pause labels

Set `GRAIL_SQLITE_PATH` to the inventory database file. A generated
SQLite shop's `bin/grail` sets this automatically for its own database.

```sh
grail jobs:queues
grail jobs:pause inventory.labels
grail jobs:status inventory.labels
grail jobs:resume inventory.labels
```

`Labels.Pause(ctx, db)` stops new claims once committed. A printer
already holding a label can renew and finish it. New stock edits,
scheduled labels and operator retries still enter the queue. Call
`Labels.Resume(ctx, db)` to allow new claims. Both operations are
idempotent. Even empty paused queues appear in `admin.Queues(ctx, db)`.

`Labels.Stats(ctx, db)` counts ready, scheduled, blocked, claimed, expired and
failed jobs in one snapshot. Expired leases can be reclaimed after
resume. Latency measures the oldest ready job's time since eligibility,
including time paused. Immediate jobs with a zero due time count as ready but contribute no age. A keyed schedule stays scheduled
until dispatch. Blocked jobs wait for capacity.

### Clear ready labels

**This permanently deletes work, even on a paused queue.** For example,
after a warehouse reprints its labels from a new inventory snapshot,
`grail jobs:clear-ready inventory.labels 100` deletes due, unclaimed labels
in groups of at most 100. Omitting the size uses 500. Check the database
path and queue name first. The operation preserves future work, parked
failures and all leases, including expired ones.

`Labels.ClearReadyInBatches(ctx, db, 100)` fixes the eligible set when
it starts. A new label or a job promoted, released or retried between pages
survives. Each page commits independently. On error the count includes
completed pages. Running the command again selects a fresh set.

### Retry by error

Use named rules when different failures need separate budgets.

```go
runner := job.Runner[StockChange]{
    Queue: Labels,
    Rules: []job.Rule[StockChange]{
        {Discard: true, Match: func(err error) bool {
            return errors.Is(err, ErrProductGone)
        }},
        {Name: "printer", Attempts: 3, Wait: job.Polynomial(0.15),
            Match: func(err error) bool {
                return errors.Is(err, ErrOffline) || errors.Is(err, context.DeadlineExceeded)
            }},
    },
}
poll, err := runner.Handle(printLabel).Poll(db)
if err != nil {
    return err
}
```

The first matching rule wins. Offline errors and timeouts share three
attempts. Keep names stable across deployments and destinations. Set
`Queue` or `Priority` to reroute a retry. Its ID, counters and printer
key travel with it. A named rule defaults to five attempts and three
seconds. Use `job.Unlimited` with a positive delay to keep retrying.
Unmatched errors and crashes spend the runner's separate default budget.
Operator retry resets all counters.

Set `Report` for handled retries and explicit discards. To record a lost
label, give the rule a `Handle` function taking
`(context.Context, record.Tx, *StockChange, job.Stop)` and returning
an error. It runs on discard or exhaustion, after rollback of handler
writes. A decoding failure passes nil for the label. A successful
`Handle` consumes the job. Without one, exhaustion parks the job.
`Runner.OnStop` takes the same arguments. It runs after a successful rule callback or
on its own for a terminal decision, such as after a crash in the last attempt. A callback error or panic rolls back both callbacks
and parks the job if the worker still owns it. `stop.Settle` removes a job that would be
parked, once the callbacks have succeeded. Keep these writes short.
The worker holds SQLite's writer until acknowledgement.

### Recover failed labels

With the same database selected, inspect parked jobs.

```sh
grail jobs:failures inventory.labels
```

Each line is a JSON object. Treat the error message as sensitive.
Pass the last printed ID after the queue name for the next 100 rows.
For example, if the reviewed ID is `failure-42-3`, retry the third
failure of job 42 after fixing the printer with
`grail jobs:retry inventory.labels failure-42-3`. To permanently remove
a failed label instead, use `jobs:discard`. Both commands accept multiple
IDs in one transaction and print the number changed. Duplicates, resolved
failures and selections from another queue count as zero.
Job commands wait up to five seconds for a SQLite lock. If a retry
returns `SQLITE_BUSY`, check the failures again after the writer finishes.

Stored diagnostics retain the first 8,192 Unicode characters, replacing
invalid UTF-8 and NUL with U+FFFD. Callers receive the original error.
Failure to record an outcome instead reports a storage error and keeps the idle
delay, so an unavailable database cannot drive a tight retry loop.

The [worker](../../job/worker_sqlite.go) rounds
scheduled times up to milliseconds, orders due rows by priority and ID and renews
every 20 seconds. A busy claim or acknowledgement returns an error to
the poller. A busy renewal retries within the last confirmed lease.
A failed acknowledgement can leave work for redelivery on expiry.
After a handler failure the job waits 3, 18, 83 and then 258 seconds by default.
Five unsuccessful attempts exhaust the default budget, including crashes. Failed jobs stay
available for explicit retry with the same ID. These checks exercise
process exit and WAL contention. Power loss and sustained fairness
remain untested. [D52](https://github.com/mbriggs/grail/blob/1e16ea5d/docs/archive/DECISIONS.md#d52-how-should-a-sqlite-queue-fit-into-a-worker)
discusses the public API.

### Claiming from a backlog

Solid Queue selects ordered candidates from a separate ready table.
The SQLite queue keeps scheduled and leased jobs alongside ready jobs.
The time index first checks for any due work. If there is work, check
the first 128 nonfailed rows in priority and ID order. A due row in
this prefix outranks every later row. Otherwise, check the lowest and
highest priorities in the queue. When equal, take the minimum due ID.
Mixed queues use a top-one sort of the due rows. Both fallbacks can
scan every due row while holding the writer.

[Two WAL connections](../../job/backlog_sqlite_test.go) contend
for the writer. One claims and rolls back while the other retries an
immediate transaction after observing SQLITE_BUSY. The wait includes
scheduling and polling. The separate [label benchmark](queue_test.go)
times enqueue, typed claim, transactional printing and acknowledgement
on an otherwise empty queue. It checks the printed revisions and queue
after the loop.

```sh
go test -run '^$' -bench '^BenchmarkClaimWriterWait$' -benchtime=150ms -count=5 -cpu=2 ./job
go test -run '^$' -bench '^BenchmarkLabelTransaction$/typed' -benchtime=200ms -count=5 -cpu=2 ./examples/sqlite
```

Median microseconds (range), Go 1.27.3 on an M5 Pro. Five alternating
runs after one warmup per side. The baseline used `bbb87b6` with the
first three queue migrations. Equal priorities in the first five rows.

| Future rows first | Due tail | Baseline wait | With priority |
| ---: | ---: | ---: | ---: |
| 32 | 128 | 89 (89–90) | 96 (95–96) |
| 32 | 100,000 | 99 (98–100) | 98 (98–99) |
| 20,000 | 33 | 92 (91–92) | 113 (112–114) |
| 128 | 20,000 | 1,694 (1,687–1,729) | 1,702 (1,701–1,719) |
| 20,000 | 20,000 | 1,691 (1,684–1,708) | 1,705 (1,693–1,726) |
| 32 | 20,000 mixed | — | 98 (98–99) |
| 20,000 | 20,000 mixed | — | 2,558 (2,543–2,595) |

Sorting all fallback candidates even at equal priority took 4,387 µs
(4,348–4,413) behind 128 future jobs. The index endpoints recover
the earlier cost there. Sparse wait increased by 21 µs. A separate
profile was dominated by system calls and scheduler waits, so the
source of that increase remains uncertain. End-to-end label times
overlapped at 185 µs (180–206) and 206 µs (203–235). These runs
cannot establish sustained throughput or fairness.

### Writer cost across queues

With two idle queues alongside the 32-future, 20,000-due mixed queue,
median writer wait rose from 101 µs (100–101) to 125 µs (125–128) for
global priority and 124 µs (123–125) for explicit order. Both modes
check eligibility per name and compare up to one candidate per queue.
Each additional busy queue can incur its own backlog scan.
The typed label transaction took 203 µs (201–262) on its own, 212 µs
(208–256) globally and 212 µs (209–215) in explicit order. The ranges
overlap. This does not establish a difference in full delivery time.

Five interleaved runs after warmup on the same machine, using
`BenchmarkClaimWriterWait/(urgent|global|ordered)` and
`BenchmarkLabelTransaction/(typed|global|ordered)` with `-benchtime=200ms -cpu=2`.
The writer benchmark verifies the queue, ID, attempt and payload.
These measurements exclude handler registration.

## Cache product labels

When another writer holds the cache and SQLite returns `SQLITE_BUSY`,
[ProductLabel](labels.go) reports a handled warning and renders directly
from the supplied product. Rendering is safe to repeat. Cancellation,
invalidations and other database errors stay visible. The [contention test](labels_test.go)
checks a stale revision, escaped output and recovery after release.

Run `sqlite.MaintainLabels(ctx, labels, 100)` in an application goroutine
to remove expired labels. It tries up to four batches, then rests for a
second. A busy writer ends the current pass and reports a warning through
the context subscriber. Other failures return to the caller. Cancel and
join the goroutine before closing the label database.

[OpenLabels](labels.go) migrates a dedicated SQLite file and returns a cache store. Give each inventory database its own label file. The label template uses the product ID as its key and the optimistic lock version as its revision. The labels:v2 namespace uses the [typed text codec](../../cache/README.md#typed-values) with compression and a checksum. Old labels:v1 rows expire independently. Bump the namespace when changing the template. For codec changes, the [upgrade test](labels_test.go) demonstrates how to deploy [both readers](../../cache/README.md#rolling-format-upgrades) before changing writers and roll back without regenerating the labels. [The test](labels_test.go) reopens the cache and verifies that editing stock replaces the old label.

```go
labels, err := sqlite.OpenLabels(ctx, "labels.sqlite")
if err != nil {
    return err
}
defer labels.Close()
html, err := sqlite.ProductLabel(ctx, labels, product)
```

### Print a sheet

Mount [LabelSheet](sheet.go) on a ServeMux with the open shop database and the label store.

```go
mux.Handle("GET /labels", sqlite.LabelSheet(shop, labels))
```

A request for `/labels?id=1&id=2&id=1` prints two copies of the first label with the second label between them. The handler accepts up to 100 labels, uses [FindMany](https://github.com/mbriggs/grail/blob/1e16ea5d/docs/archive/AREL.md#finding-several-records-by-key) with generated Products.Key values to verify every product before sending HTML, and creates one [local cache](../../cache/README.md#request-local-caching) per request. [Request tests](sheet_test.go) cover ordering, HTML escaping, invalid IDs, missing products and a stock edit between requests. They also count [cache events](../../cache/README.md#events-and-statistics). The cold request generates two labels. The warm request decodes both in one batch. After a stock edit, only the changed label regenerates.

The sheet decodes every hit before publishing any misses. An unreadable encrypted entry rejects the whole sheet, even if an earlier product needs a new label. If a fetch encounters a busy writer, the handler warns once and renders the remaining misses directly. Copies share the rendered result. The next request tries the cache again. This also skips warming healthy shards for the rest of that sheet. Errors during the initial batch read still fail the request.

The [import test](labels_test.go) loads a trusted Active Support string into an empty label file. The first request reuses it. A stock edit advances the revision and renders a fresh label. See [cache imports](../../cache/README.md#importing-older-entries) for the supported formats and replay rules.

### Distribute labels across files

Open two separate label files with `OpenLabels` and keep both handles open for the server lifetime. The shop stays in its own database. Pass the resulting [sharded cache](../../cache/README.md#sharding) to the same handler.

```go
labels, err := cache.NewSharded(map[string]cache.Store{"east": east, "west": west})
if err != nil {
    return err
}
mux.Handle("GET /labels", sqlite.LabelSheet(shop, labels))
```

With these names and the `labels:v2` namespace, product 1 goes to west and product 2 goes to east. The request test checks the files directly and repeats the request after a stock edit.

### Encrypt stored labels

Use [EncryptedLabelSheet](sheet.go) with a dedicated namespace and keys loaded at startup. For sharding, set the namespace on each file before constructing the sharded store.

```go
ring, err := cache.NewKeyring(currentKey)
if err != nil {
    return err
}
labels.Namespace = "private-labels:v1"
mux.Handle("GET /labels", sqlite.EncryptedLabelSheet(shop, labels, ring))
```

The [rotation test](sheet_test.go) reads an existing sheet during a key change and verifies a stock edit writes with the new key. If a label cannot be authenticated, the handler returns HTTP 500 before sending the sheet. This protects cached values at rest. The application still needs to authorize requests and protect the inventory database. See [cache key rotation](../../cache/README.md#rotate-keys).

## Cursor batches

[Warehouse tests](batches_test.go) walk a WITHOUT ROWID table with a composite key, NOCASE region, descending code and inclusive endpoints. The adapter scans cursor values separately to preserve SQLite storage classes even when two values scan into the same Go field. Pages close their rows before preloading and calling application code, so callbacks can use the same connection. See [cursor batching](https://github.com/mbriggs/grail/blob/1e16ea5d/docs/archive/AREL.md#cursor-batching).

## Current scope

Inspection and generation open an existing file read-only. To initialize from the [schema snapshot](db/schema.sql) and apply pending migrations, run `go run ../../cmd/grail db:prepare --sqlite "$db"` on a fresh file. See [SQLite migrations](../../MIGRATIONS.md#sqlite) for rollback and rebuild behavior. The embedded [label worker](#queue-a-label-after-a-stock-edit) runs on this file. SQLite support currently covers ordinary tables and views in main. Virtual and shadow tables are excluded.

SQLite INTEGER maps to int64. Unknown numeric declarations and untyped columns use any. Nullable columns use pointers. The example driver decodes DATE, DATETIME and TIMESTAMP into time.Time. See [SQLite timestamp bindings](https://github.com/mbriggs/grail/blob/1e16ea5d/docs/archive/AREL.md#sqlite-timestamp-bindings) before upgrading an existing database. Other database/sql drivers may require different timestamp configuration. Existing values that violate the declared type can fail to scan.


SQLite RETURNING reports the row before AFTER triggers run. When Grail increments lock_version, leave that column out of trigger writes. Reload inside the same transaction if a caller needs values assigned by an AFTER trigger.

## Archive an inventory snapshot

A shop can send a consistent copy to a private bucket while sales
continue. Use `sqlite.Backup` to publish a new file in a private
directory. Copying the live database file can miss committed WAL pages.
The snapshot includes the entire database, including queued work and
private tokens. Restrict access to the same operators who can read the
live file. It does not include photo bytes held elsewhere.

```go
if err := sqlite.Backup(ctx, db, path); err != nil {
    return err
}
file, err := os.Open(path)
if err != nil {
    return err
}
defer file.Close()
archives := Archives{Transport: signingTransport, Bucket: bucketURL}
digest, err := archives.Save(ctx, file)
if err != nil {
    return err
}
return archives.Restore(ctx, digest, newPath)
```

Use a trusted HTTPS bucket URL without a query string. The transport
signs requests for the private `snapshots/` prefix. Allow conditional PUT,
multipart creation, part upload, conditional completion, abort and GET.
Set an operation deadline. Keep the source file unchanged until success.
Store the returned SHA-256 with the export record only after success.

[Archives](archive.go) switches to sequential 5 MiB parts at 5 MiB.
It accepts up to 10,000 parts. Repeating Save can transfer the file again.
If a competing writer won or the completion reply was lost, the shop
accepts only a byte stream matching the expected digest. After failure
it attempts to abort the known upload even if the caller canceled.
Configure bucket cleanup of incomplete uploads for process exits, lost
creation replies and failed aborts.

Restore verifies a private temporary copy before linking it at a fresh
path on a filesystem supporting hard links. Choose a path with no SQLite
sidecars. Verify schema and application compatibility before opening
the copy. Keep workers disabled on read replicas to avoid replaying jobs.

## Shared product photos

[Photos](photos.go) uses [storage.Disk](../../storage/README.md#local-disk)
for immutable originals, thumbnails and staging cleanup. Give it one shop opened with Open, a dedicated os.Root outside
the public file tree and a purpose-specific signed verifier. Close the
root and database when the application stops.

```go
links, err := signed.New[string]("catalog.photo", secret)
if err != nil {
    return err
}
photos := Photos{DB: db, Files: root, Links: links}
mux.Handle("GET /photos/{token}", photos)
```

All handles in this process share two image decode slots. Uploads stream
to disk before waiting. Cached thumbnails need no slot. Canceling the
context stops a queued decode. A running decoder finishes normally.
Size each process for decoder scratch space as well as pixels. A 188 KB progressive 4:4:4
JPEG at 4000 × 4000 pixels took 244 MB of total allocations in a single
preview run on Go 1.27.3 (darwin/arm64).
Peak memory depends on the image, live requests and garbage collection.

An authorized catalog import can supply a reader and the expected SHA-256
from its manifest. Upload checks the bytes and image before publishing a
file. Reuse the returned Photo to attach the same original to other products.

```go
photo, err := photos.Upload(ctx, src, digest)
if err != nil {
    return err
}
row, err := record.Transaction(ctx, db, func(tx record.Tx) (inventory.ProductPhoto, error) {
    return photos.Attach(ctx, tx, product.ID, photo)
})
if err != nil {
    return err
}
token, err := links.SignURL(row.AccessToken, time.Now().Add(15*time.Minute))
if err != nil {
    return err
}
path := "/photos/" + token
```

Issue the link after commit.
Anyone holding it can retrieve the thumbnail until expiry or revocation.
Replace the attachment or call inventory.ProductPhotos.Destroy with the
product ID to revoke it. An already authorized response can finish.
Deleting a product cascades to its attachment.

The shop fits the JPEG's display orientation into 256×256. The first
request builds `256-v3.png` from the original.

Run photos.Sweep(ctx, time.Now().Add(-24*time.Hour)) periodically.
Choose a grace period longer than upload, retry, thumbnail generation
and attachment combined. In a retained directory older than the cutoff,
the sweep removes abandoned staging names by
modification time. It keeps the original and the current thumbnail. A writer
stalled longer than the grace period can lose its temporary file.
The cutoff uses directory modification time, so a previously shared
image may be removed on the first sweep after detaching. A late attach
fails if cleanup already removed the file. A failed sweep can be retried.
Use a filesystem supporting atomic rename and hard links. Keep the
directory exclusive to this database. Back up the database and files
together.

The example assumes bounded local import and thumbnail concurrency.
Concurrent misses can duplicate decoding. Only a complete PNG wins
publication. Cleanup takes the SQLite writer lock during local removal,
so this design would stall writes with a slow remote provider.

### Publish an original to a private bucket

Choose one primary per shop. For remote storage, apply the
[reservation migration](db/migrate/20261216053000_reserve_originals.sql).
Give [Originals](publication.go) a dedicated private bucket prefix
(`inventory/`) and a signing transport for conditional PUT, HEAD with
checksum mode enabled, GET, ListObjectsV2 and DELETE. Require immutable
keys and an unversioned bucket that returns SHA-256 on HEAD. Keep the
prefix out of mirror cleanup and provider lifecycle expiration.

```go
upload, err := originals.Reserve(ctx, sha256.Sum256(data))
if err != nil {
    return err
}
photo, err := upload.Publish(ctx, bytes.NewReader(data))
if err != nil {
    return err
}
_, err = record.Transaction(ctx, db, func(tx record.Tx) (inventory.ProductPhoto, error) {
    return photo.Attach(ctx, tx, productID, "tea.png", "Tea")
})
return err
```

Check edit permission and the product version inside the same transaction. Bound incoming
bodies before buffering and set timeouts on the source and bucket requests.
The shop checks the image and its digest before PUT. If the reply is
lost, retry `Publish` with the same upload and a fresh reader. Even if
the object already exists, the stored size and checksum must match.
A confirmed rollback lets you retry the attachment. After an uncertain
commit, read the product again before deciding whether to retry.

Run `originals.Sweep(ctx, time.Now().Add(-24*time.Hour))` periodically,
choosing a cutoff longer than the allowed edit and retry window.
An expired reservation cannot attach once swept. A late PUT can leave
an unused object until the next pass. Restarting the process loses the
in-memory upload handle. Start a new reservation and let cleanup reclaim
the old one. This flow uses single PUTs up to 5 MiB.

### Download a private remote original

Mount [Originals](original.go) for attachments already published to a
private bucket. Supply a trusted HTTPS bucket URL without a query string
and a transport that signs HEAD and GET requests. The reader looks up
`inventory/<blob key>` and never falls back to the local directory.
Keep this bucket separate from mirror cleanup.

```go
links, err := signed.New[sqlite.OriginalLink]("catalog.original", secret)
if err != nil {
    return err
}
mux.Handle("GET /originals/{token}", sqlite.Originals{
    DB: db, Links: links, Transport: signingTransport, Bucket: bucketURL,
})
```

After authorizing the viewer for the original, sign the current
attachment's access token. Anyone holding the URL can use it until
expiry or revocation. Thumbnail links have a different purpose and type.

```go
token, err := links.SignURL(sqlite.OriginalLink{AccessToken: row.AccessToken},
    time.Now().Add(5*time.Minute))
if err != nil {
    return err
}
path := "/originals/" + token
```

The shop requires an immutable object, a known size of 1 byte through
5 MiB and a strong ETag. It stages the full response or one byte range
before checking the link and attachment again. A detach or replacement
before that check withholds the download. A later revocation cannot
recall bytes already released. Four transfers can stage concurrently
per process with a 15-second deadline for fetching and checking access.
Another 28 can be on their way to slow readers. With checks of uploads, that
can take 180 MiB of memory.
Set the HTTP server's write timeout separately.

Use the [remote publication flow](#publish-an-original-to-a-private-bucket)
for this reader. Local upload and attachment helpers publish to disk. Mirroring can lag or fail,
so an attachment alone does not establish that a remote copy exists.

### Mirror originals to a private bucket

Run [Photos.Mirror](mirror.go) periodically and after local cleanup. Give
each shop its own private, unversioned S3-compatible bucket. Reserve
`inventory/` for this process. It copies product and gallery photos. **It
deletes photo keys that have no local directory and that no row uses.** Check the database, mounted root and
bucket together before starting maintenance. Pause it during restores.

```go
ctx, cancel := context.WithTimeout(parent, time.Minute)
defer cancel()
return photos.Mirror(ctx, signingTransport, bucketURL)
```

Supply a trusted HTTPS bucket URL without a query string. The application's
`http.RoundTripper` signs each request for the configured endpoint.
Allow ListObjectsV2 under the prefix, conditional PutObject with SHA-256,
HeadObject with checksums and DeleteObject. Keep user downloads and
access checks on the local primary.

The shop trusts the keys in the initial listing. For each missing original,
[`Bucket.Copy`](../../storage/README.md#private-s3-compatible-storage) tries
to create the copy. If a second worker got there first, Grail checks the
winning object's size and checksum before accepting it. Memory grows
with the key count plus one original. An interrupted pass can leave work
for the next run. Alert on persistent errors, including timeouts.
A mirror follows deletions and cannot replace a backup.

### Direct browser uploads

[Photos.Editor](direct.go) runs a photo edit with the Rails Active Storage
JavaScript client and [Grail’s direct upload checks](../../storage/README.md#direct-browser-uploads). The shop owns its files and its authorization
policy. To try it, use the Photos value above and mount the editor on a
fresh mux. Serve the Active Storage browser bundle from your assets.
The [Chromium test](direct_test.go) uses the script directly from Rails.

```go
editor, err := photos.Editor(secret, currentEditor)
if err != nil {
    return err
}
mux.Handle("GET /assets/activestorage.js", activeStorageScript)
mux.Handle("/", editor)
```

Supply `currentEditor(r *http.Request, productID int64) string` from your
application. Return a stable, nonempty editor ID only when the current
session may edit that product. The handler checks permission on the form
GET, reservation POST and final submission. Keep the secret stable across
requests and dedicated to this shop. Signed payloads are readable.

Open `/products/1/photo` for an existing product. Select a PNG or JPEG up
to 5 MiB and save. The browser posts the size, media type and SHA-256
checksum with a CSRF token. The shop reserves a private directory and
returns two different signed values.

* The PUT URL authorizes only the specified bytes for five minutes.
  Anyone holding it can retry the upload until it expires. Each attempt
  validates its own bytes before linking a complete file. Keep these URLs
  out of logs. Limit inbound connections and staging disk space separately.
* The hidden photo field authorizes attachment for thirty minutes by the
  same editor, on that product and revision. The final form needs CSRF
  protection too. It updates the name and attaches the photo atomically.
  The redirect opens a five-minute thumbnail link.

Return to the editor to change the caption or remove the attachment
without uploading again. Send `product[photo_attributes][caption]` to
change the caption. Omit it to keep the current text or send an empty
string to clear it. Send `product[photo_attributes][_destroy]=1` with
the signed `current` grant to remove the photo. No child ID is needed.
The grant identifies the attachment even if a client supplies an ID.
Old forms using flat `caption` or `remove` fields return 422. Reload
the editor to get the nested controls.

Captions are plain text up to 1,024 bytes. A
blank caption displays the filename. Products sharing an original can
have different captions. Each edit checks the editor, product revision
and current attachment. Removal revokes that product's thumbnail link.
A sweep can reclaim the original once the last removal commits.

A stale edit returns 409. Reload before editing again. If the browser
stops after reservation or PUT, the ordinary sweep removes abandoned
directories. Keep the sweep grace period longer than both grants.

### Quote photos in a product gallery

[Gallery](gallery.go) stores ordered groups of Trix figures in a product.
[richtext.Gallery](../../richtext/README.md#trix-photo-galleries) keeps a
caption per occurrence. A quote follows the specific attachment
and disappears when that attachment is removed or replaced. The source
product owns the file. A quote never extends the source file's lifetime.

Authorize the destination product first. Supply a source visibility check
using the current user's permissions. Keep it local since it also runs
inside the save transaction. The gallery verifies each distinct token and
looks up all the photo IDs in one query. An ID present in both source
tables is ambiguous and fails the operation. Reusing one photo with
different captions is fine.

```go
refs, err := signed.New[string]("catalog.gallery", secret)
if err != nil {
    return err
}
gallery := Gallery{Photos: photos, References: refs, Visible: canReadProduct}
return gallery.Save(ctx, product.ID, product.LockVersion, submittedHTML)
```

Use `gallery.Figure(photo, caption)` to insert a figure. Pass the saved
`product.Gallery` to `gallery.Edit(ctx, ...)` for the editor and
`gallery.Render(ctx, ...)` for readers. Never expose the raw column.
Both paths exclude hidden attachments. A stale save returns
`record.ErrStale`. Reload before retrying.

Use a separate `div` for each group of figures. The document can hold
32 figures in total, including repeats. Surround groups with prose or
nest them in a `blockquote`. Trix can move a group outside a quote when
editing. The server preserves the submitted groups, sanitizes prose
and rejects text mixed with figures in the same group.

Allow 1,024 bytes per caption and 128 KiB of saved markup.
The 512 KiB input limit leaves room for Trix preview markup. Discard submitted previews on save and
use `Edit` to rebuild them with current filenames and five-minute links.
[Chromium](testdata/gallery.mjs) runs Trix against real thumbnail URLs.

### Edit a gallery in the browser

[Gallery.Form](gallery_form.go) serves an existing gallery and its reader
preview. Mount the editor behind product edit authorization. Load the
current user's source permissions on every request, including POST.
For a staff session that may edit a specific product, the route can use
the same `Gallery` value as the example above.

```go
mux.Handle("/products/{id}/gallery", web.FormProtection{
    MaxBytes: sqlite.GalleryFormLimit,
}.Handler(http.HandlerFunc(gallery.Form)))
mux.Handle("GET /photos/{token}", photos)
```

Here `sqlite` is the inventory example package. Serve Trix's CSS and
UMD build at `/assets/trix.css` and `/assets/trix.js`. The editor posts
the hidden gallery field with the revision it loaded and a masked form
token. The request limit accounts for URL encoding. The gallery limits
still apply to the decoded and stored documents.

A successful save redirects to the editor. Follow **View gallery** to
see the reader markup. A stale product or a removed source returns
409. Reopen the editor to see current figures before retrying. Invalid
gallery content returns 422.

### Upload directly from Trix

Use [Gallery.UploadForm](gallery_upload.go) to let staff insert new
photos without replacing the product's primary photo. Use the Trix
assets above and mount Rails' `activestorage.js` at
`/assets/activestorage.js`. The handler serves the [upload script](gallery.js),
gallery form, signed PUT, temporary previews and thumbnail links.

```go
editor, err := gallery.UploadForm(secret, authorize)
if err != nil {
    return err
}
mux.Handle("/", editor)
```

Use a dedicated mux for the editor. The handler owns `/products/`.
Return a stable staff ID from `authorize(r, productID)` on every permitted
request and an empty string on denial. As with the form above, construct
the gallery with the current viewer's source permissions. A shared
handler is suitable only when those permissions are shared.

The file picker accepts an image for upload. The server checks PNG or
JPEG bytes and the SHA-256 digest before publishing. The save button stays
disabled during uploads. A failed upload removes the pending figure.
The temporary preview and attachment grant are bound to the editor,
product and revision. Refresh after a conflict and upload again.

Saving replaces the grant with a durable signed reference. Repeated
figures share one attachment. Removing the last occurrence from its
owning gallery or deleting the product revokes that attachment. Run
`Photos.Sweep` with the same grace period as for primary uploads to
reclaim unreferenced files. The migration refuses rollback with attached
gallery photos. Move or remove those attachments before downgrading.

### Send gallery originals to a private bucket

Apply the [preview migration](db/migrate/20261216070000_gallery_previews.sql).
Pass the same pool to both the gallery and the bucket. If you wrap the
pool, pass the same pointer to both so the gallery can check their identity.
Use the [private bucket settings](#publish-an-original-to-a-private-bucket)
and configure a provider signer for browser uploads alongside the transport
for server reads.

```go
gallery.Bucket = &sqlite.GalleryBucket{
    Originals: originals,
    Presign:   signPut,
}
editor, err := gallery.UploadForm(secret, authorize)
```

Supply `signPut(req *http.Request, lifetime time.Duration) (string, error)`.
Return an HTTPS URL signed for the exact PUT path, content length, media
type, SHA-256 checksum and `If-None-Match: *`. Use the five-minute lifetime
passed in. Allow PUT from the editor origin with `Content-Type`,
`x-amz-checksum-sha256` and `If-None-Match` in the bucket's CORS policy.
Keep the bucket private. Redact signed URLs from logs.

The shop reads the uploaded image back once to check the bytes and
build a 256-pixel preview. The preview moves from the reservation to
the gallery attachment on save. The original stays in the bucket.
Keep the local photo directory for existing disk photos. Run
`originals.Sweep` periodically with a cutoff older than the 30-minute
attachment grants. Repeat after interrupted uploads. Use a dedicated
prefix isolated from mirror cleanup. A failed upload in the editor
requires choosing the file again.

## Edit stock and warehouse aisles together

[Stock.Locations](locations.go) serves a small shop's staff editor. Mount
it behind authorization for the product and **all** listed warehouses.

```go
stock := Stock{LabelAt: new(time.Time)}
mux.Handle("/products/{id}/locations", staffOnly(stock.Locations(db)))
```

Open `/products/1/locations` with products and warehouses in the shop.
Choose Add beside an available warehouse, enter an aisle or cancel the
addition. Without JavaScript all available aisles appear immediately.
A blank new aisle leaves the warehouse unassigned. Edit a saved aisle to
move it or check Remove to delete the placement. Clearing an
existing aisle asks for a correction. Omitting the whole row keeps it.
Stock changes schedule a label and publish a display update in the same
transaction. An aisle-only edit advances the product version without
printing another label.

The parent and each placement use `web.RecordForm`. Each slot binds
with an indexed scope such as `product[placements_attributes][2]`. The
handler reads the submitted version separately. An index groups the fields
of one row. It can skip numbers and carries no warehouse identity. The
handler matches each original digest once against the current product's
warehouse list and checks the placement ID. New warehouses can change the
display order without redirecting an edit. On redisplay the form uses
the current order and assigns fresh indices. The
original-value digest detects changes by importers that bypass the parent
version. It is visible to the client and provides no authorization.
A stale form returns 409. Reload before retrying. A 422 preserves the
submitted values and shows errors beside their fields.

### Edit pack sizes

Apply the [packs](db/migrate/20261216080000_product_packs.sql) and
[barcodes](db/migrate/20261216090000_pack_barcodes.sql) migrations.
On the same page, choose **Add pack**, enter a label and units per pack,
then save. For example, a carton of 12 and a tray of 6 can belong to the
same product. Adding rows needs JavaScript. Existing rows can be edited
or removed without it. A blank new row is ignored. Use **Discard pack**
for a new row or **Remove pack** for one already saved.

The [pack editor](packs.go) groups `product[packs_attributes][73][units]`
with its label, optional ID and removal flag. It orders indices numerically
and renumbers them for redisplay. The ID must belong to this product and
appear at most once. Omitting a saved row preserves it. Save removals
before adding more packs at the 32-row limit. All pack writers must
advance the product lock version. A pack-only edit advances it once
without generating a stock label or broadcast.

Choose **Add barcode** inside a pack to enter a code of 1 to 32 digits.
Leading zeroes survive editing. You can add a pack and its codes together.
Each pack has room for eight codes. Save removals before adding codes at
the limit. Removing a pack also deletes its codes.

The [barcode editor](barcodes.go) handles a second collection inside
each pack. In `product[packs_attributes][73][barcodes_attributes][9][code]`,
73 and 9 only group controls. The submitted pack ID must belong to the
current product and the barcode ID must belong to that pack. Changing
only a barcode advances the product version once. A rejected edit
preserves the entered codes and pending removals for correction.

### Locate a rejected child

For an HTML response the editor shows saved rows in catalog order
and appends accepted additions. Each error appears on the corresponding
control. A script posting the same form with `Accept: application/json`
gets 204 on success or a 422 object of [message arrays](../../model/README.md).
For example, if a blank new pack comes before a tray with an invalid
first barcode, the response includes

```json
{"packs[1].barcodes[0].code":["Enter 1 to 32 digits."]}
```

Count from zero within each submitted collection, including blank rows
and pending removals. Omitted rows take no position. Sort decimal group
keys numerically first. Keys 7 and 91 occupy positions 0 and 1, even
if 91 arrived first. A stale edit or an ID outside the current parent
returns 409 and requires reload. Invalid indices, duplicate IDs, file
parts in the product form and excess rows return 400.

The editor renders the whole warehouse list and uses the default form
body limit. Large catalogs need a bounded selection of warehouses. Keep
the omission rule when editing only one page.
