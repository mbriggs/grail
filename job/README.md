# PostgreSQL jobs

For [SQLite queues](../examples/sqlite/README.md#queue-a-label-after-a-stock-edit), use `github.com/mbriggs/grail/job/sqlite` with the same `job.Worker`.
See [SQLite failure recovery](../examples/sqlite/README.md#recover-failed-labels)
for the CLI commands and two-part failure IDs.

Run `grail generate install job` and `grail db:migrate` on a fresh database.
Commit the [job baseline](migrations/001_job_baseline.sql),
[delivery parts](migrations/002_delivery_parts.sql),
[recipient lists](migrations/003_delivery_recipients.sql),
[thread identifiers](migrations/004_delivery_thread.sql) and
[automatic replies](migrations/005_delivery_auto_reply.sql) copied into
`db/migrate`. Repeat both commands to apply pending
[delivery migrations](../mailer/README.md#local-postgresql-capture). The second
migration accepts existing text rows. Its rollback refuses to discard
rich deliveries. The third adds nullable recipient lists. Archive and
drain captures with address lists before rolling it back. The fourth
stores the parent ID and ordered reference IDs. Its rollback refuses
to discard either. The fifth treats existing mail as ordinary mail.
Archive and drain automatic replies before rolling it back.
Reinstalling preserves local edits to scoped migrations.
Add `cache` to the install command for the shared counter table.

For rollback, stop services and empty all job tables, including deliveries,
processes, schedules and batch history. The reverse migration locks the
tables and refuses to remove stored data. Application objects that depend
on job tables must be removed by their own migrations first.

## Claim consistency

Workers claim a job and read its submission metadata in the same transaction.
The second statement checks the lease token and sees the locked row, including
progress saved before a manual retry reset the attempt count. A failed read
rolls back the claim. External handlers run after commit and release the pool
connection before doing work. Use the job ID for idempotency across retries.

A worker can die after committing an effect and before acknowledging the
job. Its replacement can repeat that effect under the same job ID after
lease expiry. For a database-only effect, use `WorkOneTx` with the
supplied transaction. For an external service, send a stable idempotency
key that the service enforces. Solid Queue operators should note that
[pruning a process](../COVERAGE.md#worker-loss-and-administration) in
Grail leaves its job leases intact. A dead worker alone does not put
those jobs on the failures list.

Claim consistency adds a metadata query per claimed job. Single-queue external polls also
open and close a transaction when idle because dispatch can change other
queues even when this queue has no work.

## Lease renewal and shutdown

External jobs renew a one-minute lease every twenty seconds. A transient
failure triggers a retry after one second, within the last confirmed lease.
A missing token or an exhausted renewal window cancels the handler.
PostgreSQL checks the deadline after taking the row lock. A renewal that
waits past expiry fails even before another worker claims the job.

While a renewal is in flight, a separate timer cancels the handler at
the last confirmed deadline. The worker waits for the call to return.
Even a late success leaves the job for recovery, so a renewed database
lease can delay redelivery. During shutdown the worker keeps renewing
while a canceled handler unwinds. Handlers must honor cancellation
and make external effects idempotent.

When Worker.Run exhausts its grace period and an external handler returns
context.Canceled (possibly wrapped), the worker releases the claim without
spending a retry. The worker saves progress made by external steps and
refreshes the reservation window for keyed jobs. Transactional work rolls
back with the claim, including its attempt increment. A joined application error still follows the job's error
policy. An unavailable database can prevent release. In that case the
usual lease recovery rules apply.

## Resumable jobs

For SQLite use [sqlitejob.Runner and sqlitejob.ResumePolicy](../examples/sqlite/README.md#resume-a-job).
Both engines share the step and cursor API.

Upgrade every worker on a queue before allowing jobs to pause. A consumer that ignores a saved cursor can repeat work.

Use a stable name for each step. Return a pause directly or wrap it with a single `%w` at each layer. Joining a pause with a write error fails a transactional attempt and rolls back the page. In this example, each invocation copies a page and records the next ID in the same database transaction.

```go
runner := job.Runner[int64]{
    Queue: "copy_account",
    Resume: &job.ResumePolicy[int64]{Wait: job.Fixed(0, 0)},
}
handler := runner.HandleTx(func(ctx context.Context, tx pgx.Tx, id, account int64) error {
    return job.RunCursor(ctx, job.Step{Name: "contacts"}, int64(0),
        func(cursor *job.Cursor[int64]) error {
            lastID, more, err := copyPage(ctx, tx, account, cursor.Value())
            if err != nil || !more {
                return err
            }
            return cursor.Pause(lastID)
        })
})
```

The PostgreSQL fixture uses this pattern for [unread notifications](../internal/campfirepg/chat/notices.go). Each page keeps the same job ID, arguments and batch membership. The job completes once, after its last page. A paused job retains its place in ID order among jobs with equal priority. Use a delay when other jobs should run between pages.

- **Steps.** Call `step.Run(ctx, fn)` for work without a cursor. Completed steps are skipped on resume. Use `job.Step{Name: "publish", Isolated: true}` to give a step its own attempt. Every attempt must encounter recorded steps in order. Missing, renamed, nested or duplicate steps return `ErrInvalidStep`. Run steps serially inside the handler. Keep step names and cursor types stable across deployments.
- **Pause signals.** A planned pause returns nil to the perform hook and passes a nil cause to the resume delay. At the limit the runner reports `ErrResumeLimit`. A genuine handler error that exhausts the limit remains available through `errors.Is`.
- **Cursors.** `RunCursor` uses the initial value only on first entry. `cursor.Resumed()` reports whether this step was in progress. Call `cursor.Set(next)` to snapshot a JSON value in memory and check for shutdown. Pass the next position explicitly, for example `cursor.Set(i + 1)` or a composite database key. Return `cursor.Pause(next)` to request another attempt immediately. A pause takes effect when the worker commits its fenced update. Return the error unchanged through any perform hooks.
- **Shutdown.** During `Worker.Run` shutdown, the handler can checkpoint before the grace period expires. Checkpoints run between steps and on each Set. Within a step, `job.Checkpoint(ctx)` checks without changing the cursor. Use `job.Pause(ctx)` to request another attempt inside a plain step. A plain interrupted step starts again at its beginning. Finishing the last step completes the job even when stopping.
- **Failures.** A transactional handler commits on a planned pause. An error rolls back its writes and cursor together and follows ordinary retry rules. An external handler that returns an error after completing a step or changing its cursor normally resumes from that point. Set `DisableResumeOnError` to use ordinary retry rules instead. An unchanged cursor without other progress, or a panic, follows ordinary error handling. A process crash can repeat everything since the last committed pause. External effects still need idempotency keys, typically a job ID and item ID.
- **Policy.** The default wait is five seconds. Set `Wait`, `Queue` or `Priority` on the resume policy to change subsequent delivery. The destination needs a compatible handler. A positive `MaxResumptions` bounds resumptions. Exceeding it returns `ErrResumeLimit` and parks the job unless a rule handles the error. Manual retry preserves saved progress and resets counters. Incompatible cursor JSON follows the invalid-payload policy.
- **Monitoring.** A committed pause emits `ResumeScheduled` and returns success from the poll. The event carries the delay, destination and any triggering error. `job.Current(ctx)` includes the number of prior resumptions. They count as attempts and have a separate budget from crashes and named retries.

## Submission times and priority

```go
if attempt, ok := job.Current(ctx); ok && !attempt.ScheduledAt.IsZero() {
    logger.InfoContext(ctx, "processing report",
        "priority", attempt.Priority,
        "submitted", attempt.EnqueuedAt,
        "due", attempt.ScheduledAt)
}
```

`EnqueuedAt` records when PostgreSQL started the submission statement. `ScheduledAt` records the requested due time, including immediate delivery. Both use UTC and PostgreSQL microsecond precision. Grail rounds explicit due times and reservation durations up to the next representable microsecond when needed. Zero still selects immediate delivery or the default reservation duration. A caller's transaction can commit later. A recurring task's calendar occurrence remains available separately in `CurrentOccurrence` during its enqueue hook.

SQLite workers expose the same fields in `job.Current` and parked failures
after the [submission migration](sqlite/migrations/010_stamp_sqlite_jobs.sql).
SQLite samples its database clock during the write and rounds explicit
due times up to milliseconds. A row already present at upgrade has zero
timestamps until a new submission. Its eligibility time may already be
a lease deadline. Rolling back drops the timestamps.

For a [SQLite label run](../examples/sqlite/README.md#finish-a-batch-of-labels),
pass a managed `*sqlite.Tx` to `EnqueueAll(ctx, tx, values)`.
Use `EnqueueAllWith` for shared options or `EnqueueBatch` for a slice
of `job.Entry[T]` with individual priorities, schedules or keys.
Immediate entries share a due time. Each insert records its own submission
time. SQLite admits rows in input order, then uses priority to choose
among eligible jobs. A conflict discard counts as completed batch work.
A failed submission rolls back all its inserts to a savepoint. Return
the error from the surrounding transaction to cancel its other work too.

An automatic retry or cursor resumption submits a new schedule and may change the queue or priority. The previous attempt's events still describe that attempt. Manual replay of a parked failure resets the attempt counter and preserves the last submission. Blocking, promotion, heartbeat renewal and reclaim can change eligibility without changing either timestamp. A due time can precede submission, for example when importing past-due work.

Worker events embed these fields in `Execution`. Code constructing a keyed `job.Event` literal should use `Execution: job.Execution{ScheduledAt: at}`. Readers can continue to use `event.ScheduledAt`. Producer events report requested options before commit. A mixed COPY has no single requested schedule or priority.

## Locale and time zone

```go
ctx, err := job.WithEnvironment(ctx, job.Environment{
    Locale: "fr-CA", TimeZone: "America/Toronto",
})
if err != nil {
    return err
}
return reports.Enqueue(ctx, tx, reportID)
```

In the handler, pass `job.CurrentEnvironment(ctx).Locale` to your translator and use `instant.In(job.Location(ctx))` for local time. IANA names and Rails display names resolve using the worker's time-zone database. Leave the locale empty for application-defined defaults. Both an empty zone and `"UTC"` use Go’s built-in `time.UTC` without requiring installed zone data. The worker never changes process-wide settings.

PostgreSQL and SQLite capture locale and time zone on submission. A PostgreSQL COPY shares one environment across the submitted rows. Retries, argument resolution, perform hooks, handlers and terminal callbacks see the saved values. Pass the handler context to enqueue a child with the same settings. A plain job starts with empty settings even if its worker has a scoped context. An unreadable environment follows invalid-payload policy.

Batch callbacks capture settings at `StartBatch`. Recurring jobs capture them when the scheduler enqueues each occurrence. [Retries](environment_test.go) keep that environment and decode the original arguments again. Scheduler calendar zones control when a task runs independently of the job's display zone. An enqueue hook can override the settings by passing a derived context to `next`.

## Request correlation

With [web.RequestIDs](../web/README.md#request-ids) mounted, pass the
request context to enqueue. The job inherits the server-generated ID.

```go
return reports.Enqueue(ctx, tx, reportID)
```

An explicit `WithEnvironment` replaces that ID. Use only server-generated
values. The optional field accepts up to
128 ASCII letters, digits, underscores or hyphens. Both engines store the ID
with the locale and time zone and include it in attempt error reports.
PostgreSQL also includes it in `job.LogEvents`. Copy the current environment when changing
one field. Replacing it with a literal drops omitted fields.

An enqueue inside a transaction is provisional. A PostgreSQL worker claim precedes
environment decoding and logs the job ID alone for correlation. From
`Started` onward use `request_id`, `job_id` and `attempt` together.
[Stockroom](../examples/store/README.md#follow-a-request) shows a
single edit fanning out to several deliveries.

For SQLite, install the [environment migration](sqlite/migrations/011_scope_sqlite_jobs.sql)
and update all workers and batch sweepers before relying on propagation.
Older workers ignore saved settings. Older jobs and batches start with
application defaults. A downgrade refuses to drop settings still needed
by pending or parked jobs or unfinished batches.

## Choose the execution boundary

Enqueue through a pgx transaction. A rollback cancels the enqueue. Use EnqueueAt for scheduled work and EnqueueAll for COPY. Give each queue name a single compatible payload type.

Inside `WorkOneTx`, a selected `HandleTx` or `OnStop`, register [transaction callbacks](../ACTIVE_RECORD.md#transaction-callbacks) on the supplied handle. A failed handler rolls back its savepoint and drops its commit callbacks. Successful handler callbacks wait for the transaction containing the acknowledgement. A rollback callback on a savepoint still runs inside the outer transaction, which can hold a pool connection and locks.

A panic in a transaction callback propagates to the poller. `Worker.Run` stops on a poller panic. If PostgreSQL already committed, observers receive the committed job outcome. A panic before acknowledgement produces `Interrupted`. Both paths release the active attempt count. [Regression tests](selection_test.go) cover direct polling, queue selection, rollback and external job finalization.

For external operations, provide a pool and pass the job ID to the downstream service as an idempotency key.

```go
const reports job.Queue[Report] = "reports"
worker := job.Worker{
    Concurrency: 3,
    Queues: []job.Poll{
        func(ctx context.Context) (bool, error) {
            return reports.PerformOne(ctx, pool, sendReport)
        },
    },
}
return worker.Run(ctx)
```

Use `reports.EnqueueWith(ctx, tx, report, job.Options{Priority: -5})` to put urgent work ahead of the default priority of zero. `EnqueueAllWith` applies the same options to a COPY batch. Set `At` for future work. Eligibility gates priority. Among due jobs in the same queue, workers prefer the lowest number and break ties by job ID. This changes the previous ordering by due time. Across queues, the worker rotates pollers.

PerformOne claims one eligible job with SKIP LOCKED. The claim commits before the handler starts. A one-minute lease renews every 20 seconds. A crash makes the row eligible after the lease expires. A replacement claim changes the token so a late worker cannot acknowledge or reschedule its replacement's work. External effects can occur more than once. Confirmed lease loss cancels the handler context and leaves the claim for recovery.

Use WorkOneTx for short PostgreSQL-only operations such as [local mail capture](../examples/store/inventory/restock.go). Handler writes and acknowledgement commit together. A failed handler rolls back its savepoint before scheduling a retry. This mode holds a connection and row lock throughout the handler.

If PostgreSQL cannot confirm the handler or stop callback savepoint, Grail returns a storage error and reports `Interrupted`. Retry and discard rules only handle application errors after a successful rollback. For `WorkOneTx` the enclosing transaction rolls back the claim. For `PerformOne` the earlier claim remains leased until recovery. A [batch callback pair](savepoint_test.go) also rolls back as a unit if its savepoint fails, leaving the batch eligible for another poll.

An `Interrupted` event can also mean the worker lost the final COMMIT reply. Let the queue decide whether to run the job again. Enqueuing a replacement can duplicate committed work. In the [lost reply test](savepoint_test.go), PostgreSQL either commits both the handler write and the acknowledgement or rejects both at a deferred constraint. Only the rejected job runs on the next poll.

Both execution modes reject a nil handler before polling, even on an empty queue. No attempt is charged. A panic inside a configured handler still follows the job's failure policy.

## Enqueue after commit

For work in the same database, enqueue on the active transaction.
A rollback removes the job and a commit makes it visible atomically.

When another database owns the queue, register a callback on the
source transaction. Capture the destination and schedule by value.
For example, a stock edit in PostgreSQL can submit to a separate
printer pool after commit.

```go
func printAfterCommit(ctx context.Context, tx pgx.Tx, printer *pgxpool.Pool,
    producer job.Producer[Label], entry job.Entry[Label], failed func(error)) error {
    return record.AfterCommit(tx, func() {
        send, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
        defer cancel()
        if err := producer.EnqueueWith(send, printer, entry.Value, entry.Options); err != nil {
            failed(err)
        }
    })
}
```

Use `sqlite.AfterCommit` for a SQLite source. For several managed
transactions use `record.AfterAllTransactionsCommit` with their callback
scopes. A released savepoint passes the callback to its parent. Rolling
back either scope cancels it. A pool scope runs immediately.

Group immediate and deferred bulk entries separately. Submit the latter
in a new destination transaction inside the callback. Copy any mutable
payload data before registering. Enqueue hooks run at publication time
for individual producer calls. Bulk methods skip them.

Registration success says nothing about the later insert. The callback
runs synchronously after commit, so a failed insert cannot undo the
source edit. A crash can prevent the callback entirely. For guaranteed
handoff, persist an outbox entry with the edit and deduplicate at the
destination. See the [two-file example](../examples/sqlite/README.md#separate-printer-database).

## Job arguments and record references

A queue name identifies one Go payload type. Grail stores JSON in PostgreSQL and uses Go's `encoding/json` conventions, including `MarshalJSON` and `UnmarshalJSON` for custom values. A normal field captures a snapshot. Use `job.Reference[Model, Key]` when the worker needs the current record. It serializes just the key, even after the record has been loaded. Choose a stable JSON field name for queued jobs that must survive deployments.

```go
type Notice struct {
    Message job.Reference[Message, int64] `json:"MessageID"`
    After   int64
}

const notices job.Queue[Notice] = "chat.notices"

func notify(ctx context.Context, tx pgx.Tx, msg Message) error {
    return notices.Enqueue(ctx, tx, Notice{Message: job.Ref[Message](msg.ID)})
}

var runner = job.Runner[Notice]{
    Queue: notices,
    Resolve: func(ctx context.Context, tx pgx.Tx, n *Notice) error {
        return n.Message.Load(ctx, tx, Messages.Find)
    },
    Rules: []job.Rule[Notice]{
        {Discard: true, Match: func(err error) bool {
            return errors.Is(err, job.ErrRecordNotFound)
        }},
    },
}
```

Register the configured runner with `runner.HandleTx` or call `runner.WorkOneTx`. The handler reads `n.Message.Record`. A plain queue execution has no resolver. For external handlers, `tx` is nil and the resolver should use an explicit pool. Every retry decodes the original payload and resolves references again before perform hooks run. A resolver error skips both the hook and handler. In transactional mode the worker rolls back any writes made during a failed lookup.

Use a persisted key. Zero is a valid key. An unset reference or a null key fails encoding. Missing fields fail when loaded. The caller chooses the finder, including any tenant filters and locks. For a composite key, use a struct with exported fields and adapt the generated finder in a closure. `job.LoadMany` calls one lookup with distinct comparable keys in first-seen order. Return a map of keys to row pointers. All keys must resolve. Repeated references share a pointer, and a missing row leaves the entire collection unloaded.

On SQLite, set `sqlitejob.Runner[T].Resolve` and call
`sqlitejob.Load(ctx, tx, &n.Message, Messages.Find)` in a transactional
worker. With `Poll`, pass the pool in place of the nil transaction.
For either engine, `ref.Resolve` accepts a key lookup closure and
`job.ResolveMany` accepts a batch lookup closure. See the
[inventory sheet](../examples/sqlite/README.md#print-a-sheet-with-current-counts).
A missing row joined with another failure retains both causes and
does not acquire the automatic `job.ErrRecordNotFound` classification.

| Error matched with errors.Is | Meaning and default handling |
| --- | --- |
| `job.ErrSerialization` | A payload or cursor couldn't be encoded for storage. COPY errors also retain the PostgreSQL cause when available. |
| `job.ErrDeserialization` | Decoding or resolution failed. Inspect the underlying cause to choose a policy. |
| `job.ErrInvalidPayload` | Malformed payload, missing required key or panicking JSON decoder. Park immediately unless a rule matches. |
| `job.ErrRecordNotFound` | A finder returned no rows or a batch lookup omitted a record. Retry by default. Add an explicit discard rule when deletion makes delivery unnecessary. |

Both adapters wrap JSON encoding failures in `job.ErrSerialization`.
Use `errors.Is` to match the category or application cause and
`errors.As` to inspect a `*json.MarshalerError`. This also applies to
recurring arguments, batch metadata and callback arguments.

Active Job and SQLite can serialize a string containing NUL. PostgreSQL
JSONB cannot store that character, even in an object key. The PostgreSQL
adapter rejects it during serialization. Use `[]byte` for binary data. Literal text such as `\u0000`
round-trips unchanged. Grail checks the payload before sending an INSERT.
`EnqueueWith` also encodes a single batch member before COPY starts.
If payload encoding fails, the caller can submit a replacement in the same
transaction. For bulk submissions, roll back on error. Streaming COPY
may already be underway when a later payload fails.

A custom JSON marshaler should return an error for unsupported values. A panic propagates on the calling goroutine during a direct insert. COPY converts a marshaler panic to an encoding error because streaming runs on a pgx goroutine.

A transient lookup failure retains its cause and follows normal retries. Keep errors free of secrets because the worker stores failure text. [Stockroom](../examples/store/inventory/restock.go) checks product ownership under a shared lock. [The PostgreSQL fixture](../internal/campfirepg/chat/notices.go) resolves the message again when a page resumes from its saved cursor.

### Dates, named zones and ranges

Use `time.Time` for an instant and `calendar.ZonedTime` for calendar calculations in a specific location. A numeric UTC offset alone cannot tell a worker when daylight saving time changes. The [Stockroom report test](../examples/store/report_test.go) counts products created on a 25-hour Sunday in Toronto.

```go
opening := calendar.ZonedTime{Time: day.In(storeLocation)}
closing := calendar.ZonedTime{Time: opening.AddDate(0, 0, 1)}
window := job.Range[calendar.ZonedTime]{Begin: &opening, End: &closing, ExcludeEnd: true}
return reports.Enqueue(ctx, tx, window)
```

The producer supplies the start of the reporting day. Each endpoint stores a UTC instant with nanosecond precision and a location name independent of the worker environment. Use UTC or a location from `time.LoadLocation` available on both hosts. An unnamed offset, `Local`, an unknown zone or an offset that disagrees with the named location fails encoding. Workers apply their installed time zone rules to the stored instant.

When the worker computes the end of a window, send the start as `calendar.ZonedTime` and the period as a [calendar.Duration](../calendar/README.md). A calendar day and 24 elapsed hours can end at different times. The unit order survives [PostgreSQL JSONB and SQLite queue storage](../examples/store/report_window_test.go).

A nil endpoint means unbounded. The encoded object must include both bounds and the end exclusion flag. An endpoint that encodes as JSON null fails serialization. Validate application rules such as ordering and required bounds before querying. For PostgreSQL calendar dates and precise finite decimals, `pgtype.Date` and `pgtype.Numeric` already [round-trip through the queue](value_arguments_test.go). Keep the payload typed to avoid decoding numbers through float64.

For [SQLite reports](sqlite/report_test.go), use `job.Range[string]` with
ISO dates and `json.Number` for the price. Validate each present endpoint
with `time.Parse(time.DateOnly, value)` before comparing dates as text.
Bind `price.String()` to a TEXT column to preserve the digits. Numeric
affinity can round large values. Validate required prices before enqueue
because the zero value of `json.Number` marshals as zero.

The [Active Job comparison](arguments_rails_test.go) uses the same open
and bounded date ranges and exact prices as both queue tests. All preserve
leap days and values such as `9007199254740993.5`. When importing Rails
jobs, parse the decimal serializer's string directly. Grail stores a JSON
number for a finite `pgtype.Numeric`. The comparison checks values across
each queue's own format and makes no guarantee about trailing zeroes.

The [live comparison](arguments_rails_test.go) exercises zoned ranges and GlobalID record loading with `GRAIL_RAILS_ROOT` set to the Rails checkout and the globalid gem installed. Grail uses its own typed payload format. Rails job envelopes and Ruby class names are outside this API.

## Enqueue and perform hooks

Use a `Producer[T]` when a single enqueue needs application code before or after the insert. It opens a transaction on a pool or connection and a savepoint inside a transaction. A failed hook rolls back the insert and any other writes in that scope. The [PostgreSQL fixture verification producer](../internal/campfirepg/chat/verification.go) locks the account settings and gives repeated requests for one recipient a shared concurrency key.

```go
producer := job.Producer[Report]{
    Queue: reports,
    AroundEnqueue: func(ctx context.Context, tx pgx.Tx, entry *job.Entry[Report], next job.Next) error {
        if entry.Value.Disabled {
            return nil
        }
        entry.Options.Concurrency.Key = entry.Value.Account
        if err := next(ctx); err != nil {
            return err
        }
        return record.AfterCommit(tx, wakeWorker)
    },
}
err := producer.Enqueue(ctx, db, report)
if err == job.ErrAborted {
    return nil // Disabled reports are intentionally skipped.
}
return err
```

A hook calls `next(ctx)` synchronously and at most once. Run setup before that call, check its error, then run work that depends on success. The hook can pass a derived context. Changes to the entry before the call affect serialization and scheduling. Returning nil without calling next aborts the operation. A second call fails the operation. Ignoring the error returned by next still propagates the failure. Use `record.AfterCommit` on a managed transaction for effects that must wait for commit.

`Runner[T].AroundPerform` uses the same convention with a `*T` payload. It runs after successful decoding and resolution on each attempt, including retries. Read `job.Current(ctx)` for the queue, job ID and attempt. For transaction handlers, the hook and handler share the work savepoint. A failure rolls back both before retry rules run. For external handlers, the transaction argument is nil and effects need their own idempotency. Returning nil without calling next discards the job with cause `job.ErrAborted` and runs the ordinary discard path, including OnStop. If a handler returns `job.ErrAborted` from a nested enqueue, the parent’s retry rules decide the outcome. A panic in a perform hook follows the handler panic policy. A panic in a producer hook rolls back its transaction and propagates to the caller.

SQLite uses `sqlitejob.Producer[T]` with an
`AroundEnqueue` hook taking `*sqlite.Tx` and `*sqlitejob.Entry[T]`.
Pass a pool (`*sql.DB`) for an independent transaction or a managed
`*sqlite.Tx` for a savepoint. Use `sqlite.AfterCommit` for wakeups.
`sqlitejob.Runner[T].AroundPerform` receives the decoded payload and
shares the writer transaction with `PollTx`. With `Poll` it receives
a nil transaction. Only the handler can advance a continuation.

Hooks belong to the producer or runner value. Direct Queue calls, COPY bulk submissions, retries and ordinary SQL batch callbacks bypass producer hooks. A [batch callback](#callback-enqueue-hooks) can require a Go producer. A scheduler can [register producers by queue](#recurring-enqueue-hooks). Use a [database hook](#database-enqueue-hooks) when a rule must cover SQL inserts. Observers report a skipped enqueue with Skipped set and Count zero. A producer operating on a pool reports the transaction outcome. Events inside a caller-owned transaction remain provisional.

## Selecting queues

A worker rotates independent pollers for fairness. To give some queues precedence, bind their typed handlers into one poller. Each handler keeps its own retry policy, dispatch batch size and transaction boundary.

```go
poll, err := job.Select(pool, []string{"cleanup", "reports.*"},
    job.Runner[int64]{Queue: "cleanup"}.HandleTx(removeExpired),
    job.Runner[Report]{Queue: "reports.daily"}.Handle(sendReport),
)
if err != nil {
    return err
}
return (job.Worker{Queues: []job.Poll{poll}, Concurrency: 3}).Run(ctx)
```

- An empty list or a standalone `*` anywhere selects the lowest priority number across registered queues, then the lowest job ID. Grail keeps this ordering when a queue is paused. Solid Queue expands the wildcard into separate queues when pauses exist.
- Otherwise the first queue with available work wins. A trailing star expands a literal prefix in lexical order. Percent and underscore are ordinary characters. Overlapping patterns keep the earliest position. A continuously busy queue can starve later queues.
- Each pattern must match a registered handler at startup. This catches misspellings even when the database is empty. Register each name once. Workers leave jobs for other queues alone. Pauses and resumes take effect on the next claim.
- Global selection dispatches up to one batch per registered queue before comparing eligible jobs. Ordered selection stops at the first claim. The global priority index can still scan many rows when earlier jobs belong to paused or unregistered queues or are scheduled for the future.

## Concurrency across workers

`Worker.Concurrency` limits goroutines in one process. To limit jobs for one account across processes using the same PostgreSQL database, give them the same key when enqueuing.

```go
opts := job.Options{
    Concurrency: job.Concurrency{
        Key:   strconv.FormatInt(report.AccountID, 10),
        Group: "account-exports",
        Limit: 2,
    },
}
return reports.EnqueueWith(ctx, tx, report, opts)
```

Use the same `job.Concurrency` in [SQLite options](../examples/sqlite/README.md#limit-work-per-printer).

Omit `Concurrency` for unrestricted work. A nonempty key defaults to one slot and uses the enqueue queue as its group. Supply the same group on different queues to share capacity. A retry keeps the original key and group even if routed elsewhere. All outstanding jobs for one group and key must agree on the limit. PostgreSQL stores a SHA-256 digest of the length-prefixed group and key. The payload still contains the data you submit.

- **Admission.** A due job reserves a slot in its enqueue transaction. A future job waits until dispatch. A full key blocks new jobs by default. With `DiscardOnConflict: true`, the database deletes the conflicting job during admission. Enqueue still succeeds and the handler and stop callback never run for that job.
- **Release.** Success, failure, rescheduling and clearing release capacity in the same transaction. Blocked jobs compete in priority and job-ID order across the group. A retry goes through admission again. An immediate retry can compete with jobs already waiting. A delayed retry holds no slot during its delay.
- **Expiry.** A ready reservation lasts three minutes by default. Set `Duration` to change this interval. A paused queue can hold capacity until another job needs its expired slot. Once a worker claims a job, its renewable lease controls ownership. Transactional workers also hold the job row lock. After expiry a waiting job can take the slot and the former owner returns to the blocked set. The old claim token cannot finish, renew or free the new reservation. External handlers must still honor cancellation and use idempotency keys.
- **Dispatch.** Enqueue, release and polling advance the queue. A poll considers due schedules and expired holders with waiters in that queue. The [dedicated dispatcher](#dedicated-dispatcher) can also advance schedules and sweep blocked keys. A scheduled keyed job stays in the scheduled count until dispatch. See [bounded dispatch](#bounded-dispatch) for batch sizes and ordering.

`EnqueueAllWith` applies a single configuration to a COPY batch. For a batch with different keys or schedules, pass `[]job.Entry[T]` to `EnqueueBatch`. PostgreSQL locks distinct keys in consistent order within the statement. If you issue separate statements for multiple keys in one transaction, keep a consistent order among producers to avoid deadlocks.

[The PostgreSQL fixture](../internal/campfirepg/chat/verification.go) uses the normalized email address as the key for verification mail. Repeated requests wait their turn. Other recipients can proceed independently.

### Recovering blocked jobs

Add a shared maintenance poller to each worker that should perform periodic recovery.

```go
worker := job.Worker{Queues: []job.Poll{poll, job.ConcurrencyMaintenance(pool)}}
return worker.Run(ctx)
```

Use `job.MaintenancePoll` for application cleanup that can run once
a minute. Return the count processed, whether another page is due,
and any error. The worker rotates through other queues between pages.
Each process runs its own sweep, so make concurrent sweeps safe at the
database. [Campfire’s worker](../examples/campfire/cmd/worker/main.go)
trims the retained cable log in pages of 500.

If every waiter is locked when a holder finishes, the release trigger skips them. This can leave a free slot with nobody left to release it. Maintenance checks for these gaps and expired reservations on its first poll and at most once per minute thereafter. It runs as the worker rotates through pollers. Busy handlers can delay the next check.

Share one `ConcurrencyMaintenance` or `BatchMaintenance` poller among
the worker goroutines. While one goroutine runs a page, the others move
on to the next poller, even after the minute elapses. The interval runs
from the start of each sweep, including failures. Separate poller
instances and processes have independent timers.

Run `grail jobs:release-blocked 100` or call `job.SweepBlocked(ctx, pool, 100)` for one pass. The default CLI limit is 500 keys. The returned count is the number promoted. The limit bounds successful promotions and the capacity locks retained by the sweep. Finding those keys can scan the blocked backlog. Competing sweepers skip keys held by another transaction. A pass promotes at most one waiter per key and respects live leases. A second pass may find more capacity.

For a specific key, call `reports.Admin().ReleaseBlocked(ctx, pool, job.Concurrency{Key: accountID})` where accountID is a string. Supply the original Group if the key is shared. Only Key and Group identify the reservation. Stored settings govern admission. A false result with a nil error means no promotion occurred.

Recovery covers all queues, including paused queues and groups shared across queue names. It only changes eligibility. Pauses and worker selection still govern execution. The [PostgreSQL fixture recovery test](../internal/campfirepg/invitation_test.go) holds the second verification request locked during delivery of the first, then drains the worker after releasing the lock.

## Job batches

For SQLite see [batch maintenance and callbacks](../examples/sqlite/README.md#finish-a-batch-of-labels).
The examples below use PostgreSQL.

The database maintains counts on insert, deletion and terminal failure.

```go
id, err := job.StartBatch(ctx, tx, job.BatchOptions{
    Description: "Daily reports",
    Metadata: map[string]int64{"account_id": accountID},
    OnSuccess: job.BatchCallback{Queue: "reports.published"},
    OnFailure: job.BatchCallback{Queue: "reports.failed"},
    OnFinish: job.BatchCallback{Queue: "reports.audit"},
}, func(work pgx.Tx, id job.BatchID) error {
    return reports.EnqueueAllWith(ctx, work, values, job.Options{Batch: id})
})
if err != nil {
    return err
}
status, err := id.Status(ctx, tx)
```

Pass a pool to start a transaction, or an existing transaction for a savepoint. Pass the supplied transaction and batch ID to each participating enqueue. A plain enqueue in the same transaction stays independent. You can add members to a running batch with `Options.Batch`. Adding to a finished batch returns `job.ErrBatchFinished` and aborts that statement's transaction. Creation and startup commit together. An empty batch immediately attempts completion. If a selected callback requires a producer, a worker finalizes the batch.

`status.State()` reports pending before startup, enqueued while processing or awaiting callback recovery, and completed or failed after finalization. A batch with no pending jobs can still be enqueued. `status.Progress()` counts resolved members, including failures, and returns zero for an empty batch. Each logical job contributes one to the total across automatic retries. Completion includes discards, including admission conflicts and administrative clears. Only terminal failures count as failed. Manually retrying a parked job detaches it from the batch. The original failure remains in the count.

The queue spreads active batch counts over up to 16 rows. Use `id.Status`, `job.Batches` or the `grail_jobs.batch_status` view for exact counts. During processing, the underlying batch row includes only progress from counters that have drained.

Workers acknowledge jobs on different counters independently. Jobs sharing a counter can still wait for each other. The last acknowledgement on each counter transfers its totals to the batch row. Additions lock active counters and serialize with final completion.

Register each callback as a `job.Queue[job.BatchResult]`. Its payload snapshots the ID, description, JSON metadata, final counts and completion time. Set `Priority` or an absolute `At` on each callback as needed. Success or failure is enqueued first, then finish. These jobs have independent leases and retries. Processing order depends on queue selection and priority. Keep sensitive data out of metadata.

Descriptions and callback queue names must be valid UTF-8 without NUL.
`StartBatch` returns `ErrSerialization` before calling the batch body if
either check fails or metadata fails encoding. This prevents JSON encoding
from silently redirecting a callback by replacing malformed bytes with
the Unicode replacement character.

For callback-specific arguments, use `job.Callback` with a typed queue. Pass the resulting callback as `OnSuccess`, `OnFailure` or `OnFinish`.

```go
const failures job.Queue[job.BatchNotification[int64]] = "reports.failed"
callback, err := job.Callback(failures, accountID, job.Options{Priority: -5})
if err != nil {
    return err
}
opts := job.BatchOptions{OnFailure: callback}
```

The handler receives the snapshot plus `Arguments` containing the account ID. Arguments are serialized at configuration time. Callbacks support regular admission limits, scheduling and discard rules. Only the key digest is stored. A busy admission lock defers the callback pair for maintenance with SQLSTATE `55P03`. Callbacks cannot join another batch.

If a callback insert fails, the callback pair rolls back together. The resolved members stay resolved. The batch records the SQLSTATE in `CallbackError` and remains unfinished. A deadlock during callback insertion leaves the member acknowledgement intact. Serialization failures abort the poll transaction. For application producers, SQLSTATE 40001 leaves the callback immediately eligible for another poll with a fresh snapshot. If you passed an open transaction, retry the outer transaction. After a callback is enqueued, its own delivery failures use regular queue recovery.

Include `job.BatchMaintenance(pool)` alongside the worker's regular pollers.
A sweep starts on first use and at most once per minute. Each poll tries
up to 500 stalled batches. A full page keeps the sweep active on the next
queue rotation even if every callback failed. This lets `Worker.Drain`
reach later batches while giving ordinary jobs a turn between pages.
As with dispatcher maintenance, later pages skip batches started or
retried since the first page began. A database error ends the sweep.
Use `grail jobs:sweep-batches` or `job.SweepBatches` for one page.

Both the SQL sweeper and the application callback poller take the oldest eligible batch in their own group. The first attempt uses the batch start time. A retry uses the most recent failed attempt time. Batch ID breaks ties. Each poll skips locked batches, so concurrent workers may finish in a different order. The application poller also skips failures during their one-minute cooldown.

[Recovery tests](callback_order_test.go) cover mixed retries and first attempts, row contention and PostgreSQL plans.

### Callback enqueue hooks

SQLite workers use [sqlitejob.BatchCallbacks](../examples/sqlite/README.md#apply-a-policy-to-a-batch-report).
The PostgreSQL example below uses a producer with a pgx transaction.

Deploy the callback poller before setting `RequireProducer`. For example, a worker can prioritize notifications when all deliveries fail.

```go
const alerts job.Queue[job.BatchResult] = "reports.alerts"
producer := job.Producer[job.BatchResult]{
    Queue: alerts,
    AroundEnqueue: func(ctx context.Context, tx pgx.Tx, e *job.Entry[job.BatchResult], next job.Next) error {
        if e.Value.Failed == e.Value.Total {
            e.Options.Priority = -5
        }
        return next(ctx)
    },
}
poll := job.BatchCallbacks(db, job.ForCallbacks(producer))
opts := job.BatchOptions{
    OnFailure: job.BatchCallback{Queue: alerts, RequireProducer: true},
}
```

Use `opts` with `StartBatch`. Include `poll` in `Worker.Queues` alongside the callback delivery handler and `BatchMaintenance`. For a callback with custom arguments, set `RequireProducer` on the value returned by `job.Callback` and register a `Producer[job.BatchNotification[T]]`. [Stockroom](../examples/store/inventory/restock.go) uses this approach.

PostgreSQL selects success or failure, then finish. If either selected callback requires a producer, PostgreSQL keeps the drained batch unfinished. This works for empty batches, direct SQL and administrative clears. A worker locks one such batch with SKIP LOCKED and commits completion and both callback inserts together. Only marked callbacks run a hook. The others use ordinary callback insertion. A hook can change its custom arguments, priority, delivery time and concurrency key. The original batch result stays immutable. Returning nil without calling next skips that callback and rolls back its hook writes. The other callback can still enqueue.

Register every required producer on every callback poller. A missing producer, hook failure or panic before commit rolls back both callbacks. Members remain resolved. The poller records a PostgreSQL error code or `GB002` for application errors and retries after one minute. The poller returns the error to its worker, so a one-shot drain exits on failure. No worker means no completion for these batches. Use `grail jobs:batches` to inspect `AwaitingProducer` and `CallbackError`. The SQL sweeper and `grail jobs:sweep-batches` skip these batches.

### Database enqueue hooks

PostgreSQL enqueues callbacks in the transaction that finishes the batch. For a database rule that must run on every enqueue, including maintenance retries, install a trigger in an application migration. Use a queue dedicated to that callback. This example lets a quiet report skip its success notification while the finish notification still runs.

```sql
CREATE FUNCTION filter_report() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.payload->'Metadata'->>'quiet' = 'true' THEN
        RETURN NULL;
    END IF;
    RETURN NEW;
END
$$;

CREATE TRIGGER filter_report BEFORE INSERT ON grail_jobs.pending
FOR EACH ROW WHEN (NEW.queue = 'report.success') EXECUTE FUNCTION filter_report();

---- create above / drop below ----

DROP TRIGGER filter_report ON grail_jobs.pending;
DROP FUNCTION filter_report();
```

Returning NULL skips that insert and leaves the batch eligible to finish. Raising an exception rolls back both callback inserts and any trigger writes together. Keep network calls in the Go handler. A trigger on this queue also sees direct producer inserts.

### Batch administration

Use `grail jobs:batches` to see the latest 100 batches with counts and timestamps. Pass the last ID to fetch the next page. The CLI omits descriptions and metadata. `job.ClearBatches(ctx, pool, cutoff, 500)` deletes up to 500 successful batches finished before the cutoff. Failed batches remain for inspection.

## Recurring tasks

[SQLite schedulers](../examples/sqlite/README.md#schedule-recurring-work)
share the calendar and occurrence rules. To preview a schedule without
registering a job, use `job.ParseSchedule(expression, defaultZone)` and
call `Next(after)` on the result.

Run the scheduler separately from the workers. It only enqueues jobs. Workers still control claims, pauses and retries.

```go
task, err := job.Recurring("daily_report", "every weekday at 9am",
    reports, report, job.Options{Priority: -2})
if err != nil {
    return err
}
return (job.Scheduler{
    Static: []job.Task{task},
    TimeZone: "America/Toronto",
    BatchSize: 500,
    Concurrency: 2,
}).Run(ctx, pool)
```

Use five cron fields with optional leading seconds, named schedules such as `@hourly`, or elapsed intervals such as `@every 30s` in positive whole seconds. Grail also translates common Solid Queue phrases to cron at registration. Workers only need Go and time zone data. The [fixtures](testdata/calendar.rb) use Fugit to check calendar behavior.

| Schedule | Stored cron before applying a default zone |
| --- | --- |
| `every second` | `* * * * * *` |
| `every 5 minutes` | `*/5 * * * *` |
| `every 5 minutes at seconds 10 and 40` | `10,40 */5 * * * *` |
| `every 15 minutes from minute 2` | `2,17,32,47 * * * *` |
| `every hour at minute 12` | `12 * * * *` |
| `every 2 hours at minutes 0, 15 and 45` | `0,15,45 */2 * * *` |
| `at 5am every day` | `0 5 * * *` |
| `@noon America/Toronto` | `CRON_TZ=America/Toronto 0 12 * * *` |
| `every day at 00:40 and 15:40` | `40 0,15 * * *` |
| `every Thursday at 1 AM` | `0 1 * * 4` |
| `every Mon, Wed, and Fri at 9am` | `0 9 * * 1,3,5` |
| `every Friday through Monday at noon` | `0 12 * * 5,6,0,1` |
| `every weekday at noon` | `0 12 * * 1-5` |
| `every month` | `0 0 1 * *` |
| `every 29th of the month at noon` | `0 12 29 * *` |
| `every month on the first and the fifteenth` | `0 0 1,15 * *` |
| `every month on the last at 9pm` | `0 21 -1 * *` |
| `every month on the first and the last` | `0 0 1,-1 * *` |
| `every 3 months on day 31` | `0 0 31 */3 *` |

Compact intervals are case-sensitive. `every 3m` runs every three minutes. `every 3M at 9am` runs quarterly on the first day of January, April, July and October. The units are `s` or `sec`, `m` or `min`, `h`, `d` and `M`. These follow the same calendar boundaries as their full names. Grail stores the expanded cron schedule so another scheduler can continue it.

Use `from` or `starting at` to stagger jobs within a calendar field. For example, `every 15 minutes starting at minute 2` restarts at minute 2 each hour. Match the unit to the interval and use seconds or minutes 0–59, hours 0–23, days 1–31 or months 1–12. Grail rejects mismatched units even when Fugit ignores the mismatch.

Check the versions in your application lockfile when moving schedules. Grail follows Fugit 1.14.0 and EtOrbi 1.4.2 for these examples. Solid Queue’s development lockfile uses Fugit 1.11.1 and EtOrbi 1.2.11. That pair rejects the offset phrases above, counts alternating weeks differently and expands `SAT-TUE/2` to every day. Use `SAT,MON` for the same two days across versions.

Use `at seconds` to select seconds within each scheduled minute, or `at minutes` to select minutes within each scheduled hour. Both accept numbers from 0 through 59 and the abbreviations `sec` and `min` in singular or plural. For example, `every 5 minutes at seconds 10 and 40 every Sunday America/Toronto` runs 552 times on the 23-hour spring Sunday and 600 times on the 25-hour autumn Sunday.

Combine a weekday selection with a minute or hour interval in either order. For example, `every weekday every 15m from 9am to 5pm` runs through Friday at 4:45pm and resumes Monday at 9am in the task's zone. `every 2 hours at minute 12 every Sat and Sun` runs on weekends at 00:12, 02:12 and so on. Use explicit cron for seconds combined with weekdays. Fugit can restrict such a schedule to the first minute of each selected day.

Use `every day from Monday to Friday at 9am` for a daily run on an inclusive weekday range. Minute and hour intervals also accept weekday endpoints. For example, `every 2 hours from Fri to Mon at minutes 10 and 40` runs on Friday, Saturday, Sunday and Monday. Grail rejects `every 2 days from Mon to Fri` because cron would also run on weekends matching the day-of-month step.

Whole-hour windows follow Fugit's endpoint rules. `every weekday from 9am to 5pm` includes 5pm. `every 15 minutes from 9am to 5pm` ends at 4:45pm. For a minute interval ending at midnight, write `24:00`. An overnight weekday range applies the weekday to each run. For example, `every Fri from 10pm to 2am` runs at midnight, 1am, 2am, 10pm and 11pm on Friday. Use cron for fractional hours, multi-hour steps or an additional `at` clause. Grail rejects those combinations because Fugit can silently discard part of the request.

Use full weekday names or three-letter abbreviations. Specify one inclusive range with `-`, `to` or `through`, or list individual days with commas, `and` or `or`. Ranges can cross Sunday. Grail rejects mixtures such as `every Mon-Fri and Sun` because Fugit can silently omit the extra day. Spell out the list or use cron.

Cron hour `24` means midnight on the selected date. For example, `30 24 * * MON` runs at 00:30 on Monday. Fugit applies steps before converting hour 24 to 0. The range `24-2/2` selects hours 24 and 1 from the sequence 24, 0, 1, 2, so it runs at midnight and 1am. For a step starting at hour 0, write `0-2/2`. Midnight runs once even when both `0` and `24` occur in the same list.

Cron ranges can cross a field boundary. For example, `50-10/7 23-2 * NOV-FEB *` runs at minutes 04, 50 and 57 of hours 23, 00, 01 and 02 from November through February. Each field matches independently. The seven-minute step continues from 57 to 04 across the boundary. Date ranges use a 31-day cycle, so `30-2` selects days 30, 31, 1 and 2 where they exist. Use `-3-L`, `-3-last` or `-3--1` for the last three days of each month.

The start of a range determines how Grail counts dates. For example, `-5-L/2` runs on the fifth-to-last, third-to-last and final days. Steps keep their phase even when the starting date falls outside a short month. With a positive start, Fugit treats any negative endpoint as day 31. Both `28-L` and `28--2` select the 28th through the end of the month. To stop one day early, use a relative start as well, such as `-5--2` for the four days before the last day.

Cron accepts both `0` and `7` for Sunday. A range can cross Sunday. For example, `0 9 * * FRI-MON/2` runs on Friday and Sunday at 9am. Grail expands this to `0 9 * * 5,0` when registering the task. Steps start at the first day of the range. `0-7` covers the week, while `7-0` covers Sunday alone. Use explicit endpoints for stepped ranges. Grail preserves the cron library's existing `MON/2` meaning of Monday, Wednesday and Friday. Fugit treats that shorthand as Monday alone.

A monthly date skips months that lack that day. The 31st skips April, and the 29th skips February in non-leap years. For multiple dates use `every month on days 1, 15 and 31` or `every month on the 1st and 15th`. Grail rejects `every 1st and 15th of the month` because Fugit drops the second date.

Use `every day from the 28th to the 2nd at 9am` for a closing period that includes both endpoints. February contributes only the dates it has. For a window ending on the final day, use `every month from the 28th to the last at noon`.

For [month-end inventory](../examples/store/report_test.go), use `every month on the last at 9pm`. Cron accepts `L`, `last` or `-1` for the final local date. Count backward through `-31`. For example, `0 9 -2 * *` runs at 9am on the second-to-last day. Short months skip offsets that fall outside the month. Use individual negative days, a comma-separated list or a range with two negative endpoints. For example, `-5--1/2` selects the fifth-to-last, third-to-last and last days. Upgrade all schedulers before registering these tasks so every replica can advance the stored expression.

When dates and weekdays are combined, Fugit first removes explicitly selected months that cannot contain any requested date. For example, `0 9 31 APR,MAY MON` runs on Mondays in May and on May 31. Grail stores `0 9 31 5 MON` so a second scheduler applies the same rule. February qualifies for the 29th even in common years. With an unrestricted month (`*` or `JAN-DEC`), Mondays in every month qualify. A relative date such as `L` also keeps every selected month. Static schedules update at the next sync. Re-register affected dynamic tasks to update their stored months.

Fugit treats `1-31` as an unrestricted day of the month. Grail stores it as `*` on registration. Thus `0 9 1-31 * MON` runs only on Mondays. An explicit list such as `1-30,31` still participates in the union with Monday and runs every day. Re-register existing dynamic schedules to apply range normalization.

Use `0 17 * * FRI#L` to review inventory at 5pm on the last Friday of each month. `MON#1` means the first Monday and `5#-2` means the second-to-last Friday. Use three-letter weekday names or numbers (0 and 7 both mean Sunday). Positions run from 1 through 5 or -1 through -5, with `L` and `last` equivalent to -1. A missing fifth occurrence skips the month. With both day fields restricted, either can match. For example, `0 9 15 * WED#2` runs on the 15th and on the second Wednesday. Use cron for these schedules. Fugit can parse the English phrase as a one-time date. Upgrade all schedulers before registering these expressions.

Append `&` to either day field to require both matches. For example, `0 17 1-7 * MON&` runs on the first Monday at 5pm. Without `&` it runs every Monday and every day from the 1st through the 7th. A date that meets both conditions runs once. `0 9 L * MON-FRI&` skips months that end on a weekend. Upgrade every scheduler before using `&`.

Use `0 9 * * MON%2` for alternating Mondays at 9am and `0 9 * * MON%2+1` for the opposite weeks. The count starts with week zero on Monday, December 31, 2018 in the task's zone, following EtOrbi 1.4's default. It continues across years and clock changes. A positive period and optional nonnegative offset fit signed 64-bit integers. The offset wraps modulo the period. Mix weekdays as in `0 9 * * SUN%2,TUE%3+2`. For weekday rules the scheduler searches up to 401 years for the next occurrence. Older EtOrbi versions and customized week anchors can give different dates. Upgrade all schedulers before registering these expressions.

For [Stockroom inventory reviews](../examples/store/report_test.go), `every day at nine am, noon or five pm` schedules three reviews in the store's zone. Use commas, `and` or `or` between times. Each time stands alone, so `nine and five pm` means 09:00 and 17:00. Hour 24 means hour 0 on the selected day, including `every Thursday at 24:30`.

Grail accepts English minute names from `zero` through `fifty-nine` after a named hour. Use hyphens in compound numbers, as in `every day at eleven forty-five pm`. Fugit 1.14.0 rejects some names such as `fourteen` and `forty-five`. Use numeric times when sharing these schedules with Solid Queue.

Each task must fit one cron expression. Use separate tasks for 00:40 and 15:20 so the scheduler never adds 00:20 or 15:40. Calendar steps reset at field boundaries. Use `@every 7m` for elapsed intervals across hours. The phrase parser covers a subset of Fugit. Unsupported phrases return errors. Grail snapshots typed JSON arguments at construction. Use stable application IDs to read fresh data at execution.

**Time zones.** The default is UTC. `Scheduler.TimeZone` accepts an IANA name, a [Rails time zone name](../calendar/zones.gen.go) or a fixed UTC offset. Give an individual task an explicit zone with `CRON_TZ=Europe/Madrid 0 9 * * *` or `every day at 9am Europe/Madrid`. The explicit zone wins. Use a named zone in place of machine-local time so replicas agree. Keep time zone data consistent across hosts. Clock changes skip nonexistent local times and schedule both instants of a repeated time.

In a phrase, put the zone after either clause. `every day in Europe/Madrid at 9am`, `every day at 9am in Europe/Madrid` and `at 9am in Europe/Madrid every day` store the same expression as `0 9 * * * Europe/Madrid`. A phrase also accepts `on` before the zone. Cron takes the zone directly. Single-component IANA names such as `Japan` and `NZ` require matching zone files on every scheduler. Prefer regional names like `Asia/Tokyo` and `Pacific/Auckland` for portability.

For a clock that stays at a fixed offset all year, use `every day at 9am -03:30`, `0 9 * * * -0330` or `CRON_TZ=-03:30 0 9 * * *`. All three run at 12:30 UTC, even when the scheduler's default zone observes daylight saving time. Signed offsets accept quarter-hour steps from `-14:00` through `+14:00`. Grail honors the sign of `-00:30` and accepts offsets of twelve hours or more. EtOrbi 1.4.2 interprets that negative half hour as positive and rejects hours above eleven. Upgrade every scheduler before registering fixed offsets. The execution environment's time zone is a separate setting.

`task.Expression()` returns the task's cron expression. Static sync applies the default to a copy and stores the effective expression. For a preview or dynamic registration with the same default, call `resolved, err := scheduler.Resolve(task)`, check the error, then use `resolved.Next(after)` or `resolved.Schedule(ctx, tx)`. A later change to the scheduler default leaves existing dynamic registrations alone.

**Static configuration is authoritative for the entire database.** Use identical lists on all replicas. At startup `Run` calls `Sync` to replace the static list atomically. Passing nil preserves existing schedules and still polls them. An explicit empty slice removes all static tasks. A changed expression starts from database time. An unchanged expression keeps the next scheduled instant, including when the payload changes.

For runtime registration, call `task.Schedule(ctx, tx)` in a transaction and enable `Dynamic: true` on the scheduler. Duplicate keys fail. Only dynamic tasks can be removed with `job.Unschedule(ctx, tx, key)`. Removing a task leaves pending jobs intact. Use `grail jobs:recurring` to inspect schedules, next times and the most recent retained enqueue times without exposing arguments.

### Recurring enqueue hooks

Register a typed producer on the scheduler to apply an [enqueue hook](#enqueue-and-perform-hooks) to every static or dynamic task for its queue. For example, with the report producer above, configure the scheduler before calling `Run` or `Tick`.

```go
scheduler := job.Scheduler{
    Static: []job.Task{task},
    Producers: []job.ScheduledProducer{producer.Scheduled()},
}
```

For [SQLite](../examples/sqlite/README.md#refresh-a-recurring-label),
supply `sqlitejob.Scheduled(queue, hook)` in `Scheduler.Producers`.
The hook takes a managed `*sqlite.Tx`, a pointer to the typed entry and
`job.Next` after the context. The scheduler serializes writes on SQLite.

Register the same producers on **every scheduler replica**. The database stores schedules and job arguments. Each scheduler supplies its own Go code. An unconfigured scheduler will enqueue directly. Use database constraints for rules that must hold across different scheduler versions. Duplicate registrations for a queue are rejected.

The scheduler locks the due task and checks its execution history before calling the hook. Use `job.CurrentOccurrence(ctx)` to read TaskKey, Queue and the original ScheduledAt. The hook receives the latest stored payload and priority. Changing the entry affects only this occurrence. Setting At delays eligibility while preserving the original execution marker. An empty Concurrency inherits the stored settings because only the digest of the original key is available. Supply a new key to replace them. A recurring job cannot join a batch.

Keep hooks short and use the supplied transaction. A hook returning nil without calling next rolls back its own writes and advances the schedule without a job or marker. A hook error or panic before commit leaves the occurrence due. After a commit callback panics, Tick counts the committed job and returns an error. Observers receive one EnqueueRecurring event per attempt. See [Campfire’s cleanup check](../internal/campfirepg/maintenance.go) and [failure and concurrency tests](scheduled_producer_test.go).

### Scheduling a backlog

`Tick` attempts at most one due occurrence per task. It fixes the database time cutoff and highest visible task ID on its first read. Each page advances by task ID, so advancing next_at on an overdue task cannot move it into a later page. A task created with a higher ID waits for the next tick. The pages are separate reads. There is no global chronological ordering across tasks.

`BatchSize` defaults to 500. It limits due rows read at once and the number of static configuration writes sent together in a pgx batch. The scheduler releases the page reader before processing the rows. Static configuration changes across all pages still commit together. Tick processes every page, including those following a failed task. Its return value counts successful enqueues and joins task errors.

`Concurrency` defaults to one. A connection or an explicit transaction runs serially. For more parallelism, pass a `*pgxpool.Pool` and set Concurrency above one. The scheduler runs up to that many enqueues within one page and waits for them before reading the next. Size the pool for other workers and supervisor heartbeats too. An observer can receive simultaneous events in any order. The supervised process reports its configured concurrency and the number of active enqueue attempts at each heartbeat.

The default enqueue uses one PostgreSQL statement. A registered producer runs the equivalent steps in a transaction with a savepoint for the hook. It locks the task with SKIP LOCKED, checks the expected instant, expression and queue, then advances the schedule, inserts the job and records the unique task key and instant. Contention or a stale selection skips the attempt. A payload change with an unchanged schedule and queue takes effect immediately. A failed enqueue leaves the instant due. When passing an explicit transaction, each attempt uses a savepoint and all successes remain provisional until the outer commit. A concurrency discard advances the schedule without recording a job. External delivery still needs idempotency.

The default polling interval is 250 ms. The scheduler advances from the scheduled instant and catches up after downtime. Choose a polling interval shorter than the shortest schedule. A large backlog on one task takes multiple ticks even when other tasks can enqueue in parallel.

Execution history survives job completion. `job.ClearRecurring(ctx, pool, cutoff, 500)` removes at most 500 markers older than the cutoff whose jobs have left the queue. Pruning allows replay of those instants. The baseline refuses rollback while tasks or execution history remain.

## Bounded dispatch

A scheduled job without concurrency limits becomes claimable when its timestamp arrives. A keyed job first needs admission. Each poll selects up to 500 due keyed jobs by scheduled time, priority and job ID. Locked rows are skipped. The limit applies before grouping by key, so thousands of jobs for one account still advance in batches. Each poll can also recover expired reservations on up to 500 keys. A shared key can affect waiting jobs on another queue.

Set `Runner.DispatchBatchSize` to tune both limits. Zero selects the default. A full batch can consist entirely of blocked or discarded jobs. If a poll finds no claim in that case, the runner commits its progress and polls again before returning idle. When using an explicit outer transaction, that transaction still owns the locks until commit.

Use `Admin.DispatchNext` or `grail jobs:dispatch reports 100` to advance one
queue by up to 100 jobs. The result counts due keyed jobs processed, including
those blocked or discarded on conflict. Recovery of expired reservations is
separate from this count. A paused queue can still admit work. Pausing stops
claims.

### Dedicated dispatcher

For SQLite, see [dispatch scheduled jobs](../examples/sqlite/README.md#dispatch-scheduled-jobs).
The following supervisor example uses PostgreSQL.

```go
dispatcher := job.Dispatcher{BatchSize: 100}
return (job.Supervisor{}).Run(ctx, pool, dispatcher.Process("admission"))
```

The `grail_jobs.key_limits` table has one row per outstanding concurrency key, including parked
failures. Removing the last job frees that key for a different limit.
A bulk insert of future jobs checks capacities with row locks and leaves
slot allocation to dispatch. This also applies to scheduled batch members.

Immediate admissions, retries, release and dispatch share the same capacity rows.
A bulk COPY can reserve many distinct keys in one
transaction without consuming a PostgreSQL advisory lock per key. Workers
and dispatchers skip busy capacity rows when polling. Producer transactions
can wait for a competing enqueue. A batch completion callback already holds
its batch lock, so it uses NOWAIT on an existing key. If a competing first
insert is still invisible, PostgreSQL applies a 1 ms lock timeout just to
the reservation helper. Contention records SQLSTATE 55P03 for later retry.

Both queue-specific and global dispatch skip locked capacity before counting
the page. Global dispatch also checks expired owners with blocked waiters.
A failure callback sharing a concurrency key sees the released slot once
the failed member has been updated.

Separate queue-specific and global page selection lets
PostgreSQL use the ordered queue index with a generic plan. Run
`go test ./job -run TestDispatchPlans -bench BenchmarkIdleDispatch` with
`GRAIL_TEST_URL` set to check both plans and measure an idle queue.

Dispatch and maintenance skip a busy capacity row, expired owner or waiter without
spending a place on the recovery page. PostgreSQL uses a subtransaction
per candidate key to release locks on a missed transfer. A heavily
contended page can probe more keys than its limit. Each recovery pass
moves at most one waiter per key. Shared groups still choose the highest
priority available waiter across queues.

A dispatcher can run independently of handlers. It admits one page across
**all queues** ordered by scheduled time, priority and job ID, skipping
locked rows. The default page size is 500. It polls again immediately after
progress and waits `Interval` (one second by default) after an empty page
or error. Multiple instances can share the workload. A busy concurrency key
can delay admission until a later poll.

For one page, call `dispatcher.DispatchNext(ctx, db)` or run
`grail jobs:dispatch-all 100`. This operation leaves periodic maintenance to
the running service. The global `DispatchScheduled` event has an empty queue.

`Dispatcher.Run` also starts a maintenance goroutine. It checks blocked jobs
and retries stalled batch callbacks immediately and then every
`MaintenanceInterval` (ten minutes by default). Both sweeps use the dispatch
batch size. Blocked job recovery attempts one page per cycle. Batch recovery
continues after each full page of attempts, even if all callbacks failed.
Each page commits separately. After the first page the dispatcher skips
batches started or retried since that page began, using PostgreSQL time.
This keeps a failing callback from repeatedly filling the next page.
Another dispatcher can still retry it independently. Locked rows can wait
until the next cycle. Observers receive one `SweepStalledBatches` per page,
including the final empty check after an exact multiple of the page size.

Set `DisableConcurrencyMaintenance` or `DisableBatchMaintenance`
to skip either sweep. Disabling both removes the maintenance goroutine.
Allow pool capacity for admission, maintenance and supervisor heartbeats.
Error handlers and observers can run concurrently. Stop hooks run after
maintenance shuts down. For an unsupervised service use
`dispatcher.Run(ctx, pool)`.

Inspect effective settings with `grail jobs:processes`. The `Dispatcher`
object contains the page size, enabled sweeps and durations in nanoseconds.

## Supervising workers and schedulers

To validate a group in a deployment check, build the same children that
the worker command passes to `Run`. Return the first error to the caller.

```go
return supervisor.Check(worker.Process("labels"), scheduler.Process("clock"))
```

Use `CheckSQLite` for `RunSQLite` on either supervisor. For Unix
children, `ExecSupervisor.Check` and `ExecSupervisor.CheckSQLite`
also validate boot and shutdown deadlines. A standalone worker or scheduler has its own `Check()`.
Startup repeats these checks automatically. They run without a database,
polls or lifecycle hooks. Validate dependencies when constructing each poll.
Conflicts with dynamic tasks are detected when startup syncs the schedule.

For example, `go run ./cmd/passwords check` in a generated shop also opens
the database, checks migrations, opens the outbox and builds the mailer.
It exits before claiming jobs or writing mail. It cannot prove the outbox
is writable or a delivery provider is reachable.

Direct calls to `Worker.Run`, `Worker.Drain` and `Scheduler.Run` remain available without registration.

```go
ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
defer stop()
ctx = job.WithObserver(ctx, job.LogEvents(nil))
return (job.Supervisor{}).Run(ctx, pool,
    worker.Process("delivery"),
    scheduler.Process("calendar"),
)
```

Import `github.com/mbriggs/grail/job/sqlite` as its declared name
`sqlitejob`. The transaction type `*sqlite.Tx` comes from
`github.com/mbriggs/grail/record/sqlite`.

For SQLite, install the [registration](sqlite/migrations/012_register_sqlite_jobs.sql)
and [dispatcher metadata](sqlite/migrations/013_describe_sqlite_jobs.sql)
migrations. Use the same SQLite file for
the supervisor and the queues. Keep transactions short so heartbeats
can acquire the writer. A busy timeout shorter than the heartbeat
interval leaves time to report contention and retry.

```go
clock := sqlitejob.Scheduler{Static: []sqlitejob.Task{daily}}
dispatch := sqlitejob.Dispatcher{BatchSize: 100}
return (job.Supervisor{}).RunSQLite(ctx, db,
    worker.Process("delivery"), clock.Process("clock"), dispatch.Process("dispatch"))
```

Inspect registrations with `job.SQLiteProcesses(ctx, db)` or point the
CLI at the file with `GRAIL_SQLITE_PATH`. Use `grail jobs:recurring` to
inspect the shared schedule. Static tasks synchronize once when the group
starts. A replacement scheduler reads the current rows, preserving edits.
A replacement dispatcher runs batch recovery on its first pass. Omit
either service if it runs elsewhere.

A supervisor runs one or more named services in goroutines. Names must be unique within a group. At most one scheduler owns the group's static list. The supervisor validates configuration, synchronizes that list and registers the group in one startup transaction. Startup errors return to the caller. Each replacement gets a fresh process ID and retains the group identifier. Multiple replicas can use the same service names.

- `grail jobs:processes` lists the host, OS PID, supervisor identifier, service name, concurrency, heartbeat and expiry. Active is a sample of running job attempts at the last heartbeat. Short attempts can fall between samples.
- A registration renews every minute and expires after five minutes by default. Configure `Heartbeat` and `Timeout` on the supervisor. Allow pool capacity for heartbeats while handlers are using connections. A failed heartbeat leaves the previous deadline unchanged. PostgreSQL checks the previous expiry under the row lock, so a heartbeat queued before expiry can still arrive too late. A registration that has expired cannot be renewed.
- A lost registration or a panicking poller stops that service. Its worker drains using the configured grace period. After it exits, the supervisor waits `RestartDelay` (one second by default) and registers a replacement. Siblings continue. Normal handler panics use job retry rules. An application error handler supplied via `Supervisor.OnError` must be concurrency-safe and return promptly.
- On cancellation, heartbeats continue through the drain. The supervisor waits for the services to exit and attempts to deregister each one. Handlers must cooperate with cancellation. Use a service manager to restart the Go executable if the OS process dies.
- Pruning runs on startup and every timeout interval in pages of 50. `grail jobs:prune-processes` prunes one page of expired registrations. PostgreSQL skips locked rows. SQLite uses one writer turn. Grail uses independent renewable job leases. Pruning cannot cancel or reclaim a live lease. After a crash, jobs become eligible when their own leases expire.

After pruning, check `grail jobs:status labels` alongside `grail jobs:processes`.
A missing worker can still have a running handler. For example, three
labels share one printer slot. While the first job's lease is live,
one job stays claimed and two stay blocked. Once the lease expires,
a poll can transfer the slot to the second label. The first label then
competes again with its original ID. A late acknowledgement from its
old handler returns `ErrClaimLost`. Deduplicate external effects by job
ID even if the worker has disappeared from the process list.

### Separate worker processes

For a standalone Unix command, use `ExecSupervisor` to isolate workers, dispatchers and schedulers. [Stockroom](../examples/store/main.go) runs its delivery and maintenance queues this way with the `workers` command. Keep `Supervisor.Run` for embedding services in an existing process.

```go
supervisor := job.ExecSupervisor{
    Supervisor:      job.Supervisor{RestartDelay: time.Second},
    BootTimeout:     30 * time.Second,
    ShutdownTimeout: 35 * time.Second,
}
return supervisor.Run(ctx, pool,
    delivery.Process("delivery"),
    maintenance.Process("maintenance"),
)
```

For SQLite, use `supervisor.RunSQLite(ctx, db, children...)`. Each
invocation must open the same file and construct its polls with its
own pool. In-memory databases cannot share registrations across
processes and fail at startup. The parent synchronizes static schedules
before launch. Each child registers separately. A failed launch can
leave the new schedule in place.

Use `job.Supervisor` to run services as goroutines in one process.
Both `ExecSupervisor` entry points require Unix.

The parent launches the same executable with the same arguments for each named service. Each service starts in a separate Unix process group so the supervisor handles foreground terminal signals, including QUIT during child startup. The supervisor signals or kills only its direct children. Handlers that launch commands own their cancellation and cleanup. Every invocation must construct the same service list, open its own pool, call Run and exit when Run returns. Keep application initialization repeatable. Reserve `GRAIL_JOB_CHILD` and file descriptors 3 and 4 for the startup handshake. Build the executable before running it so the service manager can signal the supervisor directly. Budget database connections for the parent and each child pool.

The parent validates configuration, checks the process registry and synchronizes static schedules before starting children. Each child registers under the group ID with its own PID and heartbeat. Registration occurs before service start hooks. Polling waits until those hooks finish and the parent acknowledges readiness. Observe `ChildReady` and `ChildExited` in the parent with `Event.ChildPID` and `Event.ProcessName`. The supervisor lifecycle runs in the parent. Service hooks run in the corresponding child.

- An unexpected exit, including a clean exit, restarts that service after `RestartDelay`. Siblings keep running. A boot that exceeds `BootTimeout` (five minutes by default) triggers a kill and reports `ErrBootTimeout` through OnError.
- Cancellation, SIGTERM or SIGINT starts a drain. Set `ShutdownTimeout` longer than the worker's grace period to allow time for cleanup. The default is 35 seconds. At the deadline the parent kills the child and reports `ErrShutdownTimeout`. SIGQUIT to the parent skips the grace period.
- The parent waits for each child to exit and cleans up its registration before replacement. A killed child cannot run exit hooks. External jobs retain their renewable leases until expiry. Transactional work rolls back when the connection closes. Make external effects idempotent.
- If the parent dies, children detect the closed control pipe and drain independently. In that case there is no parent to enforce the hard deadline. Use a service manager to restart the supervisor and bound unresponsive processes.

See [subprocess tests](exec_unix_test.go) and Solid Queue's `fork_supervisor.rb`, `processes/runnable.rb`, `processes/supervised.rb` and `supervisor/signals.rb`.

### Process lifecycle hooks

Set `Lifecycle` on a worker, scheduler, dispatcher or supervisor. Each service owns
its hooks. A replacement starts a new lifecycle with a new registration ID.

```go
scheduler.Lifecycle.Start = []job.ProcessHook{
    func(ctx context.Context, p job.ProcessInfo) error {
        slog.InfoContext(ctx, "scheduler ready", "name", p.Name, "id", p.ID)
        return nil
    },
}
```

- **Start** runs after validation and schedule sync. The supervisor commits
  group registration before running its start hooks and launching children.
  A service with failed startup has no lifecycle callbacks.
- **Stop** runs when polling stops. A worker may still have active handlers.
  Its grace period includes time spent in stop hooks. The supervisor's stop
  hooks can overlap child shutdown.
- **Exit** runs once the service has drained. Child exit hooks finish before
  deregistration. Supervisor exit hooks run after all children finish cleanup.

Each list runs synchronously in order. Stop and exit hooks receive a context
without the service cancellation or deadline. Give external calls a timeout.
An error or panic causes a `ThreadError` event, a report and an `OnError`
call. Remaining hooks still run. Use validation for mandatory prerequisites.
Hooks shared by services must be concurrency-safe.

`Worker.Drain` runs one serial lifecycle. `Scheduler.Tick` processes a single
tick without lifecycle callbacks. `ProcessInfo.Concurrency` gives the worker
or scheduler limit, one for a dispatcher, or the number of children for a supervisor. Dispatcher hooks also receive `BatchSize`. Only supervised
children have a name and registration ID.

## Job events

Pass an observed context to producers, workers, queue administration or the scheduler. Stockroom and Campfire enable structured logging for their worker commands.

```go
ctx = job.WithObserver(ctx, job.LogEvents(slog.Default()))
return worker.Run(ctx)
```

[BenchmarkIdlePoll](poll_bench_test.go) measures a warm `PerformOne`
including pool checkout, transaction control and the empty result. With
promotion capture available, the observer adds setup and drain statements.
A no-op observer isolates this cost from logging.

| Jobs in queue | Plain | Observed |
| --- | --- | --- |
| Empty | 131 µs | 166 µs |
| 20,000 unkeyed jobs scheduled tomorrow | 67 µs | 106 µs |
| Client statements per poll | 3 | 5 |
| Allocations per poll | 32 | 54 |

Medians of three 500 ms runs on an Apple M5 Pro, Go 1.27.3, PostgreSQL
18.7 over a local socket. The pgx trace counts each server function call
as one statement. PostgreSQL chooses plans based on statistics and
execution history, so an empty table can have a different plan.

Solid Queue selects from ready executions. Grail stores future jobs and
ready jobs together. The [poll function](migrations/001_job_baseline.sql)
checks the earliest nonfailed timestamp with the existing pending_ready
index inside the claim statement. A queue with nothing due can skip
walking the priority index. Dispatch still runs first. A due timestamp
alone says nothing about priority, locks, pauses or concurrency slots.
A blocked job can still cause a scan. Global priority selection across
multiple queues keeps its own query.

Before the due-time check the same future backlog took 1,099 µs plain and
1,141 µs observed. The [generic plan test](dispatch_plan_test.go)
measured 408 shared buffer accesses before and three after in the
candidate lookup. The [upgrade test](install_test.go) checks priority
and locked rows across rollback and reinstallation. A separate probe
with one high-priority ready job ahead of the backlog measured 104 µs
before and 110 µs after, including a savepoint and rollback per claim
in a warm transaction (three 250 ms samples, forced generic plan).
This optimization targets idle queues.

Repeat with a disposable `GRAIL_TEST_URL` and
`go test ./job -run '^$' -bench '^BenchmarkIdlePoll$' -benchtime=500ms -count=3`.

For metrics or traces, supply a `func(context.Context, job.Event)` instead. The observer applies to this context and its children. A nested observer replaces its parent. Passing nil disables it. Inside a handler or terminal callback, `job.Current(ctx)` returns the current queue, job ID, attempt, priority and [submission times](#submission-times-and-priority). The original caller's context is unchanged.

| Event | Meaning |
| --- | --- |
| `Enqueue`, `EnqueueAt`, `EnqueueAll` | A single, scheduled or bulk producer call returned. Count is the number submitted. InTransaction indicates a caller-owned transaction. BatchID identifies a shared batch. Independent jobs and mixed batches report zero. An empty bulk call emits nothing. |
| `EnqueueRecurring` | The scheduler attempted an occurrence. Check TaskKey, ScheduledAt, JobID, Skipped and Err. Another scheduler may already own a skipped occurrence. |
| `ThreadError` | Infrastructure failure. Operation identifies the failed step, Err carries the error, and ProcessID identifies the registration when available. The observer runs before report subscribers. |
| `ProcessRegistered`, `ProcessStopped`, `ProcessesPruned` | Supervised service lifetime and stale registration cleanup. Worker events carry the current logical ProcessID. |
| `DispatchScheduled` | Admin.DispatchNext or Dispatcher.DispatchNext processed scheduled jobs or returned a database error. Count is the requested limit. Affected includes schedules that were blocked or discarded. A failed statement or commit reports zero affected jobs. A canceled poll that read no jobs returns the cancellation to its caller and emits no dispatch event. |
| `BatchProgress` | A member resolved with work still pending, or the batch is waiting for a callback producer or SQLite maintenance. TotalJobs, PendingJobs, CompletedJobs and FailedJobs reflect the acknowledgement transaction’s snapshot. |
| `FinishBatch` | The batch finished, including batches with failed members. Empty batches and successful sweep recoveries have no JobID. |
| `BatchProgressError` | CallbackError carries the SQLSTATE or application code when callback enqueue stalled. Err reports a failed status read. The member’s own outcome is reported separately. |
| `SweepStalledBatches` | Count is the number of stalled batches retried. Affected is the number finalized. LogEvents warns when any remain stalled and logs idle sweeps at debug level. |
| `ClearFinishedBatches` | Count is the requested limit. Affected is the number of successful batches removed. |
| `ReleaseBlocked` | A single-key call or sweep tried a specific waiter, or PostgreSQL automatically promoted a blocked job. JobID, Queue and Released identify the outcome. ConcurrencyDigest holds the stored key digest in hex. LogEvents omits it. A direct call also reports storage errors. No waiter means no per-job event. |
| `ReleaseManyBlocked` | SweepBlocked finished. Count is the key limit and Affected is the number promoted. Duration covers the sweep. A successful empty sweep logs at debug level. |
| `Polling` | Worker.Run or Worker.Drain finished a poll. Count is one when the poller reported work and zero when idle. Duration includes any execution inside the poll. |
| `Claim` | A worker acquired one job or encountered a storage error while claiming. Duration includes pool wait and admission pages. Idle polls emit no Claim. |
| `Started` | An attempt began, before decoding. |
| `Completed`, `Discarded`, `Failed` | The worker acknowledged success, discarded the job or parked it for inspection. Cause carries the handler or policy error, including for a handled discard. |
| `ContinuationResumed` | The handler entered with saved progress. Step identifies the interrupted step when there is one. |
| `StepSkipped` | The worker recognized an already completed step. Its body did not run. |
| `StepStarted` | Step execution began. Resumed indicates an incomplete step from an earlier attempt. |
| `ContinuationInterrupted` | The handler requested a pause. Reason is `PauseRequested`, `WorkerStopping` or `StepIsolation`. |
| `StepFinished` | The step returned or panicked. Duration measures the step. Reason identifies a cooperative pause and Cause identifies an error. |
| `ResumeScheduled` | A continuation was scheduled. Wait and RetryQueue describe the next attempt. Cause reports a triggering error when present. |
| `RetryScheduled` | The next attempt was scheduled. Rule, RetryQueue and Wait describe the decision. |
| `Interrupted` | The worker could not confirm the outcome. Err carries the lease, storage or commit error. Cause can also hold a handler failure. |
| `RetryFailures`, `DiscardFailures`, `ClearReady` | Queue administration returned. Affected includes completed pages on a partial clear. |

The five step and continuation events carry an independent `event.Continuation` snapshot. It includes the step name, the number of completed steps and the most recent completed step. At a boundary between steps, Step is empty. A resumed job can skip several completed steps before starting a new one. Step names appear in structured logs, so keep them static and free of application data. The snapshot omits cursor values. Application errors can still contain sensitive data.

For a paused page, expect `StepStarted`, `ContinuationInterrupted`, `StepFinished`, then `ResumeScheduled`. An interruption request can still fail. A failed checkpoint write yields `Interrupted` with the storage error. An external step that returns an error after making progress can produce `StepFinished` and `ResumeScheduled` without a pause request. Only the acknowledgement determines the durable outcome. Events emitted within an outer transaction remain provisional until commit.

Solid Queue can claim several jobs in one operation. Grail claims one per worker poll. For a successful job, a worker observer sees Claim, Started, Completed and Polling in that order. A direct call to PerformOne or WorkOneTx omits Polling. An idle claim poll can still release a waiter in another queue. A maintenance poll can also emit a sweep summary. LogEvents uses debug level for successful polls and error level for failed polls. The runner’s internal admission work is part of claim timing. DispatchScheduled only covers explicit DispatchNext calls. Sweep results are collected before notification, so an aborted statement emits only the failed summary. Events inside an explicit transaction remain provisional until commit.

#### Automatic releases

On PostgreSQL a job observer receives `ReleaseBlocked` when an acknowledgement, admission, poll, dispatch or administrative operation moves a blocked job into a slot. The event names the waiter that acquired the slot. A shared concurrency group can put that waiter in a different queue. A new job acquiring its first slot emits no release event. Automatic releases have `Released=true` and zero duration. Explicit releases and sweeps still report their own attempts once.

On a pgx pool or connection, Grail collects these transitions in a short transaction and emits them after commit. With `record.Transaction`, delivery waits for the outer commit. Rolling back a savepoint removes its transitions. A caller-owned raw pgx transaction gets provisional events marked `InTransaction`. For application SQL, use `job.ObservePromotions(ctx, db, func(tx pgx.Tx) error { ... })` and run the statements on that handle. Nested operations share the outer observer. This is local instrumentation. A process crash after commit can lose notifications.

Capture uses a transaction-local setting and creates a session-local temporary table on the first automatic release. Rows contain ordering information, a key digest, the job ID and queue. Grail drains the rows before commit and PostgreSQL clears any remainder on commit. Observed operations add round trips for setup and collection. Without an observer, no capture queries run. Roles without database TEMP privilege and narrow adapters exposing only Exec or QueryRow retain ordinary job events without automatic releases.

Observed external workers open a short transaction for acknowledgement after the handler returns. A batched acknowledgement reads the counts inside a savepoint before committing. Observers receive the terminal outcome with BatchID followed by one batch event. Retries and interrupted attempts emit no progress. Concurrent workers can report snapshots out of order. Use `id.Status` for the latest counts.

An observed sweep emits each recovered `FinishBatch` before its summary. Repeated stalls appear in the summary. Direct SQL and implicit admission discards update database counts without individual worker events. An empty batch can finish during startup. The observer never receives batch descriptions, metadata or callback arguments.

An observed `Admin.ClearReady` or `Admin.ClearReadyInBatches` on a pgx pool, connection or transaction reports one batch event per affected batch per delete statement. Events arrive in batch ID order before the final `ClearReady` summary. Each has the cleared Queue and BatchID, a zero JobID and an Affected count for that batch on that page. Counts include completed discards. The summary also includes independent jobs. A batch spanning pages can report several progress events.

Grail reads all affected batches together after the delete triggers run. A failed status read reports `BatchProgressError` and preserves the deletion. A failed commit emits no events for that page. Earlier committed pages still count. An explicit transaction reports provisional events. Adapters exposing only Exec or QueryRow receive the summary alone. Retrying or discarding a parked failure leaves its original batch counts unchanged and emits no batch progress event.

A successful Claim precedes Started and carries the same queue, job ID and attempt. Count is one. External handlers receive a committed lease. For a PostgreSQL transactional handler, InTransaction is true because its claim, work and acknowledgement share one transaction. A rollback after Started produces Interrupted. A failed claim reports Err and a zero count without invoking the handler. Queue can be empty when a multi-queue poll fails before selection. Worker events identify a supervised process through ProcessID.

Each started attempt normally emits one outcome after acknowledgement. Duration includes decoding, execution and finalization. With an explicit outer pgx transaction, the worker can only confirm its savepoint. `InTransaction` flags provisional results. Observations are process-local and a crash can leave an unmatched start. Use transactional writes for durable auditing.

SQLite schedulers report `EnqueueRecurring` for each attempted occurrence.
A stale schedule, existing marker or concurrency discard sets `Skipped`.
A failed occurrence sets `Err` and leaves the job ID zero. When passed a
managed transaction, `Tick` reports provisional results until the caller commits.

SQLite reports `ReleaseBlocked` after commit for each waiter promoted
during dispatch, a sweep, worker polling, acknowledgement or a queue
clear on a pool or managed transaction. The winner can belong to a
different queue. A worker can report a promotion before claiming a job
and another before reporting its outcome. Idle polls skip capture.
Observed dispatch pages with candidates, keyed acknowledgements and
clears create a TEMP trigger and table within the writer transaction
and drop both before commit. Capture failures abort that transaction
or savepoint. See [worker measurements](../COVERAGE.md#worker-observation-cost).
The dispatch summary counts scheduled admissions,
including blocked and discarded jobs. A release alone produces no
dispatch summary. A sweep always reports `ReleaseManyBlocked`, including
when idle.

A SQLite `ClearReady` summary on a caller transaction is provisional.
A managed transaction defers promotions until outer commit. A raw
`*sql.Tx` or narrow executor receives only the summary. Batched clears
report each committed page's transfers and a final total that excludes
any failed page. Direct SQL and admission during enqueue can transfer
slots without observer events.

SQLite typed queues use the same `job.WithObserver` for enqueue, claim,
start, continuation steps and attempt outcomes. An enqueue through
`*sqlite.Tx` or `*sql.Tx` sets `InTransaction`. Its caller can still roll
back. SQLite commits the claim before both `Poll` and `PollTx` invoke the
handler. The terminal event follows acknowledgement. A failed commit
produces `Interrupted` even if the handler succeeded. A panic in an
after-commit callback propagates with the committed outcome intact.

An observed SQLite batch member reports its outcome with the batch ID,
then `BatchProgress`. An external handler uses a short transaction for
acknowledgement and counts. `PollTx` reads the counts in its existing
transaction. Each snapshot belongs to that member even when notifications
arrive out of order. Retry and rollback produce no member progress.

A SQLite sweep reports `FinishBatch` after the callback pair commits or
`BatchProgressError` with the fixed label `enqueue failed` after recording
a rejected pair. The final `SweepStalledBatches` event counts attempted
batches and committed finishes separately. A competing worker can finish
a selected batch first. Empty batches can finish during creation and
report only after outer commit. Administrative deletes and admission
discards contribute to the counts without individual SQLite progress
events.

Observers run synchronously and may run concurrently across workers. Keep them fast. A claim, start or enqueue observer can run with a connection checked out, so waiting on the worker's pool can deadlock. Grail recovers observer panics. The built-in logger omits arguments, lease tokens, exception text and stacks. Queue names, rule names and task keys appear in logs. Custom observers receive errors that may contain private data. Worker and scheduler default error handlers log error types. Use a trusted [report subscriber](#error-reporting) for structured failures. An `OnError` panic is logged without its value and the service continues.

## Failure and shutdown

With the default policy, an error or recovered handler panic schedules another attempt after 1, 2, 4 or 8 seconds. A fifth failure parks the job. Incompatible JSON goes straight to failure. An expired fifth claim is parked on the next poll. Inspect failures with the following query. Treat error text and payloads as sensitive.

```sql
SELECT id, queue, attempts, failed_at, last_error
FROM grail_jobs.pending
WHERE failed_at IS NOT NULL
ORDER BY failed_at, id;
```

Worker.Drain processes ready jobs serially and returns on the first error or a full idle cycle. Worker.Run rotates through queue pollers, reports errors and keeps polling. Defaults are one goroutine and 100 ms between idle cycles. A recorded retry or parked failure counts as work and still reaches OnError. Poll and acknowledgement errors count toward the idle delay. Configure a positive wait for unlimited retries to avoid a tight loop. Cancellation stops new polls. After 30 seconds the worker cancels outstanding handler contexts and waits for them to return. Handlers must cooperate with cancellation.

## Error reporting

Use one logger for job events and [error reports](../report/README.md).
Pass nil for the default logger.

```go
return worker.Run(job.WithLogging(ctx, nil))
```

Reports include queue, attempt, job ID, operation, process ID and request ID
when present. Pass additional safe field names such as `"receipt_id"` after
the logger to include them on any report in this context. This replaces the
observer and the subscriber named `"log"`. For separate destinations use
`job.WithObserver` and `report.WithSubscriber` directly.

Set `Report: true` on a rule for handled warnings before a retry or explicit
discard. An exhausted retry resolved by a terminal handler remains quiet.
A parked failure produces an unhandled error. These reports use source
`application.active_job` and include the queue, job ID and attempt number.
Each attempt has its own scope. Subscribers can run inside a transaction.

An interrupted attempt reports the storage error under `grail.job`.
Worker polls report independent failures and panics under
`application.solid_queue`. They respect the attempt's reporting policy.
`Worker.Run` still invokes `OnError` for returned poll errors, including
scheduled retries. `Drain` still returns the first error.

### Supervisor and scheduler failures

Infrastructure reports use source `application.solid_queue` and include
`operation`. Supervised processes add `process` and, once registered,
`process_id`. Every replacement gets a fresh ID. A poll panic is reported
once even when it causes a restart. Losing a registration produces a
`heartbeat` failure with `ErrRegistrationLost`. A failed group registration
produces a single `startup` report after rollback.

If pollers panic while draining, `Worker.Run` returns all their failures.
When registration loss triggered the drain, the supervisor includes both
`ErrRegistrationLost` and the worker failures in `ProcessStopped` and the
restart error. Cancellation alone stays quiet. Joining a cleanup failure
with cancellation still reports the failure.

The scheduler reports each failed occurrence separately with operation
`schedule_enqueue`, `queue`, `task` and the original UTC `scheduled_at`.
The scheduler can deliver reports concurrently. A failed schedule read or
initial sync has operation `schedule_read` or `schedule_sync`. `Tick` returns
the combined error and `Run` passes it to `OnError` once per failed tick.
Idle skips and ordinary cancellation produce no failure reports.

To compare observer and subscriber ordering against a local Solid Queue
checkout, run `GRAIL_SOLID_QUEUE_ROOT="$PWD/../solid_queue" go test ./job -run TestSolidQueueThreadError -count=1`.
The test invokes the Ruby AppExecutor with a capturing instrumentation
method and error handler.

## Retry and discard rules

[SQLite runners](../examples/sqlite/README.md#retry-by-error) use the same
matching, budgets and delay functions with SQLite transactions and
millisecond precision.

Use a typed runner when errors need different treatment. It supports the same `PerformOne` and `WorkOneTx` calls as a queue. The first matching rule wins. Put specific cases before broad matches.

```go
runner := job.Runner[Report]{
    Queue: reports,
    Rules: []job.Rule[Report]{
        {
            Match: func(err error) bool { return errors.Is(err, ErrReportDeleted) },
            Discard: true,
        },
        {
            Name: "network",
            Match: func(err error) bool {
                return errors.Is(err, context.DeadlineExceeded) || errors.Is(err, ErrOffline)
            },
            Attempts: 8,
            Wait: job.Polynomial(0.15),
        },
    },
}
worked, err := runner.PerformOne(ctx, pool, sendReport)
```

A retry rule's name identifies a persistent counter. In this example, timeouts and offline failures share eight attempts, including the first failure. Other named rules have independent counters. Keep names stable across deployments. An operator retry clears every counter. Unmatched errors and unfinalized claims consume the default budget. A matching rule can explicitly retry or discard `job.ErrInvalidPayload`. An expired final claim always parks.

- A named rule defaults to five attempts and a three-second wait. Use `job.Unlimited` for an unlimited number of matching failures. Give unlimited retries a positive delay.
- `job.Fixed(d, jitter)` adds a random fraction of the delay. `job.Polynomial(0)` waits 3, 18, 83 and 258 seconds for the first four retries. A jitter of 0.15 adds up to 15% of the fourth-power term. A custom `func(int, error) time.Duration` receives the rule's one-based failure count and the handler error. Retry and continuation waits round up to PostgreSQL microsecond precision. Return zero for immediate eligibility. A negative delay or policy panic parks the job. Polynomial delays saturate at the largest Go duration starting at failure 310 without jitter.
- Set `Queue` to another queue with the same payload type or `Priority` to an `*int32` to reroute the next attempt. The job keeps its ID and counters. Configure the destination worker with the rules it should use.
- A successful discard returns `(true, nil)`. Rescheduled and parked jobs return the cause, so `Worker.Run` reports it and `Worker.Drain` stops. The default queue methods use no named rules.

### Terminal callbacks

A matching discard rule can run `Rule.Handle`. A retry rule runs it only when the retry budget is exhausted. For example, an export worker can commit a fallback notification when the reporting service stays offline.

```go
job.Rule[Report]{
    Name: "network",
    Match: func(err error) bool { return errors.Is(err, ErrOffline) },
    Attempts: 3,
    Handle: func(ctx context.Context, tx pgx.Tx, report *Report, stop job.Stop) error {
        return queueFallback(ctx, tx, report, stop.JobID)
    },
}
```

**Success consumes the job.** The worker emits `Discarded` and returns success. Without a rule handler, an exhausted retry parks the job. The handler receives the decoded value, including changes made during resolution and perform hooks. It can be nil if execution failed before decoding succeeded. Resolution may have populated only some references.

The worker verifies claim ownership and rolls back failed transactional work before invoking callbacks. It calls the matching rule handler first, then `Runner.OnStop(ctx, tx, stop)` for shared terminal work. Both use one savepoint. If the rule handler fails, the shared callback is skipped. If either returns an error or panics, their writes roll back together and the worker parks the job with both the original error and the callback failure. Keep network calls outside this transaction. A stale owner cannot run either callback. Operator actions bypass application callbacks.

[Stockroom](../examples/store/inventory/restock.go) discards stale subscription jobs and retries serialization failures and deadlocks. Its [request suite](../examples/store/store_test.go) forces a PostgreSQL serialization error and verifies recovery after operator retry.

## Queue administration

Use the same PostgreSQL DATABASE_URL as the application. With Stockroom, pause mail delivery before restocking a product, inspect the resulting jobs and resume delivery.

```sh
grail jobs:pause stockroom.restock
grail jobs:queues
grail jobs:status stockroom.restock
grail jobs:failures stockroom.restock
grail jobs:resume stockroom.restock
```

A pause takes effect for new claims once committed under the default PostgreSQL isolation level. It allows producers to enqueue and workers to finish existing claims. Status counts ready, scheduled, blocked, claimed, expired and failed jobs separately. Expired leases can be reclaimed when polling resumes. Transactional handlers keep their claim uncommitted until completion, so an outside snapshot can still show their jobs as ready.

`Admin.Stats` takes a single database snapshot. `Latency` measures time since the oldest ready job's eligibility timestamp, including time spent paused. A new call refreshes the snapshot. Empty queues and queues with only scheduled, blocked, leased or failed work have zero latency.

`grail jobs:status` returns numeric `Latency` in nanoseconds and a `HumanLatency` label such as “5 minutes and 1 second”. Use `stats.HumanLatency()` in Go. The label drops partial seconds and uses [Active Support's average months and years](../calendar/README.md#describing-elapsed-time). Ages beyond the range of `time.Duration`, including a PostgreSQL eligibility timestamp of `-infinity`, saturate at its maximum and the label starts with “at least”.

Failures print one JSON object per line, up to 100. The output includes EnqueuedAt and ScheduledAt when known. Treat LastError as sensitive. For the next page, append the last printed ID, for example `grail jobs:failures stockroom.restock failure-100`. Refresh from the beginning to catch concurrent late commits.

After fixing the cause, run `grail jobs:retry stockroom.restock failure-7 failure-8` with the IDs you reviewed. This resets attempts, preserves priority and submits the selected jobs for immediate admission. Keyed jobs can block or be discarded according to their conflict policy. `grail jobs:discard stockroom.restock failure-9` permanently deletes that failed execution and its job. Both commands print the number of rows changed. Duplicate IDs, resolved failures and IDs from other queues contribute zero. A subsequent failure of a retried job gets a new ID, so an old selection cannot act on it.

In Go, obtain an administrator from `reports.Admin()` or `job.Admin("reports")`. This keeps payload decoding out of inspection and recovery, including for malformed jobs.

```go
admin := reports.Admin()
page, err := admin.Failures(ctx, pool, 0, 50)
if err != nil || len(page) == 0 {
    return err
}
// After reviewing the failure, use its ID in the recovery transaction.
_, err = admin.Retry(ctx, tx, page[0].ID)
return err
```

Use `Admin.Discard` for selected failed executions and `Admin.ClearReady` to delete all due, unclaimed jobs in one statement. ClearReady preserves scheduled jobs, blocked jobs, failures and all leases. Both clear methods lock jobs in admission order. They wait for concurrent claims to resolve and preserve any new admission of the same job. The single-statement clear also preserves rows updated during a lock wait. A job promoted by clearing its predecessor survives this call. For a large queue this can hold many row locks until commit. For large queues, `Admin.ClearReadyInBatches(ctx, pool, 100)` and `grail jobs:clear-ready reports 100` **permanently delete** eligible work in groups of at most 100. The CLI defaults to 500. Each call fixes a time cutoff and an upper admission ID at the start. A retry or promotion receives a new admission ID even when the job ID stays the same. This protects newly eligible work from later batches. The CLI and pool commit each batch separately and report the completed count on failure. Use an explicit transaction when the whole operation needs to roll back together.

Pass the failure ID to `Admin.Retry`. If the job fails again, retrying the earlier failure ID leaves the new failure untouched.

## Primary sources and differences

The reference implementations are solid_queue's async_supervisor.rb, processes/registrable.rb, supervisor/maintenance.rb, process/prunable.rb, batch.rb, batch_execution.rb, batch/callbacks.rb, batch/status.rb, batch/sweepable.rb, batch/clearable.rb, recurring_task.rb, recurring_execution.rb, scheduler/recurring_schedule.rb, queue_selector.rb, dispatcher.rb, scheduled_execution.rb, queue.rb, semaphore.rb, job/concurrency_controls.rb, blocked_execution.rb, execution.rb, ready_execution.rb, claimed_execution.rb, failed_execution.rb, process.rb and worker.rb, plus Rails activejob/lib/active_job/{callbacks,enqueuing,execution,exceptions}.rb. Grail stores claims and failures on the job row and uses a renewable lease per job. Solid Queue tracks processes and separate execution rows. The five-attempt default follows Active Job's retry_on count. Grail's exponential delays are a local policy. Rails searches retry and discard declarations from the bottom up. Grail checks the Go slice in order. Rails can swallow a handled retry exception. Grail reports reschedules to the poller and provides one transactional terminal callback.
