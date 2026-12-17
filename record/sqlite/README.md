# Opening a SQLite application database

Run `bin/grail db:prepare` before starting the application. Generated
apps check the schema in `internal/boot/database.go`, then open the
file with the same settings as `testdb.SQLite`.

```go
import (
    "context"
    "database/sql"

    "github.com/mbriggs/grail/record/sqlite"
    _ "modernc.org/sqlite"
)

func openApp(ctx context.Context, path string) (*sql.DB, error) {
    return sqlite.Open(ctx, path)
}
```

Pass a file path, including any literal spaces or question marks. A missing
file fails to open. The startup context can expire after opening. Call
`db.Close()` when all users of the pool have stopped.

Each connection enables foreign keys, write-ahead logging (WAL), a
five-second busy timeout and immediate transactions. The pool allows one
connection by default. Pass the current transaction to nested operations
so they don't wait for their own connection. To allow concurrent readers,
raise `db.SetMaxOpenConns` and `db.SetMaxIdleConns` together.

## Moving checkpoints off the writer

SQLite normally copies pages from the WAL back into the database as part
of a commit once enough pages accumulate. If those commits delay requests,
measure `sqlite.OpenWithBackgroundCheckpoints(ctx, path)` with your own
workload. Use it in every writing process. It adds one dedicated connection
per pool outside the application limit. Close waits for the current
checkpoint and attempts a final one. The busy timeout does not bound disk I/O.

Allow disk space for bursts and long reads. The 64 MiB journal size limit
applies when SQLite reuses a checkpointed WAL. It cannot cap a live log.
If the log keeps growing, check for long read transactions, unclosed rows
and checkpoint warnings. Resolve disk errors and allow readers to finish.
The worker retries after errors. Never delete a live WAL.
