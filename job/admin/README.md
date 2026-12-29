# Inspect queues

All admin operations take a `record.DB`. Use `db := pg.Wrap(pool)` for
PostgreSQL or `db := sqlite.Wrap(pool)` for an existing SQLite pool.
A `record.Tx` also works when several calls share a transaction.
The adapter chooses the SQL dialect. Unsupported dialects return `record.ErrDialectMismatch`.

## Every queue and its jobs

`admin.Stats(ctx, db)` returns the numbers of every queue at one time, sorted by name. A
queue that is paused is there even without jobs. `job.List` returns the jobs behind a number:

```go
queues, err := admin.Stats(ctx, db)
// ...
page, err := job.List(ctx, db, job.Filter{Queue: "mail", State: job.StateFailed}, job.Located{}, 50)
```

New code needs the `waited` migration for `job.Find` and `job.List`, and `turns` for the numbers
of a queue. Install them with `grail generate install job` and run `db:migrate` first.

Leave out the queue or the state to get any. Pass the last job of a page to get the next
one. Failed jobs start with the latest failure, and all others with the highest ID. Each call
sees the jobs as they are by then, so a list can differ from the count shown next to it, and a
job that fails again while someone pages moves to the top. Each
job has its state, attempts, last error and times. It leaves out the payload, which can hold
private data. `LastError` is your application's own text, so check what that can contain.

| State | The job |
| --- | --- |
| `StateReady` | can start now |
| `StateScheduled` | waits for its time or its next attempt |
| `StateBlocked` | waits for another job with its concurrency key |
| `StateClaimed` | runs now |
| `StateExpired` | had a worker that died, and is taken by the next poll |
| `StateFailed` | gave up, and waits for `Retry` or `Discard` |

`StartedAt` tells a job that hangs from one that runs normally, even if its worker still renews
the claim. `job.Filter{StartedBefore: time.Now().Add(-12 * time.Hour)}` lists the ones that a
worker took longer ago. It leaves out a job that was taken before the `waited` migration, whose
`StartedAt` is zero.

Every job counts once. `Waiting()` adds up the ready and the expired jobs, which a worker takes
next unless the queue is paused.

`Latency` says how long the queue has needed a worker: since the oldest ready job could have
started, or since the claim of a dead worker ended. Jobs that share a concurrency key take turns,
and a job that nobody starts loses its turn to the next. It still counts from its own time,
although it is blocked by then, until a worker takes a job with that key. So `Latency` can be
above zero while `Waiting()` is zero, and work that takes long doesn't raise it for the jobs
behind it. Look for that with `StartedBefore`. `HandleTx` is for short work, and a long one does
raise `Latency`: on PostgreSQL its job counts as ready until it ends, and on SQLite as one of a
dead worker after a minute.

A page of a list needs no count of its own: the number is in `admin.Stats`. That
reads all jobs in the database, about 60 ms for a million on a laptop with PostgreSQL. A list of
scheduled jobs can take as long when there are few of them, because they have no index.

## The other lists

Use `admin.Queues(ctx, db)`, `admin.Processes(ctx, db)` and
`admin.RecurringTasks(ctx, db)`. The lists include paused
queues and expired registrations.

For either queue, use `queue.Stats(ctx, db)` and
`queue.Failures(ctx, db, after, limit)`. Start with zero, then pass the last
failure's `Cursor()`. These reads work even if the worker cannot decode a job.
Pass each `Failure.ID` whole to `Retry` or `Discard`. An ID from the other
engine is an error and changes nothing.

People and agents often know only a job's ID. `job.Find(ctx, db, ids...)` returns its
queue and state, and the failure to pass to `Retry` or `Discard` if it has one. A job that
finished or was discarded is no longer there.

## Unclear calls

`admin.OpenEffects(ctx, db, after, limit)` lists the calls of [`job.Once`](../README.md#call-at-most-once)
without a saved outcome, for a staff page. Start with a zero `Effect`, then pass the last one.
Give the listed effect to `MarkEffectDone` or `ReleaseEffect`. Both return false if that call
was settled meanwhile. `ReleaseEffect` allows a second call, so ask the person first, and
returns `ErrEffectRunning` while a worker has the job.

`Active` means that the call's job hasn't given up. It runs, or runs again soon and then fails
because of the unclear call. A staff page can leave those out until then.

## Recurring tasks

`admin.RecurringTasks` answers whether a schedule works, not only whether it fires:

- `LastSuccess` is when one of the task's jobs last finished its work. A job that was
  discarded, skipped by a hook or given up by a rule doesn't count, and a failure that
  you retry does once it succeeds. It is nil when no success is known, as for a new task.
- `Running` means that a worker has one of its jobs now, so a task that takes hours
  isn't reported as late. On SQLite, a `HandleTx` job stops showing after a minute.
- `Retrying` means that one of its jobs failed and waits for its next attempt. It stays true if
  that attempt is due and no worker takes it, so look at the queue's `Latency` too. A job that
  only returned `job.WaitUntil` hasn't failed, and doesn't count.
- `Next(after)` works out the schedule from any time. A task is late if it isn't running
  or retrying, and `Next(*LastSuccess)` is well past. Without a
  `LastSuccess`, count from `RegisteredAt` instead, so that a task which fails every time
  is noticed.
- `RegisteredAt` is when the task was added. Tasks from before the `task_registered`
  migration count from that migration.
- `LastRun` is the scheduled time of the latest job that the scheduler queued, however
  it went. `RunNow` doesn't change it.

`Scheduler.RunNow` queues a task outside its schedule, with the payload, priority and
concurrency it already has:

```go
id, admitted, err := job.Scheduler{Producers: producers}.RunNow(ctx, db, "nightly-prune")
```

If the task discards conflicts and one of its jobs is in the way, `admitted` is false.
A task without that option waits its turn. Pass the producers that your scheduler has,
because their hooks run here too. The next scheduled run stays as it was.

A task that only wakes a queue which other work also fills can look late when it isn't.
With `job.Discard`, its job is dropped while another one holds the key, so the task
is neither running nor succeeding although the work gets done. Judge such a task by its
queue instead.

These need the `task_success` and `task_registered` migrations. Run `grail generate install job` and
`db:migrate` before any process of this version starts, since workers, schedulers and
this page use what it adds. Processes of an earlier version can keep running meanwhile.
What they finish isn't counted, and most of what their schedulers queue isn't either,
whoever finishes it. A task has a complete record from its first run after they stop.

## Batches and maintenance

Use `admin.Batch(ctx, db, id)` for the
current counts and callback error. For a dashboard, page through
`admin.Batches` with a zero cursor, then use the last
`admin.BatchID` returned. These pages omit application metadata.

| Operation | Function |
| --- | --- |
| Remove expired registrations | `admin.PruneProcesses` |
| Clear successful batch history | `admin.ClearBatches` |
| Clear completed recurring executions | `admin.ClearRecurring` |

Each call processes one bounded page. `Scheduler.Run` already deletes recurring
executions after 30 days, or after its `KeepRuns`, and leaves the newest of each task.
`ClearRecurring` removes that one too, which empties the task's `LastRun`. Keep them for
the entire replay window.

The dispatcher owns active recovery because a sweep can promote work or
enqueue callbacks. Use `job.Dispatcher{BatchSize: 50}`. Call
`dispatcher.SweepBlocked(ctx, db)` to release expired reservations or
`dispatcher.SweepBatches(ctx, db)` to retry stalled callbacks.
