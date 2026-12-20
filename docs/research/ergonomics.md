# Grail ergonomics scorecard

Use the same checkout, Go version and machine for before and after measurements.
Keep Stockroom, Campfire and the Guides in the test set. Record missing evidence
as open. A passing generator test alone cannot establish developer productivity.

| Goal | Evidence so far | Remaining check |
| --- | --- | --- |
| 40-table warm edit and test below 2 s and 500 MB | [All ten edits passed](query-builds.md#five-edits-after-caching-form-keys) with compact records in a separate package. PostgreSQL measured 1.595 s median and 438 MB peak. SQLite measured 1.371 s and 406 MB. Each edit changed a bound value and exercised all 40 tables. | The [40-resource HTTP test](query-builds.md#a-request-in-a-forty-resource-shop) fell from 14.661 s to 1.500 s on PostgreSQL and 14.684 s to 1.618 s on SQLite. Both first edits exceeded 3 s and peak RSS was 855–868 MB. Recompiling all of Campfire chat took 2.806 s and 962 MB. |
| Automatic reload | All four fresh shops recovered from a bad template at startup and kept serving during later broken template, SQL and Go edits. HTTP checks saw all three repairs, including a SQL-only save. A POST before the first valid template returned 503 without invoking the action. SQL regeneration also checks referenced Go fields, including a swap of two same-type `db` tags. | `TestDevelopmentReload` repairs invalid SQL and Go before the first launch, then checks a rejected edit and a graceful restart with a worker. A child process failure still stops the pair. Windows cross-compiles, but termination and restart need a Windows runtime test. |
| Add a column in at most three files, controller under 75 lines | [48 formatted controllers](../../cmd/grail/controller_size_test.go) measured 53–58 lines on both engines, including locking, unique fields and up to 12 parents. Adding stock, an exact decimal and a UUID changed only the migration, domain input and detail page. | The three-file count covers scalar fields. Adding a required parent also needs a valid ID in the request test. Both engines rejected reassignment to two missing parents without changing the stored IDs or version. |
| Nested location form under 60 lines | The dynamic pack and barcode form takes 59 nonblank Go lines including validation and parent wiring. Both database adapters enforce owner and version on Sync. | Browser edits and three Rails comparisons passed. The fixed warehouse slots have separate concurrency rules. |
| No unchecked application SQL in Campfire | 119 checked statements across accounts (40), chat (68), demo (7) and database maintenance (4). All four views have SQL callers. Startup repair replays the embedded trigger migration. Settings use a named struct plus a separate user ID. | The race suite passed for compact records. Browser tests for the subsequent settings change passed in Chromium. Keep checking for new inline SQL. |
| No defensive controller guards | The 12 checks at `e784e78a` are now zero. [Client error handling](../../web/README.md#client-errors) covers Stockroom JSON, Campfire bot access, profile edits and permission checks. A message card can display an unreadable-text placeholder without suppressing an error. | Keep checking wrapped validation text, joined failures and failed rollbacks. `TestErrorStatus` compares classification with the actual response from `web.Failure`. |
| Consistent adapters, transactions, logging and JSON | [Both job adapters](#job-registration) now check handlers and callbacks at registration. [Driver checks and logging](#drivers-and-logging) cover SQLite application imports, migration progress and command failures. Both transaction adapters expose the same rollback error. | Adapter names still vary in mailbox and delivery capture. Stored JSON intentionally preserves existing bytes. |
| Advanced workflows | Campfire exercises attachments and jobs. Stockroom exercises [mail previews](#mail-previews) and inbound mail. The ticket handler uses public MIME.Walk for transactional attachment storage. Both password workers submit and register jobs with the same two calls. | Cache batch loading passed on PostgreSQL, SQLite and the in-memory SQLite adapter. [Photo storage](#photo-storage) fell from 831 to 600 lines of Go. The [gallery editor](#gallery-editor) fell from 684 to 422 lines of Go. See [job registration](#job-registration). |
| First working extension in under five minutes | [Cold application caches](#first-application) took 53.33–84.10 s on SQLite and 46.15–87.33 s on PostgreSQL, including an extension and error recovery. The Guides ranking report in `967b1441` bound a struct and scalar on both engines and caught a deliberately changed count. | The scripted exercise excludes human typing, public internet downloads and database provisioning. |
| Independent review at least 9/10 | The external reviewer rated the working tree 7.5–8/10 before nullable fields and adapter changes. | Reassess after production build speed and application wiring improve. |

## First application

Run [the onboarding benchmark](../../bin/bench-onboarding) from a checkout
with Grail's Go dependencies already downloaded. Supply a disposable
PostgreSQL database through `GRAIL_TEST_URL`.

```sh
GOMAXPROCS=2 bin/bench-onboarding
```

At `2c522267`, Go 1.27.5 on darwin/arm64 produced the following cumulative
times. Each application started with independent empty Go module and build
caches. The source was the local Grail checkout. The local Go download
cache served as the module proxy. Preparing the test runner, installing Go
and starting PostgreSQL are outside the timed section.

| Engine | Generate and migrate | Add stock and pass request tests | Serve and recover from edits |
| --- | ---: | ---: | ---: |
| SQLite, first run | 23.77 s | 42.81 s | 53.33 s |
| PostgreSQL, first run | 22.86 s | 35.72 s | 46.15 s |
| SQLite, repeat | 36.92 s | 65.43 s | 84.10 s |
| PostgreSQL, repeat | 44.19 s | 69.23 s | 87.33 s |

The [exercise](../../cmd/grail/edit_loop_test.go) creates an external shop,
scaffolds products and extends the database, input struct and detail page.
It starts the server, submits broken template, SQL and Go edits, checks the
diagnostic and the last working page, and verifies each repair over HTTP.
A previous run with warm caches took 19.27 s on SQLite and 18.26 s on
PostgreSQL. A first-time developer's reading and typing time is unmeasured.

### Compact shop

`grail new --compact` puts the product input in `domain/product`
and its controller in `web/controllers/products`. Each resource has
separate packages. Generated records and checked queries stay in
`domain`. Compact records omit generated associations and preloads.
The default package layout is unchanged.

The 40-resource HTTP benchmark checks a validation edit in one package.
The request test still links the entire application. In a separate SQLite
run, the linker peaked at 868 MB while compiling the changed controller
took 132 MB. [See the individual measurements](query-builds.md#five-edits-after-caching-form-keys).

On warm caches the compact exercise completed in 15.56 s on SQLite and
16.75 s on PostgreSQL. In addition to the three-file extension and
broken-edit recovery, each app rendered a product-specific layout,
added a locked review with a reference, an offer with unique decimal
and UUID fields, and authentication. Both shops passed `grail lint`
and their generated test suites.

```sh
GOMAXPROCS=2 go test -p 1 -tags=editloop -count=1 ./cmd/grail -run '^TestShopEditLoop$/^(sqlite|postgres)-compact$' -v
```

### Installing authentication

At `f528066f` both compact shops ran the following sequence after extending
Product, exercising the reload loop and adding Review and Offer.

```sh
bin/grail g authentication
bin/grail db:prepare
bin/grail db:generate --check
go mod tidy -diff
go test -count=1 ./...
```

The generator installs missing job and delivery migrations and runs
`go mod tidy` before it publishes the sign-in filter and routes. The
`-diff` check fails if another module edit would be needed. From shop
creation through the last test the scripted run took 29.15 seconds on
SQLite and 28.47 seconds on PostgreSQL with warm caches.
`TestAuthenticationPublication` also forces a module error on a fresh
project and one with jobs installed. Both keep their previous routes
and job migrations and succeed on retry.

## Exact fields on both engines

`TestNewApp` generates a locked Charge resource with two unique indexes.
The generated request tests round-trip `9007199254740993.01234567890123456789`
and compare the edit controls with `webtest.AssertValue`. A malformed UUID
survives redisplay, uppercase UUIDs normalize to lowercase and `1.20`
conflicts with `1.2`. PostgreSQL uses native types. SQLite scaffolds
preserve precision with canonical text, which sorts lexically. See the
[generator instructions](../../cmd/grail/README.md).

## Nested form count

Count the two levels of dynamic controls, labels, limits, validation,
binding and error aggregation in [packs](../../examples/sqlite/packs.go)
and [barcodes](../../examples/sqlite/barcodes.go). Include the page field
and the three-line binding call in `locations.go`. Exclude package and
import declarations, empty lines and `savePacks` (30 lines of database
writes). The two complete files are 121 physical lines, down from 186.

```sh
awk '/^package /,/^\)/{next} /^func .*savePacks\(/,/^}/{next} NF{n++} END{print n}' examples/sqlite/{packs,barcodes}.go
rg 'Packs +\[\]packRow|if err := page.bindPacks' examples/sqlite/locations.go -A2
GOMAXPROCS=2 go test -p 1 ./examples/sqlite -run '^$' -bench '^BenchmarkPackBinding$' -benchmem
```

The first command gives 55 lines. The parent adds four. For 32 new packs
with eight barcodes each, allocations fell from 796 KB to 593 KB per bind
on darwin/arm64. Single runs took 510 µs and 550 µs on a shared host.

## Photo storage

The [SQLite photo example](../../examples/sqlite/photos.go) uses a common
`storage.Store` for disk and bucket originals. `Disk.Variant` handles
bounded preview generation and competing publishers. `Bucket` handles
conditional writes, checksums, private downloads and paginated inventory.
`Bucket.Copy` also verifies the winning upload after a conflicting PUT
(`47967e1e`).
The application owns the signing transport, grants, decoder budget,
transactional reference checks and post-download authorization.

Count the same five files before and after the extraction. These include
the application-specific policies as well as the storage calls. The
[seven photo queries](../../examples/sqlite/inventory/queries.sql) shared
with the editor occupy another 49 lines of SQL. They replace 33 lines in
`inventory/photos.go` and inline queries in the counted files. Generated
functions are excluded from both counts.

```sh
for f in examples/sqlite/{photos,original,publication,mirror,gallery_bucket}.go; do git show c182f65e:$f; done | wc -l
wc -l examples/sqlite/{photos,original,publication,mirror,gallery_bucket}.go
wc -l examples/sqlite/inventory/queries.sql
GOMAXPROCS=2 go test -race -p 1 -count=1 ./storage ./examples/sqlite -run '^(Test(Disk.*|Variant.*|Bucket.*|UploadHeaders|.*Photo.*|.*Original.*|.*Gallery.*)|FuzzDirectUpload)$' -v
```

The bucket tests use HTTP fixtures. They check lost replies, stale object
versions, byte ranges, corrupt payloads and repeated page tokens. A real
provider's signing configuration needs its own integration test. For the
browser and Rails comparisons, set `GRAIL_RAILS_ROOT` and install Trix
next to the package selected by `GRAIL_PLAYWRIGHT`.

## Gallery editor

[Gallery](../../richtext/README.md#trix-photo-galleries) canonicalizes
Trix markup and emits fresh previews after authorization. The SQLite
example still owns the grants, access checks, transaction, form and upload
handlers. At `1208a25e`, `Gallery.Verify` checks each distinct token and
`VerifiedGallery.References` supplies photo IDs in first-appearance order for
an authorized lookup. Repeated placements retain their own captions.
The example uses 154 lines for the gallery, 104 for its form and 164 for
uploads. Compare the same three files including those policies.

```sh
for f in examples/sqlite/gallery{,_form,_upload}.go; do git show 9ffb0af3:$f; done | wc -l
wc -l examples/sqlite/gallery{,_form,_upload}.go
GOMAXPROCS=2 go test -race -p 1 -count=1 ./richtext ./examples/sqlite -run '^Test.*Gallery.*$' -v
```

The browser tests reopen a real Trix document and exercise uploads to disk
and a private HTTP fixture. The Rails comparison covers figure rendering.
The library tests cover duplicate references, revocation, untrusted editor
previews, malformed attributes and the size limits.

## Mail previews

Custom headers in `cdbbe5f1` round-trip through both job databases.
Stockroom sends a per-subscription mail link for unsubscribing. Reversing
the migration with stored headers failed on each engine and left the
messages intact. Older captures without headers survived a downgrade
and upgrade.

At `e784e78a` the Stockroom preview test opened the unsubscribe header,
broke the plain-text template, observed a diagnostic and read the repaired
message from the same process. Campfire rendered all three account
messages. Chromium checked that the header view excluded the Bcc address,
attachment filename and HTML body. The two Guide shops exercise header
links and live template repairs in `5f6dfd3d`. The example commands also
encode all four messages from disk in process as of `9cf0b8f9`.
Run the following with the database
and browser fixtures used by the verification suite.

```sh
go test -race -p 1 -count=1 ./mailer/... ./examples/{store,campfire}/cmd/mailers ./examples/campfire/accounts -run '^Test(.*Preview.*|MessageHeaders|DeliveryHeaderMigration|SQLiteDeliveryMigration|SQLiteCapture)$'
```

## Job registration

The generated password mailers use `resets.Submit(ctx, db, payload)`
and `resets.Handle(send).Poll(db)` on both engines. Campfire's mail worker
selects two handlers in one priority-ordered claim. The SQLite inbox uses
`HandleTx` so the reply and receipt commit alongside the acknowledgement.
The two `TestQueueRegistration` tests check invalid configurations,
rollback of a standalone submission inside a transaction, scheduling and
priority via `SubmitWith`, and a second job enqueued by a transactional
handler. Campfire validates setup for
cleanup, moderation, media, webhooks, imports and push delivery before
starting the worker. Cleanup and moderation rotate with cable maintenance.
Media, webhooks and imports still run as separate serial processes.

```sh
GOMAXPROCS=2 go test -race -p 1 -count=1 ./job ./job/sqlite -run '^Test(QueueRegistration|SelectedClaims)$' -v
GOMAXPROCS=2 go test -race -tags grail_sqlite -p 1 -count=1 ./examples/campfire/cmd/worker ./examples/campfire/web ./examples/sqlite -run '^Test(WorkerCheck|ModerationRecovery|LabelReport)$' -v
```

Both release shops passed `TestReleasedShop` with checked handlers.
A short Campfire soak (`GRAIL_SOAK=7s go test -tags=soak -count=1
-run '^TestSoak$' ./examples/campfire/web`) completed 78 jobs, 78
connections and one forced worker termination. The worker reclaimed
the abandoned job and checked each published message position against
the job sequence.

Invalid registrations return an error and no runnable poller. SQLite
requires a `*sqlite.Tx` for `Enqueue`, `EnqueueWith` and `EnqueueAt`, just
as PostgreSQL requires a `pgx.Tx`. Both engines accept `Submit` and
`SubmitWith` on a queue or a producer with hooks. Both registration tests
pin the type of `Enqueue` and verify that an outer rollback removes both
the directly enqueued job and the job submitted through a savepoint.

Stockroom and the SQLite inventory use `queue.WithEnqueueHook(hook)`
for typed producers (`b3ed9ad0`). Register a recurring job with
`producer.Scheduled()` or a batch notification with
`ForCallbacks(producer)`. At `d928e1d0`, `BatchCallbacks` began returning
`(Poll, error)` on both engines. A missing database, invalid queue or
duplicate producer fails at registration. A callback discovered later
in stored data can still fail at poll time and be retried.

The SQLite label benchmark covers a standalone insert, a claim and a
transactional handler. Three half-second samples on the same shared
darwin/arm64 host measured 0.727 ms median and 177 allocations per job
with an implicit insert transaction at `4b37e22e`. Using `Submit` measured
0.693 ms and 207 allocations. The timing ranges overlap. Opening a managed
transaction for a standalone submission costs 30 extra allocations here.

```sh
GOMAXPROCS=2 go test -p 1 -count=3 -run '^$' -benchtime=500ms -benchmem -bench '^BenchmarkLabelTransaction$/^typed$' ./examples/sqlite
```

## Drivers and logging

At `3234dc84` the import checks passed for ordinary builds and
`-tags=grail_sqlite`. The tagged Campfire and SQLite applications built
without pgx. Both engines use JSON v2. Cache entries, queued arguments
and signed values use a single stored format. `TestStoredJSON` checks
byte-for-byte compatibility with existing data, including duration,
nil slice and map values. Public HTTP and WebSocket JSON use v2 defaults.

Campfire, Stockroom and the Guides use `slog` for command failures.
`grail server --debug-errors` includes error messages and database codes
in private development. A migration runner logs each commit at debug level with
`slog.Default()` or its own logger. The CLI selects a plain progress
stream so it can report a write failure after a commit. On both engines
`db:migrate --quiet` from `web/` produced no output and `db:rollback`
printed a single line. At `6a96ca88`, all 57 migration tests passed
under the race detector and all five deliberate regressions were caught.

A layout change exposed PostgreSQL row decoders that relied on the order
of Go struct fields. `TestRecurringClaims` and
`TestBatchIndependentAcknowledgements` failed on the old scans and
passed after `18e3b549` bound fields explicitly. The same fix restored
Stockroom's inventory schedule and schema round trip. Lint checks for
this pattern in `555e2a38`. A Campfire startup failure also runs under
the leak check. Omitting cleanup on the error path left a SQLite
checkpointer running and failed `TestServerLifecycle`.

```sh
go test -p 1 -count=1 ./tools/testlog ./internal/wirejson
go test -p 1 -race -parallel 1 -count=1 ./migrate ./job ./job/sqlite ./examples/store ./examples/campfire -run '^Test(.*Migration.*|QueueRegistration|.*Callback.*|RecurringClaims|BatchIndependentAcknowledgements|RecurringInventory|SchemaSnapshotRoundTrip|ServerLifecycle)$'
go test -p 1 -tags=grail_sqlite -count=1 ./migrate
go build -p 1 -tags=grail_sqlite ./cache ./job/sqlite ./cable ./examples/campfire/... ./examples/sqlite
```

## SQLite delivery

Campfire attaches a [local hub](../../cable/README.md) to HTTP and socket
requests. SQLite notifies subscribers after the outer commit. Another
worker still reaches them through polls. The test below waits for an
empty read and publishes in a new transaction. The encrypted delivery
test sets a one-hour poll interval to catch a missing notification.

```sh
GOMAXPROCS=2 go test -p 1 -run '^TestSQLite(Hub|LocalDelivery)$' -bench '^BenchmarkSQLiteDelivery$' -benchtime=11x -count=3 ./cable
```

On the Apple M5 Pro the three runs took 101.99, 101.79 and 101.60 ms per
iteration with polling. With the hub they took 0.220, 0.178 and 0.187 ms.
This measures a local subscriber, including its first read and the write.
It excludes the WebSocket and browser. Campfire's browser checks for
room resubscription and presence also passed under the race detector.

The [idle sweep benchmark](../../cable/sqlite_sweep_test.go) starts
1,000 distinct topics at their committed positions. It compares
reading pages of 64 cursors with checking topic positions first.

```sh
GOMAXPROCS=2 go test -p 1 -count=3 -run '^TestSharedIdleQueries$' -bench '^BenchmarkSQLiteSweep$' -benchmem -benchtime=400ms ./cable
```

| Idle sweep | Statements | Median | Allocations |
| --- | ---: | ---: | ---: |
| Read payload pages | 16 | 2.364 ms | 5,797 |
| Check positions first | 1 | 0.387 ms | 41 |

With 1,000 concurrent `Next` calls and the default 100 ms interval,
three 3-second samples on `f5d884ab` each counted 448 statements.
The same samples with position checks each counted 29. The reader
used a separate `testdb.SQLiteQueries` pool. Clear its counter after
the first reads settle, then read the count once at the end. The
counter resets on each call. A busy sweep with 65 changed topics now
takes one position check and two payload reads.

[Socket reporting](../../actioncable/README.md#reporting-failures) inherits
Campfire's request logger. [TestSocketReports](../../actioncable/report_test.go)
checks that a failed stream still reports when another producer revokes
access, that repeated actions have separate scopes and that a wrapped error
already reported during authentication reaches a subscriber once.

## Outbound requests

Both [link previews](../../examples/campfire/opengraph/fetch.go) and
[file imports](../../examples/campfire/imports/download.go) use the
[bounded public client](../../publichttp/README.md). Each selects its
own size, timeout and redirect policy. Fixtures check stream bounds,
cancellation, credentials, port checks and redirect handling.

```sh
GOMAXPROCS=2 go test -race -p 1 -count=1 ./publichttp ./examples/campfire/opengraph ./examples/campfire/imports -run '^Test(Preview.*|RedirectTargets|Download|DroppedDownload|Client.*|PinnedRedirect|Destinations|TricklingResponse|StalledResponse|AddressPolicy|.*Lookup.*|ResolveCanceledReply|TimedConn.*)$'
```

## Repeatable checks

After the browser stack change, the generated-shop suite passed on both
engines with the embedded-migration check from `6d6183de`. It exercises
authentication, portrait uploads, worker startup and a pending migration
compiled into the app. Stockroom's restock trace now checks that nested
middleware, SQL and job retries share a single server-issued request ID.
The SQLite [shelf exercise](../../examples/guides/web/content/migrations.md)
also covers assigning and clearing a nullable field in a browser.

Run from the repository root with a disposable PostgreSQL test database
configured in `GRAIL_TEST_URL`. For browser tests set `GRAIL_PLAYWRIGHT`
to the installed Playwright package path and `GRAIL_BROWSER_CHANNEL` to
`chromium`. Run compiler measurements separately on an idle machine.

```sh
go test -tags=editloop -p 1 -count=1 -timeout 12m ./cmd/grail -run '^TestShopEditLoop$' -v
go test -p 1 ./web -run 'Test(NullableRecordForm|NamedMemberMiddleware|App|NestedRequestIDs)$'
go test -p 1 ./cmd/grail -run 'Test(NestedApplicationCommands|SQLiteFlagPosition|ControllerSize|ScaffoldColumnEdits)$' -v
go test -p 1 ./model ./web -run '^Test(References|FormPageAccess|FormSaveFailure)$'
go test -p 1 ./cache ./cache/memory -run 'Test(FetchBatch.*|PrivateConnections)$'
go build -tags=grail_sqlite ./cache ./cache/memory
go test -p 1 -parallel 1 -count=1 -timeout 15m ./cmd/grail -run 'Test(NewApp|ControllerSize|ScaffoldColumnEdits|AppSessionBinding|Authentication.*)$' -v
go test -race -p 1 ./internal/formvalue ./model ./params ./web ./web/webtest -run '^Test(TextCodec|CanonicalText|FormattedFields|FormattedRecord|ExampleValues|AssertValue)$'
go test -p 1 ./params ./web ./record/core ./record ./examples/sqlite -run 'Test(Indexed.*|TextValues|Child.*|OwnedMessage|SyncMissingChild|SparseLocations|LocationFileCollisions|LocationEdits|PackScopes|DiscardedPackLimit|PackEdits|PackLimit|BarcodeEdits|BarcodeLimit|SubmittedErrors)$|^FuzzPackScopes$'
# Set GRAIL_RAILS_ROOT and GRAIL_PLAYWRIGHT to the Rails checkout and Playwright module.
go test -p 1 ./examples/sqlite -run 'Test(BrowserLocations|RailsLocations|RailsIndexedErrors|RailsPacks)$' -v
go test -p 1 ./cmd/grail -run 'Test(DevelopmentReload|ServerQueryRefresh|SQLiteQueryGeneration|PostgresQueryGeneration|Scaffold)$'
go test -p 1 ./mailbox ./mailer -run '^(Test(MIME.*|Ticket.*|SQLiteTicketThread|Inline.*)|Fuzz(IncomingMIME|Attachment))$'
go test -p 1 ./recordgen -run 'Test(SQLite|Postgres)TypedQueries$'
go test -p 1 ./cmd/grail -run '^Test(ServerQueryStructRefresh|QueryInputStructs)$'
go test -p 1 ./examples/campfire/web -run '^Test(AccountSwitches|BrowserAccountSettings|BrowserVerificationRetry)$'
go test -p 1 ./examples/campfire/chat -run 'Test(ImportTakeover|MediaJobRecovery)$'
go test -p 1 ./examples/store -run 'Test(UnsubscribeErrorReporting|RestockTrace)$'
go test -p 1 ./examples/store/web ./examples/campfire/web ./record/sqlite -run 'Test(ProductRollbackFailure|MessageEditRollback|FailedSavepointCleanup)$'
rg 'report\.(Single|IsOnly)\(' examples/*/web/controllers cmd/grail/scaffold/{controller,password_controller,sessions}.tmpl
rg -c '^-- name:' examples/campfire -g queries.sql
rg -ni '\b(select |insert into |delete from |update .+ set )' examples/campfire -g '*.go' -g '!*.gen.go' -g '!*_test.go'
go test -p 1 ./record ./recordgen -run 'Test(CompactTable|CollectionColumns|QueryTypeErrors)$'
GOMAXPROCS=2 bin/bench-edit --compact --layout split --tables 40 --runs 5 --check
GOMAXPROCS=2 bin/bench-edit --compact --sqlite --layout split --tables 40 --runs 5 --check
GOMAXPROCS=2 GRAIL_BENCH_RUNS=3 bin/bench-compile chat
```

The controller search should return no matches. The SQL search locates
candidates for inspection. It counts matching lines, including comments
and subqueries, and cannot establish how many distinct operations remain.
