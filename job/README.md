# Jobs

Use `job` for typed queues on PostgreSQL or SQLite. The database you pass
selects the engine, so a queue, handler or schedule is declared once.
Start with [restocks](../examples/guides/web/content/restocks.md),
[batches](../examples/guides/web/content/batches.md) and
[recovery](../examples/guides/web/content/recovery.md).

Run `grail generate install job` and `grail db:migrate`. Commit the copied
scripts. Reinstallation preserves local edits to scoped migrations.
The CLI includes [local delivery capture](../mailer/deliveries/README.md).
Programmatic installations use `job.Migrations()` for PostgreSQL or
`job.SQLiteMigrations()` for SQLite and must include the capture migrations explicitly.
Stop services and drain or archive data before a downgrade.

Use [job/admin](admin/) for queue names, registered workers and recurring
schedules. Pass a `record.DB` to `restocks.Stats(ctx, db)` on either engine.
An operator who only knows the queue name can use `job.Queue[any](name)`.
Retry and discard use the failure identifiers returned by that queue.

## Register a typed queue

Declare a queue once and use it on either engine.

```go
const restocks job.Queue[Restock] = "restocks"

// Write the job alongside an inventory update in the same transaction.
if err := restocks.Enqueue(ctx, tx, Restock{ProductID: id}); err != nil {
    return err
}
```

Pass the `record.Tx` from the record write to `Enqueue` or `EnqueueWith`.
On SQLite, use the handle passed to `record.Transaction` or `HandleTx`.
A raw `*sql.Tx` wrapped with `sqlite.Wrap` cannot supply savepoints.

Use `restocks.Submit(ctx, db, item)` with a `record.DB` for an independent submission.
It opens a transaction, or a savepoint when given an active transaction.
The outer transaction still decides whether the job commits. For a delay
or priority, pass the same options to `SubmitWith` or `EnqueueWith`.

```go
return restocks.SubmitWith(ctx, db, item, job.Options{At: tomorrow})
```

## Start workers

Use one `record.DB` backed by a pool for the worker and its dispatcher.
Wrap the pool at startup with `pg.Wrap(pool)` or `sqlite.Wrap(pool)`.

```go
runtime := job.Runtime{
    Handlers: []job.Handler{restocks.Handle(sendNotice)},
}
return runtime.Run(ctx, db)
```

Use `Check(db)` for validation without writes,
`Drain(ctx, db)` to process available work and `RunProcesses(ctx, db)`
to supervise separate Unix processes. Configure `Scheduler` for recurring
tasks. A zero `Scheduler` starts none. If you run several Runtimes, such as one with its
own `Concurrency` for slow jobs, give each a `Name` to tell them apart in
[job/admin](admin/), and put every static task in one Scheduler. A second one
would replace the first one's tasks. Use `Callbacks` for batch producers and `Worker.Concurrency` to
set local capacity.

An idle worker looks for jobs every `Worker.Interval`, 100 ms by default, whatever its
`Concurrency`. Claiming a job wakes the next goroutine, so a burst fills them all. A `Poll`
of your own can't say that it found a job until it returns, so there they join one interval
apart. To start urgent jobs while slow ones hold every
goroutine, give their queues a Runtime of their own.

If a worker can't reach the database, one goroutine tries again after `Interval`, then after
twice as long each time, up to 5 seconds. The first success lets the others back in. The
scheduler and the dispatcher wait longer in the same way.

A PostgreSQL server that has gone silent refuses nothing, so Grail ends its own calls after
15 seconds: claiming a job, dispatching and reading the schedule. That includes waiting for
a free connection, so give the pool more connections than the worker has goroutines, plus a
few for the other services. Enqueueing a scheduled job, completing a batch and saving the
result of a `HandleTx` job can take a minute, since your hooks can run there. Handlers and
your own polls have no limit, so set one on the calls they make. A poll in your own
transaction has none either. If a claim's commit gets no answer, nobody runs that job until
the claim expires. SQLite has no such limits.

A process that can't reach the database for `Supervisor.Timeout`, five minutes by default,
loses its registration. It then stops as on shutdown: running jobs get `Worker.Grace`, and
then their contexts end. After that it registers again, first after `RestartDelay` and then
after twice as long each time, up to 5 seconds. A process that crashes soon after each start
waits in the same way.

A `Handle` job that has finished keeps trying to save its result until its claim runs out,
usually 40 to 60 seconds. Each try starts from the same decision, but `Runner.OnStop` and
`Rule.Handle` run again if the transaction they were in was lost. They get the same value,
so don't change it, and keep outside effects out of them. When the worker's grace is
over, it has five more seconds. If nothing can be saved, the error says that the handler had
finished and that the job can run again. The result may still have been saved, because a
lost reply looks the same, so the attempt is reported as `Interrupted`. A `HandleTx` job
doesn't need this, since its work is rolled back with the result. It returns to the queue
with a delay, and the attempt counts.

After a failed save, the goroutine leaves the queue alone for one `Interval`.

External handlers such as `sendNotice` receive a context, job ID and typed
payload. For short database work, use `HandleTx`. Its second argument is
a `record.Tx` on both engines. Its writes commit with the acknowledgement.
The claim commits before that, so a job whose worker died waits up to a minute until its
claim runs out. On PostgreSQL the job's row stays locked while the handler runs, and nobody
else takes the job however long that is. Deferred constraints are checked when the handler
returns, so your rules and `OnStop` hear of a violation. In a poll within your own
transaction they still wait for your commit. So does everybody who enqueues with the
concurrency key of a job that the poll let through, so keep that transaction short.
A configured `Runner` offers the same two methods for custom retry rules.
For a single attempt, register `restocks.Handle(sendNotice).Poll(db)`,
check the error, then call the returned poller with the context.

For custom process groups, use `job.Supervisor` or `job.ExecSupervisor` on
either engine. `Check(children...)` validates the group without opening
a database. `Run(ctx, db, children...)` then rejects settings its engine
does not support before registering any process.

### Where the engines differ

SQLite has one writer, so keep its write transactions short. A job that can't start
because another connection holds the writer goes back to its queue with its attempt.

These settings return an error on SQLite instead of being ignored.

| Setting | On SQLite |
| --- | --- |
| `Scheduler.Concurrency` above one | Occurrences are enqueued one at a time |
| `Dispatcher.DisableConcurrencyMaintenance` | Dispatch always recovers expired reservations |
| `Runner.DispatchBatchSize` | Claims admit due work without a separate batch size |
| `Queue.ReleaseBlocked` | Use `Dispatcher.SweepBlocked` |

PostgreSQL refuses job arguments containing NUL, because JSONB cannot store it.

## Claim consistency

Workers claim a job and read its submission metadata in one transaction.
A failed read rolls back the claim. External handlers run after commit.
The job ID stays the same across attempts.

## Lease renewal and shutdown

External jobs renew a one-minute lease every twenty seconds. A worker
can die after an effect and before acknowledgement. A replacement can
repeat the effect, unless [`job.Once`](#call-at-most-once) guards it. Confirmed lease loss cancels the handler context.

## Resumable jobs

Commit each durable step with its cursor. Keep saved cursors readable
across deployments and upgrade every worker before enabling pauses.

## Submission times and priority

Use `EnqueueWith` and `job.Options{At: due}` for scheduled work. Lower priority numbers run first
among eligible jobs. Timestamps alone do not determine claim order.

### Jobs that expire

A push message, a login code or a "your table is ready" is worth nothing hours later. Say how
late the job may start:

```go
return pushes.EnqueueWith(ctx, tx, push, job.Options{StartWithin: time.Hour})
```

The time counts from `At`, or from the enqueue without one. For a recurring task it counts
from the time in the schedule, even if a hook delays the job, so a scheduler that was away doesn't start last night's
report at noon. After an outage the scheduler queues the newest missed run that can still
start, and not the first one. With `CatchUp` it queues them all, and the late ones expire.
`RunNow` counts from now.

- A worker checks it before every attempt, retries included. A late job doesn't run and is
  discarded: `OnStop` gets its data, with `job.ErrExpired` as the cause, and rules aren't asked.
- In a batch it fails instead, because a batch counts discarded jobs as completed. It also fails
  if an earlier attempt made a [`job.Once`](#call-at-most-once) call that is still unclear.
- Retrying a failed job by hand clears its limit, because a person asked for it.
- A job with a finished [step](#resumable-jobs) goes on, however late it is.
- An attempt that started in time isn't stopped. Use a context deadline for that.
- Batch callbacks can't expire.

It needs the `start_within` migration before new workers and schedulers start. Other jobs can be
queued without it. Until the last old worker has
stopped, it can still run a late job. In tests, use `jobtest.MissStart`.

### Jobs that wait

When a service is busy and says when to come back, put the job back until then:

```go
if wait, busy := retryAfter(res); busy {
    return job.WaitUntil(time.Now().Add(wait), err)
}
```

Waiting isn't a failure. It uses up no attempt, asks no rule and reports nothing, and its
event is `Deferred`, logged at the info level. The worker is free in the meantime, and so is
the job's place under a concurrency limit. A batch goes on waiting for the job.

- The job starts again from the top, except for finished [steps](#resumable-jobs). So return
  `WaitUntil` before a call that mustn't be repeated.
- To save your own state too, use `Handle`, commit it in a transaction of your own and then
  return `WaitUntil`. If the worker dies in between, the job runs again at once, so save the
  time to come back as well if that matters.
  In `HandleTx` the wait rolls the transaction back.
- Nothing limits how often a job may wait. [`StartWithin`](#jobs-that-expire) ends it, but not
  once a step is finished. Such a job has to look at the age of what it works on, as
  [Campfire](../examples/campfire/chat/webhook_http.go) does when a bot is busy.
- Another job with the same concurrency key can run in the meantime. If the key is taken when
  the wait ends, the job queues behind it.
- A time in the past counts as one second from now.
- Inside `job.Once`, wrap the error in `job.NotApplied` if the service refused the call.
  Otherwise its outcome is unknown, and the job fails instead of waiting.

In tests, `jobtest.MakeDue` ends the wait.

### When the key is taken

`Concurrency.OnConflict` says what happens to a new job whose key is taken. It belongs to the
job, so jobs with the same key can choose differently.

| `OnConflict` | The new job |
|---|---|
| `job.Keep`, the default | Queues behind the others |
| `job.Discard` | Is dropped if there is no free place when it is due |
| `job.DiscardIfWaiting` | Is dropped if another one waits to start |

A dropped job is no error, and a recurring task skips that run. A job that has started once
is never dropped because of its key. Its retries and waits queue instead.

Use `DiscardIfWaiting` for a job that says "something changed, look again":

```go
return db.Transaction(ctx, func(tx record.Tx) error {
    if err := saveChange(ctx, tx); err != nil {
        return err
    }
    return syncs.EnqueueWith(ctx, tx, struct{}{}, job.Options{
        Concurrency: job.Concurrency{Key: "catalog", OnConflict: job.DiscardIfWaiting},
    })
})
```

After the commit, a job starts that sees the change: the one that waited, or this one. A
running job doesn't count, since it may have read the old state. For that promise:

- Make the change and enqueue in one transaction. Until it commits, the waiting job can't
  start, so enqueue near the end.
- Let the handler read the state after it starts. The waiting job keeps its own payload, so
  put only names or IDs in it, and make the key stand for them.
- If you use several keys in one transaction, always use them in the same order. Otherwise two
  transactions can block each other, and the database ends one with an error.

Sometimes two jobs wait, because a worker was just taking the first. The waiting job can still
fail, or be removed by a person or a rule, like any other. `DiscardIfWaiting` needs a `Limit`
of one, and can't be combined with a `Group`, `At`, `StartWithin` or a batch. If a hook adds
a time or `StartWithin` to a recurring task that has it, that run is kept.

Run the `conflicts` migration before a new process schedules recurring tasks or queues with
`DiscardIfWaiting`. Every job with a key that is stored by then counts as started.

### Rate limits

A service that allows so many calls in a while needs one limit for all your workers:

```go
var restockMail = job.Rate{Name: "restock-mail", Max: 50, Per: 10 * time.Second}

if err := restockMail.Take(ctx, db); err != nil {
    return err
}
```

`Take` never sleeps. With room it returns nil. Without, it returns a `*job.RateError`, and a
job that returns it [waits](#jobs-that-wait) without using up an attempt. Refused jobs get
times one after another, which spreads a thousand of them out as well as it can.

- Up to `Max` calls can go at once, and then one every `Per/Max`. So any stretch of `Per` can
  see twice `Max`. For a service that counts strictly in windows, set a little less than half,
  since calls can also bunch up on the way.
- Take before the work and before `job.Once`, since the job starts again from the top.
- `TakeN` takes several at once, for a service that counts some calls as more.
- The times are hints. New jobs can be quicker than waiting ones, and a job waits at least a
  second, so refused jobs of a fast rate come back in groups.
  [End the wait](#jobs-that-wait) of a job that must not wait for ever.
- Outside a job, `RateError.Until` says when to try again.
- It can't be used in a transaction or `HandleTx`, where it would hold up all others.
- It relies on the database's clock. If that jumps ahead, room comes back early.
- During a deploy that changes the numbers, old and new processes each go by their own.

Every `Take` writes one row that all users of the rate share, and the first one ever writes it
twice. That is fine for calls to a
service, but not for limiting web requests, which [web.RateLimit](../web/README.md) does. If a
service reports what is left, trust that instead and use `WaitUntil`.

It needs the `rates` migration. In tests, `jobtest.Refill` makes room again.

## Locale and time zone

Use the submitted environment for localized work. Keep time zone data
consistent across workers. See [calendar conventions](../calendar/README.md).

## Request correlation

Propagate the request context from [RequestIDs](../web/README.md#request-ids)
through enqueue and use the job context when reporting an attempt.

## Choose what may happen twice

A job can run again: its worker may be killed, or the database may be away when it
finishes. Choose for each effect, not for the whole job. One job can change a row, send
an email and call a service, and each part needs its own rule.

| You want | Use |
|---|---|
| Work that can be repeated safely, tried until it succeeds or gives up | `Handle` |
| Database changes that commit once, together with the job | `HandleTx` |
| A call outside the database at most once | `job.Once` around that call, in `Handle` |
| Only one job at a time for a key, or at most N | `Concurrency` with a `Key` and a `Limit` |
| No second job while one with the same key is there | `Concurrency` with [`OnConflict: job.Discard`](#when-the-key-is-taken). A change made while that job runs can be missed |
| One job for many changes, and no change missed | `Concurrency` with [`OnConflict: job.DiscardIfWaiting`](#when-the-key-is-taken) |
| No late run of a job that is worthless by then | [`StartWithin`](#jobs-that-expire) |
| No more calls to a service than it allows, over all workers | A [`Rate`](#rate-limits) |
| A long job that continues where it stopped | `Resume` with steps |
| Steps after each other, each with many jobs | A [batch](#job-batches) whose callback starts the next one |
| Another try when a service says when to come back | [`WaitUntil`](#jobs-that-wait), which uses up no attempt |

Enqueue on the transaction that owns the write. Keep network calls out of `HandleTx`.

### Call at most once

`job.Once` saves a mark in the database before the call. Another run with the same key
finds the mark and doesn't call again:

```go
return orders.Handle(func(ctx context.Context, _ int64, o Order) error {
	message, err := confirmation(ctx, db, o)
	if err != nil {
		return err
	}
	return job.Once(ctx, db, fmt.Sprintf("order-mail:%d", o.ID), func(ctx context.Context) error {
		return mail.Send(ctx, message)
	})
})
```

| The call | What follows |
|---|---|
| returned nil | The effect happened. Later runs return nil without calling |
| returned `job.NotApplied(err)` | Nothing happened. The mark goes away, and the job's usual retries apply |
| did anything else, such as a timeout or a panic | Nobody can tell. The job fails at once with `job.ErrOutcomeUnknown`, whatever its rules say, and a retry by hand doesn't call either |
| never came back, because the worker was killed | The same, when another worker takes the job after about a minute |

At most once means that a message can stay unsent until someone looks. If sending twice is
the smaller harm, or the service recognizes a repeated key by itself, call it from `Handle`
and pass that key along.

- Name the effect in the key, not the job. With the order's ID, a second job for the same
  order finds the same mark. If each request may send again, as with password mail, store a
  random ID with the job and use that. An address or a domain can change between two runs.
- Keep personal data and secrets out of the key. It appears in errors and logs. Staff who see
  the failed job get your words if you wrap the result:
  `fmt.Errorf("check whether the order mail went out: %w", err)`.
- Return `NotApplied` only if the service certainly did nothing, for example because it
  refused the request or was never reached. `mailer.Delivery` says so by itself. Tests of
  your own client can ask with `job.IsNotApplied(err)`.
- Submit once in the call, and switch off retries in the client it uses. If ctx has no
  deadline, the call gets a minute.
- `Once` prevents a second submission. A queue that delivers one message twice still needs
  a receiver that recognizes it.
- If two jobs with the same key run at the same moment, one calls and the other fails with
  `ErrOutcomeUnknown`. Once the first call has worked, a retry completes the second job.
- If the call worked but its mark couldn't be updated, `Once` returns nil and reports it.
  Another run with that key then fails with `ErrOutcomeUnknown`.
- Marks are never deleted, because a late retry would call again without one. A backup
  restored from before a call doesn't have its mark.

`Once` fails in a transaction and in `HandleTx`, where a rollback would undo the mark but
not the call.

`Once` needs the `effects` migration: run `grail generate install job` and `db:migrate`
before a worker that uses it starts. The guarantee begins with the first run that writes a
mark. An older worker sends without one, so a job that it had already started may have sent,
even if it's now waiting for another try. To have the guarantee for those jobs too, stop the
old workers first. Check every remaining job that had an attempt with the service, whether
it's waiting, claimed or failed. Keep only those that were certainly not sent, and discard
the others, or accept that they may send twice. Then start the new workers. The database
can't tell you which ones were sent.

#### Settle an unclear call

`grail jobs:effects` lists every call without a saved outcome. Look the key up at the
service, then:

- It happened: `grail jobs:effect-done KEY ATTEMPT`. Retry the failed job, and it goes on
  without calling again.
- It didn't: `grail jobs:effect-release KEY ATTEMPT --allow-duplicate`, then retry the job.
  If you are wrong, the call happens twice.

`Running` in the list means that a worker still has the job, so wait. A release is refused
until then. In Go, use `OpenEffects`, `MarkEffectDone` and `ReleaseEffect` from
[job/admin](admin/). Check the list now and then: a call that worked but whose mark
couldn't be saved shows only here and in the error report, because its job completed.

## Enqueue after commit

Use after-commit dispatch for a separate system only when a crash between
commit and submission is recoverable. For durable work in the same
database, enqueue on the active transaction.

## Job arguments and record references

A queue name identifies one Go payload type. Use a nonempty UTF-8 name
without leading or trailing whitespace, NUL or `*`. Stars are reserved
for worker selection patterns. An empty retry or resume destination
keeps the current queue.

Keep JSON compatible with
pending, paused and failed jobs. Resolve record references on each
attempt and choose a policy for a missing record. Pass a lookup to
`Reference.Resolve` that uses the transaction and ownership checks for
this attempt. For example, given a generated product finder and a
`record.DB` named `db`, the lookup can call `Find` directly.

```go
return ref.Resolve(func(id int64) (inventory.Product, error) {
    return inventory.Products.Find(ctx, db, id)
})
```

### Dates, named zones and ranges

Use `time.Time` for an instant and `calendar.ZonedTime` when the named
zone matters. Preserve endpoint inclusion when encoding a range.

## Enqueue and perform hooks

Use `producer := queue.WithEnqueueHook(hook)` when a submission needs
an enqueue hook. Call `Submit` or `SubmitWith` just as you would on a queue. The hook and
job run in one transaction or savepoint. Skipping the call to `next`
rolls both back and returns `job.ErrAborted`. Queue bulk writes skip
per-job hooks. Bind perform hooks to the worker that executes the job.
Register the same policies on every replica.

For recurring jobs register `producer.Scheduled()` on the scheduler.
The database keeps a record of each scheduled run, so that no run is queued twice.
`Scheduler.Run` deletes those older than 30 days once their jobs are gone, one page at a
time, and always keeps the newest one of each task. Set `KeepRuns` for a shorter or
longer period, such as when you replay older runs. A negative value keeps everything.
For batch notifications pass `job.ForCallbacks(producer)` to
`job.BatchCallbacks`. Check its error before adding the poller to a
worker. `queue.WithEnqueueHook(nil)` is rejected.
When a callback marked `RequireProducer` should pass through unchanged,
register a producer with just its queue, such as `job.Producer[job.BatchResult]{Queue: notices}`.

## Selecting queues

A worker rotates pollers for fairness. Use separate workers when queues
need independent capacity or latency guarantees.
To take the highest priority job across several queues in one claim,
use `job.Select(db, nil, first.Handle(send), second.HandleTx(update))`. See [Campfire's mail worker](../examples/campfire/accounts/account_mailer.go).

## Concurrency across workers

`Worker.Concurrency` limits one process. Use a shared concurrency key
for a limit that spans workers. Derive it from stable business identity.

### Recovering blocked jobs

`Runtime` starts a dispatcher that reclaims expired slots and promotes
eligible waiters, including when workers are idle. The
[Store worker](../examples/store/main.go) shows how to register a runtime.
If you build a worker directly, run a dispatcher or include
`(job.Dispatcher{}).BatchMaintenance(db)` and `job.ConcurrencyMaintenance(db)` in its pollers.

## Job batches

A batch resolves its members before completion callbacks. Give the
worker access to every queue needed to finish those callbacks.

### Callback enqueue hooks

Register required producers on every callback poller. A hook failure
rolls back callback admission and leaves resolved members intact.

### Database enqueue hooks

Use a database trigger for an invariant that applies to every enqueue,
including maintenance retries and direct SQL.

### Batch administration

Inspect `grail jobs:batches` for unresolved members, missing producers
and callback errors. Restore the required worker before retrying.

## Recurring tasks

Give a queue a schedule. By default its runs don't overlap: one that is due while the last
one still waits or runs is skipped.

```go
nightly, err := Prunes.Recurring("0 4 * * *", PruneArgs{}, job.Options{})
```

The task has the queue's name, which is also its concurrency key, so a job that you enqueue
with that key counts too. The other options stay as you set them. A `Limit` above one lets
runs overlap, and `DiscardIfWaiting` lets one wait while another runs. A `Concurrency.Key`
of your own is used with its `OnConflict`, so without one a run queues behind the others.

A run that has waited to start for longer than `Concurrency.Duration`, three minutes by
default, no longer keeps the next one out. Both then run, one after the other. Set it higher
if the queue can be that far behind.

For two tasks on one queue, use `job.Recurring` with a name for each.

Use five cron fields, optional leading seconds, a descriptor such as
`@hourly` or an elapsed interval such as `@every 30s`. Intervals require
positive whole seconds. Replace English registrations with cron.
Existing tasks already store the normalized expression.

| Schedule | Expression |
|---|---|
| Tuesdays at 4 pm in Toronto | `CRON_TZ=America/Toronto 0 16 * * TUE` |
| Every weekday at 9 am | `0 9 * * MON-FRI` |
| Last calendar day at 9 pm | `0 21 L * *` |
| First Monday at 9 am | `0 9 * * MON#1` |

The default is UTC. An explicit zone overrides `Scheduler.TimeZone`.
Local clock gaps skip missing times. Repeated times run twice.
`Next` returns the first occurrence strictly after its argument.
Use `Resolve` for previews with a scheduler default. Static sync is
authoritative for the database. Use identical task lists on all replicas.

### Recurring enqueue hooks

Register producers on every scheduler. Use dynamic registration inside
a transaction and set `Dynamic` on the scheduler that should run it.

### Runs that can't be queued

If a run can't be queued, as when a producer fails or the disk is full, `Scheduler.Run` tries
it again after its interval, then after twice as long each time, up to five seconds. Each try
is reported. Other tasks don't wait for it, and changing the task's time tries it at once.

### Scheduling a backlog

Each `Tick` attempts at most one due occurrence per task. After downtime,
the default scheduler handles the first missed occurrence and advances to
the next time after the tick began. Set `Scheduler.CatchUp` to replay each
missed occurrence, one per task per tick. The [warehouse guide](../examples/guides/web/content/warehouses.md#downtime)
compares a stock count with a daily sales report.

## Bounded dispatch

Scheduled work without a concurrency limit is claimable at its due time.
Keyed work must also be admitted under the shared limit.

### Dedicated dispatcher

Run a dispatcher when scheduled admission and maintenance need separate
capacity. See the [SQLite example](../examples/sqlite/README.md#dispatch-scheduled-jobs).

## Supervising workers and schedulers

Validate the configured children with `Supervisor.Check`. Keep their
configuration stable across restarts and cancel the parent for shutdown.

### Separate worker processes

Use `ExecSupervisor` on Unix for process isolation. A child process must
reconstruct its dependencies on startup.

At shutdown a child gets the longest `Worker.Grace` and 30 seconds more, so a minute by default.
Then it is killed, and its jobs run again once their claims expire. Set `ShutdownTimeout` on
`Runtime` or `ExecSupervisor` to change that. It has to be longer than `Grace`. Give whatever
runs the command, such as systemd's `TimeoutStopSec` or Kubernetes'
`terminationGracePeriodSeconds`, more time still.

## Job events

Pass a context from `job.WithObserver` through submissions, workers and
administration. A supervised service emits `ProcessRegistered` before
polling and `ProcessStopped` after deregistration. Step events include
the step name, completed count and interruption reason. Keep payloads, credentials and recipient information out of event logs.

#### Automatic releases

A PostgreSQL observer can receive `ReleaseBlocked` during other queue
operations. Count promotions separately from completed jobs.

## Failure and shutdown

Return handler errors to the runner. Honor cancellation and allow
unfinished claims to recover. Keep external effects safe to repeat.

## Testing jobs

Use [jobtest](jobtest/README.md) to run queued work in a test and to skip a
schedule, retry delay or lease.

## Error reporting

Use [report](../report/README.md) to correlate infrastructure failures and
job events. Subscribe on the context that you pass to the worker.

Without a subscriber or an `OnError`, a failure is logged without its message, such as
`job worker error_type=*pgconn.ConnectError`. If the error wraps others, `cause_types` names
them, and `sqlstate` or `error_code` has the first database code. The job events of
`LogEvents` say the same about a job that failed. With a subscriber, the report takes the place
of that line. An `OnError` of your own gets every failure either way.

`job.WithLogging` installs a logger for both the events and the reports. A service that
can't do its work then writes one line for each try, with its `operation` and `process`.
The events with the same error, such as a failed claim, are logged at the debug level. An
observer of your own gets them all.

A job that gives up is reported once, as unhandled, with the source
`application.active_job` and the fields `queue`, `job_id` and `attempt`. A failure that
will be tried again isn't reported, unless its rule sets `Report`. Don't report `Failed`
events from an observer as well, or a tracker counts each of them twice.

After a panic in a handler, a rule or `OnStop`, `Stack` in the report is where the panic happened, and `Message()` is the text
without it. `errors.AsType[*report.Panic]` has the value. A rule never takes a panic with an
error for that error. The same goes for a panic in a producer's hook or a batch callback's.

### Supervisor and scheduler failures

Monitor process health, overdue work and enqueue failures independently.
A running scheduler can still have a failing task.

## Retry and discard rules

A job that fails starts again after about 3, 18, 83 and 258 seconds. After five attempts, in
all about six minutes, it stays among the failures and is reported. That outlasts a short
outage of the service it needs. `Runner.Attempts` and `Runner.Wait` change this for errors
that no rule matches, and `Rule.Attempts` and `Rule.Wait` for those that a rule does. With
more attempts the delay grows to at most an hour. A job that waits gives up its concurrency
key, so another with the same key can run first.

If someone is waiting for the result, choose a short delay, such as
`job.Fixed(2*time.Second, 0)`. If a scheduled job runs again soon anyway, give it one attempt.

Match typed failures and set an explicit attempt budget. Apply a discard
rule only when losing the work is acceptable.

### Terminal callbacks

`Rule.Handle` runs for a matching discard or exhausted retry budget. Once it
succeeds, the job is removed and isn't among the failures, so record what you need of
it in the callback. If it returns an error, the job stays there.

Rules aren't asked about every job that ends. A job that is [too late](#jobs-that-expire), or
whose worker died in its last attempt, never reaches one. `Runner.OnStop` hears of those too, and
gets the job's data. Use it for state that shouldn't stay open:

```go
runner := job.Runner[Upload]{
    Queue: uploads,
    OnStop: func(ctx context.Context, tx record.Tx, upload *Upload, stop job.Stop) error {
        if upload == nil { // The stored data can't be decoded.
            return nil
        }
        stop.Settle()
        _, err := Uploads.Update(ctx, tx, upload.ID, Uploads.Status.Set("failed"))
        return err
    },
}
```

`stop.Settle` removes a job that would otherwise stay among the failures, where someone can
retry it with its saved progress. Use it when the record says all that's needed. The failure
is still reported and counts in the job's batch, and `Poll` and `Drain` still return it. A job that a rule or a deadline discards is
removed either way, without a report unless the rule asks for one.

The job stays, even after `stop.Settle`, if the callback returns an error or if a call it made
with `job.Once` [has an unknown outcome](#call-at-most-once). In that second case the
callback's writes are kept, so check `errors.Is(stop.Cause, job.ErrOutcomeUnknown)` before you
record that nothing happened. After a crash the cause can't tell you, but the job still stays.

Both callbacks take the same arguments, so one function can serve either. A rule's `Handle`
runs first, and if both are set, both run, unless `Handle` fails. The data is nil only if it can't be decoded. A panic
over that counts as an error from the callback, and the job stays among the failures.
`Runner.Resolve` hasn't run on the data of a job that never started, so a `Reference` in it
has its key but no `Record`. If `Resolve` failed, it may have half done its work.

A worker calls `OnStop`, so it doesn't hear of jobs that never get to one: those that a
concurrency key drops, or that someone clears from the queue. If its own error stops it, its
writes are undone and the job stays among the failures. Watch the failures too.

Treat callback effects as part of terminal handling.

## Queue administration

Select the same database and environment as the application. Inspect
failures before retrying, clearing or discarding work. See the
[operations guide](../examples/guides/web/content/recovery.md).

When a deployment changes a shared concurrency key's limit, the latest enqueue
updates its capacity. Existing running jobs keep their reservations. A decrease
prevents further admission until enough reservations finish. Deployments should
use consistent limits while they overlap. A single PostgreSQL bulk enqueue must
still use one limit for each shared key.
