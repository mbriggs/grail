# SQLite queues

Import `github.com/mbriggs/grail/job/sqlite` as `sqlitejob`. Install the
queue with `bin/grail g install job` in a SQLite app and run
`bin/grail db:prepare`. For a programmatic install use
`sqlitejob.Migrations()` and add [capture migrations](../../mailer/deliveries/)
when recording mail locally.

Keep queue names and JSON payloads compatible across deployments.
Follow the [same registration steps as PostgreSQL](../README.md#register-a-typed-queue).
The `Enqueue` methods accept a managed SQLite `record.Tx` so the job
and its data commit together. Use the handle passed to `record.Transaction`
or the native `*sqlite.Tx` passed to `HandleTx`. Passing an unmanaged
`*sql.Tx` through `sqlite.Wrap` cannot supply managed savepoints.

Use `Submit` for a standalone job and `SubmitWith` to specify a schedule
or priority. Both take a `record.DB`. For an existing `*sql.DB`, pass
`sqlite.Wrap(db)` from `github.com/mbriggs/grail/record/sqlite`.
Attach a hook with `producer := queue.WithEnqueueHook(hook)`.
Use the producer for `Submit` and `SubmitWith`, register `producer.Scheduled()`
for recurring work or pass `sqlitejob.ForCallbacks(producer)` to
`sqlitejob.BatchCallbacks` for batch notifications.

Use `sqlitejob.StartBatch` with the same `record.DB`. Pass the callback's
`record.Tx` to each enqueue operation so that the batch and its members
commit together.

Register `queue.HandleTx(fn).Poll(db)` for database-only work and
`queue.Handle(fn).Poll(db)` for external calls. Check the returned
error before starting a worker.
SQLite allows one writer at a time. Keep write transactions short.

See [job](../) for the worker lifecycle and [SQLite inventory](../../examples/sqlite/)
for a running application. Build SQLite-only binaries with `-tags=grail_sqlite`.
