# Local deliveries

Use `Capture` or `CaptureSQLite` inside the job transaction. A rollback
discards the message. A retry with the same job ID keeps the first
committed copy. These functions never send mail.

`grail generate install job` includes the capture migrations. With a
`migrate.Runner`, supply both `job.Migrations()` and
`deliveries.Migrations()` for PostgreSQL, or `sqlitejob.Migrations()` and
`deliveries.SQLiteMigrations()` for SQLite. Keep the original versions
and migration scope when upgrading.

`All` and `AllSQLite` return messages in job order, including attachments,
additional headers and Bcc recipients. Keep them private. The terminal
listing from `WriteMailbox` or `WriteMailboxSQLite` omits these fields.

For an existing application, run `grail generate install job` and apply
the migrations before starting the new workers. Old captures have empty
header lists. The downgrade refuses to drop stored headers. Archive and
remove the affected captures before rolling back.
