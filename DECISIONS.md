# Active architecture decisions

The [design principles](DESIGN.md) govern new changes. The [previous
decision log](https://github.com/mbriggs/grail/blob/1e16ea5d/docs/archive/DECISIONS.md) records experiments, measurements
and superseded APIs.

## Module boundaries

The framework and CLI ship together. Generated applications can pin the
library and `go tool grail` to one version. The CLI uses `x/tools/go/packages`
to lint unsaved buffers. Its module requirements include Goldmark, which
only Guides imports. Check package imports with `go list -deps` and linked
modules with `go version -m`.

Each example owns its module and providers. Verify the whole workspace with
`go test github.com/mbriggs/grail/...`. Verify a module's dependency
declarations with `GOWORK=off go mod tidy -diff` in that module.

Application binaries include the database adapters imported by their
startup code. SQLite servers and workers build without pgx by default.
The [dependency tests](tools/checks/driver_test.go) check the application
graph, including imports reached through shared packages.

Test helpers live in their own packages so applications don't link them. They
drive the real queue, WebSocket and browser. `jobtest` changes only when a job is
due or its lease ends. `cabletest` hides only heartbeats. `browsertest` never
owns the server, because an app with sockets must also shut those down.

`grail generate javascript` copies Turbo, the Action Cable client and Stimulus
into the application. We keep Drive off by default so installing it changes no page. The
application owns its copy and replaces it on request. The Turbo bundle must match
the one Campfire tests in browsers.

The import map is the only inline script content the page policy admits. Its bytes
are fixed when the application starts, so the policy can name their hash. Rails
adds a nonce and an inline `import "application"`. We load the entry script by
URL instead, which keeps pages cacheable and inline scripts blocked. The map also
lists each script's plain URL, so an older relative import cannot load a second
copy of Turbo.

Template helpers follow Rails' names and output, spelled as Go methods. We chose
`LinkTo` over `link_to` because templates already call exported methods. Named
options are checked against a Go struct when the template loads. Helpers that
need the visitor's token live apart from `helper.Base`, so HTML shared by a
broadcast cannot contain one.

`turbo` rechecks the session and the stream's rule before each private delivery,
with no cached answer. Rails checks only the signed name, so a removed member
keeps receiving. We accept a query per page per change. Broadcasts are explicit
calls that take the caller's transaction. Models never broadcast on their own.

`Audience.Reload` makes each page fetch a frame again. Turbo's own page refresh
drops a change that arrives during a refresh, and would run a room's scripts in
the wrong page after a redirect. Campfire sends the same message through its
existing channel, so `turbo` has no way to join another Action Cable server yet.

Stream names have no deadline and are not tied to a session, because the check
decides access. A page refetches one frame on each connection to cover changes it
missed. Replaying messages from a position would save that request, but the page
would need the position from before its own queries.

`web.Serve` waits for handlers that call `web.OnShutdown`. An application built
from `Routes` returns only a handler, so asking it to pass a shutdown hook to
`main` would change the shape of every existing app.

## JSON

Use `encoding/json/v2` for encoding and decoding, and `jsontext.Value`
for delayed decoding. Reject duplicate names and invalid UTF-8 in new
request bodies. Use [stored JSON options](internal/wirejson/options.go) for cache
entries, queued arguments and signed messages. Sort map keys, encode nil
collections as null and store durations in nanoseconds.

## Persistence

Share query compilation in Arel and mutation policy in `record`.
PostgreSQL uses `record` and SQLite uses `record/sqlite`. Keep driver
types at the adapter boundary. Generated SQLite models use the shared
core for snapshots, keys and options. Use typed SQL for queries that
depend on engine-specific features.

Keep typed PostgreSQL operations with demonstrated semantics, including
[range boundaries, JSON paths and text search](arel/postgres_test.go).
The compiler owns SQL that needs private query state, such as key matching
with database collations. The record layer owns decisions about when to
probe a batch boundary or expose a row to a caller.

Single-row relation finders return pointers. A direct association takes
an owner pointer so an inverse can refer to the original row. A loaded
collection owns its elements. Keep addresses stable while traversing a graph.

The database handle selects the engine. Give each operation one public name
that accepts a `record.DB`, and keep engine code in private files beside it.
One `job` package covers PostgreSQL and SQLite this way. It replaces D52,
which put the SQLite queue in its own package. Applications had to change
types and imports to move engines, though the calls were the same. A setting
one engine cannot honor returns an error there. Store each engine's existing
format unchanged. The cost is that every application using jobs now links
Grail's SQLite adapter. It still links only the database driver it imports.

Callbacks belong to a transaction. Register `AfterCommit` and
`AfterRollback` on `record.Tx`, since a pool cannot say which one is meant.

`DestroyWhere` is a method on each generated table, like `TouchWhere`. A
`Destroy` on the filtered collection would read better, but it cannot keep the
key and version typed, and tables would no longer satisfy `Collection`.

Pass the transaction explicitly. Touch rows at the intended write point
using the latest lock version. A stale write returns an error immediately.
Return the error to roll back dependent writes. After-commit callbacks
belong to the outermost managed transaction.

## Application boundaries

Forms accumulate errors. Call `AddErrors` for each source, then `OK`. This
replaces the `Form.Valid` call in D44, which discarded errors added earlier and
could let a rejected record save. Removing the method makes old code fail to
compile instead of changing what it does. Bind a new form to validate again.

Generated inputs have one `Save` that accepts a `record.DB`. Removing the
separate `SaveTx` finishes D120. It could leave a PostgreSQL transaction aborted
behind an ordinary validation error.

Keep that `Save` in the application, though it repeats 20 lines per model. A
generated `Edit(ctx, db, id, change)` would lock the row before its callback
checks references. Deleting a parent takes the same locks in the other order, so
the two can deadlock. An edit that ran inside the caller's transaction avoids
that but saves only eight lines, and Stockroom could not use it because it
compares the old row with the saved one.

Generated nested resources keep their own controller. Moving child actions onto
the parent's controller saves about a dozen lines, but a filter limited to
`Create` or `Destroy` would silently miss `CreateReview`.

Controllers own HTTP input and response policy. Domain code owns data
access and transactions. Select permitted fields explicitly. A form label
permits redisplay, so omit it on secrets. Compile views from the same
syntax used by formatting and linting.

Register recurring work as cron or an elapsed interval. The schedule
includes its effective time zone so another replica can resume it.
External effects must tolerate retries after a lost acknowledgement.

Local mail capture shares the job transaction. The deliveries package
owns the capture upgrades. CLI installation retains the historical
migration scope to avoid replaying an upgrade in an existing app.
