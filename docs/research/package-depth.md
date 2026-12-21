# Package boundaries before v0.1

The biggest gain is a shared transaction. A caller can pass the same
`record.Tx` to a generated write and a queue submission, then register a
callback for the outer commit. The caller no longer has to translate
transaction types or coordinate savepoints. The cost is that selecting the
wrong database for a model now fails at runtime with
`record.ErrDialectMismatch`. Exercise the configured database in startup
and integration tests.

## What callers see

Across these packages the default build went from 752 to 523 package-level
names, including the new adapters and subpackages. The baseline is 30728f7c.
Count exported types, aliases, functions, variables and **each** constant
from non-test Go files selected by the build. Exclude methods and fields.
For example, this counts 190 original queue names across both engines.
Moving a declaration to another package only helps callers who can skip
the new import.

| Package | Names before | Names now | Direct consumers now | Direct Grail imports now |
| --- | ---: | ---: | ---: | ---: |
| arel | 150 | 77 | 19 | 1 |
| record | 86 | 80 | 30 | 6 |
| record/core | 37 | 0 | 0 | 0 |
| record/pg | 0 | 15 | 4 | 4 |
| record/sqlite | 66 | 15 | 10 | 7 |
| job | 153 | 117 | 10 | 9 |
| job/sqlite | 37 | 25 | 5 | 10 |
| job/admin | 0 | 14 | 1 | 4 |
| web | 139 | 95 | 21 | 11 |
| web/browser | 0 | 3 | 2 | 0 |
| cache | 63 | 57 | 3 | 9 |
| cache/memory | 1 | 4 | 2 | 2 |
| cache/rails | 0 | 3 | 0 | 1 |
| testdb | 20 | 10 | 1 | 5 |
| testdb/pg | 0 | 8 | 0 | 3 |

Direct consumers count importing packages across the module and examples.
Tests and template strings are excluded, which particularly affects
`testdb`. Recheck edges with these commands from the repository root.

```sh
go list -json=ImportPath,Imports,Deps github.com/mbriggs/grail/...
go list -deps ./examples/campfire ./examples/sqlite
go list -deps ./examples/store
```

## Selected direct imports

Arrows point to dependencies. Applications import their database adapter
at startup. A service that needs PostgreSQL notifications imports
`cable/pg` separately.

```mermaid
flowchart TD
  cli["cmd/grail"] --> admin["job/admin"]
  admin --> run["internal/jobrun"]
  admin --> record
  sqjobs["job/sqlite"] --> job
  sqjobs --> sqlite["record/sqlite"]
  sqjobs --> run
  job --> run
  job --> record
  cable --> record
  pg["record/pg"] --> record
  sqlite --> record
  pg --> hooks["record/internal/txhooks"]
  sqlite --> hooks
  record --> hooks
  record --> arel
  record --> sql["internal/sqlcore"]
  sql --> arel
  sql --> ast["internal/sqlcore/ast"]
  arel --> ast
  mailbox --> job
  mailbox --> sqjobs
  web --> view["internal/view"]
  mailer --> view
  cache --> record
  cache --> sqlite
  rails["cache/rails"] --> cache
```

## What the graph cannot show

1. **Transaction ownership matters.** A pool can start an independent
   write. A transaction can only create a savepoint. For example, mailbox
   must own the outer commit before acknowledging a receipt. Maintain
   rollback and nested callback tests whenever an adapter changes.
2. **Check the shipped binary.** A test can use a different database from
   its application. The Store module resolves SQLite for tests of shared
   packages. Its server imports only the PostgreSQL driver. Inspect the
   final module list with `go version -m` alongside the Go import graph.
3. **Look up methods as a caller would.** Try `go doc ./arel Select` and
   `go doc ./record Collection`. Arel owns the typed builders, and record
   owns the query and write methods on generated tables. The compiler
   and query state live in `internal/sqlcore/ast`. Only record needs the
   additional operations in `internal/sqlcore`.
4. **Compare complete workflows.** Check the steps from a queue declaration
   to a running worker and from a generated form to a committed write.
   Keep queue inspection in `job/admin`. Keep Rails decoding and
   process-local eviction independent of database cache clients.
5. **Measure tooling dependencies separately.** Rendering Grail templates
   parses Go expressions, so web and mailer still need the syntax parser.
   The CLI supplies SQL lint checks. Neither renderer needs the Go type
   checker.

The [dependency tests](../../tools/testlog/driver_test.go) guard adapter
isolation in the default build. The generated shop tests check the linked
modules in the server and worker binaries for both databases.
