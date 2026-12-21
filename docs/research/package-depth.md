# Package boundaries before v0.1

The biggest gain is a shared transaction. A caller can pass the same
`record.Tx` to a generated write and a queue submission, then register a
callback for the outer commit. The caller no longer has to translate
transaction types or coordinate savepoints. The cost is that selecting the
wrong database for a model now fails at runtime with
`record.ErrDialectMismatch`. Exercise the configured database in startup
and integration tests.

## What callers see

Across these packages the default build went from 752 to 538 package-level
names, including the new adapters and subpackages. The baseline is 30728f7c.
Count exported types, aliases, functions, variables and **each** constant
from non-test Go files selected by the build. Exclude methods and fields.
For example, this counts 190 original queue names across both engines.
Moving a declaration to another package only helps callers who can skip
the new import.

| Package | Names before | Names now | Direct consumers now | Direct Grail imports now |
| --- | ---: | ---: | ---: | ---: |
| arel | 150 | 77 | 14 | 1 |
| record | 86 | 73 | 19 | 4 |
| record/core | 37 | 0 | 0 | 0 |
| record/pg | 0 | 28 | 9 | 5 |
| record/sqlite | 66 | 21 | 18 | 7 |
| job | 153 | 112 | 10 | 10 |
| job/sqlite | 37 | 23 | 5 | 10 |
| job/admin | 0 | 26 | 1 | 7 |
| web | 139 | 95 | 22 | 10 |
| web/browser | 0 | 3 | 2 | 0 |
| cache | 63 | 63 | 4 | 5 |
| cache/memory | 1 | 0 | 0 | 0 |
| testdb | 20 | 17 | 1 | 6 |

Direct consumers count importing packages across the module and examples.
Tests and template strings are excluded, which particularly affects
`testdb`. Recheck edges with these commands from the repository root.

```sh
go list -json=ImportPath,Imports,Deps ./... ./examples/{campfire,guides,sqlite,store}/...
go list -tags grail_sqlite -json=ImportPath,Imports,Deps ./... ./examples/{campfire,guides,sqlite}/...
```

## Selected direct imports

Arrows point to dependencies. Dashed edges disappear under `grail_sqlite`.

```mermaid
flowchart TD
  cli["cmd/grail"] --> admin["job/admin"]
  admin --> run["internal/jobrun"]
  admin --> sqlite["record/sqlite"]
  admin -.-> pg["record/pg"]
  sqjobs["job/sqlite"] --> job
  sqjobs --> sqlite
  sqjobs --> run
  job --> run
  job -.-> pg
  run -.-> pg
  job --> record
  cable --> record
  pg --> record
  sqlite --> record
  pg --> engine["record/internal/core"]
  sqlite --> engine
  record --> engine
  record --> arel
  engine --> arel
  engine --> sql["internal/sqlcore"]
  record --> sql
  arel --> sql
```

## Where to keep simplifying

1. **Keep database policy behind the transaction.** The adapters still
   expose native conversions and operations such as SQLite backup.
   Generated code can need PostgreSQL value types or SQLite JSON support.
   Review adapter imports in generated models when adding a field type.
   A regular find or update should need only the shared handle. Keep
   native access at the call site that actually needs it.
2. **Separate queue operations from inspection.** Only the CLI imports
   `job/admin` in production. Keep maintenance that participates in a live
   worker's observation and scheduling on the dispatcher. The next useful
   split is the PostgreSQL path through `job` and `internal/jobrun`.
   In the default build `job/sqlite` reaches 241 dependencies including
   pgx. With the SQLite tag it reaches 150 and excludes pgx. Keep the tag
   until both paths pass the same dependency checks.
3. **Review methods through the caller's type.** Arel aliases expose
   methods declared in `internal/sqlcore`. Counting declarations in
   `arel` alone misses those methods. Check completion on a generated
   column and a select, especially when adding engine functionality.
   Keep complex reporting in named SQL queries when only one app needs it.
4. **Prefer a complete operation over more helpers.** A controller can
   bind a record form and redirect with the default status. Browser policy
   has two direct consumers and can evolve independently. Cache still has
   151 exported method declarations on exported receivers. Compare a real
   cache fill and invalidation across backends before adding more wrappers.

The transitive checks in [TestDriverDependencies](../../tools/testlog/driver_test.go)
guard both directions of adapter isolation and keep administrative code out
of workers. Pair them with generated-app builds and rollback tests. A smaller
name count alone cannot detect a driver leak or an early commit.
