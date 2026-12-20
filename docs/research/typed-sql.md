# Typed SQL in Grail

See the [implemented query format](../../recordgen/README.md#generate-typed-sql-queries)
for usage. Grail owns query generation and uses its existing drivers.
Applications need no sqlc binary, configuration, runtime or service.

## What to borrow from sqlc

- [Query annotations](https://docs.sqlc.dev/en/latest/reference/query-annotations.html)
  give each statement a Go name and result convention. Start with
  `:one` (first row, driver error on no rows), `:many` (possibly empty
  slice), `:exec` (error) and `:execrows` (affected count and error).
  A write with RETURNING can use either row convention. The annotation
  makes no uniqueness guarantee.
- [Generated reads](https://docs.sqlc.dev/en/latest/howto/select.html)
  scan directly into fields. Generate a scalar for one column and a
  projection for several. Require distinct, stable names for computed
  columns. A projection has no record persistence state.
- [Named parameters](https://docs.sqlc.dev/en/latest/howto/named_parameters.html)
  make call sites understandable. Use native SQLite named parameters
  and PostgreSQL positional parameters with names in a comment. Keep
  the SQL executable in a database console with ordinary bindings.
- sqlc [binds a Queries instance to a transaction](https://docs.sqlc.dev/en/latest/howto/transactions.html).
  Grail emits package functions taking the existing DB interface.
  Callers pass the pool, transaction or snapshot reader explicitly.

## Application examples

[Campfire's reindex page](../../examples/campfire/chat/search.go) now
uses a generated scanner. Its query lives in chat/queries.sql.

```sql
-- name: ReindexPage :many
-- params: after int64, size int
-- result: id int64, body string, filename string
SELECT m.id, m.body, coalesce(f.filename, '') AS filename
FROM messages m LEFT JOIN message_files f ON f.message_id = m.id
WHERE m.id > :after ORDER BY m.id LIMIT :size;
```

The call is `entries, err := ReindexPage(ctx, tx, after, size)`.
The generator emits ID, Body and Filename fields and a positional scanner
for [sqlite.Collect](../../record/sqlite/projection.go). Bind parameters
by name. Check the declared names against the prepared statement. A
declared expression type is a developer assertion checked by Scan at
runtime. Test both a missing file and a populated filename.

The PostgreSQL example uses [ProductSummaries](../../examples/store/inventory/summary.go).
The wrapper escapes literal search terms. The query counts the child key
so products without subscribers contribute zero. The Store request test
checks these cases and ordering ties.

## How much can the generator prove?

sqlc's [compiler](https://github.com/sqlc-dev/sqlc/blob/main/internal/compiler/compile.go)
separates catalog loading and query analysis. Its
[output column analysis](https://github.com/sqlc-dev/sqlc/blob/main/internal/compiler/output_columns.go)
illustrates the maintenance cost of interpreting SQL. Its
[PostgreSQL analyzer](https://github.com/sqlc-dev/sqlc/blob/main/internal/engine/postgresql/analyzer/analyze.go)
also uses pgx Prepare and catalog lookups. [The CLI](../../cmd/grail/records.go)
keeps the PostgreSQL connection open after inspection for query analysis.
[Statement description](https://www.postgresql.org/docs/current/protocol-flow.html)
provides parameter and output types. Base column constraints alone cannot
establish result nullability after an outer join.

SQLite experiment with native SQLite 3.54.0, separate from Grail's Go
driver. Load [Campfire's schema](../../examples/campfire/db/schema.sql)
in memory. Concatenate deviceBadges and roomDevices from
[notifications.go](../../examples/campfire/chat/notifications.go).
Call sqlite3_prepare_v2 without stepping. Inspect bind parameter count,
column names and [declared types](https://www.sqlite.org/c3ref/column_decltype.html).

- Eight bindings and seven columns. The first six had declared types
  INTEGER, INTEGER, TEXT, TEXT, TEXT and INTEGER. The unread count had
  no declared type and its name was the entire subquery. Give it an
  alias and declare its Go type.
- Replacing p.endpoint with p.missing_endpoint failed at prepare time.
- Selecting avatar_version from chat_directory returned INTEGER. The
  view left joins avatars, so the result can still be NULL.

The [describer](../../internal/querydescribe/describe.go) uses the SQLite
library shipped with the Go driver. It prepares statements on a read-only
handle without stepping them. PostgreSQL uses an unnamed pgx statement.
Both engines default to nullable results and require types for unknowns.
Go compilation checks callers against generated code,
while regeneration checks the SQL against that database.

## Views and generation

All four Campfire views serve handwritten production SQL.

| View | Example |
| --- | --- |
| shared_rooms | [Bot listing](../../examples/campfire/accounts/bots.go) |
| chat_directory | [Mentions](../../examples/campfire/chat/mentions.go) |
| room_presences | [Presence](../../examples/campfire/chat/presence.go) |
| active_push_devices | [Notifications](../../examples/campfire/chat/notifications.go) |

A search of handwritten Campfire Go found generated relation references
for SharedRooms and RoomPresences in tests. Keep the whole catalog
available for query validation independently of which relations get Go
code. Preserve existing generation defaults.

## Verification

The generator tests compile and run queries against both engines. They
cover a rolled-back write with RETURNING, a nullable left join, repeated
bindings, affected counts and empty results. CLI tests change a selected
column and delete the query file to exercise --check. The examples exercise
a page of Campfire search data and the Store index.

Build time and peak memory for larger sets of named queries remain
unmeasured. Campfire's notification query still composes SQL fragments.
