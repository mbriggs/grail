# Active architecture decisions

The [design principles](DESIGN.md) govern new changes. The [previous
decision log](docs/archive/DECISIONS.md) records experiments, measurements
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

SQLite records never require pgx. The CLI and test helpers work across
engines, so a normal build includes both sets of services. Deploy
SQLite-only servers and workers with `-tags=grail_sqlite`. This keeps
the import paths for jobs, migrations, cache, cable and mail stable.
The [dependency tests](tools/testlog/driver_test.go) check the application
graph, including imports reached through shared packages.

## JSON

Use `encoding/json/v2` for encoding and decoding, and `jsontext.Value`
for delayed decoding. Reject duplicate names and invalid UTF-8 in new
request bodies. Keep [the established options](internal/wirejson/options.go)
for cache entries, queued arguments and signed messages so older data
remains readable and changing a serializer cannot change signed bytes.

## Persistence

Share query compilation in Arel and mutation policy in `record/core`.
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

Pass the transaction explicitly. Touch rows at the intended write point
using the latest lock version. A stale write returns an error immediately.
Return the error to roll back dependent writes. After-commit callbacks
belong to the outermost managed transaction.

## Application boundaries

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
