# Opening a SQLite application database

Run `bin/grail db:prepare` before starting the application. Generated
apps check the schema in `internal/boot/database.go`, then open the
file with the same settings as `testdb.SQLite`.

Use `sqlite.BatchOptions`, `sqlite.UpsertOptions`, `sqlite.Key` and
`sqlite.ErrStale` from the same adapter as `sqlite.Transaction`. Both
adapters accept `BulkRow[T]` for a list of assignments. In SQLite,
`Row` describes the result of a single-row query. Importing the PostgreSQL
`record` package for shared types adds pgx to the binary. SQLite records work without
build tags. For a server using shared services such as jobs or cable, use
the [SQLite deployment build](../../README.md).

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

Go builds a separate test binary for each package. A domain test that
opens a database with [testdb.SQLite](../../testdb/README.md#sqlite)
needs the driver import `_ "modernc.org/sqlite"` in that test package
if only the application boot code registers it.

Each connection enables foreign keys, write-ahead logging (WAL), a
five-second busy timeout and immediate transactions. The pool allows one
connection by default. Pass the current transaction to nested operations
so they don't wait for their own connection. To allow concurrent readers,
raise `db.SetMaxOpenConns` and `db.SetMaxIdleConns` together.

## Back up a live database

Use a fresh path in a private directory on a filesystem that supports
hard links. From a generated SQLite application, run

```sh
mkdir -m 700 -p backups
bin/grail db:backup backups/shop.sqlite3
```

The launcher uses the same `GRAIL_SQLITE_PATH` as the server. To select
another source, use `bin/grail db:backup --sqlite SOURCE NEW_FILE`.
The command opens a separate read-only connection. For a copy inside
a Go process, pass a pool with a free connection.

```go
if err := sqlite.Backup(ctx, db, path); err != nil {
    return err
}
```

The new file contains committed data from the main database, including
WAL changes. SQLite's `VACUUM INTO` can renumber implicit rowids. Use
explicit integer primary keys for persistent identities. The copy needs
space for the database and any WAL growth while the read runs.
Keep the destination private and unused until publication. If the file
or its `-wal`, `-shm` or `-journal` companion exists, `Backup` returns an
error matching `os.ErrExist` and leaves it untouched. Choose a new name.
An old WAL can replace pages in a newly opened copy. Restore to a fresh
path too. Remove abandoned `.grail-backup-*` files only after all backup
processes have stopped.

## Reading custom SQL

Use `sqlite.ScanRow` for one result or `sqlite.Collect` for a list.
Both take the active pool, transaction or savepoint. Bind values as
arguments and keep the SQL in your domain package.

```go
func roomNames(ctx context.Context, db sqlite.DB, userID int64) ([]string, error) {
    return sqlite.Collect(ctx, db, `SELECT r.name FROM rooms r
        JOIN memberships m ON m.room_id=r.id
        WHERE m.user_id=? ORDER BY lower(r.name),r.id`,
        []any{userID}, sqlite.RowTo[string])
}
```

For one column, pass `sqlite.RowTo[T]` with the destination type.
Use `sqlite.RowTo[*string]` for nullable text. For several columns or
custom validation, pass a function that calls `row.Scan`.
Scan binary values into `[]byte`. Finish reading before issuing another
query on the same connection. An empty query result gives an empty slice.
A query, iteration or decoding error discards the whole result.

Use `sqlite.ForEach` when building a map or grouping rows as you read them.
Grail closes the rows before returning, including when the callback fails.
Each scan overwrites the same variables. Store their values in the map
and check the returned error before using it. Earlier visits may have
filled only part of it.

```go
names := make(map[int64]string)
var id int64
var name string
err := sqlite.ForEach(ctx, db, "SELECT id, name FROM rooms WHERE type=?", []any{kind}, []any{&id, &name}, func() error {
    names[id] = name
    return nil
})
if err != nil {
    return nil, err
}
return names, nil
```

For a list in custom SQL, bind `sqlite.JSON(ids)` once and use SQLite's
`json_each` to read the elements. For example, this counts matching rooms
even when the input repeats an ID.

```go
func roomCount(ctx context.Context, db sqlite.DB, ids []int64) (int, error) {
    var count int
    err := sqlite.ScanRow(ctx, db, `SELECT count(*) FROM rooms
        WHERE id IN (SELECT value FROM json_each(?))`,
        []any{sqlite.JSON(ids)}, &count)
    return count, err
}
```

The argument captures the value immediately as JSON text. A nil `[]int64`
encodes as `[]`, so it matches no rooms. The query returns any encoding
error before SQLite executes it. The same `encoding/json/v2` rules apply
to objects and nested lists. Bind binary data directly as `[]byte`.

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
