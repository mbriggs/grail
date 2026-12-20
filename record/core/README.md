# Shared record policies

Generated SQLite records import this package as `record`. It supplies
key and batch metadata, change tracking, write options and optimistic
locking without loading either database driver.

Application code uses the same types. For example, pass
`core.BatchOptions[Product]{Size: 100}` to `FindEach` in a SQLite app.
The PostgreSQL package re-exports these options as `record.BatchOptions`.
Look up shared methods with `go doc github.com/mbriggs/grail/record/core StoreFor.Touch`.

Use [record/sqlite](../sqlite/) for SQLite execution and [record](../)
for PostgreSQL. Both adapters use the same write option types. Check
`errors.Is(err, core.ErrStale)` after a versioned update or destroy.
Touch a row explicitly inside the transaction, using the lock version
returned by the last successful write.

To run a callback after two SQLite transactions commit, pass both handles
to `core.AfterAllTransactionsCommit(refresh, sqlite.Callbacks(left), sqlite.Callbacks(right))`.
If either rolls back, Grail skips the callback. Each database commits independently.
