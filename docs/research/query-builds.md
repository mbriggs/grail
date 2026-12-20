# Query generation and compiler cost

## Campfire

In two paired chat compilations, disabling generated associations cut
archive size by 20%. All Campfire packages and their tests compiled with
associations disabled. The app still uses foreign keys, the four SQL
views and composable access scopes.

| Generated chat associations | Compile seconds | Peak RSS GB | Archive MB |
| --- | --- | --- | --- |
| Off | 11.47, 12.86 | 2.15, 1.97 | 152.15 |
| On | 12.44, 14.59 | 2.42, 2.47 | 190.11 |

Use one CLI binary and one database built from Campfire's SQLite schema.
Generate both variants of chat from the same SQL. Compile the handwritten
files with each generated file in off, on, on, off order. Keep the
accounts package and all other dependencies warm and identical. Use
`go tool compile -pack -c 2` with GOMAXPROCS=2 on darwin/arm64.
Measure the compiler with `/usr/bin/time -l`. The machine was shared.
Times overlap. These samples exclude linking, test execution and reload.
An earlier pair interrupted by a change in the record import path is
excluded.

## Which layer to investigate next

Run `GRAIL_BENCH_RUNS=3 bin/bench-compile scale --tables 40` and repeat
with `--associations=false` to isolate association generation. The
benchmark also reports the largest generic families by the sum of their
symbol sizes. Symbol bytes exclude compiler export data. They cannot
attribute compile time.

In an exploratory chat archive before the record import change,
`arel.Expr` accounted for 53,421 named symbols (3.39 MB),
`sqlite.Relation` 16,186 (2.94 MB), `assoc.Association` 13,352
(2.52 MB) and `record.StoreFor` 11,998 (2.14 MB).
`arel.Number` had 8,971 (0.44 MB).

The following exploratory runs used the 40-table benchschema workload
and two compiler workers. Each row is a single compilation. Each
successive removal changes the generated API. The first removal also
drops foreign-key metadata in the generator input. It differs from
the package switch tested above.

| Layers remaining | Seconds | Peak RSS GB | Archive MB |
| --- | ---: | ---: | ---: |
| Full | 31.61 | 5.96 | 452.78 |
| Without foreign keys | 19.21 | 5.06 | 370.33 |
| Also remove batch schema declarations and bindings | 18.37 | 5.00 | 369.45 |
| Also remove generated persistence operations | 16.51 | 3.57 | 263.80 |
| Also replace numeric columns with basic columns | 16.03 | 3.36 | 224.17 |

A separate probe kept only the 40 row structs and 40 structs embedding
`record.Relation[T]`. Changing the embedded type to `record.Relation[*T]`
reduced 7.99 seconds and 1.84 GB to 6.08 seconds and 1.38 GB. No queries
ran in this probe. The pointer version changes the API. Even the reduced
program exceeded the two-second, 500 MB goal. Measure a shared execution
core with the same query workload before changing public record types.

## Warm source edit through test execution

`bin/bench-edit` creates a fixed-path application under recordgen/testdata.
It warms dependencies and the test binary once. Each timed run changes
the first bound ID in application source, recompiles, links and runs
`go test -count=1` with all 40 lookups. The test builds SQL and checks
the argument for each query. It does not contact a database. Peak RSS
is the largest process reported by wait4, not simultaneous memory summed
across the process tree. Runs use Go 1.27.5 on darwin/arm64 with two Go
workers on a shared host. Recheck timings on an idle host.

| Layout and API | Warmup | Edit seconds | Peak RSS MB |
| --- | ---: | --- | ---: |
| Generated records in separate package, full API | 53.164 | 20.205 | 4258 |
| Shared read-only query probe, separate package | 1.719 | 0.850, 0.770, 0.889 | 177 |
| Shared read-only query probe, same package | 1.162 | 1.086, 1.460, 1.802 | 261 |

```sh
bin/bench-edit --layout split --tables 40 --runs 1
bin/bench-edit --layout split --tables 40 --query-core
bin/bench-edit --tables 40 --query-core
```

The probe retains the 40 distinct row shapes, typed columns, equality,
ordering, limit and projection of every column. Its typed wrappers use
a single Arel source type internally. It omits scanning, writes, snapshots,
associations and most methods. The measurements establish a budget for
adding these back. They do not demonstrate the full framework target.

### Add direct scans and writes

The compact CRUD experiment uses the same 40 layouts and adds typed
assignments, positional pgx scans and revision capture. The benchmark
creates 40 temporary PostgreSQL tables inside a transaction, then tests
create, update, ordered collection read, find, delete and a missing-row
lookup for each. It rolls back before returning. Supply a disposable
PostgreSQL connection string in `GRAIL_TEST_URL`.

| Package layout | Workers | Compiler | Seconds per edit | Median | Peak RSS MB |
| --- | ---: | --- | --- | ---: | ---: |
| Same | 2 | Default | 2.834, 2.976, 2.985 | 2.976 | 450.25 |
| Split | 2 | Default | 2.354, 2.332, 1.936 | 2.332 | 350.01 |
| Split | 6 | Default | 2.202, 2.770, 2.573, 2.232, 2.277 | 2.277 | 341.69 |
| Split | 4 | Fixture inlining disabled | 1.873, 1.980, 1.587, 1.630, 1.889 | 1.873 | 289.36 |

```sh
GOMAXPROCS=2 bin/bench-edit --crud-core
GOMAXPROCS=2 bin/bench-edit --crud-core --layout split
GOMAXPROCS=6 bin/bench-edit --crud-core --layout split --runs 5
GOMAXPROCS=4 GOFLAGS='-gcflags=github.com/mbriggs/grail/recordgen/testdata/editbench/...=-l' bin/bench-edit --crud-core --layout split --runs 5
```

The final run changed both the worker count and the compiler settings on
a busy host. It cannot isolate the effect of inlining. The prototype only
supports the fixed benchmark schema. It returns pointers, assumes a single
integer primary key and omits dirty saves, optimistic locking, bulk writes,
associations and SQLite. It lives under testdata. Existing applications
still use the full generator.
