# SQLite queues

Import `github.com/mbriggs/grail/job/sqlite` as `sqlitejob`. Install the
queue with `bin/grail g install job` in a SQLite app and run
`bin/grail db:prepare`. For a programmatic install use
`sqlitejob.Migrations()` and add [capture migrations](../../mailer/deliveries/)
when recording mail locally.

Keep queue names and JSON payloads compatible across deployments.
Enqueue with the application's transaction to commit the job and its data
together. Give `job.Worker` a `PollTx` handler for database-only work.
Use `Poll` for external calls and make them safe to retry after a crash.
SQLite allows one writer at a time. Keep write transactions short.

See [job](../) for the worker lifecycle and [SQLite inventory](../../examples/sqlite/)
for a running application. Build SQLite-only binaries with `-tags=grail_sqlite`.
