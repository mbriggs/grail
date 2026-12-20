# Build measurements

## Controller bindings

At `9cfa6064` a temporary 74-line Go AST reader selected declared
actions, emitted typed Page and Methods calls and checked conventional
templates. Overlays kept the comparison outside the public API. The
reader assumed a single file and conventional imports. It ignored an
extra helper and rejected missing methods, bad signatures and missing
templates. Filters still ran through BindActions.

Searches saved four handwritten lines, Bots two and Messages six for 29
generated lines (1,167 bytes). Shared forms, Save aliases, streams and
frame rendering remained explicit. Ten Campfire race tests passed,
including four Chromium cases. Once passed 15 search and bot tests.
An older shop still called the removed Forms helper. Measurements use a
fresh SQLite shop with Product name and inventory count.

| Shop variant | Controller lines saved | Generated lines / bytes | Web archive bytes | Binary bytes | Median edit s |
|---|---:|---:|---:|---:|---:|
| Scaffold | 0 | 0 | 15,048,432 | 30,646,530 | 1.473 |
| Generated methods | 11 | 20 / 724 | 15,054,634 | 30,646,578 | 1.296 |
| Mount adapter | 16 | 33 / 1,141 | 15,099,074 | 30,666,626 | 1.490 |

Go 1.27.5 arm64, three workers, five label edits through TestProducts
per variant. The mount trial also added two route helpers and mounted
the controller at three prefixes. Timings under concurrent verification
do not establish a speedup. The index made one SQLite call, malformed
IDs zero. Both used 221/74 allocations respectively with or without
generated methods (18,751–18,752 / 10,203 bytes). Resolving paths per
request added three allocations. Skipping expansion for literal paths
restored the counts (18,785 / 10,236 bytes).

The nested trial alternated two store IDs with a forged body field.
Fixing the parent to blue broke the red redirect. This checks links,
not tenant isolation. Removing Destroy from the directive changed fresh
output but the stale build still deleted the product. An explicit
route subset returned 405 and preserved the record. Widening the public
mount in TestResourceExposure failed all four write checks. See D125.

A second overlay paired the same generated methods with an executable
per-mount selection like `people.Only("Show")`. The stale shop rejected
DELETE and preserved the product. Eleven Campfire tests passed including
four Chromium cases. Removing the directives saved 15 handwritten lines
overall in Searches, Bots, Messages and routes. The selector added 32
framework lines. It checked missing names at startup, whereas Go checks
`web.Actions{Show: people.Show}` at compile time. The overlay reused
generated output. It did not implement discovery across Go files.

At `4da7b34b` a third overlay scanned conventional receiver methods
across files and inferred pages from result types. In the SQLite shop
it removed 17 lines from Products. The 23 generated lines included
the earlier mount adapter. CRUD passed under `-race` at the root,
under staff and under two store IDs. Keeping the generated Destroy
binding and omitting it at the mount returned 405 and preserved the
row. Mounting all handlers instead returned 303 and failed the test.

People and Messages saved six and nine lines respectively. The trial
still needed configuration, a panel layout, a shared edit page for
422 responses and seven extra view bindings. Adding the factories to
ApplicationController promoted both methods onto both controllers,
shadowing Viewer.People. Applying HTMLOnly to Messages broke delivery
and administration tests. The stream POST returned 406 before the
action ran and a PATCH lost its Turbo-Frame variation.

Moving the factories onto a separate value and passing HTMLOnly at
the People mount passed ten Campfire tests and the method-promotion
check under `-race`. One extra line in routes left 14 handwritten
lines saved for 29 generated lines. The overlay retained the existing
ID filters and used the existing shop path adapter. It did not measure
build cost or infer authorization, nested ownership or filter order.

At `125ed397` a fourth overlay kept controller construction at the
mount and generated a receiver method for binding. Matching existing
`web.Page` declarations by method preserved the login layout and edit
frame without configuration hooks. Scanning by template directory also
picked up the browser upgrade page owned by Access. Keep shared views
explicit. Messages still passed seven additional entries.

Discovering standard methods and exported response methods directly
on each receiver removed the separate action lists. Sessions, Messages
and Stockroom Products saved 6, 9 and 13 handwritten lines for 52
generated lines. Eleven runs of the compiled scanner plus gofmt took
median 12.5 ms for Campfire and 7.8 ms for Stockroom. These exclude
type checking and application builds. Both overlays passed 13 focused
race tests including Chromium login and message identity. Once passed
40 session and message tests (234 assertions).

With identical generated bindings, the external SQLite shop passed CRUD
and a restricted mount refused DELETE (405, row preserved). Replacing
the selection with all handlers failed the check (303). An exported
response helper also appeared in Custom, though no route exposed it.
Discovery alone cannot express Bots mapping Save to Create and Update
or RoomForms withholding Show and Update for direct rooms. Keep those
decisions in executable Go. The trial left forms, filters and paths
unchanged.

A 55-line reflective path filter saved six lines on a nested parent
and added three on a transfer token. Both versions of BenchmarkRouteFilter
used 12 allocations / 600 bytes on success and 18 / 1,323 on malformed
IDs. Neither queries the database. Build costs were unmeasured. A fresh
SQLite posts and comments app passed with either binder. Removing the
parent predicate returned 200 instead of 404 for a different post's
comment. Campfire caught four injected errors in retry order, profile
writes, query-supplied room IDs and body-supplied session tokens.

The fixed compiler checks on six workers measured chat at 6.583 s,
212,703,542 bytes and 397,980 symbols, scale at 72.192 s, 1,172,538,674
bytes and 2,304,369 symbols (five runs, scale range 56.694–126.944 s).
The chat benchmark now includes embedded invitation templates. Five
application runs on three workers measured Stockroom index medians of
541 and 1,914 µs (one query each), edit 150 µs, SQLite assignment
20.07 µs and save 21.20 µs.

### Typed action selection after the controller split

At `b046749a`, controller namespaces made conventional template paths
predictable. Rails discovers public methods in `AbstractController::Base`
and looks up templates in `ActionController::ImplicitRender`. The Go
overlay instead generated a closed set of named boolean fields and
bound only the actions selected by executable Go. For Profiles this
replaced the page, load and method table with one line.

```go
return profilesRoutes{Show: true, Update: true}.bind(c, web.HTMLOnly)
```

| Controller | Handwritten lines saved | Generated lines | Generated bytes |
| --- | ---: | ---: | ---: |
| Profiles | 2 | 23 | 583 |
| Bots | 7 | 38 | 938 |
| Emoji suggestions | 0 | 18 | 445 |
| Shop products | 11 | 39 | 1,051 |

The temporary scanner recognized only these signatures. It needed
specific rules for the private bot update method, ResetKey and the
layout-free emoji page. The shared bot form stayed explicit. Moving a
shop to `/staff/products` still required the collection in the route
file and the path assignment in the controller. Adding a conventional
action would require regeneration before selecting its field. With
`web.Methods` the handler and binding change in the same file.

Eighteen Campfire race tests passed, including four Chromium cases.
Authenticated SQLite CRUD passed under the nested prefix. Setting
`Destroy: false` with unchanged generated output returned 405 and
preserved the product. Restoring true failed the test with 303.
Misspelling the field and dropping the ID argument failed compilation.
The shop used the current scaffold’s `LoadViews` in both variants.

Go 1.27.5 arm64 controller archives grew from 31,425,426 to 31,438,848
bytes. Both variants allocated 315 times for the index and 161 for a
malformed ID over 30 runs per case. No framework, query or request
handler code changed. Build time, allocated bytes and statement counts
were unmeasured. Keep the editable scaffold and explicit bindings.

## Parallel application builds

Go 1.27.3 darwin/arm64 on 18 cores, GOMAXPROCS=6, `go build -trimpath`
through link. Campfire uses its real chat package. The PostgreSQL roster
has three tables plus 37 or 97 empty tables and one view. Each extra
table has a primary key, name, timestamp, seven integer or text fields
selected by index bits and a parent FK. Put users in slot ten, after
rooms, memberships and eight extras. Connect each chain to rooms or
users. In the split layouts each package owns ten tables. The first
also owns the view. Import every package. The same main queries memberships
and batches users in two statements, then reads the view in one. All
builds returned the same three ordered rows. SQL and EXPLAIN JSON matched
between variants per layout. The tiny result leaves
database throughput unmeasured.

The smaller variant moves eight Number arithmetic methods to typed
functions and routes the two column window shortcuts through Expr.
For example `score.Add(1)` becomes `arel.Add(score, 1)`. Generated
files, application lines and database statements stayed the same.
The overlay removes six framework lines and rewrites the arithmetic
calls in tests. Arel and recordgen tests passed including negative builds.
Compose, compose and build, and grouped writes stayed at 22/648, 34/1552
and 37/2664 allocations/bytes in BenchmarkQuery. Failure allocations
were unmeasured.

The first build invalidates each measured domain package once with dependencies
available. Then warm once and alternate the order of five pairs. Change
one private function in chat or the package owning users. Sample the
build process group every 80 ms plus ps overhead. RSS can miss brief peaks
and count shared pages twice. Each pair of GB figures gives peak single
compiler and peak summed process group RSS. MB and GB are decimal.
Archives sum domain packages. Linked size includes the application.
The host was shared, with initial one-minute load 43.14. Use ranges for
variation and treat single cold observations as descriptive.

| Layout | Methods | Cold s | Cold GB | Edit median s (range) | Edit GB | Edit whole GB range | Archives MB | Linked MB |
| --- | --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| 40 single | Current | 22.29 | 6.35 / 6.36 | 18.89 (17.43–19.61) | 6.81 / 6.83 | 6.65–6.86 | 514.2 | 27.2 |
| 40 single | Smaller | 22.49 | 6.05 / 6.07 | 19.60 (16.84–20.42) | 6.71 / 6.73 | 6.44–7.12 | 509.3 | 27.1 |
| 40 split | Current | 7.46 | 1.79 / 7.15 | 4.91 (4.90–4.98) | 1.76 / 1.80 | 1.78–1.83 | 517.7 | 25.9 |
| 40 split | Smaller | 7.38 | 1.79 / 7.02 | 4.88 (4.80–4.90) | 1.73 / 1.77 | 1.75–1.85 | 512.4 | 25.8 |
| Chat | Current | 12.06 | 2.70 / 2.75 | 12.02 (11.80–12.11) | 2.72 / 2.76 | 2.71–2.86 | 212.6 | 55.1 |
| Chat | Smaller | 11.82 | 2.67 / 2.72 | 11.98 (11.85–12.03) | 2.70 / 2.75 | 2.72–2.83 | 210.7 | 54.7 |
| 100 split | Current | 15.78 | 1.83 / 10.52 | 5.15 (5.13–5.22) | 1.77 / 1.81 | 1.80–1.83 | 1288.1 | 42.7 |
| 100 split | Smaller | 16.62 | 1.87 / 10.48 | 5.08 (5.06–5.18) | 1.73 / 1.77 | 1.72–1.83 | 1274.7 | 42.6 |
| 100 single | Current | 80.57 | 11.89 / 11.90 | 59.69 (55.97–90.32) | 12.26 / 12.28 | 11.30–13.41 | 1266.5 | 47.2 |
| 100 single | Smaller | 63.79 | 11.92 / 11.94 | 65.14 (57.38–78.17) | 12.59 / 12.61 | 11.64–13.44 | 1254.3 | 47.1 |

Keep the methods. On 40 tables, median warm time rose 3.8% and summed
RSS fell 1.5%, inside the ranges. The trial required a gain of 10%
outside variation and no regression over 5% on any layout. The single
100-table median time also rose 9.1%. These cutoffs apply only to this
trial. Timing pairs alternate within layouts. Host load changed between
layouts, so use the [earlier domain tests](../archive/record.md#connected-roster-at-scale)
as a separate check. Splitting reuses unchanged archives on edits. The
parallel cold peak remains substantial. A cohesive large domain remains
expensive even with the smaller API.

## Campfire domain packages

The shop can keep one records package. Campfire uses the same generator
with [two owners](../../examples/campfire/grail.json) under D100. Chat imports
accounts. Push targeting and webhook delivery stay with chat because
they need message rendering, membership and revocation checks. Accounts
owns the lifetime of credentials and devices. Registration still grants
rooms in the transaction that creates the user.

Go 1.27.5 arm64, compared to the 25-table domain at `a62e0bba`.
The linked build also includes the embedded menu fix at `11c38024`.

| Measure | Domain | Accounts and chat |
|---|---:|---:|
| Generated lines / bytes | 5,114 / 216,064 | 4,958 / 206,811 |
| Largest archive bytes | 341,464,610 | 208,100,658 |
| Combined archive bytes | 341,464,610 | 365,330,660 |
| Linked bytes | 93,255,810 | 90,547,586 |
| Dependencies including roots | 336 | 337 |
| Short Go doc lines | 191 | 109 + 99 |

The first split produced 427,283,518 archive bytes. Keeping device
and role checks in accounts and returning a typed active-user query
and key for the membership join reduced duplicate instantiations.
Accept the remaining 7% combined increase for independent ownership.
The split added 105 handwritten Go lines, 22 configuration lines and
111 Go test lines. Framework code stayed unchanged. Rebuild time,
compiler memory and runtime allocations were unmeasured.

`TestMemberAccountStatus` requires one statement before, during and
after a ban. Removing the status filter or joining on room ID instead
of user ID each admitted a banned member and failed the test. Omitting
the first room grant broke the registration rollback regression.

## Campfire cutover

At `2bd8d0a0` the PostgreSQL prototype and SQLite port have different
scope. For example, imports and Open Graph account for 1,388 lines in
the port. Compare the cost of working on each application. These totals
cannot isolate a driver change or establish feature parity.

| Measure | PostgreSQL prototype | SQLite port |
| --- | ---: | ---: |
| Handwritten production Go lines | 6,423 | 12,864 |
| Of those, web package | 3,513 | 4,318 |
| Generated record lines | 2,983 | 5,150 |
| Other generated Go lines | 6 | 57 |
| Chat compile median s (range) | 7.85 (7.35–8.58) | 9.72 (8.73–10.81) |
| Chat archive MB / symbols | 213.43 / 397,896 | 228.10 / 440,984 |
| Root executable MB / packages | 57.28 / 335 | 94.98 / 390 |
| Warm edit through link median s (range) | 16.26 (15.80–20.92) | 16.73 (16.29–17.72) |
| Peak process group RSS range GB | 2.56–2.75 | 2.99–3.03 |

At `7ede6acc` the port had 13,044 handwritten lines including the new
186-line demo command, 4,314 in web and the same generated totals.
Neither chat package changed. The demo builds separately. The timing
and binary sizes above describe the original measurement at `2bd8d0a0`.

Count tracked Go lines outside tests and testdata, including separate
commands. The root executable excludes the port’s standalone worker.
Use Go 1.27.5 on darwin/arm64 with `GOMAXPROCS=3`. Run
`GRAIL_BENCH_RUNS=3 bin/bench-compile chat` for each chat package. For the
prototype, pass the compiler an `-embedcfg` built from the invitation
templates in `go list -json`. The compiler reads warm
dependencies, including the port’s separate accounts archive.

Warm each application root with `go build -p=3 -o "$out" .`. Alternate
the order of three build pairs. Use `-overlay` to add a revision comment after
`package chat` to avoid cached builds from earlier trials. Insert four, five and
six blank lines before the first function in chat’s `message.go`
(prototype) or `messages.go` (port). This measures a source edit with
unchanged signatures. Sample summed process group RSS every 80 ms plus
`ps` overhead. Shared pages can count twice and short peaks can be missed.
Units are decimal. The port’s chat archive was 7% larger. The median
edit took 0.47 seconds longer, within the variation between runs. Tests
ran concurrently. Account edits and cold builds remain unmeasured.

For 1, 20, 40 and 41 boosted messages, TestTimelineQueries traced nine
PostgreSQL calls per room visit. [TestRoomQueries](../../examples/campfire/web/history_test.go)
counted seven SQLite statements including BEGIN and COMMIT. Both held
on repeat visits. The [Rails probe](../../examples/campfire/testdata/grail_room_queries_test.rb)
at `8a58768a38d3` counted 24, 61, 101 and 101 uncached SQL events on
first reads and 0, 0, 93 and 93 on repeats. For posts 2–82 around
post 42, Rails counted 193 then 186 and SQLite counted seven both times.
After deletion both showed posts 44–83. Rails counted 102 then 94 and
SQLite counted eight both times. Rails and SQLite rendered
distinct custom emoji on posts and boosts. The prototype used plain
boosts. These counters test how reads grow with page size. They measure
neither latency nor equivalent database work.

### SQLite list arguments

Rails' `PredicateBuilder::ArrayHandler` and Arel's `HomogeneousIn` expand
ordinary lists into binds. Campfire also joins ordered IDs and nested
room-to-mention maps through `json_each`. [sqlite.JSON](../../record/sqlite/README.md#reading-custom-sql)
keeps one placeholder and the same statement counts. It snapshots the
argument once, including when granting and revoking room memberships
reuse it. TestLargeRoomMembership granted 65,536 memberships and reduced
them to two from a duplicate-heavy list. Substituting `[]` on encoding
failure broke TestJSONArgument's exclusion check. An external module ran
the guide's room count with nil and repeated IDs.

Against `04733ee0` this adds one optional function, 26 framework lines
and 86 test and benchmark lines. It removes 42 handwritten lines in
Campfire and four in Inventory's gallery. Generated code stays unchanged.
With Go 1.27.5 on darwin/arm64 the chat archive shrank by 872 bytes,
Inventory grew by 1,244 bytes and Campfire's binary grew by 16,720 bytes
to 94,277,570. Concurrent builds precluded a timing comparison.
BenchmarkJSONArgument measured 26 allocations manually and 27 with the
helper for four IDs. Invalid UTF-8 cost 6 versus 17 allocations because
`database/sql` wraps the binding error.

## Application and tool dependencies

For the same checkout and toolchain, build the first onboarding shops
and CLI separately. Count packages with `go list -deps`. Use
`go tool nm -size` on each executable and sum symbol sizes whose names
contain the pgx/v5 path. This is a reachability indicator. Shared code,
metadata and linker effects prevent attributing exact savings by symbol.

| Target | Packages | pgx | modernc.org/sqlite | Linked MB | pgx symbols MB |
| --- | ---: | ---: | ---: | ---: | ---: |
| CLI | 347 | 12 | 3 | 26.52 | 1.34 |
| PostgreSQL web | 292 | 12 | 0 | 25.03 | 1.56 |
| PostgreSQL worker | 266 | 12 | 0 | 22.91 | 1.56 |
| SQLite web | 331 | 12 | 3 | 30.56 | 1.33 |
| SQLite worker | 305 | 12 | 3 | 28.48 | 1.33 |

A diagnostic overlay hardwired Runner.Check to sqliteStatus. The SQLite
web and worker executables fell to 25.64 and 22.62 MB with 0.11 MB of
pgx symbols each. The overlay breaks PostgreSQL and leaves the compile
graph intact. It isolates the startup branch for a future experiment.
