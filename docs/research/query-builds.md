# Query generation and compiler cost

## A request in a forty-resource shop

The separate request benchmark scaffolds 40 distinct models, each with
six editable fields and a lock version. It creates the database, loads
all the routes and runs the generated Product request test once to warm
the cache. Each timed edit changes a validation message in Go and runs
the test with `-count=1`. The test checks the changed text in the 422
response and exercises the rest of the generated CRUD workflow.

```sh
GOMAXPROCS=2 go test -tags editloop -run '^$' -p 1 -parallel 1 -count=1 -v \
  -timeout=15m -bench '^BenchmarkShopEdit$' -benchtime=5x ./cmd/grail
```

This includes building, linking and running the request test. It excludes
creating the application and the first compile. Each process uses normal
Go flags. The peak is the largest observed child RSS in decimal MB.

At `b0e09fd8`, the shop shared one package for all 40 input models and
one for all 40 resource controllers. Both databases missed the target.

| Engine | Warm edits in seconds | Median | Peak warm RSS |
| --- | --- | ---: | ---: |
| SQLite | 14.684, 14.525, 15.150, 14.035, 17.151 | 14.684 s | 2945 MB |
| PostgreSQL | 14.727, 14.874, 14.381, 14.529, 14.661 | 14.661 s | 2999 MB |

In the same session the separate 40-table database test passed its
median and memory thresholds. One of five PostgreSQL edits took more
than two seconds.

| Engine | Warm-up | Warm edits in seconds | Median | Peak warm RSS |
| --- | ---: | --- | ---: | ---: |
| PostgreSQL | 9.724 s | 1.683, 1.675, 1.945, 1.919, 2.215 | 1.919 s | 420 MB |
| SQLite | 10.478 s | 1.501, 1.456, 1.580, 1.685, 1.515 | 1.515 s | 404 MB |

The [Campfire chat compilation](../../bin/bench-compile) took 2.726,
2.704 and 2.712 seconds. Peak RSS was 941 MB. The archive contained
137,464 symbols in 65.4 MB. That measurement recompiles the entire
package, including its generated records, without linking or running tests.

### One package per resource

At `1ef56a2b` the compact scaffold from `dc18a647` put the product
input and controller in `domain/product` and `web/controllers/products`.
The request test still registered all 40 resources. On the same Apple M5
Pro, the command above gave these results with two Go workers.

| Engine | Warm edits in seconds | Median | Peak warm RSS |
| --- | --- | ---: | ---: |
| SQLite | 3.183, 2.098, 2.070, 2.123, 2.098 | 2.098 s | 1184 MB |
| PostgreSQL | 3.530, 2.109, 2.109, 2.073, 2.127 | 2.109 s | 1184 MB |

### Inlining generated database calls

Compiling a separate package that called `Products.Find(ctx, db, id)`
produced a 5.815 MB archive. The same probe calling
`Products.Where(Products.ID.Eq(id)).First(ctx, db)` produced 1.730 MB.
The first archive contained 1,344 symbols matching `arel.(*Expr[` and
261 matching `core.(*StoreFor[`. The second contained neither.

For the SQLite shop, preventing inlining of the five generated row
operations reduced the Find archive to 1.741 MB and removed both groups
of symbols. The product input archive fell from 6.27 to 2.19 MB and the
controller from 11.75 to 7.71 MB. An alternative using a typed interface
for the write operations left the input at 2.58 MB and the controller at
8.06 MB. It also increased the domain archive from 199 to 216 MB.

Compact records emit `//go:noinline` on Create, Find, Update, Destroy and
Touch when present. The compiler keeps the store implementation inside
the records package. The default generator and the operations themselves
are unchanged. Inspect a generated shop with these commands.

```sh
for pkg in ./domain ./domain/product ./web/controllers/products; do
  archive=$(go list -export -f '{{.Export}}' "$pkg")
  wc -c "$archive"
  go tool nm "$archive" | grep -Fc 'arel.(*Expr['
  go tool nm "$archive" | grep -Fc 'core.(*StoreFor['
done
```

### Sharing form controls

With the same 40 routes, the next trial combined the generated call
boundaries in `8fb97f48` with a shared form binding implementation.
The controller still accepts a typed input. Each form compiles its field
and control descriptions once. These measurements precede the last change
in `7f12047e` to cache the permitted keys.

| Engine | Warm edits in seconds | Median | Peak warm RSS |
| --- | --- | ---: | ---: |
| SQLite | 2.648, 1.453, 1.476, 1.492, 1.496 | 1.492 s | 861.7 MB |
| PostgreSQL | 2.477, 1.435, 1.508, 1.431, 1.397 | 1.435 s | 853.4 MB |

The first timed change on each engine exceeded two seconds. The request
test also exceeded 500 MB on both engines. The separate database test
above has a smaller link step.

The six-field binding benchmark used the same test file on both revisions
through Go's `-overlay` flag. Allocations fell from 21 and 3040 bytes per
bind at `1ef56a2b` to 16 and 1568 bytes with the cached keys. Run the
current version with this command.

```sh
GOMAXPROCS=2 go test -run '^$' -bench '^BenchmarkRecordForm$' -benchtime=400ms -count=4 -benchmem ./web
```

### Five edits after caching form keys

At `ef475713`, both database tests passed every timed edit. These runs
used Go 1.27.5 on an Apple M5 Pro with two Go workers and the usual Go
flags. Two Linux soak tests shared up to five CPUs on this host. A
separate records package stayed cached while the test changed a bound
ID, rebuilt the caller and checked all 40 tables.

```sh
GOMAXPROCS=2 bin/bench-edit --compact --layout split --tables 40 --runs 5 --check
GOMAXPROCS=2 bin/bench-edit --compact --layout split --tables 40 --runs 5 --check --sqlite
```

| Database test | Warm-up | Warm edits in seconds | Median | Peak warm RSS |
| --- | ---: | --- | ---: | ---: |
| PostgreSQL | 9.770 s | 1.664, 1.584, 1.589, 1.597, 1.595 | 1.595 s | 437.9 MB |
| SQLite | 8.855 s | 1.368, 1.371, 1.341, 1.389, 1.406 | 1.371 s | 406.0 MB |

The [request benchmark](#a-request-in-a-forty-resource-shop) links all
40 controllers. Both first edits missed two seconds. Every later edit
finished in under 1.64 seconds. Both peaks still exceeded 500 MB.

| Request test | Warm edits in seconds | Median | Peak warm RSS |
| --- | --- | ---: | ---: |
| SQLite | 3.247, 1.639, 1.523, 1.618, 1.532 | 1.618 s | 867.5 MB |
| PostgreSQL | 3.145, 1.500, 1.498, 1.476, 1.569 | 1.500 s | 854.8 MB |

In a separate SQLite run a `go test -toolexec` wrapper measured each
tool with `wait4`. The linker peaked at 867.9 MB. Compiling the product
controller peaked at 131.6 MB and its input at 82.1 MB. The archives
listed by `go list -deps -export -test ./web` included 220 MB for the
40 controllers, 198 MB for records and 91 MB for inputs. Archive sizes
on disk do not measure how many pages the linker reads.

On this revision `GOMAXPROCS=2 GRAIL_BENCH_RUNS=3 bin/bench-compile chat`
took 2.838, 2.806 and 2.694 seconds and peaked at 961.8 MB. Compiling
the whole Campfire chat package produced 137,800 symbols in 65.5 MB.

### Diagnosing the shop rebuild

A diagnostic SQLite edit with Go's action graph enabled attributed
9.974 seconds to `web/controllers`, 2.038 to `domain/inputs` and 1.005
to linking. The records archive was cached. Isolating each controller
and input in its own package dropped the request median to 2.338
seconds but kept peak memory at 1284 MB. The compiled controller
archives totaled 475 MB and the inputs 256 MB.

The generated domain also affects the link. These individual compiler
runs used the same 40 SQLite shop tables, two workers and warm imports.
The rows marked as probes changed a disposable fixture to measure costs.

| Domain source | Compile | Archive | Lines of `go tool nm` |
| --- | ---: | ---: | ---: |
| Generated at `b0e09fd8` | 11.748 s | 266 MB | 573,809 |
| Probe without bulk writes, counters, touches and creation finders | 11.175 s | 256 MB | 556,041 |
| Probe replacing calendar dates with timestamps | 8.384 s | 192 MB | 385,773 |
| All methods and dates, with a shared date expression builder | 9.518 s | 199 MB | 404,167 |

The compact SQLite field now delegates calendar operations to one
`SQLiteDate[any]` and returns typed predicates and assignments. The full
`SQLiteDate[T]` API is unchanged. `TestBoundSQLiteFields` compares both
builders on both dialects, including a day that would change in UTC.

## Production compact records

The [compact generator](../../recordgen/README.md#choose-the-records-api)
in `527162da` ran five warm edits on each database. Each edit changed a
bound ID in the application package and ran `go test -count=1`. Each run
built 40 typed queries and exercised create, update, ordered read, find,
delete and missing-row lookup on **every table**. The test uses temporary
tables and rolls back the transaction. SQLite runs in memory. PostgreSQL
uses a local Unix socket. Checked SQL generation and migration time are
outside this edit loop.

| Engine | First compile and test | Five warm edits in seconds | Median | Peak warm RSS |
| --- | ---: | --- | ---: | ---: |
| PostgreSQL | 6.431 s, 1821 MB | 1.229, 1.210, 1.220, 1.254, 1.267 | 1.229 s | 373 MB |
| SQLite | 6.404 s, 1719 MB | 1.123, 1.119, 1.144, 1.141, 1.162 | 1.141 s | 331 MB |

Use Go 1.27.5 on darwin/arm64, default compiler settings, two workers
and a disposable database in `GRAIL_TEST_URL`. The measured host was
an Apple M5 Pro. `--check` requires the median below two seconds and
the largest observed process RSS below 500,000,000 bytes across all
timed runs. Memory is measured by `wait4`. It excludes the separate
database server and does not sum overlapping processes.

```sh
GOMAXPROCS=2 bin/bench-edit --compact --layout split --tables 40 --runs 5 --check
GOMAXPROCS=2 bin/bench-edit --compact --sqlite --layout split --tables 40 --runs 5 --check
```

**Package layout matters.** The application imports the generated
package, allowing Go to reuse that archive. The earlier full API took
20.205 s and 4258 MB in this layout even without the database writes.
Editing a package that also declares the generated records recompiles
those records. During development a 40-table same-package run on
PostgreSQL still took 7.784 and 8.025 s with a peak of 1773 MB.
Repeat with `--layout same` when changing the generated declarations.

In one intermediate build, exporting the full Arel select through bulk
options pushed edits to 3.748 s and 702 MB. Using an Arel scope there
brought the median to 1.297 s and the peak to 364 MB. Both versions
supported scoped inserts and upserts. The compact adapters share the
existing write policies, cursor walker and locking rules. Go still checks
row and value types at the call site.

### Cost of restoring operations

Adding a full `Query() arel.Select[*T]` method to every compact collection
cost 5.267 and 5.659 s per PostgreSQL edit at 720 MB. Removing it gave
3.397, 2.301 and 2.546 s at 380 MB in the same busy window. Both sets
exceeded the time budget. Using `arel.Query(scope)` keeps the larger
method set local to the caller that needs it.

The following runs on a quieter host added generated `UpdateCounters`,
`UpdateCountersWhere`, `Touch` and `TouchWhere` on top of the record state
checks in `66b538c5`. They use the same commands and CRUD workload above.
The generated methods are present in the build. The database-backed
recordgen tests exercise the extra operations separately.

| Engine | First compile and test | Five warm edits in seconds | Median | Peak warm RSS |
| --- | ---: | --- | ---: | ---: |
| PostgreSQL | 7.497 s, 2112 MB | 1.327, 1.374, 1.320, 1.367, 1.318 | 1.327 s | 394 MB |
| SQLite | 7.240 s, 1966 MB | 1.136, 1.141, 1.148, 1.153, 1.143 | 1.143 s | 354 MB |

`record.RelationOf(scope)` and `sqlite.RelationOf(scope)` let callers
use the advanced finders on one model. The first five edits with this
change ran alongside several test suites. PostgreSQL took 2.490 s median
and 401 MB peak. SQLite took 2.603 s and 364 MB. Both missed the time
budget. The one-minute load average was 26 during the SQLite run. The
fixture has no set-returning functions and does not call `RelationOf`.
The generated tests check those APIs separately.

With the concurrent race runs finished, another five edits passed on
both engines. This run also includes the generated `BuildInsert`,
`BuildUpsert`, `FindOrCreate` and `CreateOrFind` methods. The generated
tests exercise builders, creation defaults and conflict fallback inside
a real transaction on both engines. The benchmark still measures the
same CRUD workload.

| Engine | First compile and test | Five warm edits in seconds | Median | Peak warm RSS |
| --- | ---: | --- | ---: | ---: |
| PostgreSQL | 9.059 s, 2257 MB | 1.651, 1.518, 1.595, 1.625, 1.602 | 1.602 s | 420 MB |
| SQLite | 8.257 s, 2076 MB | 1.410, 1.370, 1.371, 1.412, 1.459 | 1.410 s | 410 MB |

### Runtime cost

The 100-row benchmark uses the same sort order, nullable data, schema
projection and snapshot capture in each pair. Three 300 ms runs per
adapter gave the following medians. Shared-host timings vary.

| Engine and mapping | Time per read | Bytes per read | Allocations |
| --- | ---: | ---: | ---: |
| PostgreSQL relation | 57.4 µs | 38405 | 723 |
| PostgreSQL collection | 49.5 µs | 31387 | 527 |
| SQLite relation | 37.4 µs | 37570 | 742 |
| SQLite collection | 34.6 µs | 33757 | 646 |

```sh
GOMAXPROCS=2 go test ./record -run '^TestCompactTable$' -bench '^BenchmarkCollectionRead$' -benchmem -benchtime=300ms -count=3
```

## Campfire

With compact records in accounts and chat, three fresh compilations of
the chat package took 2.173, 2.087 and 2.166 s. The compiler peaked at
805 MB. The 54.19 MB archive contained 115,750 symbols. This measure
includes the handwritten files and generated records in one package.
It excludes linking and test execution. The four views still have SQL
callers.

```sh
GOMAXPROCS=2 GRAIL_BENCH_RUNS=3 bin/bench-compile chat
```

### Earlier association experiment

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
associations and SQLite. It lives under testdata. The production
measurements above use the normal generator with the compact option.
