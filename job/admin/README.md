# Inspect queues

All admin operations take a `record.DB`. Use `db := pg.Open(pool)` for
PostgreSQL or `db := sqlite.Wrap(pool)` for an existing SQLite pool.
A `record.Tx` also works when several calls share a transaction.
The adapter chooses the SQL dialect. Unsupported dialects return `record.ErrDialectMismatch`.

Use `admin.Queues(ctx, db)`, `admin.Processes(ctx, db)` and
`admin.RecurringTasks(ctx, db)`. The lists include paused
queues and expired registrations.

For either queue, use `queue.Stats(ctx, db)` and
`queue.Failures(ctx, db, after, limit)`.
These reads work even if the worker cannot decode a job. Use the failure
identifier returned by the same engine when retrying or discarding a job.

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

Each call processes one bounded page. Keep recurring execution markers for
the entire replay window.

The dispatcher owns active recovery because a sweep can promote work or
enqueue callbacks. Use `job.Dispatcher{BatchSize: 50}` for PostgreSQL or
`sqlitejob.Dispatcher{BatchSize: 50}` for SQLite. Call
`dispatcher.SweepBlocked(ctx, db)` to release expired reservations or
`dispatcher.SweepBatches(ctx, db)` to retry stalled callbacks.
