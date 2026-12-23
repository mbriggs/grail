# Inspect queues

All admin operations take a `record.DB`. Use `db := pg.Wrap(pool)` for
PostgreSQL or `db := sqlite.Wrap(pool)` for an existing SQLite pool.
A `record.Tx` also works when several calls share a transaction.
The adapter chooses the SQL dialect. Unsupported dialects return `record.ErrDialectMismatch`.

Use `admin.Queues(ctx, db)`, `admin.Processes(ctx, db)` and
`admin.RecurringTasks(ctx, db)`. The lists include paused
queues and expired registrations.

For either queue, use `queue.Stats(ctx, db)` and
`queue.Failures(ctx, db, after, limit)`. Start with zero, then pass the last
failure's `Cursor()`. These reads work even if the worker cannot decode a job.
Pass each `Failure.ID` whole to `Retry` or `Discard`. An ID from the other
engine is an error and changes nothing.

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
enqueue callbacks. Use `job.Dispatcher{BatchSize: 50}`. Call
`dispatcher.SweepBlocked(ctx, db)` to release expired reservations or
`dispatcher.SweepBatches(ctx, db)` to retry stalled callbacks.
