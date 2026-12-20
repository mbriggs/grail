# Shared record policies

Generated SQLite records import this package as `record`. It supplies
key and batch metadata, change tracking, write options and optimistic
locking without loading either database driver.

Use [record/sqlite](../sqlite/) for SQLite execution and [record](../)
for PostgreSQL. Both adapters use the same write option types. Check
`errors.Is(err, core.ErrStale)` after a versioned update or destroy.
Touch a row explicitly inside the transaction, using the lock version
returned by the last successful write.
