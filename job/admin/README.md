# Inspect queues

For PostgreSQL, open `db := pg.Open(pool)` once at startup.
Use `admin.Queues(ctx, db)`, `admin.Processes(ctx, db)` and
`admin.RecurringTasks(ctx, db)` for PostgreSQL. For SQLite use
`admin.SQLiteQueues`, `admin.SQLiteProcesses` and
`admin.SQLiteRecurringTasks` with a `*sql.DB`. The lists include paused
queues and expired registrations. Each call takes its own snapshot.

For a PostgreSQL queue, use `queue.Stats(ctx, db)` and
`queue.Failures(ctx, db, after, limit)`. For SQLite, pass the pool directly.
These reads work even if the worker cannot decode a job. Use the failure
identifier returned by the same engine when retrying or discarding a job.

## Batches and maintenance

Use `admin.Batch(ctx, db, id)` or `admin.SQLiteBatch(ctx, db, id)` for the
current counts and callback error. For a dashboard, page through
`admin.Batches` or `admin.SQLiteBatches` with a zero cursor, then use the last
ID returned. These pages omit application metadata.

| Operation | PostgreSQL | SQLite |
| --- | --- | --- |
| Remove expired registrations | `admin.PruneProcesses` | `admin.SQLitePruneProcesses` |
| Clear successful batch history | `admin.ClearBatches` | `admin.SQLiteClearBatches` |
| Clear completed recurring executions | `admin.ClearRecurring` | `admin.SQLiteClearRecurring` |

Each call processes one bounded page. Keep recurring execution markers for
the entire replay window.

The dispatcher owns active recovery because a sweep can promote work or
enqueue callbacks. Use `job.Dispatcher{BatchSize: 50}` for PostgreSQL or
`sqlitejob.Dispatcher{BatchSize: 50}` for SQLite. Call
`dispatcher.SweepBlocked(ctx, db)` to release expired reservations or
`dispatcher.SweepBatches(ctx, db)` to retry stalled callbacks.
SQLite accepts the pool directly for either sweep.
