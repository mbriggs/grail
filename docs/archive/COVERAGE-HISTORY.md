> **Historical record.** This document describes an earlier checkout. For current contracts see the [package map](../../DESIGN.md#system-map) and [Guides](../../examples/guides).

# Framework coverage

This ledger records evidence and gaps. The [roadmap](../roadmap.md) sets priorities under the [design principles](../../DESIGN.md).

The goal is behavioral coverage in idiomatic Go. Use the sibling source and tests as the reference. Record a behavior as verified only after exercising it through a public API. A working example establishes the specific flows it tests. It leaves the rest of that component open.

[Correctness in Grail](../../CORRECTNESS.md) describes how to specify invariants, test failure histories and run the verification suite.

Paths marked `PG/` refer to the historical PostgreSQL Campfire prototype
under `internal/campfirepg/` at `516acf76`. For example, read `PG/PORT.md`
with `git show 516acf76:internal/campfirepg/PORT.md`. Run commands that
name that directory at the same revision.

[Campfire PostgreSQL reads](../record.md#cost-of-tracked-reads) measure
the extra storage for revisions. [Pending edit benchmarks](record.md#keeping-only-changed-names)
measure the separate cost of copying a revision during comparison.
[SQLite parent changes](../../examples/sqlite/associations_test.go) cover all
nine transitions among NULL, zero and one. The avatar projection preserves the
profile image (`PG/profile_test.go`) and fallback (`PG/directory_test.go`).

Campfire room cleanup (`PG/rooms_test.go`) runs a queued
delete while a second PostgreSQL transaction restores membership. The
test observes the lock wait before committing or rolling back the insert.
Only rollback permits deletion of the room and its message. This covers
Read Committed and immediate foreign keys. A second case holds a boost
with a foreign key. The worker reports the named constraint, rolls back
the room, message and boost deletions and records a retry. Membership
revocation remains committed. The test releases the hold and advances
the retry timestamp to check the successful cascade without waiting.

[Live Rails room scopes](../../record/scope_rails_test.go) check alternatives,
intersection, replacement, removal and ordering against fixed membership
IDs. Five controls show how Rails can drop or replace a room constraint.
Campfire's unread worker (`PG/notices_test.go`) delivers to a
connected sender while a user connected only in another room receives no
entry in the retained log.

[Membership ordering](../../record/scope_rails_test.go) compares PostgreSQL,
SQLite and live Active Record on a fixed set of room memberships. It covers
limits before and after a join, appended and replaced order, fallback
order and regrouping with a retained aggregate filter. The Go matrix
runs without Ruby.

Campfire sidebar ordering (`PG/rooms_test.go`) keeps shared
rooms alphabetical and direct conversations in activity order on each
render. A new message in an unread direct changes its position without
changing the unread count. A more recent private room stays out of view.

Room directory pages (`PG/directory_test.go`) compare
equal-name ordering and active membership across SQL pagination and Go
Unicode filtering. A revoked viewer must get no rows. The
[checked SQL trial](record.md#concrete-columns-and-checked-sql)
showed that even the correct result column origins and parameter types
can hide a missing viewer check. These cases use a fixed directory
between page reads.

The [compilation workloads](record.md#fixed-compile-workloads) cover
Campfire and 100 synthetic tables. The [adopted baseline](record.md#pointer-tag-baseline) compares SQL
and arguments for one room query and SQL and IDs for 100 generated queries.
The [compile and transfer checks](record.md#direct-writes-after-the-cost-review)
include both engines. [Alias trials](record.md#preserving-explicit-types)
also ran the query suite and selected Campfire message flows. A [direct pointer trial](record.md#migrating-explicit-row-tags)
exercised both adapters, generated models and three applications after
source changes. Explicit low-level callers require migration.
[PostgreSQL link deletion](../../record/through_test.go) checks absent and single
links, cardinality errors on duplicates and preservation of other edges.

## Failed cache renewals

[PostgreSQL and SQLite triggers](../../cache/renewal_test.go) reject an
extension only when the old and new lease tokens match. Delaying the
claim reply on PostgreSQL and the pool checkout on SQLite reproduced
a stranded token for both cold and populated keys. The regression
checks the token count before a successor runs, the previous value,
and publication without a lease wait. A second history expires the
first owner's lease and blocks its failed loader until the successor
is working. Removing the token predicate with a SQLite overlay lost
the successor's value. [Cleanup failure](../../cache/wait_test.go) checks
both error identities and a bounded context after cancellation.
This covers a confirmed claim. A lost reply to the initial claim can
still leave a lease until expiry.

## CLI configuration and generated form tests

[CLI tests](../../cmd/grail/safety_test.go) run a compiled application that
records its listen address. They check loopback by default, explicit
`:3000`, IPv6 and flag overrides. They do not bind a socket. A bad
GOFLAGS passed through the CLI makes go mod tidy fail and leaves no
staged shop. Missing or extra copy arguments identify the copy command.

[Fresh PostgreSQL and SQLite shops](../../cmd/grail/new_test.go) set a theme
cookie before form protection. Selecting the first cookie produced a
403 on the invalid submission. Selecting grail_csrf restores the expected
422 and the subsequent create and edit flow on both engines.

[Generated process tests](../../cmd/grail/boot_test.go) build and launch the shop
and password worker from the application root on each engine. The harness
uses the bound loopback address to request /up.json and waits for the
worker to report a malformed job with its queue, ID and attempt. Each
process must exit successfully on interrupt. A new migration then blocks
both binaries and names the pending file. This checks idle HTTP shutdown,
without simulating a stalled request or sending a real email.

Both commands used to create an empty SQLite file before detecting
pending migrations. A missing path now leaves no file. The invalid
PostgreSQL URL fixture was already masked by pgx. The commands now name
DATABASE_URL without copying a parser diagnostic. An invalid worker key
must name RESET_KEY and omit the supplied value.

## PostgreSQL database drop retries

[Drop retry](../../cmd/grail/drop_test.go) keeps a competing client connected
until the server returns SQLSTATE 55006. A pgx trace hook then updates
the environment through that client and disconnects it. Development
permits one retry. A change to production prevents a second DROP and
the database survives. An overlay ignoring the retry check failed the
production case after two DROP statements. This covers changes between
attempts. Checking the target and dropping it from the maintenance
connection are still separate operations.

## Authentication route imports

[Route editing](../../cmd/grail/authentication_test.go) reproduced a rejected
`httpweb.Forms` call after the scaffold generator had already accepted
that import. Both edits now use the same Grail import path and qualifier.
An unrelated package named web and an unmatched selector both fail.
[Fresh shops](../../cmd/grail/new_test.go) compile and exercise the authenticated
routes with an explicit alias on SQLite and the default on PostgreSQL.
The editor checks syntax and import paths without resolving local shadowing.

## Adding required SQLite references

[CLI migration tests](../../cmd/grail/reference_test.go) apply both
`author:references` and `author:belongs_to` to an empty table, reject
a missing parent and insert a valid book. After rollback the same
migration on the populated table fails its NOT NULL requirement.
The book survives, the column and index are absent, and the migration
stays pending. Retrying on the empty table succeeds.

## Record package declarations

[SQLite package generation](../../cmd/grail/sqlite_test.go) previously accepted an
application function named `snapshotUser` alongside the generated helper.
Generation now checks package functions, types, variables and constants
against the proposed output before replacing any file. A conflict in the
unchanged second package must preserve both outputs. The check includes
same-package tests and skips methods, locals, external tests and files
excluded by the local build constraints. Import names and other build
configurations still require compilation.

## Optimistic locking diagnostics

[Generator tests](../../recordgen/source_test.go) compare the catalog diagnostic
with both the generated store option and expected-version argument for
PostgreSQL and SQLite. A nullable integer with DEFAULT 0 generated an
unversioned update silently. A local SQLite CLI probe with nullable and
required columns now warns only for the nullable one on both generation
and `--check`. This checks generation. Existing NULL rows still require
a migration before using versioned writes.

## Typed NULL defaults

[Generated PostgreSQL inserts](../../recordgen/source_test.go) reproduced
SQLSTATE 23502 when a required citext domain overrode its nonempty
default with a typed NULL. Saving a fresh draft now stores empty strings
for both that domain and a citext column with a text cast. PostgreSQL
still evaluates the separate `NULL::text IS NULL` default to true.
[Generator cases](../../recordgen/defaults_test.go) cover quoted enum types
and differing interval precisions. PostgreSQL discarded simple same-type
NULL defaults in the probe, so the enum case exercises supplied metadata.

## Catalog inspection

[PostgreSQL inspection](../../schema/schema_test.go) compares the complete
catalog from fresh connections under all five pgx execution modes.
The fixture includes an enum array, a domain, a dropped column and a
composite foreign key. The no-argument settings batch worked in every
mode with pgx v5.13.0.

[SQLite inspection](../../schema/sqlite/inspect_test.go) checks declaration
order, index columns paired with their collations, and explicit and
implicit composite references with reverse_unordered_selects off and on.
Rails groups foreign keys by id and sorts each group by seq in
`sqlite3_adapter.rb`. Grail orders the rows before JSON aggregation.
A Go overlay reversing seq in [catalog.sql](../../schema/sqlite/catalog.sql)
failed the test. This checks the bundled SQLite planner only.
[Inconsistent index metadata](../../schema/sqlite/index_test.go) previously
published a parsed predicate despite a mismatched key count or partial
flag. The regression supplies those mismatches directly to the decoder.

## Missing operands, casts and date expressions

[Missing operands](../../arel/invalid_test.go) exercises construction and
compilation in both dialects. A zero fallback passed to `ColumnSetWhen`
previously omitted `ELSE`, assigning SQL NULL when the condition failed.
Nil interfaces and a zero CTE also caused panics during construction or
rendering. These regressions require a build error with no SQL or binds.
They do not cover typed nil pointers inside interfaces.

[Invalid identifiers](../../arel/invalid_test.go) reproduced an empty
PostgreSQL type name compiling to a quoted empty identifier and an
empty exclusion on that expression producing an unconditional delete.
The compiler rejects the statement without returning SQL or binds.
[PostgreSQL range containment](../../arel/postgres_test.go) exercises a
custom enum subtype with a quote in the schema and a dot in the type
name. Automatic generation of custom ranges remains outside this test.

[SQLite calendar dates](../../arel/sqlite_execution_test.go) compare
`COALESCE` with equivalent `CASE` expressions across both directions
of a UTC day boundary. A timestamp fallback previously matched the
date branch instead of the timestamp rows.

## Draft ownership

[Live Active Record](../../record/association_writes_test.go) assigns a new
note to its collection owner even when the note names another folder.
[Stockroom](../../examples/store/lookup_test.go) checks the stored subscriber
key and rejects a subsequent transfer. [SQLite inventory](../../examples/sqlite/lookup_test.go)
supplies blank and conflicting composite keys, then changes the owner
variable after building the scope. Both apps preserve the caller’s draft.
[Explicit assignments](../../record/owner_test.go) still reject a second owner.

## Deferred foreign key outcomes

[Stockroom](../../examples/store/batches_test.go) verifies that PostgreSQL
rejects the outer commit after a successful savepoint release. The
rollback callback observes the original inventory and job counts.
[SQLite](../../record/sqlite/transaction_test.go) checks a real deferred
rejection with modernc. A [driver wrapper](../../record/sqlite/commit_test.go)
changes only the commit reply. Before the fix, a lost acknowledgment
joined with an unrelated foreign key error ran a rollback callback
even when the row survived. Both callback lists now stay silent for
that reply, a joined rejection and an opaque error. A wrapped rejection
still invokes rollback once. Other SQLite drivers remain unverified.

## PostgreSQL NULL payloads

[Generated product saves](../../recordgen/testdata/native_upsert_test.go)
reproduced a false change after editing just the coordinates of a NULL
element in a PostgreSQL point array. The test checks the unchanged
timestamp and a subsequent edit to a valid point. The [comparison
matrix](../../record/changes_test.go) exercises both difference reporting and
assignment generation for all seven geometry types. [Bit strings](../../record/bits_test.go)
ignore bytes and length when both values are NULL. [Integer ranges](../../record/range_test.go)
already matched PostgreSQL for NULL ranges and unbounded ends. A NULL
payload on a bounded end of a valid range is invalid input to pgx.

## Retracing an inverse

[Active Record on PostgreSQL](../../examples/sqlite/testdata/inverse.rb)
kept the original objects and issued one query for both a filtered
collection and a descending collection followed by a plain inverse
round trip. [SQLite inventory](../../examples/sqlite/inverse_test.go) compares
the query counts and IDs with Rails. Both inventory and the
[generated PostgreSQL test](../../recordgen/testdata/association_test.go)
also compare with independent reads and check duplicate owner identity.

Before the fix, repeating the same filtered association ran a redundant
query. A different nested filter or order could silently disappear on
assignment. Grail rejects conflicting scopes when traversal reaches the
pending field, before replacing it. Empty paths never reach that check.
Separate top-level loads retain their existing overwrite order.

## Atomic schema restore

[Restore regressions](../../migrate/restore_test.go) reproduced a PostgreSQL
schema left behind after an environment conflict or trigger failure.
The old loader also accepted zero, nonnumeric and numerically duplicate
versions. The tests now terminate the restoring backend during metadata
insertion, verify from another session that no tables survived the
disconnect and retry on the same database. SQLite rolls back on an
aborting trigger, a version of zero and conflicting metadata. It accepts
a comment-only snapshot. [Tool diagnostics](../../migrate/tool_test.go) check
credential omission. These tests leave a lost reply to COMMIT open.

## Seeding under the migration lock

[The CLI regression](../../cmd/grail/seed_test.go) reproduced three PostgreSQL
writes before the fix. A development seed reached a database marked
production, a second seed bypassed the migration lock and a third ran
with a pending migration. SQLite also accepted the pending migration
and rejected empty and comment-only seeds. The test holds a competing
lock on each engine, checks each refusal, fails the second statement of
a seed and counts rows before and after a successful retry. This covers
trusted scripts that leave transaction control to Grail. The environment
check requires an existing environment marker.

## Public imports

D57 moves production imports, generators, scaffold templates, required
tests and the example import audit to `github.com/mbriggs/grail`.
[Archive measurements](../record.md#public-module-path) record the cost.
The module rename leaves encryption associated data and fragment protocol
labels untouched. [TestNewApp](../../cmd/grail/new_test.go) exercises local development.

[TestReleasedShop](../../cmd/grail/release_test.go) builds two synthetic versions
from the same tracked source. Both PostgreSQL and SQLite shops pin the
tool and library, scaffold products, edit the heading, capture a queued
receipt and leave more work for the next version.
After `go get` they add reviews with a foreign key, migrate, check generation
and run generated request tests. A transactional worker creates one product
from the old job and finds no work on its next poll. Child skips, private
imports and module replacements fail the check. Removing version detection
made creation fail under `-trimpath`. The upgraded application checks the
edited controller byte for byte, existing product data and the complete
message including Bcc and binary attachment bytes. Removing Bcc in the
second archive's restoreTo failed both shops.

A separate Go 1.27.5 macOS run of `TestReleasedShop` replaced only the
first proxy zip with `git archive --format=zip` of `02f9c20` under the
same module/version prefix. Both revisions used the same go.mod. Both
engines passed with the second zip built from the current working tree.
This covers one real revision pair, without a public tag.

The CLI adds 23 net production lines and removes a checkout replacement
from versioned manifests. No new public type, application edit or database
statement is required for version selection. Clean build time and CLI
allocations were unmeasured. This exercises an application schema change.
Public distribution and browser upgrades remain separate checks.

## Replica lag and rollback

Rails' optional Active Record database selector defaults to a two-second
writer preference after a write. Grail lets the caller choose the handle.
Use the writer for reads that must include a commit. A standby can receive
the commit record before applying it.

[Stockroom](../../examples/store/replica_test.go) creates a PostgreSQL streaming
standby from a base backup. A direct update there fails with SQLSTATE
`25006`. With replay paused, a restock and its job roll back together.
The next edit commits. After the standby receives that WAL position, its
edit page still submits version zero. The writer returns 409 with the
proposed quantity and reloads version one. Resuming replay exposes the
committed count and one job on the standby.

[SQLite inventory](../../examples/sqlite/snapshot_test.go) takes a read-only
`VACUUM INTO` copy from a second connection during a pending edit. The
first copy excludes the aborted stock change, label job and broadcast.
After a successful edit, a stale write from that copy fails. A new copy
contains exactly one job and one broadcast. The old file stays unchanged.

Go overlays dropping the submitted version changed Stockroom's 409 to
303 and let SQLite accept the stale write. No production code, generated
output, query count or public API changed. Build time and allocations
were unmeasured. These checks cover explicit routing and snapshot reads.
They do not establish failover, automatic routing or distributed commit.

## Stockroom reporting

Rails' Action Dispatch filters selected request parameters. Active Job
can suppress arguments while still logging exception messages.
[Stockroom](../../examples/store/store_test.go) checks a 500 report against
a matched route, token, query, cookie and Authorization header.
[Provider failures](../../examples/store/inventory/report_test.go) exercise
an echoed MIME letter, a wrapped outage and a panic. Before normalizing
the transport result, each leaked into the worker error and PostgreSQL
`last_error` even with clean structured logs. The test checks both sinks,
observer output, a handled retry and the unhandled parked attempt.

This protects those reports and the transport boundary only. Trusted
subscribers receive original application errors. Database diagnostics,
other handlers, payloads and server panic logs have separate policies.
The change adds 22 net production lines in the application, no framework
or generated code, no public concept and no SQL. Build and allocation
costs were unmeasured.

## Request correlation

[Stockroom](../../examples/store/observe_test.go) submits a French restock
edit through the HTTP handler and cancels its context after the 303.
A separate worker resolves the recipient twice on PostgreSQL. Its test
transport echoes a private error on the first delivery and accepts the
second. Parse structured logs for the request, pgx queries in each phase,
bulk enqueue, both starts, retry report, retry schedule and completion.
Check one server-generated ID across them, one delivery job and distinct
attempts. Search for leaked query, product, buyer, CSRF, client ID and
provider data. The transport is local. This does not prove external
provider acceptance or trace every SQL protocol operation.

[Request ID tests](../../web/request_id_test.go) run Action Dispatch and
pin Grail's stricter incoming-header policy. Canceled handlers retain
cancellation while the failure subscriber gets a live reporting context.
[An unrelated nested job](../../job/events_test.go) reproduced an inherited ID
in the claim log and error report before the attempt reset was fixed.
[Batch rollback](../../examples/store/batches_test.go) separately demonstrates
that observed enqueue events can roll back.

Replacing the environment with a fresh locale-only value via
`go test -overlay` lost both delivery IDs and failed the enqueue check.
[Retry policy](../../examples/store/store_test.go) also caught an empty ID
being reported on jobs with no originating request.

Stockroom adds 59 net production lines, the framework 63. Tests add 208
net lines. The public additions are optional middleware, a context
accessor, removal of an inherited report field and an environment field. Generated code and statement counts
are unchanged by construction. Build time, binary size and allocation
costs were unmeasured. [SQLite attempts](#sqlite-job-environment) now carry the same fields.

## Development reloads

[Generated shops](../../cmd/grail/boot_test.go) start the actual CLI on a
kernel-assigned port on both engines. Edit the sign-in form partial,
introduce a syntax error, request the page twice and repair it. The same
listener must return the last good form and log the failing file and line
once. The production CLI ignores those edits even with the development
switch inherited from the parent. Both processes drain on interrupt.

[View checks](../../web/development_test.go) cover same-size changes, an
unrelated invalid file, missing and restored partials, controller layout
creation and deletion, startup errors and failed publication. A request
paused inside the action keeps the old page, partial, Go helper and layout
while concurrent requests render the new set. This establishes snapshot
isolation per set. Several edits on disk can still expose a valid
intermediate state. See [costs](view-study.md#development-snapshot-cost).

## Shared view contracts

[Stockroom](../../examples/store/web/controllers/view_test.go) compares 32 editor renders
with the earlier html/template form, accounting for the method override
moving next to the token. It also renders the shared fields partial with
a standalone receiver for subscriber input and compares the escaped
email, summary and inline error. [A failed editor](../../examples/store/web/controllers/products_controller_test.go)
discards its staged notice deletion. Retrying with form protection
renders the original notice. [Chromium](../../examples/store/testdata/products.mjs)
submits product and subscription forms through the real middleware.

[Two controllers](../../web/views_test.go) share a layout and a card with
different data types. The same card also runs without a request.
A layout edit requiring a method only the first controller has and a
partial edit requiring a request each fail reload. Both actions and the
standalone card still render the previous revision. This checks the
declared receiver contracts. Dynamic targets need their own registrations.
See [the rendering comparison](view-study.md#stockroom-field-rendering).

Campfire's head (`PG/web/document_test.go`) matches
html/template for a title containing a closing tag, with an empty or
hostile token. After reloading changed stylesheet markup, both the pinned
and current snapshots must reference their own stylesheet. Static tags
shared by the engines cannot contain template actions. Room and editor
comparisons cover 64 and 16 documents respectively, including frames.
`TestListDocuments` compares a single message and four searches against
the previous templates, allowing layout newlines and the search token
metadata. Cases cover an empty query, no matches, one and 40 cards,
recent links and escaping in text, form values and URL parameters.
Search requests (`PG/searches_test.go`) exercise the database
and history. See [rendering costs](view-study.md#campfire-search-and-single-messages).
Chromium (`PG/testdata/appearance.mjs`) checks the profile
title, both forms' token values against the head and theme changes across
tabs. [Action View](../../web/meta_test.go) supplies the token emission matrix.
The app embeds files at build time. The reload test uses an in-memory
filesystem. See [costs](view-study.md#campfire-document-head).

## Validation messages

[Generated shops](../../cmd/grail/testdata/input.go) compile the [partial edit](../../params/README.md)
and [shared response](../../model/README.md) guides on both engines. They check
omission, JSON null, checkbox pairs, repeated fields and file collisions.
One handler preserves ordered issues across two models, escapes HTML and
propagates joined rollback failures. Removing the setup panic from
`Selection.Must` failed all four invalid definitions in `TestSelectionBoundary`.

[Active Model](../../model/testdata/errors.rb) and [Go](../../model/rails_test.go)
compare six successive snapshots of field and base errors. Each checks
the grouped JSON object, presence and three exact codes for each of three
keys. Repeated identical messages stay in order. [Local cases](../../model/model_test.go)
include empty text, an empty code and a literal field named `base`.
The comparison uses explicit messages and symbolic codes. It excludes
translation lookup, full labels and options on a validator.

[Stockroom patches](../../examples/store/patch_test.go) negotiate JSON errors
for malformed bodies, invalid versions, stale rows, unsupported input,
empty selections, cast failures and two simultaneous field errors.
A valid restock with an unacceptable response type also leaves stock,
version and the pending queue unchanged. A [canceled PostgreSQL rollback](../../examples/store/web/rollback_test.go)
after a blank name turns the same 422 into one reported 500. The event
retains both causes and the client receives no validation message.

## Regional editor

[Stockroom](../../examples/store/locale_test.go) submits a Canadian French edit,
recovers malformed input on 422 and retains the locale on a 409 reload link.
Malformed, negative and repeated quantities get distinct messages and
leave the product and restock queue unchanged. [Chromium](../../examples/store/testdata/products.mjs)
checks the language switch, raw value and accessible error for malformed
and negative quantities. [Active Model](../../web/testdata/form_errors.rb) and
[Grail](../../web/form_test.go) compare two errors on one field and a base error
through an English–French–English switch with fixture translations. The locale belongs to this edit. A later
request without it gets English. This example covers two fields and one
staff report using an [application catalog](../../examples/store/locale/messages.go).

[Six Active Job executions](../../examples/store/locale/testdata/messages.rb)
run under a Japanese worker locale. The [comparison](../../examples/store/locale/messages_test.go)
checks field and model defaults, a missing label containing a percent sign,
literal interpolation syntax in the product name and one or two failures.
Rails restores the worker locale after every job. The fixture checks
the distinct Rails override for an explicit validation message. The
Go fallback applies only when both translation keys miss. Thirty-two
goroutines exercise the shared printers, including unsupported locales.

`TestConcurrentEditors` uses the same HTTP handler and PostgreSQL pool
for two editing sessions. Both submit invalid stock before restocking.
Four buyers generate eight unsuccessful provider attempts. The test
decodes the wire subjects and verifies the two captured staff reports
on one French worker. [Repeated local hours](../../examples/store/inventory/restock_locale_test.go)
check Toronto zone abbreviations, grouped counts and ungrouped IDs.
This covers positive integer French and English failure counts. Zero
failures do not enqueue a failure report. Further plural categories and
translation-file tooling remain open.

[Localized sources](../../examples/store/web/controllers/locale_test.go) compare the public
view API with Action View using I18n backend fallbacks and English as
the default. Six locales cover independent page, partial and layout
selection. Canadian French picks a regional page, a French partial and
an English layout. Five more cases exercise ordered variants. With phone
then tablet, the same page keeps the Canadian default, picks a French
phone partial and falls back to the English tablet layout. Reversing
the order in a fault overlay selected the tablet partial and failed the
comparison. A barrier pauses reload at the layout read. English stays
unchanged and a pinned French snapshot keeps the old tree. Broken
regional and phone files retain the last good snapshot. Each view set
reloads independently.

Campfire (`PG/messages_test.go`) chooses between two typed
entries in one snapshot. Only an exact frame ID omits the layout. A
different ID, a leading zero or a path-like value yields the full GET
document, identical after normalizing the masked token. Both 200 and
422 preserve the existing Vary header and append Turbo-Frame. Variant
lookup would still require the ID check and a choice of layouts.

`BenchmarkEditorLookup` loads the real form and partials after constructing
the filesystem. Three 250 ms runs on Go 1.27.3 darwin/arm64 with one Go
processor gave these medians per set.

| Lookup | Time | Bytes | Allocations |
| --- | ---: | ---: | ---: |
| Explicit | 75.9 µs | 92,557 | 1,477 |
| Three locales then default | 77.0 µs | 93,997 | 1,507 |
| Same locales with two variants then default | 81.6 µs | 97,917 | 1,587 |

Keep the adapter in the example test. Stockroom's HTTP editor shares
markup and translates fields. Campfire already selects a frame in four
lines. No production application, framework or generated code, public
concepts or database statements changed. Build time and archive size
were unmeasured.

Rails Active Job captures the zone at construction and locale at serialization.
Grail [captures both at enqueue](../../job/environment_test.go). With a worker set
to Japanese and Tokyo time, both failed delivery attempts see Canadian French
and Toronto time. The staff notice uses batch completion time. Dropping the
callback environment in a Go overlay made the test fail on English copy.
[Fixed instants](../../examples/store/inventory/restock_locale_test.go) distinguish
both occurrences of 01:30 in Toronto and check that only counts use French
digit grouping. The application adds no SQL, generated code or framework API.

The change adds 79 net application lines. Three short Apple M5 Pro runs
on Go 1.27.3 put median English rejected creates at 15.8 → 17.6 µs and
281 → 301 allocations. The editor partial went from 228 to 236 allocations.
The shop executable grew from 26.39 to 26.76 MB. Both package archives
grew by less than 0.1%. Compile time was unmeasured. Keep this policy
local until a second application can justify shared helpers.

## Correctness pass

At `2f9b515` on Go 1.27.3 darwin/arm64, the [full and external
checks](../../CORRECTNESS.md) each observed all 248 required tests. The external
run permitted no skips. It recorded 85 Rails, nine Active Support, five
Solid Queue, two Solid Cache, one Solid Cable and 32 Playwright test
references against the [pinned checkouts](../parity.md#what-was-compared).
These categories overlap. All 42 fuzz targets executed mutations. Two
full runs found no functions over the CRAP threshold and 76 functions
with zero coverage. A separate lint pass caught deprecated Begin calls
in two SQLite fault injectors. Both tests passed 20 shuffled race runs
after forwarding BeginTx, and golangci-lint 2.16.0 reported no issues.

## Release checks

### v0.1 release audit

On macOS arm64, `bin/verify minimum` (Go 1.27.0) and `bin/verify full`
(Go 1.27.5) passed with PostgreSQL 18.7 and SQLite. Both runs enforced
the required tests and CRAP ceiling of 30 with no exemptions. The
zero-coverage report still lists 67 functions. `golangci-lint run ./...`
reported no issues. On Go 1.27.5, `bin/verify fuzz` passed every
discovered target. `bundle exec bin/verify external` passed without skips
with Chromium and the [pinned Rails and Solid checkouts](../parity.md#what-was-compared).

The [independent shop](#release-walkthrough) and [upgrade rehearsal](#public-imports)
cover both engines. The [capability map](../parity.md#v01-capability-map)
separates public contracts from app policies. The release checks include
`TestSelectionBoundary` for invalid form policies, `TestTracedTransaction`
for wrapped connections and `TestFilterReports` and `TestWrappedFilterReports`
for reporting through filters.

The examples use public imports. Campfire and SQLite render typed views.
Dispatch regressions now run in web. Jobs expose explicit execution modes
and retry by failure ID. Mail uses `net/mail.Address` throughout composition
and capture. [Numeric links](../../web/README.md#resource-routes) reuse an
escaped collection URL, while route helpers validate raw segments.

Large domains still cost substantial [compiler and parallel build memory](../research/builds.md).
SQLite builds retain some PostgreSQL dependencies under
[D103](DECISIONS.md#d103-should-build-costs-change-the-query-or-driver-apis).
The local checks do not establish hosted CI results, live provider
delivery or public checksum resolution. [Follow-up work](../roadmap.md#6-after-v01)
includes retention and cache costs under sustained load.

### Earlier platform checks

The [build matrix](../../.github/workflows/verify.yml) was exercised locally on
macOS. Go 1.27.0 passed the race suite including the SQLite example. Grail and freshly generated
PostgreSQL and SQLite apps rejected a forced Go 1.26.11 toolchain.
Grail and its examples cross-built for Windows amd64 and passed golangci-lint
v2.16.0. A temporary
negative fixture triggered SA4006, bodyclose and durationcheck.

The Linux 386 build caught the migration lock ID overflowing the native
int passed to pgx. Both lock and unlock now pass the same int64.
[TestLock](../../migrate/migrate_test.go) passed against PostgreSQL under the
race detector on macOS. All Linux 386 packages and Windows amd64
applications and test binaries cross-compiled locally. The non-Unix supervisor
[regression](../../job/exec_other_test.go) passed locally by switching build
constraints with a Go overlay. These historical portability checks carry no
[Windows support commitment](DECISIONS.md#d101-is-windows-a-supported-platform).

With dependencies installed, the local live comparison and browser suite
took 77 seconds. The one-iteration benchmark smoke run exercised 22 cases
in 1.6 seconds with a warm build cache. The negotiation benchmark checks
the selected representation for each input. An additional lint trial
reported three row errors checked in downstream helpers, two test row
lifetime warnings and thirteen error handling warnings. In particular,
matching wrapped errors indiscriminately could suppress a rollback failure
joined with a rejected enqueue. The extra profiles remain exploratory.

## Native input round trips

- [MIME delivery](../../mailbox/mime_test.go) encodes outbound mail, parses
  the inbound declaration, decodes text and binary parts and rejects
  duplicate content types. PostgreSQL receives identical bytes twice
  and delivers one message to the router. Fuzzing found that a bare CR,
  an encoded byte and LF could lose the last line break. The
  [encoder regression](../../mailer/message_test.go) fails on both plain and
  HTML parts without LF normalization. A 100-iteration local encode
  sample stayed at 37 plain and 132 rich allocations for bodies without
  CR. Normalizing CR can allocate. No transport participates.
- [Signed attachments](../../richtext/reference_test.go) alternate visibility
  on one document containing a signed and a damaged token. The checks
  compare display, editor, stored markup and search text. Removing the
  empty-ID guard exposes the label mapped to a rejected slot.
- [SQL literals](../../arel/escape_test.go) exercise alias quoting and literal
  LIKE against a competing row. Returning the unescaped pattern from
  `EscapeLike` admits a second match. SQLite runs mutations on short
  UTF-8 strings without NUL. PostgreSQL runs the fixed corpus.

## Redirect and form inputs

[Web input fuzzing](../../web/input_test.go) resolves the emitted Location
against a fixed shop origin and checks the decoded path separately.
A rejected redirect must leave headers, status and body untouched.
The form property parses URL-encoded POST bodies and checks the exact
hidden-first checkbox sequence, scalar multiplicity, UTF-8, NUL and
raw redisplay. It covers neither multipart files nor browser URL parsing.
For negative controls, remove the decoded double-slash check in
`LocalPath` or accept any two checkbox values in `params.Checkbox`.
The seeds reject both mutations (`/%2Fhost` and reversed controls).

## Deferred enqueue

[The live adapter probe](../../job/testdata/deferred.rb) runs Active Job
with Active Record savepoints and Solid Queue on PostgreSQL. Compare
[the same trace on both Grail engines](../../job/sqlite/deferred_test.go).
Roll back an outer transaction after releasing a savepoint, then roll
back one savepoint and commit its parent. Neither cancelled hook runs.
Read the queue inside the transaction and after commit. Immediate bulk
rows precede deferred rows, and only the individual job runs the hook.
Check the queue, priority and scheduled instant after the caller resets
the options. Fail the final hook and verify the earlier insert survives.
The local test also pins the expected trace independently of Ruby.
A Go overlay dropping child commit callbacks on savepoint release
left both engines without the scheduled row. Both tests failed there.

[Inventory](../../examples/sqlite/stock_test.go) sends committed changes to a
separate SQLite printer file. Roll back an edit, accept another, then
make the printer read-only. Verify the shop committed before retrying
only the failed handoff. This proves recovery after a definite rejection.
A crash between commits can lose the handoff and an unknown outcome
can duplicate it. Use same-transaction enqueue for durable delivery.

## Job reference resolution

[Inventory](../../examples/sqlite/sheet_job_test.go) compares the external
printer's callback trace with [Active Job](../../job/testdata/reference_attempts.rb)
after JSON serialization. Replay the same three references through an
outage, a successful lookup, a stock change and a deletion. Count
SQLite binds to check one lookup for two distinct products. Check
copy order, shared record identity and an entirely unloaded sheet on
failure. Rails replays the serialized envelope with an in-memory finder.
SQLite retries the durable job and discards a separate deleted order.
The comparison covers argument resolution and callback ordering. It
does not compare queue retry scheduling.

In a SQLite writer transaction, fail after an audit insert, change
the product and retry. Check the new count before perform and inside
the handler. A missing product skips both. Only one audit row survives.
Compare [PostgreSQL](../../job/arguments_test.go) and check the generated
finder preserves the missing-row cause. A lookup that joined a missing
row with a cleanup error previously gained `job.ErrRecordNotFound`,
which could discard the job. `TestReferenceMixedFailure` reproduces
this and checks both individual and grouped lookups. A Go overlay
that formatted the resolver error as plain text preserved its message
but lost the cause. Both inventory tests failed on the first poll.

## Individual SQLite job hooks

[Run Active Job](../../job/testdata/individual_hooks.rb) through its test
adapter and compare the trace with [SQLite](../../job/sqlite/hooks_test.go).
One job stops before enqueue, another before perform and the last
prints the argument edited by both callbacks. The adapter verifies
callback order and argument serialization. It cannot prove durability.

Use two SQLite connections to check the audit table after a veto,
a failed after hook and a successful retry. Check that the outer
transaction commits only accepted submissions, that a panic after
commit reports the durable insert once and that bulk inserts bypass
the producer. A rejected child enqueue goes through the parent's retry
rules. A perform veto goes directly to discard. A Go overlay that
treated both as discard made `TestNestedEnqueueAbort` fail on the
first poll because the parent returned success. Compare the
[PostgreSQL cases](../../job/hooks_test.go) and exercise a paused cursor
across two attempts. [Inventory](../../examples/sqlite/label_run_test.go)
rejects stale and sold-out reprints and ignores the submitted count.

## SQLite callback producers

[SQLite](../../job/sqlite/callback_producer_test.go) and
[PostgreSQL](../../job/callback_producer_test.go) check a missing producer,
failure after the second insert, immutable completion data, edits to
custom arguments, inherited reservations and rollback of hook writes.
Inspect the batch and queue from a second SQLite connection. A Go
overlay removing the pair savepoint leaked the success job when the
finish producer was missing. The regression caught it. Advance
the retry deadline in SQL and race two pollers after a panic. Check one
committed delivery and a cleared diagnostic. Verify a veto rolls back
its audit write and leaves the finish callback intact. Distinguish a
plain result from a notification carrying JSON null. The tests cover
separate WAL connections in one process and explicitly reset retry time.

[The live Solid Queue probe](../../job/testdata/batch_lifecycle.rb) uses
separate Active Job classes to veto success and raise after enqueuing
finish. In the failure case no callback survives. Repair the hook and
retry completion, then read both independent jobs in insertion order.
Compare [upstream callback tests](https://github.com/rails/solid_queue/blob/b9c646a8486ef3e76f70919568cac070276da0e1/test/models/solid_queue/batch_test.rb#L164).
[Inventory](../../examples/sqlite/label_run_test.go) runs empty, successful
and partially failed print batches through the public worker API.
The empty batch emits nothing and the failed run's report arrives first.

## Recurring enqueue callbacks

[SQLite](../../job/sqlite/scheduled_test.go) and [PostgreSQL](../../job/scheduled_producer_test.go)
exercise static and dynamic tasks in the same page sequence. Skip one
occurrence, fail after inserting another and commit two. Check hook
writes, commit callbacks, priorities, delays, admission keys, execution
markers and observer events. Rewind recorded tasks and inspect which
hooks run. Disabling SQLite's marker precheck with a Go overlay invoked
two extra hooks and failed at both unique marker inserts. The database
still prevented duplicate jobs. SQLite also checks nested rollback, retained and repeated
continuations, a swallowed insert error, panics on either side of commit
and a policy edit preserving a newer payload field and stored capacity.

[Solid Queue on PostgreSQL](../../job/testdata/process_loss.rb) exercises
Active Job callbacks through the upstream recurring task. Aborting
before enqueue and raising after enqueue each leave no job or marker.
Submitting the same instant twice calls the hook twice but leaves one
job with the edited priority. Grail checks the marker first.
The probe supplies the adapter name and calls the model directly.
It does not exercise Ruby timer wakeups.

[Inventory](../../examples/sqlite/label_run_test.go) skips an empty shelf,
restocks, rejects a job insert with a trigger, changes the count again
and starts fresh schedulers against the same shop. One label prints
the latest revision. The restart recreates scheduler state in process.

## Bulk label runs

[Queue tests](../../job/sqlite/bulk_test.go) send 257 snapshots over three
SQLite inserts. Check input order, locale, priority, one immediate due
time, batch counts and a single observer event. Reject the last entry
through JSON encoding, a database trigger and a finished batch. Commit
the surrounding transaction and inspect the jobs and batch from a
second connection. A Go overlay bypassing the savepoint left one extra
ready job and 719 blocked jobs across those three attempts.

[The Ruby comparison](../../job/testdata/bulk.rb) runs Active Job's
`perform_all_later` through the Solid Queue adapter on PostgreSQL.
A per-job enqueue callback raises if invoked. Compare the surviving
priorities, admission counts and batch totals with PostgreSQL COPY
and SQLite. Six entries leave three ready, one blocked and one scheduled.
The discarded sixth member completes immediately. See upstream
[enqueue tests](https://github.com/rails/solid_queue/blob/b9c646a8486ef3e76f70919568cac070276da0e1/test/models/solid_queue/job_test.rb#L203)
and [batch accounting](https://github.com/rails/solid_queue/blob/b9c646a8486ef3e76f70919568cac070276da0e1/test/models/solid_queue/batch_test.rb#L545).
The comparison covers one queue and one adapter. It does not establish
atomicity across databases or compare generated job IDs.

[Inventory](../../examples/sqlite/label_run_test.go) reprints selected
products, rejects a missing key and deduplicates repeats. Change stock
before polling and check the original snapshots. An urgent label takes
the next free printer slot while a future member keeps the batch open.

## Permitted label arguments

[TestPermittedLabelRetry](../../examples/sqlite/label_parameters_test.go)
submits missing, malformed, negative, repeated and stale stock edits.
None enqueue a label. A successful edit carries extra credentials and
forged job fields. The SQLite check reads the pending JSON and environment
before each attempt and checks the job ID and attempt counter. Changing
stock from 29 to 55 after printer failure still prints 29 at revision 1.
A Go overlay adding a password field to the encoded snapshot failed the
stored payload assertion even though the typed decoder ignores extra keys.

[TestRailsLabelParameters](../../examples/sqlite/testdata/label_parameters.rb)
parses the same successful request with Rack and Action Controller.
Unfiltered parameters raise before Active Job's test adapter records a
job. The permitted count survives two JSON deliveries, including
`retry_on` after an I/O error. Compare the two typed label snapshots.
The Rails probe uses a fixed product ID and revision. It checks
serialization and retry, leaving validation and persistence to the shop.

[TestSQLiteSerialization](../../job/sqlite/arguments_test.go) reproduced missing
`job.ErrSerialization` classification on enqueue, recurring tasks, batch
metadata and callback arguments. Both adapters now use the
[shared JSON encoder](../../internal/jobrun/decode.go). SQLite preserves the
custom marshaler error, leaves no job or batch and accepts a NUL in a
valid string. PostgreSQL [checks JSONB restrictions](../../job/arguments_test.go)
separately.

## Worker configuration checks

[TestSolidQueueCheck](../../job/process_loss_test.go) runs
[Solid Queue configuration](../../job/testdata/configuration.rb) on the upstream
schema and compares the verdict for one worker, no processes, 50 threads,
a daily schedule and an invalid expression. The large group must warn in
Ruby. Process, task and job tables must stay empty.

[TestSupervisorCheck](../../job/supervisor_test.go) compares validation and
startup diagnostics and checks the PostgreSQL pool acquisition count.
[TestSQLiteSupervisorCheck](../../job/sqlite/supervisor_test.go) holds the
only connection and checks that no invalid group even waits for it.
Separate Go overlays validating the PostgreSQL replacement scheduler
without its static tasks and ignoring SQLite preparation errors each
failed the corresponding test. [TestExecCheck](../../job/exec_unix_test.go)
covers Unix deadlines.

[Generated shops](../../cmd/grail/boot_test.go) run the password worker check
on both engines. They reject an invalid origin without leaking its value,
reject a misspelled command and observe attempt one on the queued job when
the worker finally runs. These checks cannot inspect poll bodies or
predict conflicts with stored dynamic tasks.

## SQLite worker registration

[Two WAL connections](../../job/sqlite/supervisor_test.go) observe a busy
printer and an idle sibling. The worker ID matches claim and start
events. After cancellation the sibling leaves, the blocked printer
renews, and releasing its handler lets it acknowledge and deregister.
The test checks hook order, process metadata and the empty queue.
A trigger aborting the second insert leaves no registrations. The
[migration](../../job/sqlite/migrations/012_register_sqlite_jobs.sql) refuses
downgrade until the last registration is gone.

Expiring one worker and rejecting its deregistration originally blocked
restart on a unique group and name constraint. The regression observes
the stale ID, the new ID and the unchanged sibling before pruning.
[CLI tests](../../cmd/grail/jobs_test.go) inspect and prune a stale registration
through the shop file path.

[Inventory](../../examples/sqlite/queue_test.go) exits a supervised subprocess
inside a claimed label. Moving the registration deadline into the past
and pruning it still leaves the leased job unavailable. Advancing the
job deadline separately lets another process take it. This checks abrupt
exit and recovery with real transactions. It does not simulate power loss.
[Solid Queue](../../job/process_loss_test.go) uses PostgreSQL in the live
comparison and parks claims during process pruning. See [D78](DECISIONS.md#d78-what-does-a-sqlite-worker-registration-own).

## Pruning during a live claim

The [two-engine trace](../../job/sqlite/process_loss_test.go) starts a supervised
worker with three labels sharing one slot. It waits for the startup sweep
and entry into the first handler, then expires only the registration.
The operator sees one expired process, prunes it and sees no registrations.
Queue statistics still show one claim and two blocked jobs. Another poll
cannot take work. With a live lease the original acknowledgement succeeds,
then labels two and three run.

Expiring the claim separately changes the count from claimed to expired.
The first waiter takes the slot and finishes. The late acknowledgement
returns ErrClaimLost without admitting another waiter. The first label
runs again under its original ID before the third. Both traces end empty.
The tests move database deadlines directly and finish before the normal
heartbeat interval. They check ownership and admission, not exactly-once
printing or a network partition.

The [Solid Queue trace](../../job/testdata/process_loss.rb) prunes the owner
inside an Active Job perform call. The first job fails and the second
becomes ready. The stale return leaves the third blocked and the semaphore
occupied. A separate healthy registration survives.

## Through a shared parent

[Generated apps](../../cmd/grail/testdata/connected/roster.tmpl) on both engines
follow a user's nullable composite home key to the room's feature. Two
users share one home. Changing a missing home loads its feature in one
query. Clearing the key and explicitly preloading again clears the
pointer without SQL. Two consecutive forward edges also reach each
featured room's host. Both page preloads take two reads each.

Six subscriptions reach room features through a filtered channel.
With SQLite BINARY subscriptions and NOCASE channels, correlating on
the subscription side returned counts `0 0 0 0 0 1` and only one joined
row. Comparing on the referenced side restores `1 1 2 0 1 1` and six
joined rows. One query each checks a single owner, the joined IDs and
the counts. Preloading the same collections takes two reads. Changing
one subscription to a hidden channel and reloading clears its collection
without changing the other subscriber's slice. [Generator policy](../../recordgen/through_test.go)
rejects link writes through the shared parent. A separate
[SQLite count](../../arel/sqlite_execution_test.go) checks both column
affinity and collation. Tenant 1 matches the text key `1` alone even
when `01` names a different tenant with the same channel code.

[Live Active Record](../../cmd/grail/testdata/connected/roster.rb) checks
the host names, changed and cleared home keys, joined subscription
and room IDs and a change to a hidden channel on PostgreSQL. The Ruby home check follows
Ada's deletion. Grail also checks the two owners before deletion.
The paths stay within one package and do not write shared parents.

## Singular through reads

[Generated rooms](../../cmd/grail/testdata/connected/roster.tmpl) on PostgreSQL
and SQLite load a featured channel through a composite primary key.
[Active Record](../../cmd/grail/testdata/connected/roster.rb) and Grail agree
on two visible channels, a filtered target, a disabled link and a
missing link. Both issue two reads for this scoped page. Grail also
reloads repeated owners with and without filters in one read per batch,
clears previously visible pointers and checks one room with Sole.

[Generator policy](../../recordgen/through_test.go) rejects the singular
declaration with only pair uniqueness, partial or deferrable uniqueness
or incompatible equality. Even an additional unique pair cannot enable
link writes on a singular path. This relies on the inspected constraints
remaining in force. The comparison covers reads through a reverse edge
followed by a forward edge, with no automatic intermediate writes.

## Collated channel keys

[Generated apps](../../cmd/grail/connected_test.go) read six subscriptions
using PostgreSQL citext and SQLite NOCASE. Both the generated preload
(two reads) and the [cross-package projection](record.md#collated-keys-across-packages)
(one read) retain submitted and stored spellings, duplicate subscriptions
and order. The same code names different channels in two tenants. A
hidden channel has a visible counterpart in the other tenant and must
yield a nil target. Reversing the code comparison in a Go overlay made
SQLite lose the first channel. Only the parent declares NOCASE.

[Live Rails](../../cmd/grail/testdata/connected/roster.rb) on PostgreSQL
agrees on the join. Its separate preload returns only the exact spelling
after two reads. Grail deliberately keeps all five visible matches in
both paths. This checks ASCII examples under each database's own rules.
It makes no claim that the engines share Unicode case folding.

## Order views across domains

[TestConnectedShop](../../cmd/grail/connected_shop_test.go) generates three
packages in an external module on both engines. A tenant mismatch fails
the composite FK. One rollback removes changes in all three domains.
[Batch, join and view reads](../../cmd/grail/testdata/connected/shop.tmpl)
take four, one and one queries for the same three lines. Repeated buyers,
case variants of Tea (citext and NOCASE), a hidden product and reused
tenant-local IDs distinguish lost, duplicated and unauthorized rows.

[Active Record](../../cmd/grail/testdata/connected/shop.rb) returns the same
ordered PostgreSQL rows and writes through order_notes with an explicit
composite key. Before the guard, generated UpdateAll changed the order.
Disabling FromView's read-only flag makes TestWriteBounds fail on delete.
Negative builds cover Create, Save and cross-package association access.
The shop checks materialized refresh, view removal, projection drift and
a predicate change visible only in the SQL dump.

## Rosters during deletion

[Generated applications](../../cmd/grail/connected_test.go) run the same
[roster](../../cmd/grail/testdata/connected/roster.tmpl) in one package and
across two packages on PostgreSQL and SQLite. A separate connection
deletes Ada and cascades both memberships between the second and third
reads. The five rooms still have 1, 2, 1, 1 and 0 loaded memberships.
The first two user lists become empty and Cam-only. Both lists containing
Bea stay unchanged. The tests check inverse addresses, tenant isolation,
the number of distinct users fetched across packages and three reads
with and without deletion. A separate strict FindMany query returns
the engine's no-rows error without a partial result after deletion.

[Active Record on PostgreSQL](../../cmd/grail/testdata/connected/roster.rb)
uses the same schema and rows. Its SQL notification after the membership
read triggers the competing delete. It checks the same lists and counts
one read each of rooms, memberships and users. This exercises one
committed interleaving with integer keys. It does not cover a concurrent
insert, a transaction-wide snapshot or collated text keys.

## SQLite Unix child processes

[The Unix fixture](../../job/sqlite/exec_unix_test.go) launches the test
binary as a supervisor with a worker, scheduler and dispatcher. Each
opens the same WAL file. A trigger rejects registration before the
daily schedule exists. Separately, a rejected schedule insert preserves
the previous list and prevents launch. An in-memory database fails
startup. The original promoted `CheckSQLite` accepted negative child
deadlines. The regression now requires rejection before startup.

Check distinct PIDs in one supervisor group. Exit after recording the
first delivery and verify that only the worker gets a new registration.
The claim stays leased. Advance its deadline in SQL and observe the
same job ID printed by a second PID. For TERM and abrupt parent loss,
wait for the active heartbeat before signaling. The stop hook releases
the handler. Verify acknowledgement and an empty registry. These checks
exercise local process loss with a live filesystem. They cannot establish
power-loss durability or exactly-once printing. The [PostgreSQL fixture](../../job/exec_unix_test.go)
also exercises boot deadlines, forced shutdown and startup signals.

## SQLite scheduler and dispatcher supervision

[Group tests](../../job/sqlite/supervisor_test.go) deny a dispatcher insert
after replacing a static list. The prior task remains and no service
starts. Two supervisors on separate WAL connections wait in scheduler
start hooks until both registrations and the shared list are visible.
Releasing both on one due task leaves one occurrence and one ready job.
The barrier controls startup, not which scheduler reads the task first.

An initial empty sweep precedes a drained batch. Expiring both services
forces replacement before the next hourly poll. The new dispatcher
sweeps the callback, the scheduler preserves an intervening edit and
the dispatcher hooks repeat in order. A separate writer holds the lock
through a failed dispatch and shutdown. After rollback, pruning removes
the expired registration and dispatch admits the waiting label. A plain
delayed label bypasses admission, so the test uses a shared printer key
and checks the scheduled count before taking the lock.

These are Go tests on real SQLite. The [upstream lifecycle tests](https://github.com/rails/solid_queue/blob/b9c646a8486ef3e76f70919568cac070276da0e1/test/integration/async_processes_lifecycle_test.rb)
provide the hook order. The live Ruby comparison below covers dispatch
and recurrence separately.

## SQLite job dispatch

[Solid Queue](../../job/testdata/process_loss.rb) drains three due jobs in
pages of two, one and zero, leaves a future job alone and checks semaphore
recovery. [SQLite dispatcher tests](../../job/sqlite/dispatcher_test.go) exercise
priority within a page, paused queues, shared keys, rollback on the last
admission, idle reads behind a writer, contention recovery, shutdown and
a failed batch callback followed by another page. The [upgrade rehearsal](../../cmd/grail/release_test.go)
admits a checkpoint through the new CLI before a consumer resumes it.

The live probe also checks dispatch page sizes, idle silence and release
notifications. [TestPromotionCommit](../../job/sqlite/dispatcher_test.go)
schedules two labels sharing a printer and expires its reservation.
A deferred foreign key rejects the sweep at commit after the trigger
already chose the next label. A second connection confirms that it
remains blocked. The observer sees only a failed sweep with zero changes.
The retry reports the winning ID before its summary. Structured logs omit
arguments, concurrency keys, digests and the failure message. The page
tests also check cross-queue handoff and TEMP cleanup on a reused connection.
These tests cover explicit dispatch and sweeps. See also
[worker handoffs](#sqlite-automatic-promotions).

[Two stale snapshots](../../internal/sqlitejob/dispatch_test.go) exercise
competing admissions and a WAL renewal between selection and release.
The renewal test constructs the stale deadline explicitly. The plan guard
requires an expiry index search and primary key recheck. Casting the
fractional clock to an integer turned the search into an index scan.
Integer deadlines compare directly to that clock. Page size bounds
writes, though grouping expired keys can inspect every expired candidate
and a queue filter can pass over other queues' due schedules.

## SQLite automatic promotions

[Solid Queue](../../job/testdata/process_loss.rb) reports the urgent label
released by a clear, then a waiter on another queue when the label is
destroyed. [SQLite](../../job/sqlite/promotions_test.go) verifies the winning
ID and checks ready state from a second WAL connection inside each
observer. Both single and multi-queue polls can transfer a reservation
before claim and transfer it back on completion. Retrying, parking and
discarding release the slot. A deferred foreign key failure suppresses
a captured transfer on commit failure.

A managed clear rolls back its first attempt and commits the second.
A paged clear retains the first handoff when the second delete fails.
The raw transaction and executor-only paths report only the summary.
This excludes direct SQL, enqueue-time transfers and process loss
between commit and notification.

### Worker observation cost

Run `go test ./job/sqlite -run '^$' -bench '^BenchmarkWorkerObservation$' -benchtime=300ms`.
On an Apple M5 Pro with Go 1.27.3 and modernc SQLite 1.64.0, one warmup
preceded six samples per mode. Alternate off/on then on/off three times
using the benchmark's final name component. The observer counts releases
in memory. Each busy iteration enqueues a label and polls one external job.
The handoff case keeps a second label waiting on the printer.

| Median per iteration | Observer off | Observer on |
| --- | ---: | ---: |
| Empty poll | 76.6 µs | 76.8 µs |
| Ordinary delivery | 450 µs | 458 µs |
| Printer handoff | 507 µs | 608 µs |

The handoff adds a transaction and TEMP capture to identify the winner.
It cost about 20% in this run. Individual samples varied widely, including
an unobserved ordinary delivery run averaging 5.6 ms. These local medians
exclude contention, logging I/O and application work. Measure the application
workload separately before setting a latency budget.

## SQLite batch notifications

[Two SQLite connections](../../job/sqlite/batch_test.go) hold back the first
completion observer while a second member and the sweep finish. The
delayed snapshot still shows one pending label. A deferred constraint
rejects commit after the progress read. Neither that attempt nor a retry
advances reported progress. Parking counts one failure and manual replay
leaves it in the original batch. A rejected second callback rolls back
the pair. The sweep distinguishes rejection, idle and successful retry.
An outer rollback suppresses an empty batch's finish.

[Solid Queue](../../job/testdata/batch_lifecycle.rb) checks finish notification
counts against stored status on success and failure, then bulk discards
three members and compares recovery with an idle sweep. The [external
shop](../../cmd/grail/testdata/release_sqlite.go) verifies the member, progress,
finish and sweep sequence before audit delivery. Administrative removals
and admission discards contribute to later snapshots. Per-removal
notifications remain outside these tests.

## SQLite job events

[Inventory](../../examples/sqlite/queue_test.go) rolls back a label enqueue,
then commits an edit and retries a failed print. The observer checks the
attempt sequence and provisional flags. A JSON log reader checks request
IDs and excludes the stock payload, both lease tokens and private error
text. [Queue tests](../../job/sqlite/events_test.go) reject deletion and retry
writes with triggers and defer a foreign key violation until commit.
A second WAL connection checks pending and parked rows. A callback panic
after commit preserves completion or parking. [Checkpoint tests](../../job/sqlite/continuation_test.go)
separate a refused cursor write from a scheduled resumption.

The live Active Job trace compares initial enqueue, each start, retry
and final success by attempt number. It omits the nested Rails enqueue
on retry and the perform wrapper around the handled failure.
[Solid Queue](../../job/testdata/process_loss.rb) checks the claim notification
against the actual worker and selected ID. These comparisons cover typed
queue attempts. [Batch progress and sweeps](#sqlite-batch-notifications)
have a separate comparison.

## SQLite job environment

Before the fix, the [SQLite worker](../../job/sqlite/environment_test.go)
ran a French job with the worker's Italian locale, Rome time zone and
request ID. A live Active Job comparison now checks the ordered locale
and zone trace for two parents, their children and the exception handlers.
A separate three-job sequence exercises transactional enqueue, a named
worker context, retry, terminal callbacks and correlated error reports.
The third job has no settings and must see UTC and no request ID.
A missing zone parks the job without running the application handler.

A batch sweeper in Tokyo delivers an Eastern callback. The recurring
task uses the tick context even though the task was registered with
different settings. The [upgrade rehearsal](../../cmd/grail/testdata/release_sqlite.go)
parks a recurring print job and verifies the originating settings on
manual replay in another process. The next stock check sees defaults.
The [migration](../../job/sqlite/migrations/011_scope_sqlite_jobs.sql) leaves
older work unscoped and refuses rollback before callback enqueue or
while the resulting job still needs its settings.

No new public API or extra queue statement. Empty settings use SQL NULL.
Nonempty settings add JSON storage and decoding per attempt. The claim
benchmark smoke run verifies scanning, without measuring the cost of
localized jobs. SQLite attempt reports and continuation events do not
cover all PostgreSQL lifecycle notifications.

## SQLite submission times

The [SQLite trace](../../job/sqlite/timestamps_test.go) follows the
[Active Job and PostgreSQL case](../../job/timestamps_test.go) from a past-due
submission through a one-hour retry on a different queue at higher
priority. We advance eligibility directly. The handler must still see
the requested schedule. A parked failure and its transactional manual
replay retain the same pair of times. Lease renewal, release, reclaim
and [promotion](../../job/sqlite/concurrency_test.go) preserve them too.
The [migration test](../../job/sqlite/transaction_test.go) rolls back and
reapplies the migration around a saved cursor without inventing times.

The first batch callback test read the current time for an explicit
Unix epoch schedule. Zero milliseconds meant immediate in saved callback
specifications. A separate flag now distinguishes an explicit epoch while
preserving old specifications. The [claim benchmark](../../internal/sqlitejob/backlog_test.go)
failed before this change because it scanned four fields from six columns.
Single and selected claims now share their scanner with the benchmark.
One iteration per workload checks execution only.

## SQLite job continuations

[SQLite](../../job/sqlite/continuation_test.go) and [PostgreSQL](../../job/continuation_test.go)
each compare the full attempt, cursor and step notification sequence
with [the same live Active Job probe](../../job/testdata/continuation.rb).
Each engine checks the default five-second resumption schedule independently
of the forced early poll. Rails serializes the enqueue time after computing
the delay and PostgreSQL computes the delay after statement start. Those
checks allow one second of skew. SQLite uses one clock sample for both.
A seven-page SQLite batch joins a pause with a write failure and
retries exactly that page. One callback follows the last page.
A trigger rejects the checkpoint after a page insert. The insert
rolls back. A second WAL connection takes an expired claim and advances
the cursor before the stale owner returns. Only the replacement wins.

Shutdown preserves a cursor above 2⁵³. Grace expiry after external
progress returns the attempt budget. A routed resume checks priority,
limit exhaustion, manual retry and refusal by an incompatible handler.
[Migration rollback](../../job/sqlite/transaction_test.go) refuses to drop
saved state. The [shop](../../cmd/grail/testdata/release_sqlite.go) resumes a
stocktake across separate processes and local module versions. These
checks cover durable SQLite writes. A remote effect still needs its own
deduplication.

## SQLite job batches

The [live Solid Queue trace](../../job/testdata/batch_lifecycle.rb) creates two
members, discards one, then discards or fails the other. It checks progress,
the outcome followed by finish, independent callback membership and the
serialized callback batch ID. Compare [PostgreSQL](../../job/batch_test.go)
and [SQLite](../../job/sqlite/batch_test.go). SQLite tests roll back creation
at two transaction levels, add a member through another connection,
count a conflict discard and a retry once each, and deliver snapshots
after cleanup. A trigger rejects the second insert. Neither callback
escapes. An addition invalidates an earlier completion attempt and two
WAL connections then compete to finish the same batch. One wins.

The [external shop](../../cmd/grail/testdata/release_sqlite.go) consumes a
typed audit after a blocked check runs. [CLI tests](../../cmd/grail/jobs_test.go)
check pagination and redaction. [Downgrade tests](../../job/sqlite/transaction_test.go)
protect history. SQLite requires an explicit maintenance poller and has
no producer hook for batch callbacks. The Ruby probe runs on PostgreSQL.

## SQLite recurring work

[FuzzRecurring](../../job/testdata/fuzz/FuzzRecurring/09d41b1feafa9971) found
that saving `0 0 1 1 +0 +0015` turned Sunday into a second zone on reload.
Both engines now reject signed weekdays at registration. The [Fugit
probe](../../job/testdata/calendar.rb) and TestRecurringWeekdayBeforeZone agree
that Sunday midnight at `+0015` falls at 23:45 UTC on Saturday.

The [Solid Queue probe](../../job/testdata/process_loss.rb) attempts the same
task and instant twice through `RecurringTask.enqueue`. Its notifications
identify one Active Job and one skip. One job and one marker survive. Cleanup retains
the marker until the job disappears. [SQLite tests](../../job/sqlite/recurring_test.go)
hold two WAL readers at a barrier before competing for the writer.
One advances the schedule. The observer receives one job ID and one skip,
and marks savepoint submissions provisional. A marker failure reports an
error without the rolled-back ID. The [shop](../../cmd/grail/testdata/release_sqlite.go)
also checks the scheduled printer event. A replay after completion remains suppressed
until explicit marker cleanup. An aborted marker insert rolls back both
job and deadline. A later task still runs. A trigger adds an overdue task
between pages and the new task waits for the next tick.

Static sync preserves the deadline across changed arguments and both
Toronto fall-back instants. A dynamic name conflict aborts static sync.
A discarded enqueue leaves no marker. [Rollback guards](../../job/sqlite/transaction_test.go)
preserve both registrations and execution history. The
[external shop](../../cmd/grail/testdata/release_sqlite.go) schedules its
printer, parks the failed job and checks the retained occurrence through
the upgraded CLI. The fixture sets a past deadline directly. These
checks do not measure sustained scheduler load or power loss.

## Retry budgets

The [live Active Job probe](../../job/policy_test.go) exercises a network
rule covering two exceptions, an independent unlimited rule, exhaustion,
queue and priority overrides and explicit discard. Compare the decisions
and delays with [Grail](../../internal/jobrun/policy.go). The Ruby probe
intercepts retry scheduling. Real queue persistence, callback rollback
and claim fencing have separate PostgreSQL tests.

[SQLite](../../job/sqlite/policy_test.go) rebuilds the consumer between attempts
and moves work to a different queue. Two network errors share three
attempts around seven failures on an unlimited rule. Check the original
ID, priority, reports, parked count and fresh operator retry budget.
An expired final claim bypasses even an unlimited rule. An explicit
discard can consume malformed input without invoking the handler.

A shared printer key ties three jobs together. A failed transaction
leaves no handler writes. Its exhaustion callback commits with deletion
and promotion. A stop panic rolls back both callback writes and parks
the second job. A replacement lease prevents the old worker from
running either callback on the third. The [migration test](../../job/sqlite/transaction_test.go)
refuses to drop live counters. The [external shop](../../cmd/grail/testdata/release_sqlite.go)
exhausts its printer rule before upgrading. CLI retry preserves the ID.

## SQLite concurrency limits

[SQLite](../../job/sqlite/concurrency_test.go) and [PostgreSQL](../../job/concurrency_test.go)
agree on a two-slot admission trace with priority, blocking and discard,
scheduled priority, the five deliveries around a delayed retry and
terminal failure, and takeover from a paused or expired holder.
The former token cannot renew, release or finish. While a real SQLite
handler holds a slot, a second WAL connection can deliver another key
but cannot deliver that printer's next job. A page of 500 scheduled
discards cannot hide the 501st job on a free printer. Atomic and one-row
clears preserve newly promoted jobs. Rollback restores the original
holder and waiters. The [live Solid Queue trace](../../job/testdata/process_loss.rb)
checks cross-queue blocking, discard, promotion during clear and release
on destruction. The [shop upgrade](../../cmd/grail/testdata/release_sqlite.go)
blocks an urgent check until a retried print commits on another queue.

[BenchmarkClaimWriterWait](../../internal/sqlitejob/backlog_test.go) on Apple M5 Pro
with two Go processors timed a competing WAL writer through claim, finish,
promotion check and rollback. Five paired 300 ms runs after warmup measured
a median 286 µs (285–287) for 20 jobs sharing one slot and 287 µs (285–294)
for 20,000. This excludes enqueue, dispatch, handler work and durable
commit. It does not bound many expired keys or high slot counts.

## SQLite queue selection

[Both engines](../../internal/jobrun/selection.go) validate the same names,
duplicates and prefix patterns at registration. The [live Solid Queue
trace](../../job/testdata/process_loss.rb) checks global priority, literal
underscores in prefixes and explicit queue order. [SQLite](../../job/sqlite/selection_test.go)
mixes integer and string handlers, including a paused queue, ties,
future work and a more urgent unregistered job. A transaction inserts
a row then fails. Only the earlier successful insert remains, and the
job parks under its own attempt budget. An external handler uses the
same one-connection pool after claim.

The [upgraded shop](../../cmd/grail/testdata/release_sqlite.go) retries a
print job before a higher-priority waiter checks the committed
product count. [Plan checks](../../internal/sqlitejob/backlog_test.go) require
both queue indexes and a primary-key lookup for selected jobs.
[Writer measurements](../../examples/sqlite/README.md#writer-cost-across-queues)
cover two idle queues alongside one busy queue. They do not bound
writer wait across many deep backlogs.

## SQLite priority

The [Solid Queue trace](../../job/testdata/process_loss.rb) and
[SQLite claims](../../internal/sqlitejob/priority_test.go) take six jobs one
at a time, including tied priorities and both signed 32-bit extremes.
The original worker claimed ID 1 instead of 5. SQLite repeats with
127, 128 and 20,000 higher-priority future rows ahead of the work.
[Typed retry](../../job/sqlite/typed_test.go) preserves priority after a
terminal failure. The [released shop](../../cmd/grail/release_test.go) checks
the parked priority through its upgraded CLI. [Rollback](../../job/sqlite/transaction_test.go)
refuses to erase a pending nonzero priority.
[Writer timings](../../examples/sqlite/README.md#claiming-from-a-backlog)
cover the indexed prefix and the fallback. The single queue check does
not cover selection across queues.

## Clearing ready jobs

The [upstream trace](../../job/testdata/process_loss.rb) clears five ready jobs
from a second queue, preserves the future job and continues claiming
from the original queue. [TestClearAdmissions](../../job/sqlite/clear_test.go)
forces a claim and release, operator retry and backdated enqueue during
the first one-row page. A job ID ceiling and due-time cutoff alone
removed four jobs instead of two. The generation check preserves all
three new admissions. A subsequent atomic clear deletes them while
leaving the scheduled job, live and expired leases, parked failure and
unrelated queue intact.

[TestSQLiteJobRecovery](../../cmd/grail/jobs_test.go) aborts the second
two-row page and checks both the reported count and the remaining
work. [TestReleasedShop](../../cmd/grail/release_test.go) clears a paused
queue before retrying its parked job. The tests force transitions
with triggers and real SQLite files. They do not measure fairness
under sustained contention or cover concurrent schema downgrades.

## SQLite queue controls

Before the claim predicate changed, [TestPausedClaims](../../job/sqlite/admin_test.go)
took a retried label from a paused queue. Two WAL connections now
exercise a live claim, retry, new enqueue, future scheduling, renewal,
completion, unrelated mail delivery and expired lease recovery across
pause and resume. A separate test reads status before and after the pause
commits. [Migration tests](../../job/sqlite/transaction_test.go) reject dropping
an active pause and reapply the migration over a parked job.
[The CLI](../../cmd/grail/jobs_test.go) lists an empty paused queue and checks
repeated commands. The [upgraded shop](../../cmd/grail/release_test.go) pauses
before retry, checks one ready job, resumes and delivers.

The [live Solid Queue trace](../../job/testdata/process_loss.rb) claims one
job, pauses twice, observes 63 ready and no new claims, resumes twice
and claims the other 63 before the worker exits. This runs on PostgreSQL.
SQLite checks the same pause boundary locally. The tests do not measure
status query cost on large queues or coordinate a mixed-version rollout.

## SQLite failure recovery

[TestSQLiteJobRecovery](../../cmd/grail/jobs_test.go) initially failed with
`jobs require PostgreSQL`. The command now opens an existing SQLite file,
lists failures without decoding payloads and acts on a reviewed selection
in one transaction. A trigger aborts the second deletion. The first job
must still be available to retry. Wrong queues, duplicate IDs, malformed
IDs and stale generations cannot remove unrelated work.
[TestFailureGeneration](../../job/sqlite/typed_test.go) parks the same job twice
through a real worker and attempts discard with both generations.

A 350 ms writer blocked `jobs:retry` immediately on Campfire before the
CLI adopted the application's five-second busy timeout. With that wait,
Campfire (WAL) and Inventory (DELETE journal) each retried one parked
job and returned zero on replay. Under a longer WAL write, status stayed
readable and retry returned `SQLITE_BUSY` after 5.1 seconds with the job
still parked. TestSQLiteJobRecovery checks the timeout and write access
on two physical connections per inspection command and for retry.

The [release rehearsal](../../cmd/grail/release_test.go) parks a print job in
the first SQLite shop. After upgrade, the operator lists it, retries it
and attempts a stale discard through the generated launcher. The
[transactional consumer](../../cmd/grail/testdata/release_sqlite.go) delivers
once and then finds the queue empty. The [live Solid Queue comparison](#worker-loss-and-administration)
exercises retry and discard on PostgreSQL. SQLite's writer serialization
and generation check are verified locally.

## Worker loss and administration

[The live Solid Queue test](../../job/process_loss_test.go) starts a Ruby
process that installs the pinned queue schema, registers a worker, claims
64 jobs and exits without cleanup. A [second process](../../job/testdata/process_loss.rb)
ages the heartbeat and runs upstream pruning. All 64 jobs enter the
failures list with `ProcessPrunedError`.

[Grail's Unix supervisor](../../job/exec_unix_test.go) replaces a worker that
exits after a separately committed insert. The dispatcher survives.
The claim survives too. While paused, forced expiry changes the job's
status and `ClearReady` leaves it intact. On resume the replacement
commits a second insert with the same job ID and its own PID, then
acknowledges the job. Compare the [SQLite transactional label](../formal.md)
which survives four exits with one committed effect.

Starting from failed jobs, both the upstream probe and [Grail](../../job/admin_test.go)
run sixteen groups of four through opposing bulk retry and discard calls.
Each pair waits for a PostgreSQL blocking edge before the first operator
commits or rolls back. Both orders leave the expected 32 jobs ready with
reset counters and remove the other 32. Retaining the old attempt count
in a Go overlay failed the check. Grail identifies a failure generation
where Solid Queue selects jobs. These runs bound contention to two
operators and advance expiry explicitly. They cannot establish fairness
under continuous load. The changes affect verification only. Production
code, API, generated output and query counts are unchanged. Build and
allocation costs were not measured.

## Action Cable origins

[Real socket handshakes](../../actioncable/origin_test.go) reproduced an HTTP
origin accepted behind a trusted HTTPS terminator. The verified scheme
now controls the default. An untrusted peer supplying identical headers
gets the direct HTTP policy. Neither peer can change Host by forwarding
one. A separate native callback accepts a test device credential without
Origin, rejects missing credentials, and never receives cookies or
malformed browser origins.

[Action Cable's server predicate](../../actioncable/testdata/origins.rb) supplies
the decisions for six origins with two approved frontends. In
[Chromium](../../actioncable/testdata/origins.mjs), two ports share a cookie.
Only the approved page can connect. The Rails monitor reopens twice
after transient action errors. The second connection sees a rotated
identity and the third stops on revocation. This accelerates the stale
threshold to one second. It checks the retry decision and resubscription
on loopback, excluding production backoff timing and mobile transports.

## Action Cable termination

[Callback faults](../../actioncable/interruption_test.go) cover connect, heartbeat
check, subscribe, action, connection close and channel cleanup during a
retryable error. The first five escaped to the HTTP server and the last
requested a reconnect. The [Rails client](../../actioncable/testdata/client.mjs)
now observes `willAttemptReconnect: false` after an action panic. Rails
supports application exception handlers in connection/base.rb. Grail
uses explicit errors for recoverable cases and treats panics as terminal.

An unread net.Pipe stalls both sides of the upgraded socket. Shutdown
returns after 250 ms of virtual time with the transport read stopped.
[Revocation](../../actioncable/disconnect_test.go) cancels a blocked sender and
[identifier reuse](../../actioncable/lifetime_test.go) checks for late delivery.
A broken socket cannot guarantee delivery of a disconnect frame. Application
callbacks that ignore cancellation can outlive the caller’s shutdown deadline.

## Solid Cable drain

[SQLite batches](../../cable/messages_test.go) at 1,024 direct pairs and 1,025
packed pairs each produced one distinct creation timestamp across three
topics. Both use one INSERT with the database clock default. The existing
exclusive trim boundary check covers eligibility at the next nanosecond.

[Stalled maintenance](../../cable/writer_test.go) took 101 virtual seconds for
one active and 100 queued trims at a one-second timeout. With a shared
shutdown deadline the same store receives all 51 broadcasts and one
timed-out trim. Solid Cable waits for its background executor by default.
Grail bounds optional maintenance while preserving the accepted writes.
A custom store that ignores cancellation can still stall its goroutine.

[The PostgreSQL comparison](../../cable/solid_test.go) runs the pinned Solid
Cable writer, message model and two [listener threads](../../cable/testdata/solid_cable.rb)
alongside Grail's writer and shared stream. Both start with existing
messages. A barrier holds the second batch before insertion. One reader
consumes the first batch while the other waits and adds a second topic.
Shutdown starts with the final message still queued. Both writers reject
a later submission and flush batches of two, two and one. Each room
reader gets A, B, C and E. Only the new topic subscription gets D.
An overlay dropping partial batches failed on room position four instead
of five. Eight isolated database runs passed under the race detector.

Solid Cable closes the queue with `shutdown(wait: false)`. Grail cancels
the wait on `Close`. Both allow a later wait for completion. The Ruby
fixture steps listener sleeps explicitly, runs callbacks immediately and
disables trimming and encryption. It compares per-topic delivery, leaving
database failure, process death and subscriber executor scheduling outside
this check. Application code, APIs, generated files and production SQL
are unchanged. Build and allocation costs were not measured.

## Repeated labels under contention

[SQLite label sheets](../../examples/sqlite/sheet_test.go) request 100 alternating
copies of two products while another connection owns the WAL writer.
With a zero busy timeout, the old handler made 100 fetch reads and reported
100 warnings. It now makes one fetch read and reports one warning after
the batch lookup. The first request after rollback makes two fetch reads,
then the warm sheet needs only the batch. All three responses match.
A missing label followed by an unreadable encrypted hit leaves the miss
unpublished. The [Solid Cache comparison](../../cache/testdata/failsafe.rb)
covers transient failures per call. The sheet owns the fallback policy.

This adds 21 net application lines, one private printer and no framework,
generated code or public surface. Cache events count operations. SQL
statements, allocations, compile time and archive size were unmeasured.
There is no cross-request suppression or wall-clock bound.

## Cache expiration and listener probes

[Local cache tests](../../cache/local_test.go) replace a loaded backend entry
and delete a locally written one. Virtual time advances to half the TTL
and then to the deadline. PostgreSQL supplies remaining lifetime using
its own clock. SQLite and the local cache use the virtual Go clock.
[The PostgreSQL listener](../../cable/listener_test.go) observes two writes
after the transaction barriers and checks that the backend PID has not
changed. The context deadline bounds a missing probe.

[A waiting subscriber](../../cable/postgres_test.go) exposed duplicate reconnect
signals. A direct handoff left the one-slot buffer free for a second send
to the same subscription through another topic. The deterministic test
failed three times before the fix. Reconnect now collects unique targets
under the hub lock. Ordinary publications still visit just their topic.
The waiting receiver, coalescing and live PostgreSQL listener checks
passed 20 race repetitions with shuffle seed 1797411646827367000.

All three tests passed 20 shuffled race repetitions. A Go overlay
disabling local expiry returned the old value at the deadline on both
engines. Replacing the idle ping with a successful no-op timed out
waiting for the first write. These checks observe cache visibility
and transport progress, without asserting an exact network latency.

A temporary overlay extended [the warm cache plan](../../cache/expiry_plan_test.go)
with a single expired entry at the largest ID, then an expired entry
protected by a live lease at the smallest ID. PostgreSQL's forced generic
plan for a batch of 100 removed 19,999 rows by filter in both cases.
SQLite's plan searched the age and expiry indexes. The latter is plan
evidence only. Taking the first batch by each deadline can lose the
[oldest eligible IDs](../../cache/lifetime_test.go) when age order and insertion
order differ. Solid Cache samples from an ID prefix. Grail promises FIFO
among eligible rows, including when a sweeper skips locked rows. The
PostgreSQL [regression](../../cache/expiry_plan_test.go) now measures shared
blocks across selection **and deletion** under a forced generic plan.
A hash join used to scan all 20,000 rows a second time for a single
victim. On the same fixture, shared block accesses fell from 475 to 13
for the expired tail and from 270 to 9 for the leased head. A fresh
namespace touched four and an age victim behind the lease touched 17.
The test allows 100 to accommodate plan and page differences.

PostgreSQL probes up to 1,025 deadline matches, counting an entry twice
if it matches both indexes. A complete probe of at most 1,024 uses
primary key lookups, then rechecks both deadlines and the lease under
row locks. On overflow, a FIFO scan skips a locked head and a leased
second entry to find the third, even with 10,000 later TTL candidates.
This bounds the probe only. Overflow can still scan every live entry.
SQLite retains its indexed OR query. Both engines run the same
[mixed expiry histories](../../cache/lifetime_test.go).

The [live Solid Cache comparison](../../cache/testdata/expiry.rb) copies seven
creation times into a PostgreSQL temporary table. Both implementations
remove IDs 1 and 2 in a batch of two. With a batch of one, Solid Cache
looks only at IDs 3 through 5. Grail also reaches the old entry at ID 7.
The fixture avoids random ties and checks age eviction alone.

## PostgreSQL test isolation

[Pool regressions](../../internal/testdb/postgres_test.go) reproduced two
inherited planner statistics and next values 999 and 123 instead of
1 and 51 on the same reused database. An uncalled sequence now checks
both its last value and called flag. The initial inspection uses the same
query to find seed rows and sequence changes. Rebuild migrations for
seeded state and materialized views. The previous harness failed both
the seeded sequence and refreshed materialized view replays.

A rolled-back insert left 8 KiB in an apparently empty table. Dead rows
also distorted the [future job probe](../../job/dispatch_plan_test.go) across
repeated runs. The pool checks heap size alongside visible rows before
reuse. Ten consecutive probes on the cleaned fixture each touched three
buffers. Production tables with dead tuples can still need vacuuming.

Catalog probes cover forced row security, policies, table, schema and
function grants, extended statistics and collations. The latter two
grant checks already passed. An event trigger blocks schema reset.
The planner check counts visible user column statistics. It does not
compare histogram contents for equal counts. Lock-wait helpers give
callers without a deadline a 30-second limit.

Sampling a private full run on an M5 Pro every 200 ms observed a peak
of 45 client backends and 24 on any one database across 129 samples.
The cluster allows 500 connections. Sampling excludes the observer
and can miss spikes. Keep six concurrent tests per package in the full
and external suites. No per-pool cap was added on this evidence.

## Local disk publication

[Storage tests](../../storage/disk_test.go) interrupt staging and interleave
purge or a second writer before linking. An overlay replacing Link with
Rename failed TestDiskPublication by overwriting the winning file.
[SQLite inventory](../../examples/sqlite/photos.go) also races purge with
attachment and detachment under the writer lock. [Generated shops](../../cmd/grail/testdata/portrait.go)
compile the [guide](../../storage/README.md#local-disk), upload after a password
reset, reject a guest, serve both files, keep a linked portrait and sweep
it after removal. The uncompressed PNG returned 413 with the default
64 KiB request limit on SQLite. The [portrait controller](../../examples/guides/web/content/portrait.md)
stores the key on the user. The sweep fixture assumes serial requests.
No test simulates power loss.

## Direct browser uploads

[Chromium](../../examples/sqlite/testdata/photo.mjs) uses the pinned Rails
`activestorage.js` bundle with the [SQLite editor](../../examples/sqlite/direct.go).
It observes SHA-256 metadata POST, PUT 204, a second POST with the
hidden signed ID, a 303 and the decoded thumbnail. Another connection
checks the new product name and version. Run `bin/verify external` with
[Playwright](../../CORRECTNESS.md#running-the-checks) enabled.

[Direct upload tests](../../examples/sqlite/direct_test.go) follow Rails'
`direct_uploads_controller_test.rb` and `disk_controller_test.rb` cases
for checksum, content length, media type and token validation. The shop
also inspects decoded images, separates upload, edit and download grants,
and binds the edit to a principal, product and version. Removing the
principal check by overlay let another editor obtain a 303 instead of 404.
Four competing PUTs leave the same original. A premature attachment rolls
back the name update. After a stale edit the sweep removes the orphan and
a PUT cannot recreate it. Tests cover expiry at admission. An admitted
upload may finish after expiry.

The example adds 256 net application lines including the form, one editor
handler and no generated or framework code. The form and reservation each
load one product. The PUT uses no database connection. The final transaction
updates one versioned row and upserts one attachment. Authorization can
add its own queries. Build costs and allocations were unmeasured.
The [shop guide](../../examples/sqlite/README.md#direct-browser-uploads) describes
the JPEG and PNG policy. The browser case uses PNG on local disk. No remote
provider, MD5 client or resumable upload was exercised.

[Shared direct upload metadata](../../storage/direct.go) replaced the SQLite
editor's local decoder and response map. A PUT with conflicting media
headers returned 204 before the check. It now fails before publication.
[The fuzz target](../../storage/direct_test.go) sends parsed metadata through
JSON and an HTTP write/read round trip. Seeds caught whitespace trimming
and a header outside the browser byte-string range. A local 15-second
run completed 390,154 executions. The browser test separately runs the
real Rails client. The fuzzer does not run JavaScript.

The change adds 78 framework lines for the grant, parser, response and
header checks, removes 13 net production lines from the shop and adds
93 net test lines. SQL and generated records stay unchanged. Build size,
compile time and allocations were unmeasured.

## Multipart snapshot recovery

[Inventory tests](../../examples/sqlite/archive_test.go) run the
[upstream S3 cases](https://github.com/rails/rails/blob/72fd525d9c012ecfe8177eeeb7988000a7cd873b/activestorage/test/service/s3_service_test.rb#L224-L250)
with the [Rails S3 service](../../examples/sqlite/testdata/archive.rb) and its
Ruby SDK against a loopback server. Both clients transfer identical
3, 5 and 8 MiB objects, take the multipart path at 5 MiB and abort
on a rejected second part or completion. The server assembles the
manifest in order and checks part tags. The Go path also sends SHA-256
per part. The server validates those checksums in the upload and manifest.

Separate traces cut the connection during a part, cancel the caller,
refuse cleanup, return an XML error under HTTP 200 and lose the final
reply after committing the bytes. Go overlays removing abort or
accepting completion without parsing the body failed the rejected-part
and embedded-error traces respectively. A real SQLite snapshot made with
`VACUUM INTO` reopens after restore. A duplicate save checks the
existing bytes. Corruption blocks both retry and publication of a new
copy. A local Moto 5.1.17 rehearsal restored all three sizes and found
no unfinished uploads. These checks leave hosted signing, provider
lifecycle cleanup, transfers at the size ceiling and crash durability
of the destination filesystem unverified.

## Remote publication

[SQLite Inventory](../../examples/sqlite/publication_test.go) runs the
[Active Storage integrity cases](https://github.com/rails/rails/blob/72fd525d9c012ecfe8177eeeb7988000a7cd873b/activestorage/test/service/shared_service_tests.rb#L22-L43)
against Rails DiskService and a loopback bucket. Both leave no corrupt
object after a bad upload and return identical bytes on retry. DiskService
checks MD5 after writing. The shop checks SHA-256 before sending and
again against bucket metadata after conditional creation.

The HTTP origin drops a successful PUT reply and lies about the digest
on the next HEAD. An independent SQLite connection sweeps before retry.
A deferred foreign key fails at commit, then another transaction attaches
the same publication and downloads it before detach and deletion. A
separate barrier holds PUT across reservation expiry. The next sweep
collects the late object. Go overlays removing reservation consumption
or accepting any nonempty checksum failed the respective regressions.

A local Moto 5.1.17 rehearsal with SigV4 presigned URLs observed PUT
200 and retry 412 with matching HEAD checksums. Moto required the
signing transport to declare `X-Amz-Sdk-Checksum-Algorithm: SHA256`.
Without it, HEAD omitted the checksum and publication failed closed.
The rehearsal leaves hosted permissions, object versions and multipart
transfers unverified.

## Private remote originals

[SQLite Inventory](../../examples/sqlite/original_test.go) compares full downloads,
inclusive and exclusive Ruby ranges (`19..21` and `19...22`), clipping at
EOF (`2..999`) and a missing object against Rails DiskService. See the
[shared service tests](https://github.com/rails/rails/blob/72fd525d9c012ecfe8177eeeb7988000a7cd873b/activestorage/test/service/shared_service_tests.rb#L98-L104)
and [S3 range requests](https://github.com/rails/rails/blob/72fd525d9c012ecfe8177eeeb7988000a7cd873b/activestorage/lib/active_storage/service/s3_service.rb#L45-L66).

A loopback HTTP origin changes validators, ignores ranges, redirects and
truncates bodies. A second SQLite connection detaches or replaces a photo
while the origin pauses mid-body. Removing the final authorization check
with a Go overlay exposed the staged bytes in both cases. A separate
Moto 5.1.17 rehearsal used presigned HEAD and GET requests for a full
download and a three-byte range. These checks assume an already published
object and leave remote publication and hosted AWS permissions unverified.

## Remote photo mirrors

[The Ruby comparison](../../examples/sqlite/testdata/mirror.rb) runs Rails'
[MirrorService](https://github.com/rails/rails/blob/72fd525d9c012ecfe8177eeeb7988000a7cd873b/activestorage/lib/active_storage/service/mirror_service.rb)
on two temporary disk roots without blob metadata. It checks the
[upstream cases](https://github.com/rails/rails/blob/72fd525d9c012ecfe8177eeeb7988000a7cd873b/activestorage/test/service/mirror_service_test.rb)
for reading from the primary and preserving an existing copy. Pausing a
copy after reading and deleting through a separate service instance
leaves a mirror with no primary when the copy resumes. Repeating delete
removes it.

[SQLite Inventory](../../examples/sqlite/mirror_test.go) pauses an HTTP PUT,
detaches through another connection and sweeps while the transfer is
pending. An acknowledged late write is removed immediately. Removing
the post-upload check with a Go overlay failed that trace. With a canceled
request, the server finishes after the caller returns. Another pass finds
and removes the abandoned key. A separate trace covers refused writes,
lost acknowledgements, stale thumbnail links, shared references and a
failed delete. Concurrent passes race conditional creation. Pagination
checks include an opaque token, a loop and unrelated keys.

A local Moto 5.1.17 S3 rehearsal used a temporary Go overlay and a
loopback bucket. Three passes issued one PUT, skipped the existing key,
then deleted it after sweep. An independent boto3 listing found no keys.
The regular tests inject HTTP faults and run the Ruby comparison in
external mode. They leave hosted credentials, multipart uploads,
versioned buckets and restoration from a remote primary unverified.

## Interrupted photo publication

Rails' `activestorage/test/models/blob_test.rb` checks that purge preserves
an attached blob and deletes variants after release. DiskService copies
directly to a key. [SQLite inventory](../../examples/sqlite/photos.go) publishes
checked bytes by hard link. An overlay exited two child processes after
linking the original and thumbnail, before deferred unlink. With two
products attached, sweeping left four names before the fix and two after.
The extra hard links shared bytes with the originals. An interrupted
competing PUT can also leave independent bytes.

[The regression](../../examples/sqlite/photos_test.go) recreates both states,
detaches one product and pauses a fresh upload through a pipe. The
sweeper sees an old directory timestamp. It removes the three stale
names, preserves the newer upload and both published files, and removes
the directory after final detach. The test bounds recovery on a local
filesystem with a [grace period](../../examples/sqlite/README.md#shared-product-photos).
It does not cover power loss, remote providers or indefinite stalls.

A local overlay benchmark swept two attached directories with one
thumbnail each and no abandoned files. Three runs of 500 sweeps on
Go 1.27.3, M5 Pro, six processors took median 42 → 80 µs, 7,991 → 12,212
bytes and 127 → 163 allocations per sweep. The additional directory reads
run outside the writer transaction. Each eligible directory still needs
one reference check. The example gained 34 production lines. No new
framework concepts, framework code or generated code. Build cost was
unmeasured.

## Attachment downloads

[The streaming comparison](../../storage/serve_test.go) invokes Rails'
`ActiveStorage::Streaming` with the default one-range policy and a
ten-byte in-memory blob. Compare status and partial bytes for nine
ranges. The probe supplies the controller response methods and blob.
It does not cover Rails routing or service credentials. Before the
change Campfire served the whole file for `bytes=` and returned 206
for a zero-length suffix. SQLite returned the entire PNG for a prefix.
Both now use [the shared handler](../../storage/README.md). A faulting reader
checks that range seek diagnostics stay private and early EOF aborts a
committed response. Client disconnect reporting remains with the server.

Grail serves every original as an attachment. Only generated PNGs use
the inline path. Both examples bound uploads to 5 MiB. The helpers
stream larger files without Rails' buffered 100 MiB range limit.
The two functions add 85 framework lines and remove 15 net application
lines. Generated code and SQL are unchanged. Compile costs, binary size
and serving allocations were unmeasured.

Avatar replacement (`PG/profile_test.go`) checks the staged
PNG inside a savepoint and the previous image over HTTP on a separate
connection before and after outer rollback. A malformed upload leaves
the old image intact. A revoked session cannot remove it. A successful
replacement survives an attempt to delete by another URL. Removing twice
returns to the profile and restores the default image.
Chromium (`PG/testdata/password_reset.mjs`) submits the
multipart form, decodes the PNG and removes it without saving an unrelated
bio edit. Each user owns one PostgreSQL row. This does not exercise
shared blobs or asynchronous purge.

Campfire PostgreSQL and HTTP tests (`PG/media_test.go`)
verify full and partial reads, revocation, replacement and deletion.
A response writer commits a change after receiving the first 512 bytes.
The following read stops even if the user rejoined the same room.
An upload rolled back after file insertion leaves no message, file or
pending job. Campfire accepts uploads inside the application, so there
is no separate direct-upload staging area to sweep.
Transfer costs and limits (`PG/PORT.md#download-cost-and-revocation`)
cover buffered and chunked reads.

[SQLite product photos](../../examples/sqlite/README.md#shared-product-photos)
use a local disk service. Active Storage protects shared blobs with a
foreign key and purges files after destroying the blob row. The inventory
shop stores one reference per product. Its sweep takes an immediate writer
transaction per eligible directory and checks the indexed references
before unlinking. Attach checks the original under the same writer lock.
One product can revoke a signed link without deleting another product's
image. Reattaching the same file issues a fresh token.

[Two-handle tests](../../examples/sqlite/photos_test.go) force SQLITE_BUSY
during an uncommitted attach, then retry cleanup after commit. They
exercise short reads, checksum failure, corrupt images, unclaimed uploads,
rollback, concurrent thumbnail requests, replacement and last-reference
purge. Disk writes can outlive rollback, unlike Campfire's row. Only local
filesystems with hard links were exercised. The tests do not establish
power-loss durability or remote provider recovery.
Keep the locking and cleanup policy in the application. Neither storage
strategy needs a common provider interface to exercise these behaviors.

[TestPhotoDecodeBudget](../../examples/sqlite/photos_test.go) pauses two
imports inside a registered image decoder. A thumbnail on another handle
used to enter a third decoder and a direct PUT published concurrently.
Both now wait. Canceling the PUT leaves nothing attachable and the signed
retry succeeds. A cached thumbnail remains readable throughout. This
bounds simultaneous decodes per process. Peak RSS, the number of queued
requests and disk usage remain outside the test.

The original shop trial added 188 application Go lines, one table and 195 net generated
lines. Grail adds no framework code or public concepts. Attachment costs
one upsert. Each valid thumbnail request uses one lookup, including cache
hits. Three runs of BenchmarkProductPhoto at 200 requests each on Go
1.27.3 darwin/arm64 measured median 35 µs, 6.5 KB and 86 allocations for
a cached PNG. Regenerating from a transparent 512×8 original including
removing the previous thumbnail took 521 µs, 1.21 MB and 172 allocations.
These include HTTP routing and recording, excluding network transfer.

Three alternating direct compiles of SQLite inventory with six compiler
workers against efd4ddd grew from 57.42 to 69.55 MB and median 1.267 to
1.573 seconds. The fifth table raises schema count by 25% and archive
size by 21%. The generated product also gains an association. This changes
the application schema, leaving fixed-schema D25 comparisons separate.
Host load during compilation and full edit-to-test time were unmeasured.

### JPEG orientation

[Thumbnail](../../storage/file.go) fits the display dimensions and applies
the transform while scaling. DecodeImage still returns stored pixel
order and checks the original dimensions before decoding. The
[reader](../../storage/jpeg.go) looks for orientation in the first Exif APP1
segment before the scan, in the primary TIFF directory only. Missing,
invalid or unsupported orientation leaves the pixel order unchanged.
TIFF files, HEIF, XMP and orientation in other image formats remain outside
this check.

[Six labeled cells](../../storage/jpeg_test.go) check positions at two sizes,
for both byte orders and all eight orientations. Before the change the
mirror test found A where C belonged. Truncated directories, offsets
outside the segment, unrelated APP markers and corrupt fields exercise
fallback. [FuzzPreview](../../storage/file_test.go) also probes the header walker
when the full decode fails.

Rails' Active Storage Vips analyzer tests swap axes for orientations
5–8. At a 1200×800 limit, all four racecar JPEG fixtures used to produce
1200×800. The rotated and mirrored-rotated files now yield 533×800.
[Rails Campfire](../../examples/campfire/testdata/grail_room_routes_test.rb)
and [Grail](../../examples/campfire/web/attachments_test.go) preserved the
rotated original and rendered portrait dimensions matching the preview
to the nearest pixel. Re-uploading repaired a stale PNG and its dimensions.
Omitting the dimension update failed both room and message page checks
even though the PNG was correct. [SQLite](../../examples/sqlite/photos_test.go) previously served the
old cached PNG. It now returns 171×256 on the first and subsequent reads
and sweeps both earlier formats. A manual `vips thumbnail` comparison on
the mirrored-rotated fixture confirmed 171×256. [Fit tests](../../storage/file_test.go)
also cover half pixels, narrow images, oversized bounds and no enlargement.
A 49×20 source used to yield 29×11 here. Vips and the new integer fit
both give 29×12. Automated tests use fixed geometry and do not require
libvips or compare encoded bytes across processors.

Three samples of three operations on the ordinary racecar JPEG on Go
1.27.3 darwin/arm64 with one processor gave medians of 137.6 ms before
and 134.5 ms after, both 41,294,136 bytes and 496 allocations per preview.
Treat the timing difference as noise. The change adds 112 net framework
lines and three SQLite application lines. It adds no dependencies, public
types, generated code or SQL. Compile time and archive size were unmeasured.

## Internal view compiler

[Block tests](../../internal/view/view_test.go) cover typed bindings, nested and
skipped bodies, contextual escaping, ignored callback errors and shared
template execution across 50 concurrent cases. [Stockroom](../../examples/store/web/controllers/view_test.go)
compares 32 rendered forms against the previous template after normalizing
the position and markup of the PATCH override. All four [Stockroom pages](view-study.md#stockroom-page-rendering)
use typed entries. [A missing token](../../examples/store/web/controllers/products_controller_test.go)
fails inside the editor after staging a notice and cookie deletion.
The retry receives the notice. The [view verification plan](../roadmap.md#evidence-required-for-the-view-layer)
tracks the remaining browser, reference, reload and layout checks.

## Response boundaries

The [generated PostgreSQL shop](../../cmd/grail/testdata/failures.go) uses
[`report.Single`](../../report/README.md#handling-a-rejection) before matching a
stale write or duplicate email. Both survive a single-child join. Cancelling
rollback changes 409 and 422 to 500 with both causes in one unhandled report.
Rails rescue handlers follow a single exception cause. Go joins can branch,
so the application leaves the whole failure intact at a fork. This check
does not establish which statement caused a constraint violation.

The four examples and generated scaffolds use `report.IsOnly` for 56
sentinel checks. TestIsOnly rejects even two copies of the same error.
Replacing the helper with plain `errors.Is` made TestMessageEditRollback
return 422 on a failed SQLite rollback. Generated PostgreSQL and SQLite
shops exercised the same helper for stale edits and authentication.

[Local redirects](../../web/redirect.go) accept root-relative paths.
They reject absolute URLs even with a matching host. Rails
`ActionController::Redirecting#url_from` also permits matching hosts.
Validate percent escapes once. Reject controls and literal backslashes
anywhere. Reject network paths, dot segments and encoded backslashes in
the path. Preserve encoded backslashes in queries and fragments. This
avoids Go's path cleanup turning `/items#part/../section` into `/section`.
[Redirect tests](../../web/redirect_test.go) cover failure after
staging a cookie. [Chromium](../../web/testdata/redirect.mjs) uses
trusted proxy headers, rejects unsafe inputs and follows POST with GET
for both 302 and 303. DELETE stays DELETE after Campfire's explicit 302
and becomes GET after Stockroom's default 303. Run `bin/verify external`
with Playwright configured. The same browser checks cover direct handlers
and staged actions. Forcing 303 in `web.RedirectTo` broke both the status
test and Chromium's DELETE check. The generated shop staged a 307 and
discarded its header for a rejected destination. Both Campfire ports
use the explicit status in place of local `found` wrappers. Once's session,
search and message controllers passed 47 tests with 263 assertions.

[Buffered responses](../../web/response_test.go) match a direct
Go server when a renderer changes a cookie slice and adds a second cookie
after WriteHeader or the first Write. Staging begins with a copy of
middleware headers. Add preserves earlier cookies, Del removes defaults
and Set replaces them. Through FormProtection, ServePrivate now sends
only `private, no-cache` on both 200 and 304. Previously the middleware
default `no-store` survived alongside it. Following
Action Controller's `metal/head.rb`, 204, 205 and 304 reject nonempty
bodies before the outer writer receives any headers. This includes 205
even though Go's HTTP writer permits a body there. Use direct handlers
for informational responses and trailers.

[Revalidation](../../web/response_test.go) covers a changed
template, an encrypted notice appearing and disappearing, and deleting
the notice cookie even on 304. Message edits (`PG/messages_test.go`)
exercise layout-free frames, 422 redisplay and preserving an existing
Accept variation. The same suite covers empty timelines (204) and
viewer-specific validators. Sign-in (`PG/campfire_test.go`),
[stale edits](../../examples/store/store_test.go) and
invitation limits (`PG/limit_test.go`) exercise 401, 409
and 429. Turbo Streams (`PG/notices_test.go`),
SSE (`PG/events_test.go`) and
audio ranges (`PG/media_test.go`) still use direct handlers.

## Controller filters

[Trace comparisons](../../web/filters_test.go) run a typed page, an explicit
response and an alias against [Action Pack](../../web/testdata/filters.rb).
They cover inherited skips, selectors, three halt points and interleaved
before, after and around methods. The final X-Trace header must match
the callback sequence, including around methods unwinding after a halt.
A separate Go check combines a middleware cookie, a staged action
cookie and an after filter cookie. Late writer edits stay out of the
response. Injected lookup, action, render and
callback faults leave the outer writer untouched. A barrier holds a
misused continuation open while the wrapper returns. Failed, repeated
and retained continuations cannot publish a failed action.

[Binding checks](../../web/filter_binding_test.go) overlap requests, reject
unknown selectors and prevent direct dispatch from bypassing an inherited
check. An embedded type alias beside a named field of the same type
exposed a lookup panic. The binding now follows the anonymous field. A controller that
shadowed ViewSnapshot could also conceal a shared pointer. Registration
now checks the request setter itself.
[Stockroom](../../examples/store/web/controllers/products_controller.go) uses the same check on
resource and custom actions. See [costs](view-study.md#controller-filter-costs).
Direct HTTP routes, streaming and application database commits stay
outside the buffered action boundary.

## Controller dispatch

Malformed cursors and product searches returned unfiltered pages before
[D128](DECISIONS.md#d128-parse-controller-queries-once). TestBotHistory,
TestMessageHistory and TestProductRequests now require 400. Ignoring
ParseQuery errors in an overlay let the ID filter run and return 404 in
[TestControllerQuery](../../web/resource_filter_test.go). Generated shop tests
passed on both engines.

[Conditional GET](../../web/content_test.go) checks status and render counts
against [Action Pack](../../web/testdata/conditional.rb) with strict freshness
and a strong ETag. Each side issues its own opaque tag. First reads,
exact matches, lists, wildcard and a new revision agree. Go also accepts
a weak match for If-None-Match where Rails uses literal equality.
Native tests cover HEAD, ranges, a failing If-Match taking priority and
discarding partial output when the deferred renderer fails.
Timeline cases (`PG/web/message_view_test.go`) compare
the bytes against the original HTML template across 288 combinations.
No validator can name two different outputs in that set. Independent
edits to the timeline, article and nested file partial invalidate an old
tag. Neither this check nor a digest can detect a Go helper edit if the
application neglects to change its revision.

[Campfire message dispatch](view-study.md#campfire-message-dispatch)
compares the controller with the shared HTTP guards. The required
reload regression (`PG/web/reload_test.go`) pins one
template tree before authentication and checks 200, 200, 304 with
one private cache policy. Message tests (`PG/messages_test.go`)
cover ownership, revocation while waiting to write, validator reuse
across viewers and Turbo frame rejection. A missing Turbo entry (`PG/web/failure_test.go`)
leaves the body, content type and middleware variation untouched.
Broadcast failures (`PG/web/message_stream_test.go`)
have a separate publication boundary.

Campfire documents (`PG/web/document.go`) register an
explicit messages layout. The edit frame uses a bare entry.
[Layout tests](../../web/views_test.go) check escaped titles, ordered body and
footer, invalid paths and retention after a failed reload.
Article tests (`PG/web/fragments_test.go`) cover shared
HTML, including bypass for viewer controls. [Both fresh shops](../../cmd/grail/testdata/preview.go)
exercise the same layout and fragment API outside Grail's module. The
[import check](../../tools/testlog/inventory_test.go) has no exceptions for
direct production imports under `github.com/mbriggs/grail/internal/`. This says nothing
about private test infrastructure or transitive imports.

Against 2b7673f the public layout function and three type aliases added
24 framework lines and removed seven net application lines. No queries
or generated sources changed. Three short BenchmarkRoomDocument runs
with 40 messages on Go 1.27.3 darwin/arm64 measured 7,480 allocations
before and 7,479–7,480 after. Campfire web archives were 133,713,368 and
133,709,260 bytes respectively. Concurrent suites preclude a timing claim.

Campfire profiles (`PG/web/profile.go`) bind a typed
`web.Page` under the templates root. The response consumes the alert
inside the buffered write. Profile tests (`PG/profile_test.go`),
the Action View radio comparison (`PG/web/profile_test.go`)
and Chromium appearance flow passed. Layout selection still follows
the controller name. The old internal dispatch adapter now builds only
as a test fixture. No shipped example imports it. The change adds no
queries, framework API or generated code. It moves the rendering
fixture to tests and adds explicit root selection in Campfire.

[Stockroom](../../examples/store/web/controllers/application_controller.go) binds four typed entries
with `web.LoadViews` and renders against the snapshot pinned at dispatch.
Show prepares the subscription form only on a successful out-of-stock
lookup. A rejected subscription keeps its submitted fields. The
[import check](../../tools/testlog/inventory_test.go) now rejects all direct
production imports from Grail's internal packages in Stockroom.
The race suite and Chromium product flow passed on PostgreSQL.

The switch from the private adapter added three production Go lines
and removed the implicit action wrapper. Framework code, generated code
and queries stayed unchanged. Three short runs of BenchmarkCreateRejected
on Go 1.27.3 darwin/arm64 measured 281 allocations and about 17 KB per
request both ways. The web archive fell from 28,433,014 to 28,297,216 bytes.
Compile time was not isolated.

[HTML resolution](../../internal/view/resolver_test.go) compares an escaped
page, partial and layout with Rails. Both examples use `.html.grail`.
Missing HTML sources cannot fall back to a text or foreign handler.
See [lookup and build cost](view-study.md#html-lookup-and-http-build-cost)
for the current limits.

[Helper diagnostics and rename checks](view-study.md#helper-validation-and-renames)
cover the inactive audio branch and an application-defined block helper
used both during named capture and in a shared fragment. Run
`go test -race ./internal/view ./internal/campfirepg/web -run 'Test(FragmentViewerIsolation|AttachmentHelperDiagnostics)$'`.
These checks catch invalid markup at load time. Go tooling still leaves
references inside view files untouched.

[Stockroom in Chrome](../../examples/store/testdata/products.mjs) submits
native forms through the real router. A 422 preserves raw text and links
the count error to its input. A corrected create consumes its notice
once. Two tabs then submit the same version. The winner restocks the
product and the 409 page preserves the losing draft until reload.
A third tab retries an invalid subscription after the restock. The same
submission that previously showed a 422 with an editable email now
redirects to the current product without a confirmation.
[PostgreSQL assertions](../../examples/store/browser_test.go) check one product,
one revision and one pending restock. Run `TestBrowserStockroom` with
the external suite. The requests are ordered to test staleness, not lock contention.

[Stockroom HTTP tests](../../examples/store/store_test.go) cover invalid IDs,
rejected creates without an insert, escaped redisplay, 303 redirects and
destination notices across replicas. Deleting through the same
[member handler](../../examples/store/web/routes.go) rejects missing or repeated
versions (400) and stale versions (409) before a current delete succeeds (303).
Campfire profiles (`PG/profile_test.go`)
load the authenticated viewer and their rooms. Both use the [public dispatcher](../../web/controller.go).
The [fresh shops](../../cmd/grail/new_test.go) on PostgreSQL and SQLite call a
typed Show through `web.Page`. Create renders New on rejection.
[Public view tests](../../web/views_test.go) cover reload during an action and
discard staged responses on unknown names or mismatched data.
[TestBrowserDevelopmentViews](../../web/development_test.go) exercises the
application loader independently of the PostgreSQL room fixture. Rails
Campfire enables development reloading through Action View’s resolver.
Grail keeps serving the last valid page after an invalid edit. Chromium
checked escaping and 40 rows over five edit cycles and caught a loader
that stopped watching the file after a rejected edit.
The [shop comparison](view-study.md#generated-typed-pages) records
the rendered screens and allocation cost.
A [loopback server](../../web/controller_test.go) follows a halted request,
a write redirect, one-shot flash, private revalidation and a 204.
The client checks that the private policy replaced middleware no-store.
[Dispatcher tests](../../web/dispatch_test.go) overlap requests,
cancel at three points and inject action and nested render failures.
They reject nil and shared controller parents before assigning Request.
Applications remain responsible for synchronizing shared dependencies.
A panic propagates without publishing the staged response. Middleware
cookies survive. This covers buffered dispatch with existing templates.
Streaming handlers and database writes have separate commit boundaries.

[Typed entry tests](../../internal/view/entries_test.go) validate a shared layout
for two controllers and a badge for HTTP and standalone rendering.
When a method hides a promoted field, `{{ view.Brand }}` used to invoke
the method implicitly. Reload now rejects that selector on controllers
and loop elements. The previous template can still use `view.Brand()`
and `view.ApplicationHelper.Brand` to select the two values explicitly.
An invalid edit template or request-only dependency in the shared badge
leaves the previous snapshot installed. A barrier forces a successful
reload between page and badge rendering. Layout, page, Go helper and
literal partial stay on one revision. The next page and standalone badge
see the new templates. [Passing the live set](view-study.md#passing-a-live-template-set)
instead reproduced a mixed page.
[Application measurements](view-study.md#typed-view-entries) cover
the mixed rendering path. Public page actions pin their snapshot. File watching remains open.

The [fresh SQLite scaffold trial](view-study.md#fresh-scaffold-helper-trial)
compared a shared stock label on Show and in a request-free card across
three overlays. The generator now emits shared helpers and HTML pages.

[Loop tests](../../internal/view/loop_test.go) compare nested collections and
conditional helpers with a Go traversal. They cover array and slice
inputs, empty branches, lexical scope across callbacks, URL filtering
and rejection of block calls in attribute and script contexts.
Campfire requests (`PG/rooms_test.go`) check both sides
of a direct conversation in the profile (`PG/web/templates/profile.html.grail`).
[Layout selection](../../web/layout_test.go) compares controller
ancestry, explicit choices and suppression with Rails. Campfire now binds
its profile layout (`PG/web/templates/layouts/profile.html.grail`)
and page together. [Named content tests](../../web/dispatch_content_test.go)
check nested capture against Action View, compare four-write histories
with a backwards scan, and pause a render after it captures its head slot.
A layout read failure leaves the snapshot in place. After correction,
the next request finishes on the new page, slot and layout before the
first resumes on its original versions. Parse and type errors also leave
the previous snapshot live. Run
`go test -race -count=50 -run 'Reload|LayoutFailure|PinnedEntryTree' ./internal/view ./web`.
A layout execution failure discards the redirect, cookie and body both
when returning a string and when [writing directly into dispatch](view-study.md#writing-the-profile-layout-into-dispatch).
[Costs and limits](view-study.md#named-content)
include the direct-string title difference and the legacy head helper.
The example embeds files. Reload tests use a mutable fixture filesystem.

[Conditional rendering](../../internal/view/condition_test.go) matches Go's
branch and exact helper call order over four boolean inputs. Invalid
conditions in alternate branches fail reload before publication.
The tests distinguish nil, empty and populated slices and a non-nil
pointer to false. Campfire profiles (`PG/web/profile_test.go`)
show a separator only when both room groups are present. The supported
[condition grammar](view-study.md#checked-conditions) is deliberately small.

[Action View](../../internal/view/partial_rails_test.go) and Grail render the
same nested labels and skip the same conditional body. Following
Action View’s `test/template/render_test.rb` runtime error cases, fail
before yield, inside a nested partial and after yield. Both preserve the
cause, stop at the failing call and render cleanly on reuse. Grail also
returns no partial bytes. The comparison excludes exception formatting
and runtime source positions. [Nested loops](../../internal/view/loop_test.go)
check captured names and skipped bodies against ordinary Go loops. Run
`GRAIL_RAILS_ROOT="$PWD/../rails" bundle exec go test -count=1 -run 'Partial|LoopScope' ./internal/view`
from the repository root with `BUNDLE_GEMFILE` pointing to
[the reference bundle](../../tools/reference/Gemfile). Grail requires a
literal path and one yield site for a wrapper. TestRailsPartialScope
also compares a wrapper and nested icon without inputs. The yielded
block retains its caller’s locals and escaping. TestPartialValidation
rejects implicit access to the caller’s data inside a partial.

[Partial tests](../../internal/view/partial_test.go) reject references to caller
locals, recursion, missing or duplicate yields and invalid nested reloads.
A fuzzer compares nested URL, attribute, script, textarea and text contexts
with handwritten html/template. [Source and block fuzzers](../../internal/view/escape_test.go)
mutate both page and partial source, then check repeatable output and
helper counts for accepted inputs. A second generator keeps the grammar
valid and compares yielded strings in varying sequences of text,
attribute, URL, JavaScript, CSS, textarea and template contexts with
plain html/template. These checks cover translation and repeatability.
They cannot detect a browser parsing difference shared by both renderers.
`TestPartialEscapeLocations` checks that an unmatched URL context in
one branch rejects the template and names the original tag across
partial, yield and helper boundaries. See [diagnostic limits](view-study.md#partial-scope).
Run `bin/verify fuzz` or focus on `FuzzViewSource` and `FuzzBlockEscaping`.

[Dispatch tests](../../web/dispatch_test.go)
reuse a request-aware badge from a page, Go helper and action. The
[application trials](view-study.md#partial-scope) share a form
wrapper and room links. These results apply to templates compiled together.
A Go helper returning trusted HTML still owns its markup boundary.

[Callback tests](../../internal/view/callback_test.go) use `testing/synctest`
and channels to hold a body open during a second call or helper exit.
Overlapping calls invalidate the render, a late call cannot run the
body and ignored failures survive a retry. The renderer waits for the
active body even on panic. These checks establish [callback lifetime](view-study.md#callback-lifetime)
without identifying the goroutine that invoked the callback.

## Routing and request preparation

[Resource routes](../../web/routes_test.go) run the same requests against
ServeMux and Rails Journey. The local test checks both nested IDs, all
seven actions and PUT and PATCH for updates. It checks numeric links
separately. [D58](DECISIONS.md#d58-keep-resource-registration-in-the-route-tree)
removed 21 net framework lines and a duplicate test controller. Existing
applications here and generated shops already used explicit actions.
The change removes one interface, a function and a method. It changes
no generated files or database work. Build and allocation costs were
unmeasured.

Room recognition (`PG/web/room_routes_test.go`) sends the
same paths and verbs to Campfire's production muxes and a live Journey
route set limited to the relevant resources. Each case names the expected
Go pattern and Rails action. Previously the administration mux won GET
and HEAD for `/rooms/opens/@43` and `/rooms/closeds/@43`. It also accepted
an empty anchor and treated an encoded slash as a path separator.
HTTP checks (`PG/web/routes_test.go`) distinguish missing
paths from 405 responses with Allow across both muxes. Journey reports
no action for either. Authenticated requests (`PG/messages_test.go`)
check actual timeline and edit behavior. Route recognition alone says
nothing about membership or whether an ID is valid.

The fix adds nine net production Go lines in Campfire. Framework code,
public concepts, generated files and database statements for unchanged
routes stay the same. Compile time, archive size and allocations were
not measured for this routing change.

[Route sets in Go and Action Dispatch](../../web/negotiate_rails_test.go) select
JSON on `/up.json` even when the client requests HTML. Both keep dotted
parameters intact with the Rails suffix disabled. Without Accept, Rails
still infers JSON from a filename ending in .json. Grail takes the first
offer on a negotiated route. Campfire (`PG/directory_test.go`)
registers its JSON endpoint explicitly.

Message edits (`PG/web/preparation_test.go`) exercise the
public router with two users on PostgreSQL and observe entry into the
typed handler separately. Missing and invalid sessions redirect before
parsing IDs. Only an invalid session clears both cookies. Bad IDs halt
before lookup. A mismatched room or missing message returns 404 after
entry. A reader without edit rights gets 403 and never receives the body.
A signed-in guest request redirects home before invitation lookup.
Upload slots (`PG/web/uploads_test.go`) reject excess files
with 503 and Retry-After before the handler runs.

Rails stops before callbacks when the controller has performed a response
(`actionpack/lib/abstract_controller/callbacks.rb`). Campfire's Go guards
return without calling the next function. A Go overlay replaced onMessage's
inRoom wrapper with explicit setup after authentication. Both passed the
edit, attachment and reachability tests. Keep inRoom because explicit
setup repeated ID parsing and error handling. Keep scoped reads and edit
permission in the operation.

[Rails Campfire](../../examples/campfire/testdata/grail_setup_trace_test.rb)
and the Rails authentication generator store a return URL in the session.
After a failed sign-in, a background GET changed Rails Campfire’s destination
from account settings to a room. [Chromium](../../examples/campfire/web/testdata/login.mjs)
kept the original query in Grail’s form. Removing it on retry sent the
browser to the room and failed the test. The destination grants no access.

The same Rails probe confirmed that password resets and session transfers
consume the saved room URL once, including its query. Both Grail handlers
initially redirected home. A link can open on another device, so Campfire
keeps the path in a 15-minute encrypted browser cookie. Rails uses
`session.delete`. Grail uses `EncryptedCookie.Take` and gives the login
form precedence. Counting background fetches sent Chromium to a different
room in [the transfer test](../../examples/campfire/web/testdata/transfers.mjs).
Campfire ignores requests marked as background loads and Turbo frames.
Generated apps require a separate login after resetting a password, so
the link policy stays here. Five Rails probes passed 36 assertions and
16 Go tests passed under race, including Chromium login and transfer.

RedirectToLogin pairs with ReturnTo. It replaces five lines with one in
Campfire and [generated authentication](#editable-session-handlers), removes
one generated import and adds 19 framework lines including docs. Both
generated database variants passed. No additional queries. Building the
response took 1 allocation for home and 5 for a query before and after
(12 to 22 ns and 263 to 280 ns). Campfire’s web archive grew from
149.13 to 149.24 MB with Go 1.27.5 and -dwarf=false. Single rebuilds
took 8.0 and 9.8 seconds under concurrent verification, too noisy to
attribute the difference.

[Missing snapshots](../../internal/view/fragment_test.go) reject typed HTML,
text, dynamic execution and fragment lookup without output. A nil store
or typed nil store pointer also rejects a registered fragment. A
[controller without a request](../../web/views_test.go) can render GET forms
but cannot generate a local write token.

[Interrupted delivery](../../web/report_test.go) records every status and byte
attempted by a controller route, including implicit 200, explicit 201,
short writes, canceled requests and a writer returning a lookup sentinel.
After two bytes, the old handler attempted a 500 or 404 and appended an
error page. The same cause before commit still permits a generic 500.
Wrapping and joining a cleanup failure preserves reporting. The marker
uses the reporter’s bounded 64-node error walk. A simulated writer cannot
prove which bytes a remote peer received.

[Invalid IDs and wrapped missing rows](../../web/report_test.go) map to 404.
A second cause overrides the usual missing row, request size and canceled
request handling. The reporter receives both causes in one error.
`go list -deps ./web` no longer includes pgx. The tests keep a direct
check that pgx.ErrNoRows wraps sql.ErrNoRows.

## Message views and assets

[Room benchmarks and Chrome reloads](view-study.md#campfire-render-measurements)
check byte equality across three timeline renderers and whole-room
output under concurrent hits and misses. The editable fixture exercises
literal, field, invalid and corrected headings. The application still
embeds templates. No timing threshold runs in CI.

[Health](../../web/server_test.go), autocomplete (`PG/directory_test.go`)
and message streams (`PG/notices_test.go`) use the same
[selector](../../web/README.md#response-formats). Existing explicit JSON paths
ignore Accept and omit its Vary entry. The [live Rails comparison](../../web/negotiate_rails_test.go)
pins both strict and legacy Action Dispatch behavior. Grail honors
zero-weight exclusions and thousandths, treats XML aliases separately
and matches application/* against application types only. The caller
chooses a fallback or 406. [Weight permutations and fuzz tests](../../web/negotiate_test.go)
exercise repeated fields, quoted commas and raw headers.

[Controller negotiation](../../web/negotiate_test.go) preserves existing Vary
fields. The previous HTML wrapper duplicated mixed-case Accept and
appended to a wildcard. Live Rails also varies on X-Requested-With,
which Grail ignores. Stockroom's PostgreSQL patch and Campfire's SQLite
message and emoji actions now use one call in place of two. No generated
code or queries changed. [Message administration](../../examples/campfire/web/messages_test.go)
rejects a stream-only editor frame before writing and compares a successful
standalone edit with the broadcast. Eight Once edit and deletion tests
passed 46 assertions.

On Go 1.27.3 darwin/arm64, an in-place comparison to the old Prefers
helper used the three BenchmarkNegotiate headers, three 300 ms samples
each. Median JSON selection fell from 63 to 42 ns and one allocation to
zero. Browser selection fell from 344 to 321 ns and six allocations to
four. The weighted pair rose from 268 to 282 ns at four allocations.
These are selector costs only. The change adds no queries or generated
code. The private two-format helper is gone.

Campfire message rendering (`PG/web/message_view_test.go`)
compares timeline markup and append, replace and remove streams with the
previous Go templates. Concurrent owner, member and administrator renders
check edit controls on pages and their absence from shared streams.
Timeline, search and append reject a missing creator, boost collection or
booster without emitting partial HTML. An empty loaded collection renders.
Nested viewer references fail at load time for the standalone receiver.
The [cost comparison](view-study.md#request-free-message-rendering)
excludes database and socket I/O.

Room request counts (`PG/timeline_queries_test.go`) check
the purpose of upstream Campfire’s `Message.with_presentation` preloads.
For the latest room page with two alternating authors, a boost and a
distinct shortcode per message, pgx traced five queries when empty and
nine with 1, 20, 40 or 41 messages on both visits. The test bounds
nonempty pages by the single-message request and checks the visible
message and boost counts. This includes authentication and excludes
fixture writes, background work, server-side statements and socket traffic.
Run `go test -v ./internal/campfirepg -run '^TestTimelineQueries$'` with
`GRAIL_TEST_URL` set.

[Shared fragments](../../internal/view/fragment_test.go) compare invalidation
with Action View for direct, nested and unrelated dependencies. Grail also
tracks an untaken branch. Bindings whose pointer types have identical
display names in different packages keep separate entries in the same LRU.
[Two processes](../../internal/view/replica_test.go) reuse the same SQLite text
keys for binary inputs. Membership revocation (`PG/messages_test.go`)
blocks cached articles with and without a validator. Campfire still uses
an in-memory store per process.
Two viewers alternate through one cached fragment while the layout emits
their own controls, tokens and title. Campfire tests (`PG/web/fragments_test.go`)
change display values without bumping the message timestamp and compare
each result to uncached HTML. [Warm and cold measurements](view-study.md#shared-message-fragments)
cover the process-local LRU. Applications still own helper revisions
and the choice of data safe to share.

Upstream Campfire caches `app/views/messages/_message.html.erb` and
uses collection caching in `messages/index.html.erb`. Grail shares
cards without viewer controls. Two Chrome sessions (`PG/testdata/message_escaping.mjs`)
exercise an append and replacement over Action Cable. The second
member applies the captured stream through the real timeline patcher
and compares the DOM with two full room responses. A quoted client
identifier stays one attribute, literal template delimiters stay text,
and edited rich text retains only the expected elements. This checks
the cacheable path without counting cache hits. Run
`TestBrowserMessageEscaping` with the same environment as `bin/verify external`.

Room and edit documents (`PG/web/document_test.go`)
compare the former templates across 64 room and 16 edit cases, allowing
for footer script placement, layout whitespace and the textarea newline. The two paths share
the timeline and head. Chromium (`PG/testdata/composer.mjs`)
checks script order and the browser's association of the message body,
token and method with the submitting form. It also requests the edit
frame by header, submits its native FormData with conflicting attachment
instructions, and checks the layout-free 422, escaped draft and unchanged
stored message. This exercises the frame protocol without a Turbo client.
Run `TestBrowserComposer` with the external suite.

Campfire edit requests (`PG/messages_test.go`) compare the
standalone page and the matching Turbo Frame after masking only CSRF
tokens. An invalid file replacement returns 422 with escaped submitted
text, leaves the stored message intact and allows a corrected submission.
Two live sockets (`PG/notices_test.go`) receive the same
viewer-independent replacement after an ordinary HTML edit redirects.
Chromium (`PG/testdata/composer.mjs`) exercises editing and
cancellation on the full page. After Escape, subscription confirmation
can precede the first room refresh. Hold the fetch open, check that
ArrowUp leaves the room visible, then release it and verify that ArrowUp
opens the author's last message. Waiting only for confirmation and an
idle timeline previously timed out on the second edit.
The frame check uses the HTTP protocol
directly. Campfire does not ship a Turbo client.

Campfire message writes (`PG/messages_test.go`) wait for a
room lock during author removal. Commit rejects both creation and edit.
Rollback allows both. The test checks stored content, message count,
unread state and queued broadcasts. Moving the membership read ahead
of the lock in an overlay failed both commit cases. Inline write
timing (`PG/PORT.md#inline-write-timing`) separately tests
a mentioned member leaving in a temporary overlay.

[Preformatted text](../../richtext/content_test.go) survives a second parse
with zero through three initial line feeds, including after a discarded
image or comment. Chromium checks a leading blank line through
send and reload (`PG/testdata/composer.mjs`) and
paste, edit and save again (`PG/testdata/paste.mjs`).
Campfire search (`PG/searches_test.go`) checks that a word
between a discarded comment and an unverified attachment matches in
PostgreSQL both on first save and after resubmitting the stored markup.

[Edit stability](../../richtext/edit_test.go) checks three placements of closing
tags across all triples of 18 tags. Filtering a section used to leave a
list item inside another, changing the bullets on the next edit. Parse
accepts a fragment only when the emitted HTML stabilizes within three
passes. The common unchanged case takes one. [Action Text](../../richtext/plain_text_test.go)
compares plain text on the saved fragment when comments or discarded
elements used to split text nodes. Tables use tabs between cells.
[FuzzDisplayMarkup](../../richtext/content_test.go) checks both HTML and text on
reparse. [Signed references](../../richtext/slot_test.go) trim trailing label
newlines. Trusted application fragments and arbitrary labels have their
own presentation contract and never go through the repair loop.

Asset revalidation (`PG/web/assets_test.go`) serves two
equal-length stylesheets at one URL in successive deployments. A current
validator yields 304. The previous validator retrieves the changed bytes.
Proxied requests (`PG/proxy_test.go`) fetch embedded CSS
without creating a session or CSRF cookie.

Chromium keeps two tabs in one cache on a single origin in both
PostgreSQL (`PG/web/testdata/assets.mjs`) and
[SQLite](../../examples/campfire/web/testdata/assets.mjs) ports. Test-only markers on the real avatar script
and CSS identify execution and computed style across both mixed pairs
and the fully updated page. The server observes conditional requests for
both. The first tab retains the old pair and its form, previews and clears
an avatar, then submits to a second handler. A persisted user and a session
cookie confirm signup. A temporary one-hour freshness lifetime reproduced stale
script reuse on the first switch. This verifies compatible edits only.
The browser also loads the fingerprinted lanyard on four navigations
with one network request. [Snapshot tests](../../web/assets_test.go) change
and remove source bytes, compare escaped paths with an independent
digest, and reject old versions on the new server. Without the reserved
suffix check a later file could reuse a retired immutable URL.

Changing the import map in a live Rails Campfire document forced a new
document on the next room visit. [TestBrowserRoomDeployment](../../examples/campfire/web/testdata/room-deployment.mjs)
changed only `audio.js` across two instances with shared keys. Chromium
kept the old module until Campfire tracked `Assets.Version()`. It now
loads the new player and restores the draft. TestBrowserAppearance keeps
the same document on unchanged assets.

One template line and four lines separating asset injection in Campfire
use one optional method (+9 net framework lines, no generated code or
queries). A generated shop tracked a price module with the same tag.
Version reads allocated nothing. Four loads of Campfire’s 206 files
averaged 11,783,320 bytes and 8,294 allocations before, 11,804,876 and
8,707 after. The web archive grew 5,902 bytes. The shop binary without
the feature stayed at 30,623,842 bytes. Single rebuilds took 4.0 and
9.4 seconds under concurrent verification, insufficient to isolate cost.

`BenchmarkAssetRevalidation` measures the Campfire stylesheet 304 with
a fresh recorder, excluding startup and network. Five 300 ms samples on
Go 1.27.3, Apple M5 Pro, gave median 6,143 ns, 15,579 B and 17 allocations
with per-request reads and hashing, then 483 ns, 1,072 B and 12 allocations
with startup snapshots. Each snapshot retains one copy of each file.

[Generated shops](../../cmd/grail/new_test.go) on both databases scaffold
`active:boolean` as the first field. [Chromium](../../cmd/grail/testdata/scaffold.mjs)
checks the actual ordered POST values, retained check on a rejected form,
saved state on edit and clearing a checked value. Malformed pairs fail
with 422. [Form tests](../../web/form_test.go) exercise the standalone template
and denied fields. The parser matches Rails' hidden-first markup and rejects
additional pairs even when the final value looks valid.

Campfire settings (`PG/invitation_test.go`) check malformed
checkbox pairs over URL-encoded and multipart requests. A bad pair or a file under a
setting key leaves the whole PostgreSQL account unchanged, even alongside
a valid change. The file cases include absent, unchecked and checked text
controls under the same key.
Chromium (`PG/testdata/settings.mjs`) checks the ordered
form entries and saves all eight combinations of three settings. This
covers scalar checkboxes with a hidden fallback. Lists use separate names.

## Sessions across tabs

Campfire lookup (`PG/PORT.md#session-activity`) reads the
session and owner together. The two-connection regression (`PG/session_snapshot_test.go`)
revokes the session while promoting its user. The old preload showed
administrator controls to a member. Starting with a deactivated user and
reactivating during revocation also returned 200 even though the session
was never valid during the request. The account page now takes two queries
for the member and one for the rejected session, down from three in each
case. Both tests add an unknown column to each table before the request.
Live Active Record (`PG/testdata/session.rb`) uses a single
`eager_load` query for the singular association and agrees on acceptance
for active, banned and deactivated users. This checks Rails' joined read,
not the consistency of upstream Campfire's record cache.

The [SQLite handoff](../../examples/campfire/accounts/session_handoff_test.go)
commits revocation and promotion on a second connection before the
caller scans the first row. A member keeps the original name and role.
Banned and deactivated users remain signed out. Splitting the lookup
in a Go overlay returned the new administrator in all three cases.
Rails Campfire checks the session owner's active status. Its session
controller passed 15 cases with 48 assertions. SQLite projects a read-only
viewer. The PostgreSQL prototype's editable session and user are specific
to that port. The [generated preload check](../../recordgen/testdata/preload_revision_test.go)
keeps independent dirty tracking on a PostgreSQL belongs-to and a SQLite
inverse. Skipping the manager ID copy in a generator overlay failed both.

The PostgreSQL change adds 31 application Go lines, no framework or generated lines
and no public API. The cost is coupling to the generated projection order
and package-local revision functions. The benchmark (`PG/chat/reads_test.go`)
resumes a fresh session through a local PostgreSQL pool. Across three
2,000-iteration runs on Go 1.27.3 darwin/arm64, median time went from
41.8 to 19.3 µs, bytes per lookup from 9,168 to 4,311 and allocations
from 110 to 36. Three `bin/bench-compile chat` runs each gave medians of
4.648 and 4.637 seconds with overlapping ranges. The archive grew from
206,984,884 to 207,665,718 bytes (0.33%). These measurements exclude
activity refresh, remote latency and cache hits in the upstream app.

Concurrent activity refresh (`PG/session_activity_test.go`)
blocks a second Campfire request behind an uncommitted session update.
At PostgreSQL Read Committed the first committed refresh keeps its timestamp
and device. Rollback lets the waiter refresh. Sign-out or a ban committed
while it waits makes the waiter return unauthorized. The test observes
the lock through `pg_blocking_pids`. It does not cover revocation after
the request's final read.

Campfire credential forms (`PG/campfire_test.go`) reject
repeated registration fields, sign-in credentials, verification addresses
and tokens with HTTP 400. Before this check, conflicting names could
complete first-run setup using the first value. This follows Grail's
[scalar input rules](../../web/README.md). A failed sign-in retains the escaped
email and leaves the password blank, as in Campfire's Rails sign-in view.

Campfire profile requests (`PG/profile_test.go`) exercised
sign-in, credential rotation and logout with a shared cookie jar. A
profile notice previously appeared on account settings when another tab
opened it first. Each screen now consumes its own fixed code on GET.
Chromium (`PG/testdata/password_reset.mjs`) returned to
the requested profile after password reset, checked that the browser
discarded the return cookie, then submitted an
open editor after logout in another tab, received 403 and followed a fresh
GET to sign-in. Replaying a complete revoked cookie and token pair through
the HTTP handler also left the user unchanged.

Reset requests (`PG/password_reset_test.go`) reject a file
and text under the same email or password field with HTTP 400. No mail
job is queued for the mixed address. The mixed password leaves the old
session and the reset link usable.

Reset delivery (`PG/password_reset_test.go`) forces PostgreSQL
to reject the local mail insert after token creation. No digest or message
survives. Retrying the same job commits one usable link and removes the job.
Competing changes (`PG/PORT.md#reset-delivery-order`) to
the address or account status leave no usable link in either lock order.
This covers transactional capture only. External mail delivery can still
succeed before a worker loses its acknowledgement.

Reset redemption (`PG/PORT.md#password-resets`) checks
expiry after waiting on an unchanged token row. An expired link leaves
credentials and sessions intact even if the initial lookup succeeded.

Room methods (`PG/web/routes_test.go`) check authenticated
route selection, 404, 405 and Allow across overlapping room paths.
[Stockroom](../../examples/store/store_test.go) separately checks encrypted
notices across replicas. Campfire's codes are editable presentation hints.
Two tabs on the same screen may still see the same notice.

## Imports after ownership changes

[Stockroom](../../examples/store/import_test.go) waits for PostgreSQL to block a bulk upsert on a concurrent subscriber transfer, then commits the transfer. The [Rails comparison](../../examples/store/testdata/import.rb) commits the transfer before submitting the batch. Both check returned tokens and stored ownership, email and count. A global token can move the row back. Updating only email can edit another owner's row. A [conflict predicate](AREL.md#creation-attributes-from-a-scope) skips it and lets the caller roll back the mixed batch. A product and email key permits a distinct subscription with a fresh token.

[SQLite](../../examples/sqlite/bulk_test.go) commits a transfer on another connection before submission and checks both components of the warehouse key, including NOCASE. [AssignAisles](../../examples/sqlite/aisles.go) now rejects short writes after a trigger silently skipped product 450 and left 449 committed. Five extra application lines check the existing affected count. This detects skipped inputs for distinct products, without checking arbitrary trigger rewrites. A 450-product replay still takes two upserts in one transaction. No framework, generated code or public API changes. Compile costs and allocations were unmeasured.

## Nested pack creation

[Active Record](https://github.com/rails/rails/blob/72fd525d9c012ecfe8177eeeb7988000a7cd873b/activerecord/lib/active_record/nested_attributes.rb#L543-L605)
checks the submitted limit before rejecting blank additions and resolves
saved children through the association. Its [tests](https://github.com/rails/rails/blob/72fd525d9c012ecfe8177eeeb7988000a7cd873b/activerecord/test/cases/nested_attributes_test.rb)
cover rejection, destruction and limits. [TestRailsPacks](../../examples/sqlite/packs_test.go)
feeds the same encoded requests through the shop and
[Rack with Active Record on PostgreSQL](../../examples/sqlite/testdata/packs.rb).
Compare each outcome and every owner's labels, quantities and barcodes after every
request. The Ruby adapter maps missing children and excess rows to 409.
Grail also rejects duplicate IDs and caps the whole editable collection.
The comparison uses numeric child indices at both levels.

[Chromium](../../examples/sqlite/testdata/locations.mjs) adds and discards
rows, corrects an invalid integer and preserves escaped labels and a
checked removal across validation failures. A SQLite trigger aborts
the last insert after a deletion, an update, an aisle change, a stock
edit, a label enqueue and a broadcast. The request test checks complete
rollback, retry and stale replay. Separate Go overlays allowing an ID
twice or bypassing the catalog limit by omitting saved rows both gave
303 where the regressions required 409.

### Barcodes within packs

[Active Record's grandchild tests](https://github.com/rails/rails/blob/72fd525d9c012ecfe8177eeeb7988000a7cd873b/activerecord/test/cases/nested_attributes_test.rb#L1139-L1155)
cover changing, deleting and adding children through their parent.
The [inventory editor](../../examples/sqlite/barcodes.go) preloads codes for
all packs and validates ownership inside each pack. The comparison
includes IDs from a sibling pack and another product, sparse additions,
blank rows, per-pack limits and a new pack submitted with a code.
Chromium checks removal across a rejected edit, leading zeroes and
deletion with the parent. A trigger aborting a barcode insert rolls
back earlier child edits, stock, version, enqueue and broadcast.
An overlay allowing duplicate barcode IDs returned 303 instead of 409.

The second level uses existing form and association APIs. It adds a shop
table and generated records without changing the generator or framework.
The shop owns field names, limits, validation and deletion rules. This
checks two collection levels and a bounded catalog. Build and runtime
costs for the additional table remain unmeasured.

### Indexed validation errors

[Active Record nested errors](https://github.com/rails/rails/blob/72fd525d9c012ecfe8177eeeb7988000a7cd873b/activerecord/test/cases/associations/nested_error_test.rb#L8-L76)
use either the loaded collection or the nested input sequence.
[Five rejected edits](../../examples/sqlite/pack_errors_test.go) compare paths
with [both Rails modes](../../examples/sqlite/testdata/pack_errors.rb) on
preloaded PostgreSQL rows. The SQLite editor's parsed HTML supplies
the invalid control names. Its JSON supplies the submitted paths.
The cases omit a saved sibling, skip blank and discarded additions,
reorder parents, remove a saved child and reject two fields at once.
The comparison uses inputs whose numeric order agrees with Rack's
insertion order. It compares paths, leaving message wording to the shop.

The local JSON test uses indices up to 700000000, counts a blank
warehouse and barcode, checks messages and rejects an unacceptable
response format. No version change, removal, job or broadcast survives
rejection. Correcting the same submission writes a barcode under its
owner and publishes once. An overlay using the redisplay position moved
the rejected barcode from index 2 to 1 and failed the JSON regression.
[Chromium](../../examples/sqlite/testdata/locations.mjs)
moves an empty addition ahead of two reordered packs. After rejection
the barcode's accessible description, pending removal and correction
stay with the intended saved rows.

### Indexed field grouping

[Inventory](../../examples/sqlite/indexed.go) shares decimal index parsing,
row limits and sparse ordering across placements, packs and barcodes.
Each submitted pack field is visited once during grouping. The binder
still resolves each ID against its owner. A discarded new pack with nine
blank barcode rows passed at `bdfca8d`. Replaying
[TestDiscardedPackLimit](../../examples/sqlite/indexed_test.go) against that
revision fails. Inventory now checks the eight-row bound before ignoring
the parent. Rails [checks each assigned collection](https://github.com/rails/rails/blob/72fd525d9c012ecfe8177eeeb7988000a7cd873b/activerecord/lib/active_record/nested_attributes.rb#L547-L567)
before rejecting rows. Inventory also checks descendants that will never
be assigned. Rails [permits negative indices](https://github.com/rails/rails/blob/72fd525d9c012ecfe8177eeeb7988000a7cd873b/actionpack/test/controller/parameters/nested_parameters_permit_test.rb).
Inventory accepts only canonical unsigned decimal indices to avoid aliases
and sort without integer conversion. `FuzzPackScopes` compares the parser
with an independent anchored grammar. The Rails and browser suites cover
the common submitted shapes.

`BenchmarkPackBinding` constructs new packs with eight codes each. Four
samples per version in old/new/new/old order on Apple M5 Pro, 300 ms
per sample, compared a Go overlay of `bdfca8d` with the shared pass.

| Packs | Previous time | Shared pass | Allocations before → after |
| --- | --- | --- | --- |
| 1 | 8.34–9.05 µs | 4.53–4.81 µs | 156 → 120 |
| 32 | 345–348 µs | 150–155 µs | 4,971 → 3,663 |

The change adds 28 production lines in the example. It removes per-pack
rescans and two regular expressions. Measurements exclude decoding,
rendering and database writes. Keep field names, rejection and ownership
in the shop until another application needs the same grouping contract.

## Nested writes

[The SQLite staff editor](../../examples/sqlite/README.md#edit-stock-and-warehouse-aisles-together)
checks a product version and the displayed warehouse slots under the
immediate writer lock. [The live comparison](../../examples/sqlite/testdata/locations.rb)
renders Action View `fields_for` controls and feeds the same encoded edit
through Rack and Active Record on PostgreSQL. Compare the initial child
input names and values excluding the shop's original-value digests, then
the stock count, owner IDs and aisles after adding, updating and removing.
Rails uses a smaller schema without warehouse keys. The shop also rejects
duplicate IDs where Rails can apply a later update to the same child.

[Chromium](../../examples/sqlite/testdata/locations.mjs) corrects a malformed
count and a blank aisle after a 422, retaining another row's markup as text
and the checked removal. [Request tests](../../examples/sqlite/locations_test.go)
omit one row, replay a stale version and race an intervening aisle import.
Removing the ID comparison by overlay returned 303 for a foreign ID.
A trigger aborts the last delete after the stock update, job, broadcast,
placement update and insert. None survive and the callback stays silent.
Retry after removing the trigger commits once.

Action View supplies child indices 0, 73 and 11 via `child_index`.
The old handler rejected the same submission with 409. The new one
matches current warehouse snapshots independently of index and verifies
each saved ID. `TestSparseLocations` adds a warehouse between display and
submission, checks the new field order after 422 and rejects duplicate
slots, malformed indices and stale replay. `TestLocationFileCollisions`
rejects multipart files under stock, version, child identity, aisle and
removal fields, including a file-only sparse slot. A new GET checks every
rendered control except the masked token. Chromium adds, cancels and
re-adds a row before the error and saves another with scripting disabled.
This covers one level, with one placement per authorized warehouse.
The browser cannot create warehouses or replace the whole collection.

The editor grew from 270 to 317 application lines including markup and
script. Framework code, public concepts and generated sources stayed
unchanged. The page still reads the product and the warehouse list.
Each changed child takes one scoped write. A child-only edit also touches
the parent. [BenchmarkLocationBinding](../../examples/sqlite/locations_test.go)
measures three submitted slots including the row slice copy and excluding
SQL and rendering. Median of three 250 ms runs on Go 1.27.3 darwin/arm64
moved from 1.65 to 2.20 µs, 3,664 to 4,597 bytes and 43 to 56 allocations.
Build time and archive size were unmeasured. Warehouse identity and
omission rules belong to the shop. A shared nested binder needs another
caller with matching semantics.

[PostgreSQL and SQLite order histories](../../record/nested_history_test.go)
cover 16 patches and nine replacements of two lines per engine.
Only explicit removal deletes an omitted line in a patch. The editor is
test code. [Stockroom](../../examples/store/nested_test.go) uses generated
associations and a real restock batch. It deletes one subscriber and
reuses the email while preserving the other subscriber. A late uniqueness
failure rolls back the savepoint. A separate case rolls back the outer
transaction after savepoint release. Both fire one rollback callback and
leave no work to deliver. Commit fires one commit callback and delivers
to both current subscribers.

[Stockroom subscriptions](../../examples/store/inventory/subscriber_test.go)
release two savepoints before PostgreSQL rejects a deferred foreign key
or duplicate email at commit. Neither submission receives a field error.
[SQLite inventory](../../examples/sqlite/constraint_test.go) checks every pair of
missing and repaired references. Its ProductInput.Create rejects a blank
name before SQL and preserves an identical CHECK failure from an audit
trigger on valid input. Message inheritance remains a private trial.

Campfire room responses (`PG/web/failure_test.go`)
show only the known validation message on a wrapped failure. Joining a
rollback diagnostic changes a 422 or 403 into a generic 500.

[Canceling ROLLBACK](../../internal/testdb/rollback.go) on a dedicated PostgreSQL
connection after a row lock tests the transaction boundary. Before the fix,
pgx.BeginFunc returned the operation error alone. A failed rollback looked
like an ordinary stale subscription (303), denied account change (403),
missing direct room (302), or missing room on message deletion or read
(404). The operations now use record.TransactionFunc. [Stockroom routes](../../examples/store/web/rollback_test.go)
also check the stale edit (409). Campfire (`PG/web/failure_test.go`)
passes each operation error to its HTTP response function. Clean rollbacks
keep those statuses. Failed rollbacks return 500 and report both causes
once. The tracer cancels before sending the statement. [Lost server replies](../formal.md#interrupted-postgresql-commits)
are a separate check.

Campfire message edits (`PG/messages_test.go`) reject a blank
body after locking a message without an attachment. The Turbo Frame
formerly rendered the entire error as an alert even when rollback failed.
Only a clean rejection redisplays the editor with the application's own
message and a 422. Cancelling ROLLBACK yields a generic 500 and one
report with both causes. The original message survives both requests.
Unique conflicts (`PG/chat/constraint_test.go`) also use
the single-cause check, including a join with only one non-nil error.

Campfire credential races (`PG/credential_rollback_test.go`)
hold an email change open until PostgreSQL confirms that sign-in or reset
is waiting on the user row. After the change commits, a clean rejection
returns 401 or redirects to request a fresh link. Cancelling ROLLBACK
formerly produced those same responses. Both routes now return 500,
report the rejection and cleanup error together and set neither a session
nor a reset notice.

### SQL failure attribution

[D53](DECISIONS.md#d53-where-should-sql-failures-become-input-errors) found
no safe automatic field or record messages among the tested SQL failures.
For example, [Stockroom](../../examples/store/inventory/product.go) rejects
negative stock before SQL. A valid submission that fails the same rule
after a trigger runs retains its native cause.

| Failure | [PostgreSQL shop](../../examples/store/inventory/constraint_test.go) | [SQLite inventory](../../examples/sqlite/constraint_test.go) |
| --- | --- | --- |
| NOT NULL | A BEFORE trigger clears a supplied name. The column matches the omitted-name failure. | A nested insert omits a required value. The outer name is valid. |
| CHECK | A BEFORE rewrite leaves no statement context. Reusing one rule name for a field and then a pair defeats a generation-time snapshot. | An audit table with the same expression gives the same error as blank input. |
| UNIQUE | A confirmed two-connection conflict on product and email matches a later rewrite of the same request. An expression index remains native too. | Two connections race to insert one name. A nested insert can also report a duplicate on the same table. |
| Foreign key | Repeating an insert after creating the parent still fails when a trigger changes the reference. | A nested insert references another missing parent after the original parent exists. |
| Deferred | [Two released savepoints](../../examples/store/inventory/subscriber_test.go) precede a commit failure on the earlier row. | Two references can be repaired after savepoint release. Only unrepaired transactions fail. |
| Rollback | Closing the connection before rollback preserves the CHECK and cleanup errors. | A nested INSERT OR ROLLBACK ends the native transaction. Managed cleanup adds a second cause. |

The comparisons use structured PostgreSQL diagnostics and SQLite extended
codes. Tests compare SQLite message equality to demonstrate ambiguity.
Applications never need to parse database prose. A matching name or
code alone grants no authority to render a message. The [external shop](../../cmd/grail/testdata/failures.go)
uses `report.Single` before handling known failures. A joined rollback
failure goes to reporting. The counterexamples concern databases with
mutable schemas and triggers. They do not rule out stronger evidence from
a particular application. Removing the trial changed only tests and docs,
with no additional public API, generated code, SQL or runtime allocations.
Build time and test archive deltas were unmeasured.

Campfire signup (`PG/registration_transaction_test.go`)
hits the same unique constraint name on public.users and audit.users.
Only a direct conflict on public.users signals an existing account. A trigger failure preserves
the native error and both verification tokens. The application matcher (`PG/chat/constraint_test.go`)
also rejects wrong tables and joined cleanup failures. A PL/pgSQL trigger
that updates public.users hits the very same rule. Campfire leaves failures
with server context native without parsing the context text. This cannot
identify an indirect write that supplies no context.

Campfire profile edits (`PG/profile_test.go`) previously
reported a duplicate address when a BEFORE trigger rewrote an omitted
or unchanged email during a name update. Both edits now return 500,
report the native uniqueness failure once and leave the profile unchanged.
A genuine duplicate still redirects with the taken-address notice.
The comparison cannot distinguish a trigger rewriting an address that
the operation itself also changed.

[The sponsor fixture](../../record/sponsor_test.go) compares four PostgreSQL
states with [Rails singular through associations](../../../rails/activerecord/test/cases/associations/has_one_through_associations_test.rb).
A member and a team share ID 1. Only the member's sponsor changes.
Destroying the member removes its sponsor and logs that removal, preserving
the team and all clubs. Rollback undoes both effects. Rails uses autosave,
dependent destruction and an after-destroy callback. Grail updates by
type and ID and explicitly performs cleanup inside the transaction.
This covers the durable effects for a unique link.

[Nested through reads](../../record/through_test.go) compare direct and
preloaded Rails Author.tags with Grail's nested preload on PostgreSQL,
including a repeated tag and an empty author. [SQLite inventory](../../examples/sqlite/associations_test.go)
loads categories, products and warehouses through placements in three
queries and separately checks distinct composite destinations. Neither
test covers writes through a nested path.

[Mixed sponsors](../../record/polymorphic_test.go) reads the other direction
through the public preloaders. PostgreSQL and SQLite each issue one owner
query and one query per represented target type, binding three distinct
member keys and two team keys. Both share repeated pointers, preserve
ID zero and clear old targets on reassignment. Live Rails returns the
same labels without SQL during traversal. Its null and blank type rows
start traversal with the association marked unloaded. Grail has no such
flag. This fixture exercises explicit mappings, without generated
polymorphic fields or Campfire import support.

The [dependent order trial](../../record/dependent_test.go) compares live
Active Record on PostgreSQL with an explicit Go transaction on PostgreSQL
and SQLite. Both use the same expected traces for a veto by either child,
a late parent veto, a stale parent and success. Children run in ID order.
Each refusal identifies the failing record. A failed parent write restores
both children and discards their commit callbacks. Only success runs the
callbacks, in registration order, and a second order survives every case.
The Go cases run without Ruby. This exercises a fixed set of children,
leaving concurrent changes to the collection and automatic graph traversal
outside the trial.

The same trial checks three collection calls without an outer transaction.
`Line.where(order_id: 1).order(:id).destroy_all` continues to the second
line after the first refuses. With `Line.order(:id).destroy_by(order_id: 1)`,
the first deletion commits before the second refuses. By contrast,
`order.lines.destroy_all` raises on the second refusal and rolls the first
deletion back. The Go operations use the same owner-qualified child
delete in each case. The loop controls transaction placement. These
checks compare effects and callback order, excluding Ruby object state
and association cache contents.

## Delayed dependent destruction

[The order trial](../../record/dependent_async_test.go) drives real PostgreSQL
and SQLite queues. [Active Record and Active Job](../../record/testdata/destroy_async.rb)
run against PostgreSQL with the Rails test adapter. Nine histories check
rollback, empty collections, hard and soft deletion, restoration, owner
recreation, reassignment, late insertion and a fault on the second line.
The comparison includes surviving owners, captured ID batches, blocked
jobs, state at failure and surviving children. The Rails probe replays
the failed job explicitly. Both Go workers retry the same job ID and
payload through their persisted retry policies.

A Go overlay removing `AND order_id=$2` from the worker delete made
both move cases lose line 2, leaving only line 4. [D74](DECISIONS.md#d74-what-authorizes-a-delayed-dependent-deletion)
explains this difference and the transaction boundary. The trial assumes
positive, stable line IDs. Ownership changes occur between enqueue and
execution. It does not cover concurrent owner recreation during a batch,
composite keys, through associations or generated lifecycle callbacks.
Campfire room tests (`PG/rooms_test.go`) separately race
a rejoin against the cleanup lock and inject dependent failure.

## Delayed singular deletion

[The story fixture](../../record/singular_async_test.go) runs seventeen histories
on PostgreSQL and SQLite with persisted jobs. [Rails](../../record/testdata/destroy_singular.rb)
runs the same setup and intervening edits with Active Record on PostgreSQL
and the Active Job test adapter. The cases cover a single cover, two
writer types with ID 7, an absent writer created later, a replacement
cover, rollback, owner recreation, reassignment and retries. They check
the queued class and ID, blocked work and surviving IDs in all four tables.

A fault after deleting the cover checks that it disappeared inside the
transaction. Both implementations restore the row on rollback. Rails
replays the serialized job. Both Go workers retry the same persisted
job ID. Moving the cover before retry makes a difference. Rails deletes
it by ID. The Go policy preserves it and also keeps an author subsequently
claimed by another story. Claiming studio 7 cannot protect author 7.

With two PostgreSQL sessions, the initial single-statement delete waited
for a claimant but still deleted author 7 after the claim committed.
The [lock barrier](../../record/dependent_async_test.go) proves the worker
waits. A separate target lock followed by a fresh Read Committed check
preserves a committed claim and deletes after rollback. The test assumes
every claimant takes a key-share lock. SQLite serializes writes and runs
the sequential histories. The concurrent adoption barrier covers PostgreSQL only.

Deleting and replacing cover, author or studio 7 exposed a failure in
the original Go handler on both engines. It deleted the replacement,
as Rails does, including when the cover changed between attempts.
The Go jobs now capture target identity 70. A replacement with the same
application ID gets identity 71 and survives the old job. Each table
must issue immutable keys that never repeat, including after deletion.
A unique index alone only protects keys that are still present.

An additional Rails probe commits story 1 on another connection in
the cover's before-destroy callback. The job already checked the owner
and deletes the cover. The Go PostgreSQL fixture takes an advisory
transaction lock keyed by story ID before checking existence. When
recreation holds the lock first, cleanup waits, keeps the cover after
commit and deletes it after rollback. When cleanup runs first, the
other connection cannot acquire the lock until commit. SQLite returns
SQLITE_BUSY on the competing insert. Both permit recreation after the
worker commits, by which time the old cover is gone.
Removing the worker's advisory lock with a Go overlay failed all three
PostgreSQL recreation cases. The worker finished before the creator
released its lock, and the competing creator could acquire the lock
while cleanup was still in progress.

This is a test of cooperating application writers, one dependency per
scenario and Read Committed on PostgreSQL. It does not cover bypassing
the lock or replacing a target while its identity is being captured.
See [D74](DECISIONS.md#d74-what-authorizes-a-delayed-dependent-deletion).

## Delayed through deletion

[The Rails probe](../../record/testdata/destroy_through.rb) runs Active Record
with the Active Job test adapter on PostgreSQL. Both tenants have posts
7 and 8 and tags 1 and 2. Tenant 2 has an additional tag on post 7.
The probe checks the composite owner, target key columns and captured
key pairs. It records posts, tags and links after deletion, a new link,
a retry and recreation of the owner. The database cascades link removal
from either endpoint. Rails deletes shared targets as well.

[The Go trial](../../record/through_async_test.go) runs each history with both
target deletion and orphan-only cleanup on PostgreSQL and SQLite. It
checks that a fault on tag 2 restores tag 1 before retrying the same job.
Rails commits the first deletion independently. Both policies preserve
tenant 2. With a live PostgreSQL writer adding a link, `pg_blocking_pids`
confirms cleanup waits on the target lock. A fresh Read Committed
statement sees a committed link and preserves the tag. Rolling back the
link allows removal. SQLite uses its queue transaction's writer lock.
The concurrent insert barrier runs on PostgreSQL only. Replacing the
tenant predicate on the target delete with an always-true check for
positive tenant IDs in a Go overlay lost tags 1 and 2 in tenant 2.
Both engines failed the shared-target regression.

These are explicit application policies over public queues. The
fixture captures one bounded set of tags, assumes stable target keys
and tests owner recreation before the worker starts. It does not cover
reusing a target key, simultaneous owner recreation or distributed
transactions across tenant databases.

## Subscription token rotation

[Stockroom](../../examples/store/store_test.go) opens the confirmation form,
rotates the token on a second PostgreSQL connection and starts a POST
before the rotation finishes. Wait for PostgreSQL to identify the blocker.
Committing the rotation used to return 303 and delete the row by ID.
[Unsubscribe](../../examples/store/inventory/subscriber.go) now matches the
token in DELETE RETURNING. After commit the POST returns 404 and the
replacement link works. After rollback the POST returns 303 and the
subscription is gone. The inbound mail handler uses the same statement.

[Active Record](../../examples/store/testdata/subscriber_token.rb) exercises
both creation timings, a supplied token, a uniqueness conflict and
regeneration with rollback and commit on the Stockroom schema.
[Grail](../../examples/store/import_test.go) consumes the current Rails token
and rejects the previous one. Separate local checks cover supplied tokens,
duplicate rejection and replay. A unique index prevents simultaneous
duplicates. It cannot prevent deliberate reuse after deletion.

## Stockroom edits

[Stockroom subscriptions](../../examples/store/store_test.go) previously
redirected after accepting the first of two valid email addresses.
The handler now checks form errors before subscribing. Both orders
return 422, display the first address and leave the subscriber table empty
while the product is out of stock. After restock, valid, malformed and
repeated addresses all return 303 and leave the subscriber count unchanged.
The [subscription operation](../../examples/store/inventory/subscriber_test.go)
rejects malformed UTF-8 and checks the normalized address against the
outbound encoder before any SQL. Lowercasing can expand the byte count.
The HTTP test rejects 981 bytes and the encoder accepts the stored
980-byte boundary case. This checks header encoding only. Delivery
providers can impose tighter limits.

[48 JSON pairs](../../examples/store/inventory/product_edit_test.go) check
permitted input, validation order, the saved product and version on
PostgreSQL. Stock-only edits preserve an unsubmitted name, including its
whitespace. The [live Rails comparison](../../examples/store/inventory/revision_input_test.go)
compares seven filtered submissions and root presence before validation.
The full HTML editor and [partial API](../../examples/store/web/controllers/product_updates_controller.go) use
the same permitted fields.

[Untracked input](../../examples/store/inventory/params_test.go) cannot become a
draft or a loaded row through casting. [SQLite edits](../../examples/sqlite/products_test.go)
use the original identity and lock version. The regression first redirected
a stock edit from Tea to Coffee by changing the public ID. The operation now
uses generated Save and checks for a clean baseline before comparing stock.
Its draft check relies on private generated fields within the inventory package.

[Eight parallel Stockroom requests](../../examples/store/product_input_test.go)
check escaped redisplay, protected fields and unchanged rows. Stale edits
return 409 even for unchanged values. A refreshed restock followed by
a replay produces one delivery. Campfire profile edits (`PG/profile_test.go`)
preserve omitted fields during concurrent updates.
Room requests (`PG/room_form_test.go`) distinguish repeated
scalars from member lists and check redisplay after validation.

## Document metadata

[Metadata tests](../../web/meta_test.go) parse the rendered head, check
attribute escaping and compare all eight combinations of protection,
token embedding and nonce policy with Action View's `csrf_meta_tags`
and `csp_meta_tag`. Grail takes explicit string values. Callers omit a
tag by passing an empty string. [Chromium](../../web/testdata/metadata.mjs)
submits the masked header, checks rejection without it and exercises a
response-specific script policy over two navigations. Only the current
nonce authorizes the test script. This fixture supplies the policy.

Campfire's full documents and frames (`PG/web/document_test.go`)
check placement. The live boost request (`PG/testdata/boosts.mjs`)
sends the document token in the header and leaves it out of the body
and shared card. Run `bin/verify full` for the local cases and
`bin/verify external` with Playwright for the Rails and Chromium tests.

## Local form submissions

[Button tests](../../web/forms_test.go) parse HTML and submit
the resulting controls through FormProtection for GET, POST, PATCH, PUT
and DELETE. GET carries no token. Local writes require a token source.
The internal helpers reject external and ambiguous destinations using
the [same cases as redirects](../../web/redirect_test.go).
`TestRailsButtonTo` uses Action View with button tags and token embedding
enabled and the UTF-8 enforcer disabled. Compare action, method, escaped
label and hidden fields after normalizing override case. Grail's local
destination restriction goes beyond that comparison.

[Stockroom](../../examples/store/store_test.go) submits the override from the
edit form. [Redisplay](../../examples/store/product_input_test.go) checks a
single token, version and override after invalid edits. The room
comparison (`PG/web/document_test.go`) preserves sign-out
markup. [URL-encoded](../../web/csrf_test.go) and [multipart](../../web/upload_test.go)
POSTs used to dispatch the first override even when a second was present.
After CSRF verification repeated overrides and file parts named
`_method` return 400. Run `bin/verify full`, then `bin/verify external`
with Playwright for Rails and browser flows.

[Custom form tests](../../web/button_test.go) check atomic
failure after a valid row and fuzz button output against a contextual
html/template reference. [Chromium](../../web/testdata/button.mjs)
submits the labeled button behind a trusted proxy, checks the destination
and rejects ambiguous actions before rendering. The live boost
flow (`PG/testdata/boosts.mjs`) checks the same POST and
DELETE override, owner-only controls and removal in a second viewer.
The comparison uses a separate server-rendered fixture because shared
message cards must remain token-free.

## Radio groups

PostgreSQL (`PG/web/profile_test.go`) and
[SQLite](../../examples/campfire/web/profile_sections_test.go) pin radio names,
order, values and initial checked state across all four combinations of
shared and direct rooms. `TestRailsAppearance` compares the rendered DOM
with Action View's `radio_button_tag`, including saved light and dark
preferences on SQLite. Grail wraps controls in labels and omits generated IDs.
[TestBrowserAppearance](../../examples/campfire/web/testdata/appearance.mjs)
selects by label, checks that a detached form containing the group
submits exactly the checked value or nothing, and verifies the real
profile POST fields exclude this browser preference. Run `bin/verify full`
for the local fixture and `bin/verify external` with Playwright for the
live comparisons. Port limits (`PG/PORT.md`) include
full page navigation and the JavaScript requirement for overriding
the device scheme.

[TestProfileStaging](../../examples/campfire/web/profile_staging_test.go) fails an
after filter with flash deletion, session replacement and CSRF reset
staged. The response withholds cookies and private profile data. The next
successful request displays the pending notice once. An overlay copying
buffered headers on failure broke this check.

## Multipart controls

[Fresh PostgreSQL and SQLite shops](../../cmd/grail/new_test.go) reproduced a
303 insert when a file and text shared the product name. [Bind](../../web/form.go)
checks both parts of the parsed request. Both shops
require 422 and check the database for an unintended product. Stockroom
checks product and subscriber controls and rejects a file alongside an
edit or deletion version. Campfire shares SingleFile with the shop.

The acceptance app extends the generated review form with a
[credential-protected text import](../../cmd/grail/testdata/review_import.go).
[Request tests](../../cmd/grail/testdata/upload.go) submit mixed and repeated
parts, verify no saved reviews after rejection, then read the escaped
imported text. [Chromium](../../cmd/grail/testdata/scaffold.mjs) rejects a
wrong key and a valid upload for a nonexistent product. Both responses
keep the product ID and omit the key, filename and file content. The
browser checks empty file and password inputs without value attributes,
then resubmits successfully. This covers a custom import using public
APIs. It does not generate credentials, authentication or durable uploads.
See the [shop edit measurements](view-study.md#shop-edit-latency).

Rails Action View's `FormHelperTest#test_text_field` omits a password
value by default. Campfire's profile controller permits an avatar and
checks a separate current password. Chromium (`PG/testdata/password_reset.mjs`)
submits an invalid image and credentials together, follows the redirect
and checks that neither password, the filename nor the proposed bio
survives. The next edit succeeds with no file selected. This checks
application redisplay in a fresh browser context, excluding autofill.

Single uploads (`PG/web/uploads_test.go`) cover empty
controls, named empty files, exact and excessive sizes, repeated parts
and collisions between text and file parts. TestFileLimitAndRollback (`PG/media_test.go`)
reproduced a mixed submission saving with 302. It now requires 422 and
checks PostgreSQL for both message and attachment rows. Run
`bin/verify full` for these cases and `bin/verify external` with
Playwright for the browser flow.

Message fields (`PG/media_test.go`) exercise create and edit
with repeated text, a file alongside text and a file alone under each
scalar name. The first two cases previously redirected and wrote messages.
Campfire rejects these shapes with 400 before selecting a body or format.
The test compares the saved message and file with their original values
and checks job and broadcast counts.

## Reusing filtered readings

The [stock report](../../record/materialization_test.go) joins known changes
from day 2 onward to smaller changes on later days for the same SKU.
Active Record and Grail on PostgreSQL and Grail on SQLite return the
same pairs (4, 5) and (4, 6) with each of the three CTE forms.
[Compiler tests](../../arel/materialization_test.go) check quoting, bind
order, independent hints, reuse and rejection on a derived UPDATE source.

On this fixture PostgreSQL showed two CTE scans by default and with
MATERIALIZED, and none with NOT MATERIALIZED. SQLite showed MATERIALIZE
only with the explicit positive hint. The tests allow either default
plan and leave SQLite free to materialize with the negative hint.
A Go overlay that dropped the hint preserved the pairs but failed the
SQL check and both plan checks. PostgreSQL kept two scans with the
negative hint and SQLite lost the requested materialization step.
This checks a simple self-join, without assuming a speedup, a particular
join algorithm or the same behavior for volatile or recursive queries.

## Inventory window frames

The [inventory report](../../record/window_test.go) compares sums, non-NULL
counts, running counts with ties and partition totals against hand
calculations on PostgreSQL and SQLite. A separate comparison runs the
same report through Active Record and Arel on PostgreSQL.

The report orders neighboring readings by timestamp and ID. Two readings
tie and another pair arrives out of chronological order. LAG and LEAD
look two rows away across known and NULL values, including a partition
with only two readings. A zero offset returns the current value even
when it is NULL. [SQLite date tests](../../arel/sqlite_execution_test.go)
use defaults that cross a date boundary when converted to UTC.
[Invalid arguments](../../arel/frame_test.go) fail before execution.
A Go overlay replaced the LAG default with COALESCE around the full
window expression. Both engines returned −99 for reading 6 and failed
the check because reading 3 exists and its units are NULL.

Each database also checks 168 frames across ROWS, RANGE and GROUPS,
ascending and descending order and 28 pairs of endpoints. Each reading
has a distinct bit. Summing those bits in SQL identifies which readings
contributed, even when units are NULL or the changes cancel out. The Go
model instead compares distances between hand-assigned positions in
each SKU and combines the matching bits with OR. A temporary Go overlay
that emitted RANGE for GROUPS failed on both engines. For reading 4,
the query included reading 3 when only readings 1 and 2 belonged.

[Compiler checks](../../arel/frame_test.go) cover invalid endpoints, ordering
requirements, zero offsets, parameter numbering and reuse of the base
window. The report uses integer days. It does not establish support for
timestamp ranges with interval offsets.

## Data-changing CTEs

[PostgreSQL checks](../../arel/write_test.go) exercise an insert with conflict
suppression, simultaneous reads of the old table value and the updated
RETURNING value, and a delete feeding an archive insert. A duplicate
archive key raises 23505 and leaves the source intact. A retry moves
the row. Restoring the old empty-page shortcut with a Go overlay left
row 1 behind when the outer selection used None. The test also covers
LIMIT 0. Compiler cases check shared and independent parameters, missing
filters, invalid nesting, materialization hints and SQLite rejection.
[Active Record](../../record/window_test.go) and Grail compare IDs returned
and retained through two deletion cutoffs and a replay.

Campfire (`PG/chat/administration.go`) counts selected
users while inserting missing memberships. Room tests (`PG/membership_test.go`)
check rejection, conflict handling and preservation of the caller's
unsorted slice. The compacted list also drives removal.

An in-place Go benchmark overlay compared repeated grants against
the SQL from `e1e9814` on PostgreSQL 18.7, Go 1.27.3, Apple M5 Pro.
One transaction held 65,536 active users and pre-existing memberships
for the submitted IDs. Each case ran native, typed, typed, native for
one second per sample. Timings include client work and the round trip.

| Input | Native ANY and EXCEPT | Sorted, compacted IDs and active count |
| --- | --- | --- |
| 8 distinct | 23–24 µs | 24–25 µs |
| 65,536 ordered | 44–46 ms | 38–39 ms |
| 65,536 permuted | 52–56 ms | 40–41 ms |
| 65,536 alternating between two users | 4.8–4.9 ms | 141–150 µs |

The initial typed version joined a requested-ID query and used EXCEPT,
taking 87 ms for ordered input. A Go map took 38 ms but used 8.34 MB
per call. Sorting a copy used 6.50 MB versus 5.45 MB for native SQL.
For eight IDs the typed version used 5,824 bytes versus 744 bytes.
These trials exclude application triggers, first inserts, lock waits,
removals and commit. They measure the query shapes and input handling
together. They do not isolate the cost of the builder.

## Large room memberships

[Bind tests](../../arel/any_test.go) send 65,536 distinct IDs through pgx.
An expanded list hits the extended protocol limit of 65,535 parameters.
One array succeeds. Tests cover nil, empty and repeated values, NULL
under negation, input mutation, alias qualification, placeholder reuse,
missing columns and SQLite rejection.

[SQLite](../../examples/campfire/chat/membership_test.go) and the
PostgreSQL fixture (`PG/membership_test.go`) save a closed
room with 65,536 distinct members, check every ID and reduce it to two
using 65,536 entries. The second user keeps a membership in another room.
Removing the PostgreSQL room condition with a Go overlay lost that membership.

Rails Campfire’s `Rooms::ClosedsController` filters IDs with `where` and
`where.not`. Duplicate IDs collapse, missing IDs drop out and an empty
list revokes everyone. Grail also collapses duplicates. To prevent partial
grants and accidental lockout, it rejects empty lists and missing or
inactive users. TestRoomGrantRollback checks that the name, room type,
both memberships and preferences survive a rejected change.

[TestRailsMembershipBinds](../../record/membership_rails_test.go) compares
EqAny and its negation with Active Record on PostgreSQL for empty lists,
duplicates, bigint IDs and 65,536 distinct IDs. Binding SQL NULL for
an empty array lost all four rows under negation and failed the test.
The association writer (`PG/testdata/membership.rb`)
rejects missing IDs and can violate a unique index on duplicates.
The large write uses the domain operation outside the HTTP form limits.

[BenchmarkMembershipBinds](../../arel/any_test.go) constructs a predicate
and compiles one SELECT with 4,096 int32 IDs. Three 300 ms samples
on Go 1.27.3, Apple M5 Pro, gave median 430 µs, 844,228 bytes and
16,118 allocations for expanded binds versus 2.67 µs, 16,960 bytes
and 16 allocations for one array. This compares two Go query builders.
Campfire already bound an array in handwritten SQL. It still sends one
grant and one removal statement. Its chat archive grew from 211,875,196
to 211,883,600 bytes with the same generated models (`go list -export`,
previous sources from `89a624e` via overlay). Both builds hit the cache,
so these numbers say nothing about rebuild time.

On PostgreSQL 18.7 with JIT off, two alternating runs of the validation
query took 1,790 and 1,792 ms for array containment versus 11.9 and
11.6 ms for set difference. Each run tested three arrays of consecutive
bigints starting at one, with 4,096, 16,384 and 65,536 elements. A
temporary table held IDs 1 through 65,536. For each array compare
`ids <@ ARRAY(SELECT id FROM selected WHERE id <= n)` with
`NOT EXISTS (SELECT unnest(ids) EXCEPT SELECT id FROM selected WHERE id <= n)`.
These timings exclude grants, triggers, network payloads and concurrent
writers. They explain the change, without imposing a timing threshold.

## Targeted row locks

[Active Record and Grail](../../record/lock_rails_test.go) lock the left,
right or both aliases of a PostgreSQL self-join. A second connection
selects unlocked rows with `FOR UPDATE SKIP LOCKED` during each
transaction. [Arel tests](../../arel/lock_test.go) check all four lock
strengths, quoted targets, alias scope, immutable branches, batch
reuse and SQLite rejection. PostgreSQL permits the preserved side of
a left join and rejects a lock on its nullable side.

Campfire (`PG/rooms_test.go`) races twelve creators,
distinguishes a group from a pair and checks repeated participant IDs.
A second session updates the membership while the original transaction
holds its room, skips that room and acquires it after rollback.
Removing `LockOf("r")` with a Go overlay made that membership update
time out with SQLSTATE 55P03. The array check covers ordered and empty
scalar projections.
The live Rails comparison covers one lock strength and two aliases.
It does not cover lock escalation or mixed strengths.

## Room selections

Notification requests (`PG/involvement_test.go`) cover
all 20 shared and direct transitions. Repeating a scalar previously
accepted the first choice and redirected. Missing, repeated, invalid
UTF-8 and NUL inputs now return 400 for both form encodings. PostgreSQL
checks the original membership and a notification barrier detects
unexpected sidebar changes. Chromium (`PG/testdata/directs.mjs`)
checks the two option orders from Campfire's `Rooms::InvolvementsHelper`
and submits each choice without JavaScript. Upstream uses a cycling bell.

`TestInvolvementSnapshot` removes membership and changes room kind in
one commit after the first settings query. This synthetic change exposed
a preload combining an earlier membership with later choices. A typed join
returns one coherent form in two statements including authentication,
down from three. A subsequent GET and stale PUT both return 404 without
another sidebar event. Access can still change after the read.

BenchmarkRoomInvolvement (`PG/chat/reads_test.go`) measured
40.1 → 20.5 µs, 8,011 → 5,015 bytes and 107 → 65 allocations per lookup
(local PostgreSQL, median of three 2,000-iteration runs). The projection
adds nine net application Go lines and leaves framework code, generated
code and public framework concepts unchanged. On Go 1.27.3, Campfire chat
grew from 207,665,718 to 207,891,394 archive bytes. Median compilation
moved from 4.64 to 4.73 seconds over three runs each.

Member lists (`PG/testdata/filter_people.mjs`) compare
browser form entries with a separate marker and with the hidden blank
from Rails' `test_select_with_multiple_to_add_hidden_input`. Only the
actual Campfire checkbox form is submitted. HTTP tests (`PG/room_form_test.go`)
reject blank IDs even alongside valid IDs. A multipart file mixed into
the name or member list used to save the room. Both now return 400
and leave the PostgreSQL room and memberships unchanged. See the port (`PG/PORT.md#filtering-closed-room-members`)
for the empty-list policy. Run `bin/verify external` with `GRAIL_PLAYWRIGHT`.

## Multiline text

[Textarea tests](../../web/textarea_test.go) parse the rendered HTML for
empty text, leading LF, CR and CRLF, Unicode and closing-tag text.
`go test ./web -run '^TestTextArea$'` checks both initial and submitted
values. With `GRAIL_RAILS_ROOT` set, `TestRailsTextArea` compares the DOM
text with Action View's `text_area`. See Rails' `test_textarea_with_escapes`
and `TagHelper::PRE_CONTENT_STRINGS`. Without the extra newline the HTML
parser dropped the first line break in four of seven cases.

[Chromium](../../web/testdata/textarea.mjs) posts through FormProtection,
checks one token and method override, verifies CRLF on the wire and LF
in the editor, then corrects a 422 and receives 204. Run
`bin/verify external` with `GRAIL_PLAYWRIGHT` set. The server fixture echoes errors
without persisting. [Generated apps](../../cmd/grail/new_test.go) save and
reopen a multiline bio on PostgreSQL and SQLite. Campfire's handwritten
profile (`PG/web/templates/profile.html.grail`) and
message editor (`PG/web/templates/_editor.html.grail`) use
the same protective newline.

The SQLite port lost one of two leading line breaks in the
[CSS editor](../../examples/campfire/web/testdata/styles.mjs) on save. Once kept both.
Before correction, `grail lint` flagged that editor, profile bio and message
edit form. TestLintBuffer covers conditional attributes. TestFormat keeps
the interpolation at column one. Chromium checks CSS and bio round trips
and TestMessageEditFrame checks rejected input in full and frame responses.

## Editable session handlers

[TestNewApp](../../cmd/grail/new_test.go) installs [authentication](../../cmd/grail/authentication.go)
through each shop's launcher. It edits a session handler, attempts to
generate again and checks the edit after record regeneration. [Preflight](../../cmd/grail/authentication_test.go)
rejects split user/session packages, an engine mismatch and an edited
form wrapper before publishing routes or migrations. It also rejects
conflicting base filters and legacy controller structs missing session fields.

The [catalog check](../../cmd/grail/testdata/access.go) requests the same new
product page before installation (200) and after (302). Opening Index
and Show leaves edits, an export action and later orders private. A guest
redirects before record lookup. A failed session lookup returns 500.
[Chromium](../../cmd/grail/testdata/session.mjs) follows the original order
query through login and checks that a direct webhook still requires its
own credentials.

The filter adds one session read for a protected request with a token,
none for a missing token or a skipped action. It reuses the account
page's existing session lookup. There is no new framework API. The
generator adds a preflight and shares the DB and user ID on the base.
Production template sources grew by 30 lines across the shared base,
sessions, password resets and one resource. Rendered line counts vary
with formatting. Build cost and allocations were not isolated for this change.

The Rails authentication generator signs a session ID. Grail follows
Campfire and stores a digest of a random token. The [generated test](../../cmd/grail/scaffold/sessions_test.tmpl)
checks normalized login, wrong passwords, repeated fields, safe local
return, session rotation, expiry, logout, replay, a restored pre-login
CSRF secret and the eleventh attempt in a three-minute IP window.
[Chromium](../../cmd/grail/testdata/session.mjs) checks password redisplay,
return to a filtered order list after a bad password, and revocation in
a second browser context on both engines. The limit is process-local.

Once kept the original query through a rejected login and created one
session on success (16 live tests, 58 assertions including its session
suite). Campfire's TestSessions caught a missing destination on HTTP 429.
[LoginSubmission](../../web/submission.go) carries a valid local destination
through retries. ReturnTo rechecks it after sign-in. Removing the hidden
field in an overlay failed [TestLoginSubmission](../../web/redirect_test.go)
on two distinct destinations. The generated browser case caught an
invalid incoming URL losing the safe fallback. Direct visits omit the
field. Explicit invalid destinations render the app's fallback.
TestBrowserLoginTabs and both engines’ generated sign-in flows passed.
Each template loses one line (72 bytes in the scaffold). LoginSubmission
owns the hidden field and POST method. The app still chooses the fallback.
The change adds 25 production lines in web and 51 test lines across web
and the scaffold, with no new database calls or cookie state. Build,
archive and allocation deltas unmeasured.

Login reads the user before bcrypt. One INSERT SELECT rechecks ID,
email and digest under PostgreSQL FOR SHARE or the SQLite writer.
Rotation adds a DELETE in the transaction. The account page reads the
session and user separately. An already authorized in-flight action can still finish.

In a separate Go 1.27.3 SQLite shop without CRUD, generation wrote
90 lines of domain logic, a 120-line controller, 141 lines of tests,
45 lines of shared view helpers and 389 regenerated record lines.
No handwritten handler or new framework runtime type was required.
One warm-cache `go test -count=1 ./...` took 1.95 seconds on M5 Pro.
Domain and web archives were 26.7 and 20.0 MB. Runtime allocations and
the PostgreSQL compile delta were unmeasured.

### Order preferences

`cmd/grail.TestRailsOrderPreferences` checks [Rails on PostgreSQL](../../cmd/grail/testdata/preferences.rb).
`TestNewApp` installs [application methods](../../cmd/grail/testdata/preferences.go)
beside generated records and requires [the same trace](../../cmd/grail/testdata/preferences_test.go)
with PostgreSQL JSONB and SQLite TEXT. Reading a flag and saving a note
preserves SQL NULL. Setting a missing flag to true and clearing it leaves
an explicit JSON null. The document changes even though the accessor
returns to nil. Assigning nil to a missing sibling keeps that key absent.

Reverting a stored false value keeps the original bytes and lock version.
A later edit changes only the intended flag. A stale sibling edit fails
and a reload retains the winner and the nested integer 9007199254740993.
An overlay deleting that nested field on a flag write caused the reversion
check to fail on both engines. The shops also reject malformed flag values
and invalid JSON on edit and can restore SQL NULL. This covers sequential
saves of independent revisions and JSON objects with unique keys. It
does not exercise overlapping transactions, duplicate keys, serialized
Ruby stores or automatic merging of sibling edits.

### Order states

`cmd/grail.TestRailsOrderStates` runs [Active Record](../../cmd/grail/testdata/order_states.rb)
on PostgreSQL. `TestNewApp` requires [the same trace](../../cmd/grail/testdata/order_states.go)
from generated orders after an additive migration on each engine. The
draft starts packed with postal delivery. Unknown labels leave both fields
unchanged. Shipping by courier changes the stored pair from 10 and P to
30 and C. An explicit NULL pair overrides both defaults. A third order
with unknown codes 90 and X retains them when its number changes.

The positive scopes select only the shipped order. The named negative
scopes include both the NULL and unknown pairs. Ordinary inequality only
matches the unknown pair. A Go overlay replacing the stage comparison
`IsDistinctFrom` with `Ne` lost the NULL order and failed both child
trace checks. The fixture covers distinct codes, paired columns and
application validation. It does not infer labels from schema constraints
or exercise Rails aliases, boolean codes or named nil values.

### Email normalization

`cmd/grail.TestRailsEmailIdentity` runs the Rails authentication rule on
PostgreSQL. `TestNewApp` requires the same trace from `TestEmailIdentity`
in fresh PostgreSQL and SQLite shops. Assignment trims and lowercases an
address, typed lookup finds it and a raw comparison with the original input
misses. An edit changes the stored address. A legacy mixed-case insert
loads unchanged and a canonical lookup misses it.

Rails rejects a second update to the same canonical address. Each shop
starts two writers on separate connections together and requires one
unique violation, one matching row and the losing account's previous
address. The start barrier permits either order and cannot prove lock
contention.

Before the fix, lowercasing invalid UTF-8 in direct Go calls matched an
account containing U+FFFD on both engines. The correct password could
start a session and a reset request queued mail. Both paths now reject
that input and NUL before conversion. HTTP scalar parsing already rejected
these bytes. The shared trace covers ASCII. Ruby and Go can differ on
Unicode whitespace and casing. Applications own syntax checks, existing
data cleanup and any writes that bypass `NormalizeEmail`.

### Reset link revisions

Both generated shops accepted an unexpired one-hour link issued with
the old lifetime-independent purpose. The [passwords template](../../cmd/grail/scaffold/passwords.tmpl)
now binds the lifetime to the encrypted purpose. The [worker](../../cmd/grail/scaffold/password_mailer.tmpl)
uses the same setting to calculate expiry. A policy change invalidates
outstanding links while that policy is in effect. The generated code
also rejects the earlier unqualified purpose.

[Active Record](../../cmd/grail/testdata/reset_policy.rb) and [fresh generated
shops](../../cmd/grail/testdata/reset_lock.go) must produce the same
[trace](../../cmd/grail/scaffold_test.go). Opening a session preserves a link.
A different purpose, a different configured lifetime, expiry or a changed
address rejects it. Restoring the address restores the link while the
digest still matches. A sibling link survives a rolled-back password
replacement and fails after a committed one. Rails rolls back explicitly.
Both Go adapters force expiry during a blocked replacement. The Rails
fixture uses a custom revision expression. This comparison covers
acceptance decisions, not token bytes or permanent revocation.

### Password reset mail

The [fresh shops](../../cmd/grail/testdata/passwords.go) install job migrations
and run real workers with an in-process delivery callback. A reset request
reads the account and enqueues its ID and a digest of its email and password
hash. Unknown addresses get the same redirect. The tests check response
shape, not timing equivalence. A worker rereads the account, drops stale
requests and issues an encrypted 15-minute link in both MIME alternatives
using a configured HTTPS origin. The deadline starts on each attempt.
Delivery can repeat. A provider must handle deduplication and the address
can still change after the worker's check.

Like the Rails authentication generator, a password change invalidates
outstanding links. Grail also checks the email and digest in the UPDATE,
deletes sessions in the same transaction and checks expiry after both
writes. The [contention test](../../cmd/grail/testdata/reset_lock.go) identifies
the blocked PostgreSQL writer by PID during the DELETE. SQLite holds the
immediate writer and observes a second connection in use. It does not
observe the driver's precise lock state. A late reset rolls both effects
back. Two previously verified writers produce one winner and a login
with the stale credentials cannot create a session. [Chromium](../../cmd/grail/testdata/passwords.mjs)
requests a link, corrects a mismatch without password redisplay, verifies
revocation in another context, signs in again and checks replay.

The [setup guide](../../cmd/grail/README.md#enable-password-resets) uses editable application
code and existing public APIs. A fresh SQLite shop on Go 1.27.3 added 388
generated Go lines across the controller, password operation, mailer and
local worker. No framework runtime type or handwritten handler was added.
A warm `go test -count=1 ./...` took 1.48 seconds on M5 Pro. The domain
and web archives measured 27.2 and 20.3 MB. A separate worker run wrote
a mode 0600 multipart file and exited on SIGTERM. Allocations, provider
delivery and PostgreSQL build costs remain unmeasured.

## Calendar date controls

Rails maps `:date` to `date_field` in `GeneratedAttribute`. The
[live comparison](../../web/form_test.go) checks name, type and leap day
against Action View with offsets that would change the UTC date.
[Parameter tests](../../params/params_test.go) cover date-only strings in
forms and JSON, nullable clearing, omission, range limits and rejection
without mutation. [Generated shops](../../cmd/grail/new_test.go) previously
rejected `delivery_on:date` on both engines. They now reject blank,
repeated and impossible dates without inserting or overwriting a person.

[Chromium](../../cmd/grail/testdata/scaffold.mjs) creates a leap-day delivery,
submits an impossible edit through a custom text input and reads the
saved day in a second tab before correcting the field. A native input
preserved the invalid HTML attribute but displayed an empty value.
The [form](../../web/README.md) switches that control to text on rejection.
The browser uses Los Angeles time. A separate run used a UTC+14 server.

One scaffold argument generates a typed input field, a `web.Date` call
and date formatting in the existing views. The form and parameter
packages grew by 35 net lines. No extra SQL or new record type.
Build costs, allocations and generated byte counts were unmeasured.
Timestamp parsing and optional date controls remain outside this check.

## Request sessions

[Session tests](../../web/webtest/session_test.go) run two users through form
protection. A missing token, a different jar and a reset each reject a
POST. A second GET leaves the first mask usable. Check method override,
duplicate field order, path boundaries, secure cookies and redirects.
[Token tests](../../web/webtest/token_test.go) exercise inert markup, disabled
inputs, form ancestry, entity decoding and conflicting tokens.

[Generated shops](../../cmd/grail/new_test.go) use the helper with health checks,
a cookie set before CSRF, multipart collisions, guest access and session
rotation. [Password recovery](../../cmd/grail/testdata/passwords.go) drains a
real queue, checks delivery contents and submits the form from a different
host than the configured mail origin. Both databases use public imports.
Chromium independently submits [real forms](../../cmd/grail/testdata/scaffold.mjs).

## Committed application tests

[TestSQLiteFixture](../../testdb/testdb_test.go) seeds once. Six parallel copies
each enforce the same foreign key and accept the same unique insert.
A seventh opens after the first six temporary directories are gone.

[Two private databases](../../testdb/testdb_test.go) migrate the same tables,
commit a row in one, check both contents and the test environment marker,
then verify file or database removal after cleanup. PostgreSQL exercises
a URL with a database query parameter. SQLite checks foreign keys after
reconnect and fails to reopen a missing file. The [generated shop](../../cmd/grail/new_test.go)
also checks WAL, busy timeout and competing writes.

[TestReleasedShop](../../cmd/grail/release_test.go) copies the Go blocks from
the [public guide](../../testdb/README.md) into each upgraded shop after
installing authentication. It checks module versions and direct imports,
clears the rollback URL, sets an invalid development URL and requires
two passes without skips. The test creates the same unique email twice,
checks no immediate work for an unknown account, polls one reset and
checks both mail parts, link consumption and sign-in. No Grail private
imports, running worker or provider credentials are required in the app.
The harness supplies a local module proxy, build tools and PostgreSQL
administration URL. This is an executable documentation check. Independent
developer onboarding and recovery after process death remain separate.

## Scaffold onboarding

### Independent shop

A fresh agent used public READMEs and its generated files only. No source
lookups attempted. Both shops exercised CRUD, sessions, a committed reset
job with local mail, and an authenticated account photo. The first run
needed `go mod tidy` after importing storage. A stopped script left SQLite
without `PhotoKey`. Applying the migration and regenerating fixed the
compile error. The [upload guide](../../storage/README.md#upload-from-a-generated-shop)
now covers both steps and the request limit. Both shops accepted a
262,842-byte PNG and checked the original and preview. Five tests per
engine passed without skips in 2.63 s on PostgreSQL and 2.25 s on SQLite
(warm cache, Go 1.27.3, darwin/arm64). The upload took 67 new lines, one
route edit and 82 test lines beyond copied helpers. This pass opened the
root per upload and omitted serving, cleanup and live SMTP. The
[maintainer test](../../cmd/grail/testdata/portrait.go) covers reads and cleanup.

### Release walkthrough

A second fresh agent built separate PostgreSQL and SQLite modules on
Go 1.27.5 using only the root and package READMEs and generated app
files. No source lookups or application compile errors. A sandbox denial
on the Go cache and PostgreSQL socket required local execution. An
inherited GOROOT selected the 1.27.3 compiler. Unsetting it, checking
both versions and reinstalling worked. The public guides now cover
compiler selection, changing a busy port and testing the decoded reset
path on loopback. Repeating those steps passed on both shops.

From setup to the first green browser run took about 3m30s on this
host. Each app added 77 controller lines, a 35-line helper, a 34-line
seed command and route and form edits. The agent extended the 99-line
delivery test by 32 lines. Five tests passed per engine. Simulating a
lost acknowledgement after local file delivery produced two attempts
with one message ID and one file. No real provider was contacted.

The agent had to assemble the portrait workflow from separate guides.
Both shops passed again with the [walkthrough](../../examples/guides/web/content/portrait.md).
Chromium 159 exercised CRUD, stale edit and delete (both 409), sign-in,
a byte-exact 120,303-byte PNG, another account (404), rejection of text
(422) with the original intact, a 1,200,000-byte body (413), request ID
correlation, reset, session revocation and new sign-in. TestNewApp
also compiles the guide blocks and checks the PNG preview and cleanup.
The independent shops exercised local HTTP, without a TLS endpoint.

### Product to password reset

A maintainer followed the [shop walkthrough](../../README.md#scaffold-a-web-app)
from `f2f5361` with a newly installed checkout CLI. Two independent
modules outside the repository used `example.com/shop`, a product,
reviews with a product reference, authentication and the job migrations.
PostgreSQL used separate development and test databases on a disposable
server. Each stage ran `go test -count=1 -v ./...` with no skips. Go
1.27.3 on macOS arm64, three logical processors, warm caches, one run
each. Times in seconds start at `grail new` and exclude CLI installation
and database server startup. The last column starts at copying the
[delivery test](../../testdb/README.md) and includes all application tests.

| Engine | Product | With reviews | With authentication | Delivery edit to green |
| --- | ---: | ---: | ---: | ---: |
| PostgreSQL | 1.86 | 4.73 | 9.89 | 1.58 |
| SQLite | 1.52 | 4.05 | 8.73 | 1.51 |

No handwritten application setup. The delivery test adds 95 lines and
the database helper adds 14 on PostgreSQL or 15 on SQLite, all copied
from the guide. With `GOFLAGS=-trimpath` the original checkout command
failed to locate the source. Both trials passed with `--source`.
The [release rehearsal](../../cmd/grail/release_test.go) initially used
module `shop`, so it missed a failed `shop/domain` import when following
the main README. Changing the rehearsal to the documented path reproduced
the failure. Both engines now run the corrected guide twice on upgrade.
This measures a scripted maintainer run. Independent onboarding and human
reading time remain separate.

### Generated resources

[Generated shops](../../cmd/grail/new_test.go) edit the product registration
in `web/routes.go` before adding people, reviews and authentication.
The [external route test](../../cmd/grail/testdata/route_tree.go) checks
nested captures, a show-only resource, a custom member action, a direct
handler, HEAD, 404 and method lists on both databases. Session routes
use a singleton. Password reset retains PATCH without adding PUT.
Controllers return explicit [action bindings](../../cmd/grail/scaffold/controller.tmpl)
and receive no mux. Installing the inherited session filter leaves
existing controller source and its route registrations in place.

Each generated CRUD registration grows from one line to two to share
the path with form helpers. Authentication adds an explicit block in
the route tree. The generator adds 36 net Go lines including import
handling. No new public type, application edit or database statement is
required. Compile time, archive size and allocations were unmeasured.

[Split record packages](../../cmd/grail/scaffold_test.go) compile and run CRUD
with a records package named `params`. Generated controllers and pages
refer to their records as `domain` to avoid import and local name conflicts.
Before writing a migration the scaffold parses Go comments to locate a
standalone route marker. Tests cover misleading strings, duplicate and
trailing comments, aliased imports and both directions of a PostgreSQL
and SQLite mismatch. This checks the generated `db record.DB` and
`db *sql.DB` signatures. Custom handle types still need a build check.

[Form tests](../../web/form_test.go) reject repeated scalars where Rails
`action_dispatch/http/param_builder.rb` overwrites the previous value.
[Stockroom requests](../../examples/store/product_input_test.go) exercise
duplicate names and counts before checking the stored revision and queued
restock jobs. [Partial updates](../../examples/store/patch_test.go) check the same
effects after CSRF rejection, escaped duplicate JSON keys, a chunked
oversized body, stale versions and invalid fields. A count-only edit
preserves a padded name. Query parameters cannot supply omitted fields.
[Chromium](../../examples/store/testdata/products.mjs) mixes JSON and multipart
edits from two tabs, including file collisions with a field or version.
[PostgreSQL histories](../../examples/store/inventory/product_edit_test.go)
exercise the locked operation for all 48 name and count combinations.
This covers a flat two-field edit with one version per product.

[Selection histories](../../params/params_test.go) cover partial
edits, including malformed values and explicit JSON null. Anonymous and
generic structs require a root before exposing fields. [Multipart edits](../../web/upload_test.go)
compare complete forms with partial edits on parsed bodies, including files
with and without text under the same key. [Form fuzzing](../../web/input_test.go)
checks the exact checked pair, omitted fields, scalar alternatives, query
isolation and all-or-nothing rejection against independent expectations.
`go test ./web -run TestBoundForm` compares complete operation inputs
with atomic record edits across 42 combinations. Missing fields retain
their values on partial edits. Missing counts fail on full forms. A
control outside the selection cannot render an initial or submitted value.
[Fresh apps](../../cmd/grail/new_test.go) submit missing, duplicate and malformed
counts through PostgreSQL and SQLite scaffolds under `bin/verify full`.
The generated SQLite tests use the server's connection options. The
fresh app checks WAL, foreign keys and a five-second busy timeout after
replacing the connection, then runs CRUD.
The [measurements](view-study.md#scalar-form-binding) exclude uploads
and list controls.

The scaffold’s `web.HTMLOnly` middleware negotiates once before dispatch on
each resource route. [Both shops](../../cmd/grail/new_test.go) check `Vary:
Accept`, JSON-only requests, an explicit HTML exclusion alongside a
wildcard and a permitted text wildcard. A 406 leaves no new product
and preserves the original after update and delete attempts. This
policy applies to the generated actions. Health and application-defined
routes select their own formats.

The [fresh review form](../../cmd/grail/new_test.go) posts two products and uses
their assigned IDs to create and reassign a review. Duplicate, nonexistent
and overflowing parent IDs return 422 without changing the saved parent.
Bypassing the controller yields PostgreSQL 23503 or SQLite 787.
The [Rails comparison](../../cmd/grail/testdata/review.rb) rejects an absent
required parent during validation. Deleting that parent on a second
connection in `before_save` raises `ActiveRecord::InvalidForeignKey` on
both insert and reassignment. The original review survives.

Grail holds the parent through the write. The generated controller checks
each reference inside the transaction passed to `SaveTx`. Immediately
before the write, a second connection tries to delete the selected product.
PostgreSQL's `FOR KEY SHARE` blocks the competitor's `FOR UPDATE NOWAIT`
(55P03). SQLite's immediate transaction excludes the competing writer
(SQLITE_BUSY). Both requests redirect and the saved reviews can be read.
This covers the generated connection settings and ordinary deletes.
The lookup grants no authorization. Trigger and commit failures still
propagate. The [split shop](../../cmd/grail/scaffold_test.go) compiles a controller
with parents in two records packages using scalar IDs.

The lock change adds 15 generated lines (434 bytes) on PostgreSQL and
14 (408 bytes) on SQLite for Review with a product and body. Model and
controller output stayed byte-identical for the same scaffold with an
integer field instead. Three Go generator lines reject a conflicting
`save_tx` field. No handwritten application changes or framework exports
are required. The controller still issues one query per reference.
Creation and missing-parent checks now pay for BEGIN and COMMIT. Updates
reuse their existing transaction. Invalid scalar inputs skip the checks.
Build time, archive size and allocations were not measured separately.

With `GRAIL_PLAYWRIGHT` set, the same shops run a [Chromium flow](../../cmd/grail/testdata/scaffold.mjs)
against the generated People, Products and Reviews routes after
regenerating records. Create a review, reject a missing parent, check the
saved ID in a second tab, correct the form and delete the review. Reject a blank email, keep the leading blank line
and literal closing textarea tag in the bio, correct the email, then
edit and delete. Check the POST status, one CSRF token and the expected
method override on every submission. Reload the deleted member for a 404.
On Product edit, submit malformed markup, integer overflow and negative
stock. Each 422 must retain both fields, associate the right error with
the count and leave the original values visible in a second tab. Correct
the count to zero and verify both edits on the redirected page.
The [test server](../../cmd/grail/testdata/browser.go) uses the generated test's
PostgreSQL transaction or temporary SQLite file. It bypasses application
startup and exercises the generated HTML pages.

At `c2003d3` two fresh modules outside the checkout followed the
[public guide](../../README.md#scaffold-a-web-app). Both used the installed CLI,
then the generated launcher. Go 1.27.3 on macOS arm64, warm Go caches,
three logical processors, one run each. Times start at `grail new` and
exclude the shared 0.54 s CLI install and database server startup.

| App | First passing product test | With subscribers, cumulative | Validation edit to passing tests |
| --- | ---: | ---: | ---: |
| PostgreSQL | 2.26 s | 4.95 s | 2.61 s |
| SQLite | 1.82 s | 4.28 s | 2.42 s |

No handwritten setup or missing command for two independent resources.
The generated tests exercised invalid submissions, creation, editing,
readback and deletion with no skips. PostgreSQL used a disposable migrated
database with `GRAIL_APP_TEST_URL` set. SQLite ran without a database URL.
Adding three lines to `ProductInput.Validate` rejected negative inventory.
A separate request assertion verified 422 and the field message on both.
This maintainer trial excludes a fresh developer's learning time, linking
subscribers to products and restock delivery. The trial predates the
shared Go 1.27 minimum.

An existing routes file prevented a Route collision before writes. A broken
template directory left a migration and two Go files in each app.
[Retry and conflict tests](../../cmd/grail/scaffold_test.go) now cover recovery
from that failure, exclusive creation and failed route replacement. Cleanup
assumes a single generator and a running process. It cannot recover a crash.

## Scheduler page cost

[Scheduler.Tick](../../job/tick.go) freezes the cutoff and highest task ID on
the first page. On PostgreSQL 18.7 with 10 of 20,000 tasks due and one
task per page, the original query visited 20,070 task rows after PostgreSQL
switched to a generic plan. The revised query visited 76 under a forced
generic plan. These are transaction-local tuple reads and fetches on
`recurring_tasks`, including enqueue rechecks. Statement count is unchanged.

[The regression test](../../job/tick_test.go) also checks that a dense page stops
early in ID order and that a backwards clock preserves both frozen bounds.
The additional current-time predicate helps PostgreSQL estimate how many
tasks are due. It only applies when the clock has reached the cutoff.

## Blocked recovery page cost

[The PostgreSQL plan test](../../job/dispatch_plan_test.go) prepares the same
query as [SweepBlocked](../../job/release.go). With 500 keys, the first three
live, a two-job page checks five keys and calls `try_release` twice.
Grouping and ordering waiters before checking capacity lets PostgreSQL
stop counting live holders when the page fills. The waiter scan itself
can still cover the entire backlog.

PostgreSQL 18.7, forced generic plans, 20,000 unrelated jobs, 2,000
single-slot keys with nine waiters each. Medians of five executions per
query after a warm-up, alternating order and rolling back each
`EXPLAIN (ANALYZE, BUFFERS, TIMING OFF)`. The comparison uses the
two-promotion page at `f711eef` and the same page after reordering.
Both issue one statement with the existing indexes.

| Reservations | Holder checks before → after | Shared buffer accesses before → after | Execution time before → after |
| --- | ---: | ---: | ---: |
| All expired | 2,000 → 2 | 10,952 → 1,436 | 4.04 → 2.78 ms |
| All live | 2,000 → 2,000 | 9,588 → 9,588 | 3.84 → 3.99 ms |

## Managed PostgreSQL savepoint failures

[Cancel RELEASE or ROLLBACK TO before transmission](../../record/commit_reply_test.go)
and let the parent handle the error. Previously all four cases committed
the child insert and fired the parent's commit callback. Now the managed
parent rejects commit before flushing deferred touches. Its confirmed
rollback fires the rollback callback. An independent reader sees no
rows for a root parent and only the earlier insert when the parent was
a savepoint. The caller still controls a native outer `pgx.Tx`.

## Job savepoint failures

[PostgreSQL fault tests](../../job/savepoint_test.go) cancel RELEASE or ROLLBACK TO
before transmission or [withhold the reply](../../internal/testdb/reply.go)
after transmission. In the first case the server still accepts COMMIT.
Before the fix, a catch-all discard rule could delete the job and commit
the failed handler's enqueue. A batch could finish with only its first callback.

Only a clean rollback passes an application error to the policy. The
tests check durable rows from another connection, both error causes on
rollback failure and Interrupted events. Transactional claims revert.
An external worker's stop callback rolls back while its original claim
stays leased. A batch stays unfinished without a callback cooldown.
The cases cover the pair's savepoint after the individual producer's
savepoint closes. [Lost final COMMIT replies](../formal.md#interrupted-postgresql-commits)
exercise the next poll against the durable outcome. External side effects
remain outside these tests. Active Record's `within_new_transaction` also
propagates rollback failure before `after_failure_actions`. Grail keeps
both causes available through Go error unwrapping.

## Job handler configuration

[Both PostgreSQL execution modes](../../job/execution_test.go) reject a missing
handler before claiming work. The queued row keeps its attempt count at
zero. The [inbound relay](../../mailbox/inbound_test.go) checks the
application handler before wrapping it in a transactional job.

## Job schema baseline trial

At `0d66db3`, PostgreSQL 18.7 installed 54 job functions, including
17 versioned signatures. Migration 15
calls `finish_batch_v14` for ordinary callbacks. Dropping that function
with `RESTRICT` succeeded but broke delivery with SQLSTATE 42883 in
[Stockroom after schema restore](../../examples/store/store_test.go). The
generated record comparison alone still passed. The restore test now
checks the recipient and batch completion.

A temporary Go overlay used a single forward migration derived from a
schema-only dump. The trial removed the other 16 versioned signatures,
renamed the live helper and its call to `complete_batch`, then restored
the result into an empty database. Comparing fresh dumps by object name and kind matched all 106
retained entries after the rename and blank-line removal. The comparison
excluded owners, grants and comments. The trial had 38 functions, all
16 triggers and the same indexes. The trial used 41,878 bytes of forward SQL,
compared with 79,022 across the original scripts, excluding rollback SQL.
The dump also removed comments and blank lines.

* 251 top-level job and mailbox tests passed with race detection. The
  trial excluded 22 tests using historical migrations. A separate version
  26 baseline passed the real 27 → 26 → 27 poll test.
* A synthetic next migration added a nullable column to pending jobs.
  A row lock forced the upgrade to time out. The baseline stayed applied.
  Retrying after release delivered the job queued before the upgrade and
  the new job exactly once in order. The fresh and upgrade paths passed twice.
* Replacing each example's original job script and omitting the 26 later
  job scripts in temporary fixtures passed four Stockroom restock and
  restore tests and six Campfire verification delivery, scheduling and
  recovery tests. Application code and generated records were unchanged.

### Shipped job baseline

[One script](../../job/migrations/001_job_baseline.sql) replaces the 27 files
at bd25f9f in the package, Stockroom and Campfire. The package SQL shrank
from 95,842 to 44,191 bytes including rollback. Fresh PostgreSQL 18.7
schema dumps agreed on all 106 retained entries after excluding 16 obsolete
versioned functions and renaming the one live helper to `complete_batch`.
The comparison keyed dump sections by object, skipped comments, empty
lines and random dump guard tokens, and repeated after rollback and
reinstall. The script creates tables before functions and keeps function
body checks enabled. [Rollback](../../job/install_test.go) locks all nine tables,
refuses stored data and respects dependencies outside the job schema.

All 22 cases omitted by the trial now run. The [CLI test](../../cmd/grail/job_install_test.go)
adds a reversible column under contention. The 21 package cases keep
their current behavior checks and retire expectations specific to removed
schemas. In particular, [admission](../../job/admission_test.go) and
[poll order](../../job/install_test.go) exercise queued work with the column
present and absent, [batch totals](../../job/batch_progress_test.go) read the
status view after the cycle, and [release](../../job/release_test.go) injects a
missing function inside a transaction. Old consumer compatibility and
backfills from pre-release schemas are outside the contract.

[Statement budgets](../../job/poll_bench_test.go) count pgx queries, COPY and
transaction control. Removing checks for retired schemas reduced starting
a one-member batch with a locale and required callback producer from seven
statements to five. Observed clearing of one independent job fell from
six to five statements and from seven to six with paging. Processing the
observed batch member stayed at 14. The [late retry](../../job/environment_test.go)
still needs a second read under the claim token.

Three 300 ms runs of BenchmarkIdlePoll on the empty queue kept plain and
observed polls at three and five statements respectively. Observed polls
fell from 54 to 52 allocations. These counts exclude work inside PostgreSQL.
The observer still checks TEMP privilege and nested capture state.

Three 400 ms runs of BenchmarkJobReinstall on the PostgreSQL Campfire prototype
measured median 43 µs and 223 allocations per reinstall. Copy issues no
SQL. Neither application changed its Go code or generated records.

### Reinstalling into an existing application

A follow-up trial migrated copies of Stockroom, the PostgreSQL Campfire prototype and a clean
scoped install through all 27 job scripts, then enqueued a job in each.
Reusing `create_jobs` for different SQL failed the examples' unscoped
content check. The scoped install skipped it by name. Calling the new
script `job_baseline` copied it into all three histories. Each migration
then failed with PostgreSQL 42P06 because the schema already existed.
Only the baseline stayed pending. Each worker processed the original
payload once and the next poll found no work. The overlay was temporary.
[D22](DECISIONS.md#d22-ship-one-pre-release-job-schema) allows a fresh
database for the pre-release cutover. The [current installer](../../job/README.md#postgresql-jobs) requires a fresh database for this cutover.

[Stockroom](../../cmd/grail/job_install_test.go) also starts with an unscoped
counter migration and a live PostgreSQL counter. Adding cache and cable,
then reinstalling all four packages in a different order, preserved every
filename and byte, the counter, a cached value and a broadcast. Ignoring
the unscoped migration produced a duplicate name on the next migrate.
The PostgreSQL reinstall benchmark now uses Stockroom's history.

Permanent regressions cover Stockroom restore, [repeat installs on PostgreSQL
and SQLite](../../cmd/grail/install_test.go) and [name conflicts late in a
package](../../migrate/boundary_test.go). Before the copy fix, a conflict on
the second file left the first installed. Scanning the destination once
per package reduced the median Campfire job reinstall from 2.116 ms to
0.100 ms and 13,019 to 591 allocations (three 400 ms runs, Go 1.27.3,
darwin/arm64, fixture setup excluded). No SQL runs during copy. The
change adds no generated code or public API.

[Fixed-clock install tests](../../cmd/grail/install_test.go) leave one timestamp
too few for the multi-script cache package. Previously an install on a whole second
left a partial package. Half a second later it succeeded with a file
that discovery rejected. The installer now leaves the directory unchanged
in both cases. One second of clock progress permits installation and a
repeat install without overwriting local edits. [Single-file creation](../../migrate/boundary_test.go)
uses the same cutoff as Active Record's `valid_migration_timestamp?`.
The [CLI regression](../../cmd/grail/job_install_test.go) starts with either
an empty app or an edited first scoped migration and a queued payload.
A row lock forces an additive migration to fail with 55P03. The applied
versions remain unchanged. After release, the test checks the new column
through migrate, rollback and reapply. Reinstallation preserves the local
edit byte for byte and the ledger matches every script in order. Three polls
deliver the original payload, a new payload and then no work. This uses
the CLI command dispatcher in process with a real PostgreSQL database.

## Generated edits

[Connected packages](../../cmd/grail/connected_test.go) generate both layouts
from real PostgreSQL and SQLite catalogs. The external [roster](../../cmd/grail/testdata/connected/roster.tmpl)
checks tenant isolation and inverse identity. The compiler rejects wrong
owners. A [five-room page](record.md#batched-rosters) checks repeated
local IDs, shared members and an empty roster in three statements in
either layout. A users-only edit leaves the split rooms package unchanged.
[Build measurements](record.md#connected-package-comparison) cover
single-owner traversal and a three-table cycle. A separate
[100-table experiment](record.md#connected-roster-at-scale) isolates
association omission from package reuse on both engines.

[SQLite package ownership](../../cmd/grail/sqlite_test.go) keeps the local
membership-to-user association and the foreign room key when rooms move
to a separate package. An invalid through path in the second package
leaves both outputs untouched. Correcting it regenerates only the changed
rooms source. This checks validation before writing. A filesystem failure
during the second replacement can still leave mixed versions.

[Generated PostgreSQL inserts](../../recordgen/testdata/index_test.go) preserve
zero and the empty string for required columns with
[implicit and widthless NULL casts](../../recordgen/source_test.go).
Before the fix, saving the draft failed with SQLSTATE 23502 on the
varchar column. A live Active Record check on the same two declarations
read both defaults as nil and persisted explicitly assigned zero and
empty string while letting PostgreSQL evaluate `abs(-9)`.

[TestNewApp](../../cmd/grail/new_test.go) scaffolds a product, adds a negative
stock rule and migrates a private column on PostgreSQL and SQLite. Both
the direct operation and the browser reject negative stock. A trigger
forbids an UPDATE with the same name in this name-only edit scenario.
An unchanged PATCH succeeds, then a rename persists while a forged
private value leaves the stored default intact.

The [operation](../../cmd/grail/scaffold/model.tmpl) now assigns allowed fields
to the loaded row and uses Changes and Save. Explicit Create preserves
submitted zeroes. The locked read permits a no-op return without Save's
freshness query. Counting data statements in the two implementations,
invalid creates issue none, creates one INSERT, unchanged edits one
SELECT, and changed edits one SELECT and one UPDATE with RETURNING.
This excludes transaction control and controller lookups.

The two-field SQLite Product operation went from 50 lines to 44 and
six if statements to four. The template lost three lines. An overlay
in a standalone scaffold kept the same generated records. The domain
archive went from 16,387,226 to 16,380,652 bytes. Six alternating
three-worker compiles with warm dependencies had medians of 0.50 s
and 0.50 s under concurrent test load (Go 1.27.3, macOS arm64).

Three 300 ms samples with one in-memory SQLite connection measured
the complete input Save transaction. Unchanged edits went from 94 to
95 allocations (median 4,681 to 4,776 bytes) and changing the count
went from 184 to 187 (9,097 to 9,249 bytes). Timing ranges overlapped.
The revision check costs another comparison before a write. It removes
the scaffold's second implementation of assignment selection.

## SQLite module trial

The [merged example](../../examples/sqlite/README.md) and CLI use
modernc.org/sqlite v1.64.0. With database URLs unset, the example passed
`go test -race -count=1 ./examples/sqlite/...` from the root. From the
example directory, `go run ../../cmd/grail` migrated a fresh file and
passed both the pending migration and generated source checks. Its
dependency graph still includes 12 pgx packages.

The single fast gate passed all 74 checks twice. The Go 1.27.0 full
gate ran the same 88 package-qualified checks as the two-module version,
including ten in the SQLite example. [Standalone apps](../../cmd/grail/new_test.go)
exercise both engines through generated modules with GOWORK disabled,
including a validation edit, a second scaffold and regeneration.

Before the Go 1.27 minimum, the nested example passed with database
URLs unset on Go 1.27.3 with
modernc.org/sqlite v1.64.0 (requires Go 1.26). A Go overlay hid its go.mod
and go.sum and changed the generation check to `go run ../../cmd/grail`.
Passing the overlay in GOFLAGS let the subprocess see the same module.
The example passed on Go 1.25.0 with the root's v1.59.0. A fresh
`grail new --sqlite` Product scaffold also passed CRUD with that pair
and, using a temporary modfile, with Go 1.27.3 and v1.64.0.

On Go 1.27.3 darwin/arm64, `go list -deps` counted 306 packages in the
nested app and 305 with the root module. Only golang.org/x/sys/cpu
disappeared. Both and the standalone scaffold included 12 pgx packages.
[record/sqlite](../../record/sqlite/relation.go) imports record, which imports
pgx and pgxpool. This counts compiler dependencies, not linked bytes.

## Verification boundaries

[Coverage identity tests](../../tools/crap/main_test.go) distinguish a deleted
closure from a covered function and reject an allowlist entry that
would transfer to the next sibling. An empty profile exposed one removed
Campfire connection callback independently of which tests ran.


[The inventory](../../tools/testlog/required.txt) includes the Go replays of
the [formal studies](../formal.md), the fresh application test on both
engines, the verification tools and database isolation. The
[package check](../../tools/testlog/inventory_test.go) also rejects
[direct production imports](../parity.md#what-was-compared) of private
framework packages in examples.

[Reference accounting](../../tools/testlog/reference.go) uses structured test
attributes. Removing one Chromium, Rails, Solid Cache or Solid Queue
comparison from a passing live JSON stream failed each replay. The same
tests without their checkouts produce attributed skips in full mode.
[Skip regressions](../../tools/testlog/main_test.go) include misleading log
lines, cleanup output, a different test's dependency and a configured
checkout whose runtime is missing. [Action Cable](../../actioncable/client_test.go)
requires a working Node WebSocket implementation once Rails is configured.

[Discovery](../../tools/testlog/fuzz.go) uses the compiled test binaries. A
nonexistent fuzz target returned success on Go 1.27.3. With
`GRAIL_FUZZTIME=1x`, every target in the trial reported baseline progress
only and [the runner](../../bin/verify) rejected the run. At the default five
seconds, each reported executions. An extra skipped test in an otherwise
passing generated SQLite shop also failed [the parent test](../../cmd/grail/new_test.go).
These checks establish execution. They say nothing about branch coverage.

The
[image](../../storage/file_test.go) checks decode the resulting PNG and bound its
dimensions. [WebSocket](../../actioncable/command_test.go) tests feed raw frames
and wrap mutated action data in valid commands. [CSRF](../../web/csrf_test.go)
and [proxy](../../web/proxy_test.go) tests observe whether the handler ran.
[Signed messages](../../signed/verifier_test.go) use an independent MAC check and
round-trip arbitrary bytes. [Job arguments](../../job/arguments_test.go) exposed
a UTC year overflow. Invalid instants now fail before replacing the receiver.
The same fuzzer compares JSONB string acceptance with the original Go
string's NUL content. On PostgreSQL, a NUL cursor previously failed during
acknowledgement (22P05), losing the attempt count. A [transactional page](../../job/arguments_test.go)
now rolls back its child enqueue and records the retry. A rejected single
insert leaves the transaction usable for a literal backslash escape.

[Batch serialization](../../job/batch_test.go) checks queue identity through
PostgreSQL callback delivery. Before validation, a callback addressed to
`done\xff` reached the valid `done�` queue. Invalid routing text or
unencodable metadata now fails before the batch body runs. A literal
replacement character in a valid queue name still round-trips.

Replayed [the precision regression](../../calendar/testdata/fuzz/FuzzISO8601Precision/a61a6badb66556ea)
with `go test ./calendar -run '^FuzzISO8601Precision$/a61a6badb66556ea'`.
Five race-enabled PostgreSQL and SQLite runs synchronized 12 callers after
their initial miss in [typed repairs](../../cache/values_test.go) and
[shard fetches](../../cache/sharded_test.go). Each required one loader call.

## Permalink snapshots

Campfire history (`PG/web/history_test.go`) compares cursor
windows with an independent sequence of tied IDs and Rails strict loading (`PG/testdata/permalink.rb`).
A separate writer deletes the anchor before the second SELECT. The
returned graph includes its original boosts and a later call sees no
anchor. The snapshot and statement counts (`PG/PORT.md#permalink-snapshots`)
cover this graph only. Ordinary preloads on a pool can see later commits.

## Queued report windows

[Active Job](../../calendar/rails_test.go) serializes the start and period
together. Compare the restored instant and zone with Rails' original
values because Active Support resolves UTC to Etc/UTC. The live comparison
uses Grail's serialized parts to construct the Ruby duration, so it could
miss an encoder that changed their order on both sides.

[Independent expectations](../../examples/store/report_window_test.go) pin the local time,
offset and named location after a worker reads the queued arguments.
Reversing the parts in an overlay of `Duration.MarshalJSON` broke all six
mixed windows on each engine. The [Stockroom tests](../../examples/store/report_test.go)
also check product counts through PostgreSQL COPY and a negative lookback.
SQLite exercises delivery through a second connection. It does not run
the PostgreSQL inventory query. These checks compare outcomes across
different payload formats. Build and runtime costs were unmeasured.

### Signed report windows

[Signed window comparisons](../../calendar/rails_test.go) construct the operands
independently in Ruby and Go. Each side negates eight durations and
subtracts every ordered pair before its own job JSON round trip. Four
Toronto starts exercise leap February, month-end clamping and both DST
changes. Compare the timestamp and offset for both ordered steps and
grouped wall-clock arithmetic. [Stockroom](../../examples/store/report_window_test.go)
also sends signed windows through both real queues. At 03:30 on March 8,
2025, applying one day then subtracting two hours ends at 00:30 on March 9.
Subtracting the hours first ends at 01:30.
Reversing the steps in Neg with a temporary Go overlay produced four
Rails mismatches, including February 28 instead of leap day.

[Boundary tests](../../calendar/duration_test.go) compare signed nanosecond
arithmetic with arbitrary-precision integers. FuzzDuration checks exact
cancellation across JSON and compares negated Since with Ago whenever
negation fits. The live comparison also multiplies the eight periods,
one and a half days and half a month by −2, 0, 2 and 3. Each side
serializes the result before applying it. A separate Go check starts
on January 31, 2024 and distinguishes March 31 after one two-month step
from March 29 after two monthly steps. The integer oracle covers
products outside the shared range, including the minimum int64 times −1.

## Report arguments on retry

The [shared input](../../job/testdata/report_values.json) supplies decimal text
and ISO dates independently to [Active Job](../../job/arguments_rails_test.go),
[PostgreSQL](../../job/value_arguments_test.go) and [SQLite](../../job/sqlite/report_test.go).
It includes inclusive and exclusive ends, missing lower or upper bounds,
leap days and positive and negative prices beyond exact float64 precision.
The SQLite handler selects five labeled sales across the cases. It writes
the result, changes an in-memory endpoint and fails. A second connection
checks rollback, retries the parked job by generation and verifies the
original arguments, job ID, selected labels and price text. Omitting a
range field parks the job before the handler runs.

A temporary overlay decoding through an untyped JSON value changed
`12345678901234567890.000000000123456789` to `12345678901234567000`.
The first SQLite attempt caught it. Only SQLite exercises operator retry
in this comparison. The fixtures check finite values and preserve digits
through TEXT storage. They do not exercise SQL decimal arithmetic.

## Calendar product reports

[Calendar checks](../../calendar/day_test.go) walk a 400-year Gregorian cycle
in UTC, identifying month changes a day at a time. The live Rails check
compares the month, quarter and year containing each sample, including
every month end in Toronto in 2024. Computing the month end with
`start.AddDate(0, 1, 0)` in a temporary overlay failed eight comparisons.
In Kathmandu that included the first 15 minutes of February 1986.

[Stockroom](../../examples/store/week_test.go) labels each product by its local
year and month independently of the SQL bounds. Both generated adapters
select IDs for every month, quarter and year across three adjacent years
per zone. Fixtures bracket leap day, quarter changes and New Year by one
microsecond. The application uses one bounds call and two comparisons
per query. No generator changes were needed. Build cost, allocations and
throughput for these helpers remain unmeasured.

## Weekly product reports

[WeekBounds](../../calendar/day_test.go) compares all seven week starts with
Active Support's Date#all_week around six midnight fixtures, leap day and
New Year. Each endpoint uses the reporting zone. A temporary overlay
that computed the end with `start.AddDate(0, 0, 7)` failed 48 comparisons,
including a São Paulo week ending one hour early. The local test walks
backward to each weekday independently across New Year.

[Stockroom](../../examples/store/week_test.go) selects product IDs through the
generated PostgreSQL and SQLite queries for three adjacent weeks. Fixed
UTC instants include microsecond neighbors of both boundaries in São Paulo,
Havana, Apia and Paris. Each ID must appear in exactly its expected week.
These are direct queries. The comparison covers civil dates on the modern
Gregorian calendar and inherits the [midnight limits](../../calendar/README.md#reporting-by-date).

## Adjacent business days

[StartOfDay](../../calendar/day_test.go) pins UTC instants independently and
compares the dates around each transition with live Active Support.
São Paulo and Apia failed with plain Go midnight construction. The
comparison includes Kathmandu's 15-minute gap and Casey's repeated
midnight with standard time on both sides.

[Stockroom](../../examples/store/report_test.go) enqueues three adjacent dates
per zone through PostgreSQL COPY and runs the jobs from Tokyo. For
São Paulo, Havana and Apia the product IDs in each half-open query match
the dates obtained by converting individual instants into the store zone.
Rows include microsecond neighbors of both boundaries. Apia's skipped
date selects nothing. The test exercises a queued report, with no
reporting UI or SQLite product query. It does not establish that every
historical local date forms one continuous interval.

## Application Cable

Campfire (`PG/web/cable.go`) keeps session identity on one
connection and the original membership on each room channel. The
two-room test (`PG/application_cable_test.go`) accepts either
order for the surviving refresh and the rejection. It checks continued
delivery, reconnect, refusal of a previously signed stream and refusal
of a logged-out session cookie. The Rails consumer (`PG/testdata/rooms_client.mjs`)
uses the same server, forgets the rejected subscription, reconnects the
survivor and stops reconnecting after logout. A virtual clock (`PG/web/cable_test.go`)
checks silent intervals and typing expiry. A separate PostgreSQL check
ages the heartbeat after a missed session or account revocation.

[Retained replay](../../actioncable/replay_test.go) uses the Rails JavaScript
client with both PostgreSQL and SQLite. A one-message page forces another
read after trim removes an unread position. The fixture maps the gap to
one rejection. The sibling still delivers and a fresh cursor can resume.
This tests a known recovery position. It does not reconstruct application
state, run the Solid Cable adapter or prove that an in-flight frame can
be recalled. The Campfire timeline uses its own HTTP reconciliation (`PG/PORT.md#signed-streams-and-unread-events`).

Compared with the closures at ca6150b, the three Campfire files grew from
559 to 574 lines. One membership loop now serves all room channels.
Framework production code, public concepts, generated code and SQL are
unchanged. Three alternating warm-dependency compiles per version on
Go 1.27.3, M5 Pro, six Go processors gave median web compile times of
3.172 and 3.197 seconds and archives of 132.15 and 133.06 MB.
BenchmarkCableSetup (`PG/web/cable_test.go`) measured
authentication, two RoomChannel subscriptions and teardown with real
PostgreSQL. Three runs of 200 iterations gave medians of 201 and 199 µs,
44,266 and 42,981 bytes, 545 and 540 allocations. Timing ranges overlap.
The benchmark excludes network framing and live delivery.

### Message replay after edits

Solid Cable retains the payload supplied by the broadcaster. Campfire
on Grail stores an action and message ID, so replay reads the current
record. TestMessageReplay (`PG/web/message_stream_test.go`)
compares warm and cold renderers in one process with the PostgreSQL
timeline after an edit and deletion. Removing membership denies both
replay and a fresh download. This cannot retract a download in progress
or prevent revocation between the final check and a socket write.
Fan-out measurements (`PG/PORT.md#replaying-a-changed-message`)
separate overlapping work from later replays.

### Revocation during a broadcast

Two Chromium sessions (`PG/testdata/revocation.mjs`)
sign up through Campfire and subscribe with their cookies, signed
room names and the Rails Action Cable client. The test opens a separate
same-origin page for each client to exclude the application's HTTP
refresh and EventSource fallback. A PostgreSQL lock (`PG/application_cable_test.go`)
blocks the boost preload. Once PostgreSQL confirms a blocked reader, the
test deletes and recreates the second viewer's membership with the roster
notification disabled for that change. The first client receives the
article. The second receives only its initial refresh and a rejection.
Ignoring the delivery check via Go overlay sent the article to both.

A second barrier (`PG/web/message_stream_test.go`) holds
the mention visibility query after PostgreSQL has selected its result.
After removing the mentioned member, a concurrent replay must show the
fallback while the original completes with the previous label. An overlay
omitting Forget failed with the stale label. Measurements (`PG/PORT.md#concurrent-mention-delivery`)
count every visit across up to 128 viewers. The browser test establishes
ordering around a blocked load, without assuming how many sockets joined
one load. Neither test retracts frames already authorized for transmission.

[Slow readers](../../cable/fanout_test.go) pause after one retained message
while other consumers cross a page boundary. [Stream cancellation](../../actioncable/disconnect_test.go)
checks revocation while a producer waits for a writer. The
[upstream comparison](#solid-cable-drain) also delays a listener through
a partial flush. These are separate schedules.

### Ordered action replies

[The channel comparison](../../actioncable/replies_test.go) passes identical
commands to [Rails perform_action](https://github.com/rails/rails/blob/72fd525d9c012ecfe8177eeeb7988000a7cd873b/actioncable/lib/action_cable/channel/base.rb#L189-L200)
and a live Grail socket. A [Ruby connection recorder](../../actioncable/testdata/replies.rb)
captures five transmissions across two identifiers. Compare order,
identifier and JSON values, including an array, null, false and Unicode.
A resubscription confirmation bounds the trace. The [Rails JavaScript client](../../actioncable/testdata/client.mjs)
receives both history frames before the next command's echo. Go tests
also cover empty replies, ordinary slices, rejecting one subscription
while the other remains active and a second frame that fails to encode.

[Pipe tests](../../actioncable/pressure_test.go) count marshaler calls at
blocked writes. Virtual time covers resume, timeout and shutdown.
Removing the cancellation check with a Go overlay serialized a third
frame after shutdown while the second was in flight. The wire comparison
covers successful commands. [D89](DECISIONS.md#d89-how-can-one-action-cable-command-send-several-messages)
describes partial delivery and the difference in action error handling.

### Shared Action Cable identifiers

The [Rails JavaScript client](../../actioncable/testdata/shared.mjs) runs over a
real socket against [Grail](../../actioncable/client_test.go). Two listeners
share confirmation and a reply. One leaves, another joins late, and the
last removal sends one unsubscribe. Reusing the identifier opens a new
channel after the previous close. Two rejected listeners each receive
one rejection callback and the accepted channel can still perform an
action. Two accepted lifetimes each run cleanup once.

The [Ruby replay](../../actioncable/testdata/shared.rb) feeds the actual
outgoing commands to Rails' subscription registry. It requires duplicate
subscribe commands, compares every channel frame in order and checks
that the registry ends empty. Rails raises AlreadySubscribedError inside
the registry. Grail silently ignores the duplicate. Neither sends another
confirmation. A Go overlay that reconfirmed an existing identifier failed
the callback sequence. The replay excludes welcome, pings, transport
reconnection and the duration of retries for a late listener.

### Switching live sources

[Two subscriptions](../../actioncable/switch_test.go) share a topic, then one
moves rooms while keeping its alerts. The same trace replaces and stops
sources, including a repeated stop. PostgreSQL and SQLite each forward
the same nine identifier and payload pairs as the [Ruby channel](../../actioncable/testdata/switch.rb)
using [Rails streams](https://github.com/rails/rails/blob/72fd525d9c012ecfe8177eeeb7988000a7cd873b/actioncable/lib/action_cable/channel/streams.rb#L90-L151).
The Ruby adapter dispatches synchronously. Grail waits for registration
before publishing. This comparison leaves the handoff interval open.

A separate socket test holds an old send during replacement and checks
cleanup before startup. A Go overlay discarding the retiring producer's
result sent a false success on rejection, unauthorized disconnect and a
cleanup failure joined with cancellation. All three cases failed as
expected. The [replacement model](../formal.md#replacing-a-live-source)
also found two distinct schedules after cancellation. [Go replays](../../actioncable/disconnect_test.go)
check that a retired payload cannot reach the replacement and that the
writer still observes an error handed off before producer exit.

### Pausing a channel

The [Rails test](https://github.com/rails/rails/blob/72fd525d9c012ecfe8177eeeb7988000a7cd873b/actioncable/test/channel/stream_test.rb#L162-L191)
stops two broadcasts on one channel and keeps a second listener on the
shared broadcast. The [Ruby fixture](../../actioncable/testdata/switch.rb)
and [Go socket trace](../../actioncable/switch_test.go) repeat the pause,
deliver on the other subscription and restart a source on the first
without resubscribing. Both retained log engines run the comparison.

[Paired producers](../../actioncable/disconnect_test.go) wait for each other
at cancellation. All 25 ordered pairs of cancellation, rejection,
cleanup error, lost authorization and panic sentinel check the selected
failure and empty registry. A sequential cancel-and-join overlay deadlocked
under synctest. Selecting the first error instead masked a cleanup failure
with a rejection. A real socket checks simultaneous rejection and lost
authorization, one channel close after both exits and no reconnect.
The tests assume cooperative cancellation and do not bound callback time.

### Slow socket delivery

[TestSlowSubscriber](../../actioncable/pressure_test.go) connects two WebSocket
readers to one SQLite retained stream over separate pipes. While one
write stalls, the other reader receives all three messages without
advancing virtual time. Releasing the reader preserves order. Revoking
access allows the first frame through and rejects the next delivery and
resubscription. A blocked pipe stays open until the five-second deadline.
An authorized reconnect can replay all three. Returning on handoff
failed all three cases and violates [Backpressure](../formal.md#comparing-the-fault-with-go).

[TestRailsWriteRecovery](../../actioncable/pressure_test.go) fails the second
write before it reaches the network. The [Rails client](../../actioncable/testdata/recovery.mjs)
runs its stale check with adjusted timestamps and observes positions
1, 1, 2, 3 across two connections. The consumer applies each once.
This exercises resubscription without measuring real reconnect jitter.
[Solid Cable](../../cable/testdata/solid_cable.rb) also lets the fast reader
progress. Rails buffers the blocked reader's frames and later flushes
A, B, C and E. Grail waits per producer. Neither test establishes what
a peer received after a partial network write.

## Verified slices

| Area | Reference | Evidence |
| --- | --- | --- |
| Empty write pages | [Empty scopes](AREL.md#empty-scopes) | [Both adapters](../../record/empty_scope_test.go) reject invalid and cross-dialect filters without a driver. [Stockroom](../../examples/store/none_test.go) observes zero trigger calls for None and grouped LIMIT 0, then four for a live page matching no rows. |
| Encrypted attributes | rails/activerecord encryption/encrypted_attribute_type.rb and encryptable_record_test.rb, Ecto.Type URI example | [Custom URL edits, NULL, no-op ciphertext preservation and optimistic versions](../../record/encrypted_attribute_test.go). Live Rails comparison and [offline PostgreSQL cutover](../../record/encrypted_cutover_test.go) with stale export rejection. Separate ciphertext formats. |
| Multiple databases | rails/activerecord transactions_test.rb and after_all_transactions_commit | [All four commit outcomes with two PostgreSQL databases](../../record/multidb_test.go), [mixed-engine callbacks](../../record/commit_group_test.go) |
| Active Record empty scopes | rails/activerecord relation/query_methods.rb, relation/calculations.rb and null_relation_test.rb | [Live Rails results and SQL notifications](../../record/none_rails_test.go), [PostgreSQL stock scopes](../../examples/store/none_test.go), [SQLite inventory](../../examples/sqlite/none_test.go) and Campfire blank searches (`PG/searches_test.go`) |
| Active Record exclusion | rails/activerecord relation/query_methods.rb and excluding_test.rb | [Live Rails comparison](../../record/excluding_rails_test.go), [SQLite composite keys](../../examples/sqlite/excluding_test.go) and [generated type checks](../../recordgen/source_test.go) |
| Campfire cross-room search | once-campfire searches_controller.rb, search.rb and message/searchable.rb | Reference trace (`PG/testdata/searches_test.rb`) and PostgreSQL request and concurrency tests (`PG/searches_test.go`) |
| Ordering by listed values | rails/activerecord relation/query_methods.rb and field_ordered_values_test.rb, once-campfire tracked_room_visit.rb | [Live Rails comparison](../../record/value_order_rails_test.go), [parameter reuse](../../arel/value_order_test.go), [SQLite inventory](../../examples/sqlite/value_order_test.go) and Campfire landing room (`PG/campfire_test.go`) |
| Multi-record find | rails/activerecord relation/finder_methods.rb and test/cases/finder_test.rb | [Rails duplicate matches masking missing keys](../../record/membership_rails_test.go), [SQLite label requests](../../examples/sqlite/sheet_test.go), [composite key lookups](../../examples/sqlite/finder_test.go) and [PostgreSQL product lookups](../../examples/store/finder_test.go) |
| Active Record membership and cardinality | rails/activerecord relation/finder_methods.rb, relation.rb, finder_test.rb and relations_test.rb | Live Rails comparisons for [membership](../../record/membership_rails_test.go) and [bounded counts](../../record/calculation_rails_test.go), [PostgreSQL DISTINCT ON](../../examples/store/finder_test.go), [SQLite composite keys](../../examples/sqlite/finder_test.go) and [SQLite inventory counts](../../examples/sqlite/calculation_test.go) |
| Active Record calculations | rails/activerecord relation/calculations.rb and calculations_test.rb | [Live Rails comparison](../../record/calculation_rails_test.go) of grouped and scalar calculations, [Stockroom numerical widening](../../examples/store/calculation_test.go), [SQLite inventory and date expressions](../../examples/sqlite/calculation_test.go) and [query validation](../../arel/calculation_test.go) |
| Filtered association pages | Rails QueryMethods includes and Ecto.Query preloading | [Live Rails](../../record/association_join_rails_test.go) compares joined preloads, includes, references and eager loading. [SQLite](../../examples/sqlite/associations_test.go) checks both child sets in two statements. Campfire (`PG/rooms_test.go`) selects rooms by viewer and labels them by peer. | Equal page contents on stable data. Grail issues separate preload queries. |
| Native selection and edits | Rails querying.rb find_by_sql and Ecto.Repo.load | [Rails](../../record/dirty_rails_test.go) and [Stockroom](../../examples/store/finder_test.go) edit a JSON-selected row and reject a stale edit. [SQLite inventory](../../examples/sqlite/finder_test.go) broadcasts only the successful edit. [Generated PostgreSQL](../../recordgen/source_test.go) saves a SETOF result after a column addition. | Grail custom scans have no revision. Rails tracks selected attributes and raises on a missing column read through brackets. |
| Read-only catalog | Rails readonly_test.rb and Ecto.Repo read_only | [Rails](../../record/readonly_rails_test.go) blocks instance saves and destruction but permits bulk updates. [Stockroom](../../examples/store/readonly_test.go) and [SQLite labels](../../examples/sqlite/sheet_test.go) render with readers that reject all three writes to products. | The restriction belongs to the handle. A record passed to a writer remains editable. |
| Stockroom subscriber counts | Rails Active Record Query Interface guide, left_outer_joins | [Rendered counts](../../examples/store/index_test.go) include products without subscribers and check one query across searches. [Measurements](../record.md#stockroom-subscriber-counts) cover 100 products. |
| Active Record projections | rails/activerecord relation/calculations.rb and calculations_test.rb | [Live Rails comparison](../../record/projection_rails_test.go), [SQLite inventory](../../examples/sqlite/projection_test.go), [nullable dynamic fields through Find, PickNull and Save across all five SQLite storage classes](../../recordgen/testdata/sqlite_test.go), [SQL limits and locks](../../arel/projection_test.go) and [compile-time scope and type checks](../../recordgen/source_test.go) |
| Application creation and serving | rails/railties app_generator.rb, bin/rails.tt, server_command.rb and rails/health_controller.rb | [Generate and exercise PostgreSQL and SQLite apps](../../cmd/grail/new_test.go), including a hand-edited validation and a second resource, [health checks and request draining](../../web/server_test.go) |
| Service lifecycle | solid_queue lifecycle_hooks.rb, app_executor.rb, supervisor.rb, worker.rb, scheduler.rb and integration/lifecycle_hooks_test.rb | [Live start, stop and exit failures emit instrumentation before notification. Later cleanup runs and repeated errors reach separate reports.](../../job/lifecycle_test.go), Campfire scheduler readiness (`PG/maintenance_test.go`) |
| Job infrastructure failures | solid_queue app_executor.rb, processes/registrable.rb, scheduler/recurring_schedule.rb and supervisor/maintenance.rb | [Live AppExecutor ordering, startup rollback, scheduler reads and cancellation](../../job/report_test.go), [poll panic and registration loss](../../job/supervisor_test.go), Campfire cleanup failure and recovery (`PG/maintenance_test.go`) |
| Error reporting | rails/activesupport error_reporter.rb, action_dispatch executor.rb, active_job exceptions.rb, solid_queue app_executor.rb | [Live Active Support comparison and scoped subscribers](../../report/report_test.go), [failed field filters](../../report/report_test.go), [request cancellation and body limits](../../web/report_test.go), [live retry and discard comparison](../../job/terminal_test.go), [worker polls](../../job/report_test.go), [Stockroom request and retry reports](../../examples/store/store_test.go). Campfire (`PG/invitation_test.go`) and [fresh shops on both engines](../../cmd/grail/new_test.go) force a session lookup error and malformed job. Check for reports without the query token or job contents. The harness interrupts the unmodified worker after observing its first job report. |
| Model validation and forms | rails/activemodel errors.rb and error.rb | [Ordered errors and codes](../../model/model_test.go), [escaped form summaries and parsing precedence](../../web/form_test.go), [Stockroom request tests](../../examples/store/store_test.go) |
| Browser requests | rails/actionpack request_forgery_protection.rb, remote_ip.rb and routing/mapper.rb | [Masked tokens and method overrides](../../web/csrf_test.go), [cross-site navigation and form submission](../../web/browser_test.go), [flash clock skew](../../web/flash_store_test.go), [forwarding boundaries](../../web/proxy_test.go), Campfire proxied sessions (`PG/proxy_test.go`) |
| Cross-tab forms and clock skew | Rails request_forgery_protection.rb CookieStore and Action Dispatch flash | [Chromium](../../web/testdata/forms.mjs) rejected a cross-site POST and submitted an earlier form after an external link. A [cookie jar two minutes ahead](../../web/flash_store_test.go) kept a new one-minute flash and the server rejected replay after expiry. |
| Flash messages | rails/actionpack action_dispatch/middleware/flash.rb, action_controller/metal/flash.rb and flash_hash_test.rb | [Seven-request Rails comparison, rotation, expiry and discard rules](../../web/flash_store_test.go), [Stockroom redirects and replica handoff](../../examples/store/store_test.go), [cookie and lifecycle limits](../../web/README.md#flash-messages) |
| Key derivation and rotation | rails/activesupport key_generator.rb and key_generator_test.rb, railties application.rb and application/configuration.rb | [Rails and OpenSSL vectors, concurrent cache and live digest rotation](../../signed/key_generator_test.go), [Stockroom replica handoff](../../examples/store/store_test.go), [settings](../../signed/README.md#key-derivation-and-rotation) |
| Encrypted messages and cookies | rails/activesupport message_encryptor.rb, key_generator.rb, railties application.rb and actionpack cookies.rb | [Rails JSON fixtures, Ruby reader, rotation, mutation and fuzz tests](../../signed/encryptor_test.go), [cookie purpose, expiry, size and Rails serializer](../../web/encrypted_cookie_test.go), [Stockroom subscription confirmation](../../examples/store/store_test.go) |
| Message rotation | rails/activesupport message_verifier.rb, messages/rotator.rb and actionpack middleware/cookies.rb | [Digest pairs, invalid fallback handling and live Rails rotation](../../signed/rotation_test.go), [encrypted cookies](../../web/encrypted_cookie_test.go), Campfire WebSocket subscriptions (`PG/notices_test.go`) |
| Signed messages | rails/activesupport message_verifier.rb, messages/metadata.rb and Turbo signed_stream_verifier | [JSON, purpose, expiry, rotation and Rails fixtures](../../signed/verifier_test.go), [wire format](../../signed/README.md) |
| Campfire notification delivery | once-campfire message/broadcasts.rb, unread_rooms_channel.rb, room_messages_channel.rb and system/unread_rooms_test.rb | Worker pagination, signed streams, membership checks and rollback (`PG/notices_test.go`), delayed notices between tabs (`PG/testdata/live.mjs`) and live alerts (`PG/PORT.md#live-alerts`) after worker retry, edits and removal. Offline device push remains open. |
| Campfire collaboration | once-campfire presence_channel.rb, typing_notifications_channel.rb, membership/connectable.rb, room.rb and typing_tracker.js | Presence leases (`PG/chat/presence.go`), socket and expiry tests (`PG/socket_test.go`), two Chrome sessions and reconnect (`PG/testdata/live.mjs`) |
| Remote disconnects | rails/actioncable remote_connections.rb, connection/internal_channel.rb, client_test.rb and solid_cable trim_job.rb | [Cross-server targeting, reconnect policy, rollback and cancellation](../../actioncable/remote_test.go), Campfire logout and scheduled expiry (`PG/socket_test.go`) |
| Action Cable JSON sockets | rails/actioncable server/socket.rb, connection/subscriptions.rb, channel/base.rb, JavaScript consumer and once-campfire room_channel.rb | [Handshake, lifecycle, actions, shutdown](../../actioncable/server_test.go), [Rails client](../../actioncable/client_test.go), [subscription reuse](../../actioncable/lifetime_test.go), [bounded socket model and Rails calibration](../formal.md#one-grail-socket), Campfire authorization and revocation (`PG/socket_test.go`), [scope](../../actioncable/README.md) |
| Encrypted retained messages | solid_cable message/encryption.rb and configuration.rb, rails/activerecord encryption/key_provider.rb and encryptor.rb | [Rotation, historical plaintext, isolated cursor failures and OpenSSL fixture](../../cable/encryption_test.go), [Stockroom replay and rollback](../../examples/sqlite/stock_test.go), [format and limits](../../cable/README.md#encrypted-retained-messages) |
| Shared cable polling | solid_cable subscription adapter Listener and message.rb, rails/actioncable SubscriberMap | [Fan-out, cancellation, bounded queries and independent gaps](../../cable/shared_test.go), [PostgreSQL wakeups](../../cable/messages_test.go), [SQLite stock displays](../../examples/sqlite/stock_test.go), [operational semantics](../../cable/README.md#shared-polling) |
| Incremental room messages | once-campfire messages_controller.rb, message/broadcasts.rb and messages Turbo templates | Transactional changes, authorization and HTTP responses (`PG/notices_test.go`), shared rendering and revocation during delivery (`PG/web/message_stream_test.go`), two browsers and pagination (`PG/testdata/live.mjs`) |
| Inline references | rails/actiontext attachable.rb and once-campfire message/mentionee.rb, room/message_pusher.rb and message/searchable.rb | Signed slots, per-room visibility, mentions, push eligibility and lookup counts (`PG/web/inline_test.go`) with Action Text lookup, minification and plain text (`PG/testdata/inline.rb`). PostgreSQL and Chromium trial (`PG/PORT.md#inline-reference-trial`) checks whole-mention deletion, undo and standalone submission, checks adjacent search terms and standalone mentions with an empty search vector, and checks real event replay after revocation. Chromium (`PG/testdata/emoji.mjs`) selects a member and custom emoji, checks both signatures in the editor and verifies live and reloaded display in another session. HTTP coverage (`PG/messages_test.go`) follows a signed directory token through posting, display, search and stale editing. TestInlineWriteLocks checks commit and rollback of a competing membership removal and the lifetime of the emoji lock. Mixed-room results (`PG/web/inline_test.go`) verify separate visibility in one query. Broadcast replay (`PG/PORT.md#replaying-a-mention`) compares four event cache strategies across removal and rejoining. Writer overlay (`PG/PORT.md#concurrent-emoji-removal`) checks concurrent emoji deletion during post and edit. Reader overlay (`PG/PORT.md#inline-readers`) compares display and signature reuse on one message and a page. [Document tests](../../richtext/document_test.go) check batch-local verification, immutable slot order, rejection, revocation, separate storage, editor and display markup, and word boundaries after filtering (`PG/PORT.md#search-text-after-filtering`). |
| Uploads | once-campfire user/avatar.rb, message/attachment.rb and pixel_limit.rb | [Image limits](../../storage/file_test.go), avatar dimensions (`PG/profile_test.go`), concurrent file admission (`PG/web/uploads_test.go`), media rollback (`PG/media_test.go`) |
| Live delivery | rails/actioncable PostgreSQL adapter and subscriber map, solid_cable message model, batched broadcaster and trim job | [Listener recovery and transport cleanup](../../cable/listener_test.go), [PostgreSQL and SQLite streams, large batches, exclusive cutoffs and sub-tick retention](../../cable/messages_test.go), [direct and shared reads across retention gaps](../../cable/retention_test.go), [encrypted inventory batches](../../examples/sqlite/stock_test.go), [writer lifecycle](../../cable/writer_test.go), Campfire revocation (`PG/events_test.go`) |
| Unix process supervision | solid_queue fork_supervisor.rb, processes/runnable.rb, processes/supervised.rb, supervisor/signals.rb, forked_processes_lifecycle_test.rb and supervisor_boot_signal_test.rb | [Real subprocesses](../../job/exec_unix_test.go) test sibling isolation, crash replacement, startup timeouts, TERM during hooks, INT, repeated TERM, parent loss, foreground group QUIT, worker group isolation and forced shutdown. [Stockroom](../../examples/store/README.md) runs delivery and maintenance separately. External job recovery follows the job lease. |
| Process supervision | solid_queue async_supervisor.rb, processes/registrable.rb, process/prunable.rb and supervisor/maintenance.rb | [Registration, heartbeat deadlines, restarts, draining and independent leases](../../job/supervisor_test.go), [process CLI](../../cmd/grail/jobs_test.go), [operating differences](../../job/README.md#supervising-workers-and-schedulers) |
| Job claims and polling | solid_queue ready_execution.rb, claimed_execution.rb, scheduled_execution.rb, processes/poller.rb and instrumentation_test.rb | [Claim timing, deferred commit failure, read-only transaction and selection](../../job/events_test.go), [admission pages, deferred dispatch failures and canceled idle polls](../../job/dispatch_test.go), [worker identity](../../job/supervisor_test.go), [Stockroom retries](../../examples/store/store_test.go) |
| Job continuations | rails/activejob continuable.rb, continuation.rb, continuation/step.rb, continuation/validation.rb and continuation_test.rb, solid_queue_adapter.rb, once-campfire message/broadcasts.rb | [Live Rails step sequence, shutdown, atomic pauses, limits and lease fencing](../../job/continuation_test.go), Campfire page rollback (`PG/notices_test.go`), [transaction and rollout semantics](../../job/README.md#resumable-jobs) |
| Continuation instrumentation | rails/activejob continuation.rb, continuable.rb and structured_event_subscriber_test.rb | [Live notification order](../../job/continuation_test.go), [observer isolation, logging and panic recovery](../../job/continuation_events_test.go), Campfire checkpoint failure and resume (`PG/notices_test.go`) |
| Job submission times and priority | rails/activejob core.rb, exceptions.rb and exceptions_test.rb, solid_queue job.rb and failed_execution.rb | [Rails retry comparison, lease recovery and upgrade](../../job/timestamps_test.go), [Stockroom retries and operator replay](../../examples/store/store_test.go), [failure inspection](../../cmd/grail/jobs_test.go), [execution metadata](../../job/README.md#submission-times-and-priority) |
| Job locale and time zone | rails/activejob core.rb, execution_state.rb, solid_queue batch/callbacks.rb and recurring_task.rb | [Live Rails execution, durable retries, callbacks and schedules](../../job/environment_test.go), [Stockroom COPY](../../examples/store/batches_test.go), [rollout and defaults](../../job/README.md#locale-and-time-zone) |
| ISO 8601 durations | rails/activesupport duration/iso8601_parser.rb, duration/iso8601_serializer.rb, core_ext/duration_test.rb and rails/activejob duration_serializer.rb | [Live decimal and clock comparisons](../../calendar/rails_test.go), [precision, signs, overflow and fuzzing](../../calendar/iso8601_test.go), [fractional reporting window](../../examples/store/report_test.go), [format and limits](../../calendar/README.md#iso-8601-durations) |
| Calendar durations | rails/activesupport duration.rb, time_with_zone.rb and core_ext/date/calculations.rb, rails/activejob serializers/duration_serializer.rb | [Live ordered duration and wall-clock arithmetic](../../calendar/rails_test.go), [month ends, gaps, repeated hours, overflow and fuzzing](../../calendar/duration_test.go), [Stockroom COPY and reporting](../../examples/store/report_test.go), [report windows on both queues](../../examples/store/report_window_test.go), [semantics](../../calendar/README.md) |
| Calendar and range arguments | rails/activejob serializers/time_with_zone_serializer.rb, range_serializer.rb, date_serializer.rb and big_decimal_serializer.rb | [Bidirectional Rails values across a repeated hour and shared date and decimal cases](../../job/arguments_rails_test.go), [open bounds, nanoseconds, PostgreSQL dates and decimals](../../job/value_arguments_test.go), [Stockroom reporting day](../../examples/store/report_test.go), [format](../../job/README.md#dates-named-zones-and-ranges) |
| Job argument serialization | rails/activejob arguments.rb, execution.rb and argument_serialization_test.rb, solid_queue job.rb and claimed_execution.rb | [Live GlobalID batch behavior](../../job/arguments_rails_test.go), [replacement after single-member serialization failure with exact completion counts](../../job/batch_test.go), [COPY errors, transactional retries and external batch resolution](../../job/arguments_test.go), [typed references](../../job/README.md#job-arguments-and-record-references) and Campfire pagination (`PG/notices_test.go`) |
| Job events | rails/activejob instrumentation.rb, exceptions.rb and log_subscriber.rb, solid_queue recurring_task.rb, failed_execution.rb and execution.rb | [Producer, scheduler, retry, discard, lost claim, nested transaction, commit and logging tests](../../job/events_test.go), [Stockroom recovery trace](../../examples/store/store_test.go), [event boundaries](../../job/README.md#job-events) |
| Batch callback producers | solid_queue batch/callbacks.rb, batch_test.rb and rails/activejob callbacks.rb | [Atomic callback pairs, vetoes, worker races, admission, rollback and upgrades](../../job/callback_producer_test.go), [ordered recovery under contention and index plans](../../job/callback_order_test.go), [dispatch migration](../../job/migrations/001_job_baseline.sql), [Stockroom alerts](../../examples/store/store_test.go), [worker configuration](../../job/README.md#callback-enqueue-hooks) |
| Job batches | solid_queue batch.rb, batch_execution.rb, batch/status.rb, batch/sweepable.rb and batch_test.rb | [Concurrent additions and completion, retry counts, discards, callback rollback, worker rotation past 500 failures and recovery](../../job/batch_test.go), [maintenance retry timing](../../job/heartbeat_test.go), [independent acknowledgements, migration round trip, typed callbacks, status, member progress, callback errors, database enqueue hooks, sweep events and deadlock recovery](../../job/batch_progress_test.go), [Stockroom restocks](../../examples/store/store_test.go), [membership and locking](../../job/README.md#job-batches) |
| Recurring scheduler scale | solid_queue recurring_task.rb, scheduler/recurring_schedule.rb, recurring_execution.rb and integration/recurring_tasks_test.rb | [Paged reads, concurrent schedulers, isolated errors, stale selections and cancellation](../../job/tick_test.go), [atomic enqueue](../../job/migrations/001_job_baseline.sql), Campfire maintenance (`PG/socket_test.go`), [operating limits](../../job/README.md#scheduling-a-backlog) |
| Recurring calendars | solid_queue recurring_task.rb and recurring_task_test.rb, Rails ActiveSupport::TimeZone::MAPPING, Fugit 1.14.0 and EtOrbi 1.4.2 | [1,008 reference instants including weekday windows and all eight recurring aliases](../../job/testdata/calendar.json), [1,152 Sunday runs with selected seconds across both Toronto clock changes](../../job/testdata/calendar.rb), [1,250 hourly and quarter-hourly windows including 25 rejected midnight endpoints, all 1,440 named clock minutes, 511 clock lists checked for extra runs, 3,600 minute offsets and steps through hour rollover, 49 daily from/to ranges checked against explicit weekday schedules, 343 weekday transitions at opening and after the final quarter-hour in both clause orders, 3,584 stepped weekday comparisons, 19,248 wrapping clock and calendar field cases, 1,225 stepped ranges starting or ending at hour 24, 961 inclusive date windows in leap and common years, 744 month-end ranges across 28–31 day months, all 48 month and date combinations for days 28–31 with Monday, all forward and backward monthly dates in 2024 and 2100, day unions and intersections, 5,250 week-cycle transitions, weekday positions from either end of each month in 2024–2026, clock changes, all signed quarter-hour offsets through 14 hours, zone precedence, replica handoff and parser fuzzing](../../job/calendar_test.go), [Stockroom recurring inventory](../../examples/store/report_test.go), [stored next dates across February](../../job/recurring_test.go), [Rails name generation](../../calendar/testdata/zones.rb), Campfire schedule upgrade (`PG/maintenance_test.go`) |
| Recurring jobs | solid_queue recurring_task.rb, recurring_execution.rb, scheduler/recurring_schedule.rb and recurring_tasks_test.rb | [Schedules, concurrent claims, isolation, dynamic tasks and rollback](../../job/recurring_test.go), [typed producer hooks, replay, veto and commit failures](../../job/scheduled_producer_test.go), idle trim suppression (`PG/maintenance_test.go`), Campfire expiry across transactions (`PG/invitation_test.go`) checks 501 rows in each backlog separately, one job ID, live links and the current schedule marker, [operating differences](../../job/README.md#recurring-tasks) |
| Typed multi-queue workers | solid_queue queue_selector.rb, ready_execution.rb and ready_execution_test.rb | [Global and ordered claims, literal prefixes, pause, locks and retry boundaries](../../job/selection_test.go), [SQLite typed handlers](#sqlite-queue-selection), Campfire disabled mail (`PG/invitation_test.go`), [selection differences](../../job/README.md#selecting-queues) |
| Immediate job admission | solid_queue semaphore.rb and integration/concurrency_controls_test.rb | [Atomic bulk admission and release, contended callbacks, expired capacity transfer across migrations and last-holder races](../../job/admission_test.go), Campfire recipient cleanup (`PG/invitation_test.go`) |
| Scheduled job limits | solid_queue scheduled_execution.rb and concurrency controls, PostgreSQL admission | [Future batch advisory lock count, shared limits under concurrent writes, key cleanup, migration and rollback](../../job/scheduled_limits_test.go) |
| Dedicated dispatchers | solid_queue dispatcher.rb, dispatcher/maintenance.rb, batch/sweepable.rb, configuration.rb, scheduled_execution.rb and unit/dispatcher_test.rb | [Live defaults, global ordering, competing instances, failed callback pages, cancellation, restart, process metadata, hooks and downgrade](../../job/dispatcher_test.go), [CLI admission](../../cmd/grail/jobs_test.go), Campfire verification recovery (`PG/invitation_test.go`) |
| Bounded dispatch and clearing | solid_queue dispatcher.rb, scheduled_execution.rb, execution.rb and ready_execution_test.rb | [Batch bounds, concurrent locks, clearing cutoffs and migration tests](../../job/dispatch_test.go), [CLI](../../cmd/grail/jobs_test.go), [operating semantics](../../job/README.md#bounded-dispatch) |
| Automatic job releases | solid_queue blocked_execution.rb, job/concurrency_controls.rb and integration/instrumentation_test.rb | [Worker, dispatch, savepoint and commit tests](../../job/promotions_test.go), Campfire verification emails (`PG/invitation_test.go`), [observation boundaries](../../job/README.md#automatic-releases) |
| Blocked job recovery | solid_queue blocked_execution.rb, dispatcher/maintenance.rb, integration/instrumentation_test.rb and integration/concurrency_controls_test.rb | [Page cost](#blocked-recovery-page-cost), [slow maintenance across a timer boundary](../../job/heartbeat_test.go), [locked owners, waiters and shared capacity](../../job/expiry_history_test.go), [competing sweepers, transaction rollback, priority and live leases](../../job/release_test.go), [CLI](../../cmd/grail/jobs_test.go), missed verification delivery promotion (`PG/invitation_test.go`), [recovery and event boundaries](../../job/README.md#recovering-blocked-jobs) |
| Cross-worker concurrency | solid_queue concurrency_controls.rb, semaphore.rb, blocked_execution.rb, concurrency_lock_test.rb and concurrency_controls_test.rb | [PostgreSQL reservation, expiry, COPY and retry tests](../../job/concurrency_test.go), Campfire verification mail (`PG/invitation_test.go`), [operating semantics](../../job/README.md#concurrency-across-workers) |
| Job lifecycle hooks | rails/activejob callbacks.rb, enqueuing.rb, execution.rb, callbacks_test.rb and active_job_basics.md | [Typed hooks, aborts, rollback, panic and retry behavior](../../job/hooks_test.go), Campfire verification policy (`PG/invitation_test.go`), [execution boundaries](../../job/README.md#enqueue-and-perform-hooks) |
| Job retry and discard policies | rails/activejob exceptions.rb and exceptions_test.rb, solid_queue job/retryable.rb | [Live Rails polynomial delays through saturation, independent budgets, routing, jitter and lease expiry](../../job/policy_test.go), [PostgreSQL retry and continuation precision](../../job/timestamps_test.go), [live Rails callback order, rollback and fencing](../../job/terminal_test.go), [Stockroom serialization recovery](../../examples/store/store_test.go), [policy differences](../../job/README.md#retry-and-discard-rules) |
| Administrative batch progress | solid_queue batch_execution.rb, failed_execution/batchable.rb, batch/sweepable.rb and batch_test.rb | [Grouped clears, concurrent completion, deferred commit errors, retry and discard invariants](../../job/clear_test.go), [1,003 Stockroom deliveries](../../examples/store/batches_test.go), [event ordering](../../job/README.md#job-events) |
| SQLite claims | solid_queue ready_execution.rb, claimed_execution.rb and fork_supervisor_test.rb | [Stock update and label job on WAL](../../examples/sqlite/queue_test.go). Grail retries expired claims where Solid Queue can fail orphaned work. [Exits around commit](../formal.md#sqlite-lease-ownership) check atomic acknowledgement with a local label row. [Renewal, completion and interrupted release](../../internal/sqlitejob/queue_test.go) replay [TLC histories](../formal.md#sqlite-lease-ownership) after writer contention. [Backlog checks](../../examples/sqlite/README.md#claiming-from-a-backlog) preserve priority and ID order across the 128-row probe boundary and measure competing writer wait. The fallback can scan all due jobs. |
| SQLite worker | activejob exceptions.rb, solid_queue scheduled_execution.rb and failed_execution.rb | [Scheduling, panic, exhaustion, generation-checked retry and bounded diagnostics](../../job/sqlite/typed_test.go), [cancellation before invocation](../../internal/sqlitejob/cancel_test.go) with a real busy writer and injected retry, [busy writer and stale failure](../../internal/sqlitejob/worker_test.go), [typed inventory scheduling, grace, drain, malformed labels and operator retry](../../examples/sqlite/queue_test.go), [immediate parking on decode failure, handler retries and typed redelivery](../../job/sqlite/typed_test.go), [transactional delivery, failed rollback and redelivery after deferred foreign key rejection](../../job/sqlite/transaction_test.go), [shared heartbeat histories](../../job/heartbeat_test.go). [Held renewal replies](../../internal/sqlitejob/heartbeat_test.go) delay a real SQLITE_BUSY or a successful second renewal. Only Go time advances. The handler loses its grant at 60 or 80 seconds respectively. The driver delay is injected after SQLite returns. Both engines share [JSON decoding](../../internal/jobrun/decode.go) and [attempt reporting](../../internal/jobrun/attempt.go). The [virtual clock](../../job/heartbeat_test.go) checks idle delays after storage failures. External handlers must tolerate repeated effects. The consumer chooses one attempt budget and fixed delay. [Installation](../../cmd/grail/install_test.go) excludes queue storage from default generation. Rollback refuses pending work. |
| PostgreSQL queue installation | [Single embedded job baseline](#shipped-job-baseline) | [Fresh installation and locked upgrade](../../cmd/grail/job_install_test.go) preserve the version ledger on lock timeout and process old and new payloads after retry. |
| PostgreSQL idle polling | grail_jobs.poll and promotion capture | [Real pool with empty and scheduled queues](../../job/poll_bench_test.go), measuring pgx statements, allocations and elapsed time separately. [Future-only candidate plan](../../job/dispatch_plan_test.go) and [locked priority selection across upgrades](../../job/install_test.go). Timings exclude concurrent workers and remote database latency. |
| Queue latency and elapsed durations | solid_queue queue.rb and unit/queue_test.rb, rails/activesupport duration.rb and core_ext/duration_test.rb | [Live Solid Queue labels](../../job/latency_test.go), [conversion bounds and JSON fuzzing](../../calendar/conversion_test.go), [PostgreSQL timestamp extremes](../../job/admin_test.go), [CLI](../../cmd/grail/jobs_test.go), [paused restock and drain](../../examples/store/store_test.go) |
| Queue administration | solid_queue queue.rb, execution.rb, failed_execution.rb and ready_execution.rb | [Pauses, priority, latency, failure selection, recovery and upgrades](../../job/admin_test.go), [CLI](../../cmd/grail/jobs_test.go), [Stockroom mail](../../examples/store/store_test.go) |
| PostgreSQL queue | solid_queue ready, claimed and failed execution models, process and worker, Rails activejob exceptions | [Lease, retry and recovery tests](../../job/execution_test.go), [worker tests](../../job/worker_test.go), [execution boundaries](../../job/README.md) |
| Cache counters | rails/activesupport cache.rb and cache/memory_store.rb, solid_cache store/api.rb and cache_increment_decrement_behavior.rb | [Live Ruby comparisons, concurrency, overflow and expiry](../../cache/counter_test.go), shared Campfire limits (`PG/limit_test.go`), [local limits](../../web/limit_test.go), [counter semantics](../../cache/README.md#counters) |
| Cache imports | rails/activesupport cache/{entry,serializer_with_fallback,coder}.rb and solid_cache store/api.rb | [88 live Rails 7.0 to 7.1 string rewrites, shared strings, framing errors, revision limits, unframed bytes, lease conflicts and expiry](../../cache/import_test.go), [inventory label edits](../../examples/sqlite/labels_test.go), [supported formats](../../cache/README.md#importing-older-entries) |
| Cache format upgrades | rails/activesupport cache/serializer_with_fallback.rb, serializer_with_fallback_test.rb and cache_coder_test.rb | [Mixed formats, compression and key rotation](../../cache/formats_test.go), [legacy frames and fuzz tests](../../cache/codec_test.go), [inventory rollout and rollback](../../examples/sqlite/labels_test.go), [deployment order](../../cache/README.md#rolling-format-upgrades) |
| Cache events and statistics | rails/activesupport cache_instrumentation_behavior.rb, solid_cache store/stats.rb and stats_test.rb | [Operation ordering, failures and redaction](../../cache/events_test.go), [lease takeover and cancellation](../../cache/wait_test.go), [namespace and shard snapshots](../../cache/stats_test.go), [label request counts](../../examples/sqlite/sheet_test.go), [semantics and limits](../../cache/README.md#events-and-statistics) |
| Encrypted cache values | solid_cache entry/encryption.rb and encryption_test.rb, rails/activerecord encryption/key_provider.rb and cipher/aes256_gcm.rb | [Rotation, tampering, namespaces, shards and reads during refresh](../../cache/encryption_test.go), [OpenSSL fixture and fuzzing](../../cache/codec_test.go), [SQLite HTTP rotation](../../examples/sqlite/sheet_test.go), [key management](../../cache/README.md#encrypted-values) |
| Cache sharding | solid_cache maglev_hash.rb, connections/sharded.rb, store/connections.rb and store/api.rb | [Ruby routing vectors and long keys](../../cache/maglev_test.go), [physical placement, counters, lease routing and partial failures](../../cache/sharded_test.go), [two-file label sheets](../../examples/sqlite/sheet_test.go), [operating limits](../../cache/README.md#sharding) |
| Typed cache values | rails/activesupport cache/coder.rb, compression and serializer behaviors, solid_cache store/api.rb | [Compression, corruption and fuzz tests](../../cache/codec_test.go), [concurrent repair and versioned writes](../../cache/values_test.go), [SQLite labels](../../examples/sqlite/labels_test.go), [format and limits](../../cache/README.md#typed-values) |
| Capacity costs | solid_cache entry/size/estimate.rb and entry/expiration.rb | [Exact sweep and sampled SQL trial](../../cache/capacity_bench_test.go), including errors near the target on a fixed population |
| Retained fan-out | solid_cable subscription_adapter/solid_cable.rb listener | [32 readers at aligned and lagging positions](../../cable/fanout_test.go), ordered delivery, isolated payloads and query counts |
| Cache outages | solid_cache store/failsafe.rb, entries.rb, connections.rb and unit/solid_cache_test.rb | [Live Ruby fallback and warning matrix](../../cache/testdata/failsafe.rb), [PostgreSQL disconnect, lost increment reply, timeouts and cancellation](../../cache/failure_test.go), [SQLite simultaneous misses, cancellation, WAL busy fallback and recovery](../../examples/sqlite/labels_test.go) |
| Cache versions and bulk fetch | rails/activesupport cache/entry.rb, cache_store_version_behavior.rb and solid_cache store/api.rb | [Matching, bulk revisions, stale readers, loader fencing and upgrade tests](../../cache/version_test.go), concurrent Campfire edits (`PG/web/fragments_test.go`), [version rules](../../cache/README.md#entry-versions) |
| Request-local caches | rails/activesupport cache/strategy/local_cache.rb and local_cache_behavior.rb, solid_cache store/api.rb | [Database calls, copies, concurrent writes, misses, lease loss and expiry](../../cache/local_test.go), [SQLite label requests](../../examples/sqlite/sheet_test.go), [scope and invalidation](../../cache/README.md#request-local-caching) |
| Shared and local caches | solid_cache store API, entry/expiration.rb and expiry_test.rb, Rails Active Support cache and MemoryStore | [FIFO eviction histories](../../cache/lifetime_test.go), [PostgreSQL tests](../../cache/entries_test.go), [SQLite concurrency, batches and eviction](../../cache/sqlite_test.go), [pool and writer delays](../../cache/lease_delay_test.go), [inventory labels](../../examples/sqlite/labels_test.go), [memory eviction](../../cache/memory_test.go), [store semantics](../../cache/README.md) |
| Message revalidation | once-campfire messages_controller.rb and fragment_cache.rb, Rails conditional_get.rb | [Validator tests](../../web/content_test.go) and Campfire membership and viewer tests (`PG/messages_test.go`) |
| Campfire recipients | once-campfire users/email_verifications_controller.rb and users_mailer.rb | Registration and verification lifetime (`PG/invitation_test.go`), profile changes (`PG/profile_test.go`), recovery links after MIME decoding (`PG/password_reset_test.go`) and recipient encoding limits and clock skew (`PG/PORT.md#invitation-recipients`) |
| Stockroom mail | rails/actionmailer MailDeliveryJob, actionmailbox Router::Route and InboundEmail::MessageId | [UTF-8 MIME, stable retry IDs, HTTP 503, subscription recheck, concurrent duplicate routing and rollback](../../examples/store/inventory/mail_test.go). TestUnsubscribeCommitReply drops the worker's COMMIT response after success or deferred constraint failure. A separate connection checks the subscription, routing job, receipt and eligibility for purge. [Live Action Mailer preview](../../examples/store/inventory/testdata/preview.rb) compares sender, recipient, Reply-To, display names, decoded alternatives, attachment order, Unicode names and bytes including an empty file. [Reader limits](../../examples/store/README.md#preview-and-delivery) cover literal MIME syntax in filenames. [Subject fuzzing](../../mailer/message_test.go) checks text survives Go decoding. Ruby Mail also reads a literal encoded word. Local capture and MIME delivery agree on fallback subjects for multiline and long Unicode names. A recording transport accepts a message before the worker deletes the job. A lost DELETE reply leaves the queue empty. Cancellation before DELETE leads to a second send with the same ID after forced lease expiry, unless the subscriber was replaced. Provider deduplication remains unverified. Stockroom enables the relay when configured. |
| Inbound mail | rails/actionmailbox relay, InboundEmail::MessageId, Router and Incineration | [Authenticated bounded POST, atomic receipt and enqueue, handler rollback, mixed failures, operator retry and strict purge cutoff](../../mailbox/inbound_test.go). [Reporting tests](../../mailbox/report_test.go) cover rejected relay inserts, quiet bounces, exhaustion after errors and panics, rollback, retry, redaction and raw transaction attempts. A CHECK fault blocks both bounce and exhaustion bookkeeping. The receipt survives purge and suppresses repeats until the operator retries the parked job. The HTTP relay owns the transaction. Dropping the COMMIT reply yields 500 for both success and deferred constraint failure. Retrying after repair leaves one receipt and its routing job. A duplicate blocked behind deletion of a delivered receipt routes again only if deletion commits. [Stockroom replay](../../examples/store/inventory/mail_test.go) checks rollback during an hour-long retry delay by advancing the routing deadline, then checks that two copies after purge produce one bounce against a replaced subscription. [Live Action Mailbox comparison](../../mailbox/relay_rails_test.go) checks relay statuses, exact source bytes and routing job targets for repeated deliveries, invalid UTF-8, missing IDs and changed bodies sharing an ID. Rails uses a fixed password, PostgreSQL byte storage and the test queue. Credential lookup, Active Storage, routing execution in Rails, SMTP bounce and physical attachment removal remain outside the comparison. |
| Local delivery and counters | rails/actionmailer test helper and solid_cache store/api.rb | [Plain-row migration, rich rollback refusal and first committed parts on retry](../../mailer/capture_test.go), ordered text output across plain and rich test rows and closed pipes in [Stockroom](../../examples/store/store_test.go) and Campfire (`PG/invitation_test.go`), [counter concurrency and expiry](../../cache/postgres_test.go) |
| Submitted defaults | [Rails and Ecto observations](PERSISTENCE.md#defaults-and-explicit-null) | [Generated restock rules](../../recordgen/testdata/rules_test.go) combine 12 JSON submissions at insert and edit on each engine. Omitting explicit null on insert in an overlay failed all 36 affected histories per engine. | Empty patches are permitted by this operation. The framework cannot infer presence from a draft. |
| PostgreSQL integer defaults | rails/activerecord/test/cases/defaults_test.rb and [live draft comparison](ACTIVE_RECORD.md) | [Drafts versus stored defaults on all three integer widths, zero and NULL edits](../../recordgen/testdata/native_upsert_test.go), [rounding, overflow and unsupported casts](../../recordgen/defaults_test.go) |
| PostgreSQL character defaults | rails/activerecord connection_adapters/postgresql_adapter.rb and test/cases/adapters/postgresql/schema_test.rb | [Fixed-width, varying and unbounded defaults, blank edits and explicit NULL](../../recordgen/testdata/native_upsert_test.go), [wide columns and rejected truncation](../../recordgen/defaults_test.go) |
| SQLite timestamp defaults | rails/activerecord connection_adapters/sqlite3_adapter.rb and activemodel type/date_time.rb | [Minute precision and offset literals](../../recordgen/defaults_test.go), [drafts against stored rows](../../recordgen/testdata/index_test.go) and [explicit NULL overrides](../../recordgen/testdata/sqlite_test.go) |
| SQLite BLOB defaults | rails/activerecord test/cases/defaults_test.rb, sqlite3_adapter.rb and activemodel type/binary.rb | [Drafts against SQLite inserts](../../recordgen/testdata/index_test.go), [explicit NULL and empty bytes over text, integer and real defaults](../../recordgen/testdata/sqlite_test.go) |
| SQLite numeric and boolean defaults | rails/activerecord connection_adapters/sqlite3_adapter.rb and activemodel type/{integer,boolean}.rb | [Drafts against actual inserts](../../recordgen/testdata/index_test.go), [zero, false and NULL overrides](../../recordgen/testdata/sqlite_test.go), [20 boolean scans, 256 signed mask expressions against SQLite, integer limits and rejected expressions](../../recordgen/defaults_test.go) |
| Find or create | rails/activerecord relation.rb and test/cases/relations_test.rb | [Statement sequence and validation](../../record/lookup_test.go), [PostgreSQL lock contention, unrelated conflicts and rollback](../../examples/store/lookup_test.go), [SQLite concurrent connections and composite associations](../../examples/sqlite/lookup_test.go), [lookup rules](AREL.md#find-or-create) |
| Positional and sole finders | rails/activerecord relation/finder_methods.rb, relation/query_methods.rb and test/cases/finder_test.rb | [Bounded suffix selection and reversed SQL](../../record/internal/finder/finder_test.go), [PostgreSQL locked page tails, DISTINCT ON and inverse identity](../../examples/store/finder_test.go), [SQLite composite keys and NULL placement](../../examples/sqlite/finder_test.go), Campfire account checks (`PG/chat/administration.go`), [finder rules](AREL.md#finding-records) |
| Cursor batching | rails/activerecord relation/batches.rb and test/cases/batches_test.rb | [Keyset planning and bind counts](../../record/internal/batch/batch_test.go), [PostgreSQL numeric key](../../recordgen/source_test.go), [Stockroom rollback](../../examples/store/batches_test.go), [SQLite composite keys and preloads](../../examples/sqlite/batches_test.go), [mixed storage classes](../../recordgen/testdata/sqlite_test.go) |
| Generated bulk inserts and upserts | rails/activerecord insert_all.rb, connection_adapters/{postgresql,sqlite3}_adapter.rb and test/cases/insert_all_test.rb | [Validation and defaults](../../record/bulk_test.go), [timestamp overrides on both engines](../../recordgen/testdata/index_test.go), [cross-model diagnostics](../../recordgen/association_test.go), [Custom projections and counts](AREL.md#choosing-bulk-results), [PostgreSQL conflicts and atomicity](../../examples/store/bulk_test.go), [SQLite aisle imports and stale edits](../../examples/sqlite/bulk_test.go) |
| Grouped writes | rails/activerecord/test/cases/relation/{update,delete}_all_test.rb | [Live Rails comparison](../../record/membership_rails_test.go), [Stockroom joined update](../../examples/store/finder_test.go), [SQLite composite delete](../../examples/sqlite/finder_test.go), [ambiguous key groups](../../record/sqlite/key_test.go), [scope rules](AREL.md#grouped-writes) |
| Relation batch writes | rails/activerecord relation/batches.rb and test/cases/batches_test.rb | [Range probes and exact keys](../../record/internal/batch/batch_test.go), [PostgreSQL concurrent inserts and SKIP LOCKED](../../examples/store/batches_test.go), [SQLite composite deletes and deferred preloads](../../examples/sqlite/batches_test.go), [tuple SQL](../../arel/persistence_test.go) |
| Campfire room counts | once-campfire room/messages_count.rb, initializer and room_messages_count.rake | [SQLite repair, concurrency and schema restore](../../examples/campfire/internal/boot/counts_test.go), [message counts and bot snapshots](../../examples/campfire/chat/history_test.go). The prototype’s single-room command (`PG/message_counts_test.go`) has no Once counterpart. |
| Association counter reconstruction | rails/activerecord counter_cache.rb reset_counters and test/cases/counter_cache_test.rb | [Live scoped and empty resets](../../record/counters_rails_test.go), [generated composite, through and self associations on both engines](../../recordgen/testdata/index_test.go), [coordination and comparison rules](AREL.md#reconstructing-counters) |
| SQLite temporal touch keys | UTC timestamp bindings and local calendar dates | [Generated composite-key regression](../../recordgen/testdata/sqlite_test.go) reproduced a stale commit before normalization. It checks merged touches, one keyed update, retained nanoseconds and cancellation by a savepoint destroy. |
| Deferred touches | rails/activerecord touch_later.rb, locking/optimistic.rb and test/cases/touch_later_test.rb | Live Rails comparison (formerly `record/touch_later_test.go`), savepoint ordering (formerly `record/internal/txhooks/pending_test.go`), [PostgreSQL and SQLite application cases](ACTIVE_RECORD.md#deferred-touches). Parent traversal stays explicit. |
| Timestamp touches | rails/activerecord timestamp.rb, persistence.rb, locking/optimistic.rb, test/cases/timestamp_test.rb and relation/update_all_test.rb | [Live Rails stale and preserved versions](../../record/touch_test.go), [composite keys, custom times, calendar dates and bulk defaults](../../recordgen/testdata/index_test.go), [484 scalar and array comparisons against PostgreSQL](../../internal/keycmp/hash_test.go), [generated composite NaN keys across savepoints, paginated lookups and preloads](../../recordgen/testdata/association_test.go), [examples and API](AREL.md#touching-timestamps). |
| Atomic counters | rails/activerecord counter_cache.rb, relation.rb, locking/optimistic.rb and locking_test.rb | [Live Rails comparison](../../record/counters_rails_test.go), [multiple counters and composite keys](../../recordgen/testdata/index_test.go), [concurrent Stockroom reservations](../../examples/store/counters_test.go), [SQLite display and rollback](../../examples/sqlite/counters_test.go), [write rules](AREL.md#atomic-counters) |
| Pending and saved changes | rails/activemodel dirty.rb, activerecord attribute_methods/dirty.rb and dirty_test.rb | [Live Active Model comparison](../../record/dirty_rails_test.go), [draft defaults and computed fields](../../recordgen/testdata/index_test.go), [PostgreSQL arrays](../../recordgen/testdata/native_upsert_test.go), Campfire file isolation (`PG/chat/reads_test.go`), [SQLite nullable parent edits](../../examples/sqlite/associations_test.go), [PostgreSQL trigger-adjusted restocks](../../examples/store/store_test.go), [SQLite stock events](../../examples/sqlite/stock_test.go), [SQLite text and dynamic defaults, STRICT storage classes and explicit blank or NULL overrides](../../recordgen/testdata/sqlite_test.go), [semantics](ACTIVE_RECORD.md#pending-and-saved-changes) |
| Multiple transactions | rails/activerecord/lib/active_record.rb and test/cases/transactions_test.rb | [Mixed PostgreSQL and SQLite, concurrent commits and savepoint rollback](../../record/commit_group_test.go), [two independent Stockroom files](../../examples/sqlite/stock_test.go), [delivery limits](ACTIVE_RECORD.md#waiting-for-several-commits) |
| Transaction lifecycle | rails/activerecord transaction.rb, connection_adapters/abstract/transaction.rb and transactions_test.rb | [PostgreSQL](../../record/transaction_test.go), [lost commit and rollback replies](../formal.md#interrupted-postgresql-commits), [SQLite](../../record/sqlite/transaction_test.go), [Stockroom restocks](../../examples/store/batches_test.go), [local stock displays](../../examples/sqlite/stock_test.go), [job acknowledgement, rollback, callback panics and supervisor accounting](../../job/selection_test.go), [semantics and limits](ACTIVE_RECORD.md#transaction-callbacks) |
| Conditional upserts | rails/activerecord insert_all.rb, PostgreSQL and SQLite adapter build_insert_sql, test/cases/insert_all_test.rb | [Option validation](../../record/bulk_test.go), [PostgreSQL partial-index updates](../../examples/store/bulk_test.go), [SQLite version checks](../../examples/sqlite/bulk_test.go), Campfire file reuse (`PG/media_test.go`), [timestamp rules](AREL.md#conditional-conflict-updates) |
| Scoped bulk creation | rails/activerecord relation.rb scope_for_create, relation/where_clause.rb, insert_all.rb and test/cases/insert_all_test.rb | [Predicate extraction](../../arel/creation_test.go), [merge validation](../../record/bulk_test.go), [Stockroom association precedence](../../examples/store/bulk_test.go), [SQLite composite keys](../../examples/sqlite/bulk_test.go), [generated name checks](../../recordgen/reserved_test.go), [scope limits](AREL.md#creation-attributes-from-a-scope) |
| Named bulk conflict targets | rails/activerecord insert_all.rb and test/cases/insert_all_test.rb | [Shared generated-model tests](../../recordgen/testdata/index_test.go), [SQLite catalog parser](../../schema/sqlite/index_test.go), [executed conflict targets](../../schema/sqlite/inspect_test.go), [option validation](../../record/bulk_test.go), [subscriber upserts](../../examples/store/bulk_test.go), [aisle import](../../examples/sqlite/aisles.go) |
| Direct association writes | rails/activerecord associations/association_scope.rb, relation.rb and test/cases/associations/has_many_associations_test.rb | [Both engines and live Rails](../../record/association_writes_test.go), [PostgreSQL ownership transfer through columns and expressions](../../examples/store/lookup_test.go), [grouped bind reuse](../../arel/slots_test.go), [SQLite composite keys](../../examples/sqlite/bulk_test.go) and [limits of ID subqueries](AREL.md#scoped-execution) |
| Generated persistence | rails/activerecord/lib/active_record/persistence.rb and associations/preloader/association.rb | [SQLite parent keys](../../recordgen/testdata/sqlite_test.go), [PostgreSQL projections](../../recordgen/testdata/association_test.go), [reordered ID and lock version through Save](../../examples/store/finder_test.go), [dynamic blobs](../../record/changes_test.go), [dialect checks](../../arel/sqlite_test.go), [version ownership](../../examples/sqlite/README.md) |
| Migration tasks | rails/activerecord and rails/railties | [Task coverage and gaps](../../MIGRATIONS.md) |
| Request and application flows | rails/guides and once-campfire | [Stockroom](../../examples/store/README.md) and Campfire port ledger (`PG/PORT.md`) |

## Trix figure import

[Action Text](../../richtext/testdata/attachments.rb) resolves a Go-signed
person and a Rails-signed emoji with the same numeric ID in PostgreSQL.
[TestRailsAttachments](../../richtext/attachments_rails_test.go) checks repeated
references, missing records, a different purpose, canonical markup and
editor text. Disabling Trix import lost all three slots and failed the
comparison. The Go reader accepts a figure's `data-trix-attachment`
JSON with an exact `sgid` key. Rails also merges composed attributes.
Grail takes no identity from that second object and discards supplied
filenames, captions, content, URLs and child markup. Before this change
an ordinary parse retained the forged caption and scanning could pick
up a nested reference. [Adversarial figures](../../richtext/slot_test.go)
include duplicate keys, invalid types, trailing data and nested slots.
[Visibility fuzzing](../../richtext/reference_test.go) pairs a signed Trix
figure with a forged native slot and changes permissions twice.

A PostgreSQL post containing just a custom emoji figure stores one
canonical tag and a search placeholder. A mixed post goes through
Chromium (`PG/testdata/inline.mjs`), edit, save, search
and socket replay across membership removal and image deletion.
The same standalone post renders with a nil fragment store both before
and after deletion, requiring shared-cache bypass on both paths.
This covers the Campfire editor and an application image, leaving Trix
JavaScript editing, uploaded blob previews and galleries open.

A temporary overlay measured a one-slot Scan and Stored with a fixed
verifier and label on Go 1.27.3 darwin/arm64. Native input used 112
allocations and 18,600 bytes before and after. Trix used 116 allocations
and about 19,080 bytes. Concurrent verification made timings too noisy
to compare. Building Campfire with `-buildvcs=false` grew the executable
from 54,198,498 to 54,198,610 bytes. No generated code, schema or new
public API was needed.

## Product galleries

[SQLite Inventory](../../examples/sqlite/gallery_test.go) saves three figures
referencing two attachments to one original. It removes one duplicate,
reorders the others and checks the committed revision from another
connection. Replacing a source with the same original rotates its token.
A replay with a current destination revision then fails. Both the
reader and editor omit revoked figures. Invalid shapes, forged tokens
and oversized input leave the revision untouched.

[The Rails probe](../../examples/sqlite/testdata/gallery.rb) converts the Go
figures with Action Text, finds two groups and edits the first while
preserving the [quoted second group](https://github.com/rails/rails/blob/72fd525d9c012ecfe8177eeeb7988000a7cd873b/actiontext/test/unit/content_test.rb#L227-L243).
A nested figure in preview markup contributes no extra attachment.
The Rails Trix editor emits the markup saved by Go. The check
compares the resulting order, captions, fallback filename and plain text.
The probe supplies an attachable explicitly and builds the figcaption.
SQLite handles identity and permissions.

[Chromium](../../examples/sqlite/testdata/gallery.mjs) loads the Trix build
pinned by Rails, fetches signed PNG previews and uses the editor's
composition operations to change a caption, remove a duplicate and
reorder figures. A fresh editor loads the saved document, removes a
second figure and serializes a single remaining image. Replacing its
source invalidates the pending edit. Reopening preserves the formatted
prose and omits the revoked image. The test passes the hidden input
to Go directly and verifies committed state via another connection.
In a second flow Trix moves a gallery outside its quote but keeps the
two groups separated by prose. Editing the fourth caption leaves the
first occurrence of the same photo unchanged. Detaching the other
product invalidates the stale submission and removes both of its
occurrences. Both surviving thumbnails still load.

The shop accepts single figures in their own blocks after removal.
[Action Text](https://github.com/rails/rails/blob/72fd525d9c012ecfe8177eeeb7988000a7cd873b/actiontext/lib/action_text/attachment_gallery.rb)
classifies groups of two or more as galleries. The Go parser caps the
whole document at 32 figures, discards submitted previews and rejects
mixed groups and foreign containers after HTML parsing.

## Conditional catalog responses

[Go requests](../../web/content_test.go) and a [live Action Controller](../../web/testdata/conditional.rb)
compare GET and HEAD status, render count, modification date and public
cache visibility. Each issues its own opaque tag. Rails runs with strict
freshness enabled. The matrix covers tag lists, wildcards, changed
versions, matching, stale and malformed dates, conflicting validators
and date-only responses. Go separately checks a non-UTC subsecond date,
the Unix epoch, staged cookies before and after rendering, and form
protection with a new and returning browser. Temporary Go overlays
removing the final cookie guard, the date on tagged 304s or the distinct
public tag prefix each failed their corresponding test.

The [generated shop](../../cmd/grail/testdata/preview.go) pins a fragment digest,
skips rendering on public revalidation and distinguishes two private
viewers even when a browser forwards an earlier validator. This uses
buffered HTTP recorders. It does not simulate an intermediary cache or
prove that an application supplied every input to its version.

## Template handlers

[Handler tests](../../internal/view/handler_test.go) compare a translated
page, native and translated nested partials, and a translated layout
with registered Action View handlers. Same-format priority and escaping
in text and quoted attributes must agree. A separate URL fixture checks
Go's contextual filtering, snapshot retention after a line-two type
error, digest changes, native file creation and removal, and rendering
from every pinned snapshot after reload. [Mail tests](../../mailer/views_test.go)
separate HTML and plain text and reject a broken optional layout.
Temporary Go overlays that exposed a translator's missing dependency as
a missing layout or bypassed translation reuse failed those checks.

[Generated shops](../../cmd/grail/new_test.go) register a handler in application
code and compare an embedded partial with a standalone render of the same
product after further scaffolding. The fixture uses a small substitution
language. It establishes no compatibility with third-party engines.

## Gallery uploads

[Chromium](../../examples/sqlite/testdata/gallery_upload.mjs) follows the Rails
[Trix system test](https://github.com/rails/rails/blob/72fd525d9c012ecfe8177eeeb7988000a7cd873b/actiontext/test/system/trix_editor_test.rb)
through the attachment picker, upload, caption, save and reopened editor.
An invalid PNG fails local publication or remote verification. A paused valid PUT keeps save disabled.
A denied submission leaves the revision available for a permitted save.
The [browser harness](../../examples/sqlite/gallery_upload_test.go) loads the
Rails Active Storage client and compares Action Text's canonical figures
and plain text with the saved document. The application supplies the
Trix event listener to choose SHA-256 and temporary upload grants.

Two SQLite handles check rejection before publication, editor, product,
purpose and revision isolation, rollback on lost visibility, repeated
figures, primary photo survival, stale replay, preview expiry on save,
last-reference revocation and sweeping. Temporary Go overlays omitting
the editor check or excluding gallery rows from the sweeper caused a
wrong-editor save and a missing live thumbnail respectively. Both failed
the local regression. A separate migration check
refuses downgrade while photos exist and reopens the schema after a
cascading delete and downgrade. These checks cover the local file store.
The browser comparison supplies attachables to Rails directly and does
not exercise GlobalID lookup.

## Remote gallery uploads

Rails [reserves the blob](https://github.com/rails/rails/blob/72fd525d9c012ecfe8177eeeb7988000a7cd873b/activestorage/app/controllers/active_storage/direct_uploads_controller.rb)
and [checks the S3 upload headers](https://github.com/rails/rails/blob/72fd525d9c012ecfe8177eeeb7988000a7cd873b/activestorage/test/controllers/direct_uploads_controller_test.rb#L60-L72).
The same Chromium gallery scenario runs against disk and a second HTTP
origin using Rails' Active Storage JS. The [test bucket](../../examples/sqlite/gallery_bucket_test.go)
checks the signed method, key, length, type, create-only condition and
digest. It rejects shop cookies and CSRF headers on PUT. The shop's
[verification step](DECISIONS.md#d85-when-can-a-direct-bucket-upload-enter-a-gallery)
keeps unverified objects out of the catalog.

[TestRemoteGalleryUpload](../../examples/sqlite/gallery_upload_test.go) loses
a successful PUT reply, sees 412 on replay, rejects a false checksum and
accepts repeated verification. It downloads the original after a sweep
and checks deletion after the last reference disappears.
TestRemoteGalleryChangeDuringVerification commits a competing edit
between HEAD and GET. The verifier returns 409 and leaves no preview.
Removing the revision predicate in a Go overlay returned 204 instead.
Omitting gallery references from the remote sweep deleted a live object.
Both mutations failed their respective regressions. The migration
refuses to drop a live remote preview. These checks use
a local HTTP service and test signer. They do not exercise a cloud
provider's signature implementation, expiration or bucket policy.

## Gallery form submissions

[Chromium](../../examples/sqlite/testdata/gallery_form.mjs) drags the second
photo before the first, observes a trusted drop, edits the caption in
Trix and submits the real form. The test waits for the changed document
before submission. It follows the 303 and compares the reopened editor
and reader preview with [Action Text](../../examples/sqlite/testdata/gallery.rb)
processing the submitted HTML. The Ruby probe uses
[gallery canonicalization](https://github.com/rails/rails/blob/72fd525d9c012ecfe8177eeeb7988000a7cd873b/actiontext/lib/action_text/attachment_gallery.rb)
and the [Trix editor](https://github.com/rails/rails/blob/72fd525d9c012ecfe8177eeeb7988000a7cd873b/actiontext/lib/action_text/editor/trix_editor.rb).
The comparison normalizes editor references to signed identities,
presentation and captions. It uses a fixture figure renderer and omits
expiring image URLs from the reader HTML comparison.

A second tab submits an older revision. After that conflict, a second
SQLite connection detaches a source photo while the first tab still
holds the current revision. Both attempts return 409 and leave the
first save intact. Reopening hides the revoked figure in both views.
[Request tests](../../examples/sqlite/gallery_form_test.go) check CSRF, missing
and repeated fields, permission loss, payload limits, sanitized preview
and explicit clearing. A Go overlay omitting the source check on save
returned 303 instead of 409. The shop controls destination authorization.
This flow edits existing figures and leaves file insertion to the caller.

## Shared photo captions

[SQLite Inventory](../../examples/sqlite/direct_test.go) attaches one original
to two products. Each grant binds the editor and product revision.
Replacing an attachment without changing the product revision still
invalidates a pending caption edit and rolls back its product rename.
The tests check independent captions, escaping, rejected scalar inputs
and thumbnail revocation. [Chromium](../../examples/sqlite/testdata/photo.mjs)
edits and clears the caption without another upload.

[Two SQLite connections](../../examples/sqlite/photos_test.go) exercise a sweep
during each detach. With zero busy timeout the second writer gets
`SQLITE_BUSY`. Retrying preserves the file after the first detach and
after rollback of the last detach. Only a committed last detach lets the
sweep delete the original.

[The Ruby comparison](../../examples/sqlite/testdata/photo_caption.rb) round-trips
seven captions through Rails Trix attributes and compares Action Text
plain text with the shop's rendered figure. The fixture builds the
figcaption using the filename fallback itself. It covers one figure per
product, leaving Rails blob rendering and multi-figure galleries outside
this test.

### Singular photo edits

[The photo editor](../../examples/sqlite/direct.go) uses the signed editor,
product revision and attachment token to select one current row.
[TestRailsPhotoEdits](../../examples/sqlite/photo_edit_test.go) sends nine
form submissions through SQLite and [Rack with Active Record on PostgreSQL](../../examples/sqlite/testdata/photo_edit.rb).
Compare the HTTP outcome mapped from the Rails save result, product name
and both products' stored captions after every submission. Rails
[`update_only`](https://github.com/rails/rails/blob/72fd525d9c012ecfe8177eeeb7988000a7cd873b/activerecord/lib/active_record/nested_attributes.rb#L473-L501)
updates the attached row even when the supplied ID names a different
product's photo. With no attachment that ID raises RecordNotFound.
The [upstream tests](https://github.com/rails/rails/blob/72fd525d9c012ecfe8177eeeb7988000a7cd873b/activerecord/test/cases/nested_attributes_test.rb#L412-L456)
also cover creation, omission and destruction.

An omitted caption survives a rename. An empty value clears it.
A length violation fails an edit but permits removal. Grail limits stored
captions by UTF-8 bytes. The length comparison uses ASCII. Rails sees
only the nested attributes and name. Upload, signed grants and browser
navigation are separate Grail checks. Chromium removes without an ID
and observes the old preview return 404. An SQLite trigger aborts after
deletion and a second connection verifies the parent revision, name and
caption survived. Replacing the attachment then invalidates the old grant
even on a rename that sends no caption.

## Quoted files

SQLite [TestQuotedFileIdentity](../../examples/campfire/chat/quotes_test.go) covers
forgery, revocation, renames, replacement, stale edits and deletion.
Uploading identical bytes under a new name gave Once a new blob ID
with the same checksum. SQLite follows Once here. The PostgreSQL port
retains the original file row. Skipping reindexing in the SQLite
edit path left the old filename searchable and failed the test.
Removing the room predicate with a Go overlay let a dual member reuse a
quote and failed the test. Two migration round trips preserved the file
parts and previews.

Once’s three inline file helper tests passed 14 assertions. The
[Rails room probe](../../examples/campfire/testdata/grail_attachment_edit_test.rb)
with a prepared JPEG rendered `moon.jpg` and `12.5 KB`
without an image. The new [card check](../../examples/campfire/web/testdata/files.mjs)
failed on the extra Reply button before its removal. The [editor check](../../examples/campfire/web/testdata/inline-file.mjs)
starts from stored markup and checks the reference after editing and
deletion of the original. All five attachment scenarios passed in
Chromium. At 390 and 1280 pixels the image occupied 142 × 156 pixels
without an extra button. The surrounding room and composer still differ.

Campfire replies (`PG/media_test.go`) originally returned
404 for a file reference request. The editor (`PG/web/assets/editor.js`)
now requests a signed identity for the displayed revision on demand.
A Trix figure with forged URL, children and caption saves just a signed
tag and a search placeholder. A member of two rooms cannot reuse the
reference in the other room. A removed member loses the reference
endpoint and file access. Chromium (`PG/testdata/reply.mjs`)
quotes a text file across two sessions and checks that the reader gets
no signature. Image replies (`PG/testdata/sharing.mjs`)
decode the 64-pixel preview both live and after reload.

An identical reupload preserves the preview. On a timeline containing
only the reply, the same validator gives 304 before replacement and 200
with an unavailable label afterwards. The old preview URL gives 404.
The test also deletes the source, reopens the editor and resubmits stale
markup. An already open page needs a new render to notice the change.

A local Ruby probe ran the `action_text.attachable` initializer from
`actiontext/lib/action_text/engine.rb` on a record with a filename, then
called `Attachment#to_plain_text` with and without a caption. It returned
`[spoof]` and `[tea & cake.png]` respectively, matching the cases in
`actiontext/test/unit/attachment_test.rb`. Campfire only accepts the
authorized filename. Editable captions, galleries and independent blob
retention remain open. The initializer probe was manual.

The migration (`PG/db/migrate/20261215160000_file_references.sql`)
assigned separate UUIDs to two existing files and a third new upload.
A local rollback preserved all three byte strings. Reapplying and
checking generated records succeeded. Reapplying assigns fresh identities
and invalidates old quotes. The generated record diff added eight net
lines. The darwin/arm64 Campfire build with `-buildvcs=false` grew from
54,198,610 to 54,479,730 bytes. Upload latency, migration time at scale
and compiler memory remain unmeasured.

## Mail boundaries

[Stockroom delivery](../../examples/store/README.md#preview-and-delivery)
selects one transport before polling. Before wiring it in, supplying just
a token let `work` complete the job through local capture. The first TLS
send from a different domain still directed replies to `example.org`.
[Worker tests](../../examples/store/delivery_test.go) now reject partial settings
on all three commands, drain that same job into a local TLS server, verify
an empty local mailbox and process the resulting Reply-To address through
the inbound queue. Only the test transport trusts the fixture certificate.

[Action Mailer](../../examples/store/inventory/testdata/preview.rb) switches
between test delivery and a registered provider while keeping the decoded
message identical. Stockroom selects a Go sender at startup. [TLS tests](../../examples/store/inventory/mail_test.go)
check bearer authorization, 307 refusal, cancellation, 503 retry identity
and unsubscribe between attempts. [Diagnostic tests](../../examples/store/inventory/report_test.go)
exercise an echoing or panicking sender. No external provider or DNS
forwarding was tested. Cancellation cannot retract an accepted message.

The application adds 85 production Go lines and removes the test-only
HTTP sender. Four settings opt into the existing external path. No
framework or generated code changed. Selection adds no SQL. Startup
encodes one synthetic message in external mode. Each attempted send makes
one POST after the subscription lookup. Build time, artifact size and
allocations were unmeasured.

[Stockroom retention](../../examples/store/README.md#inbound-retention) uses
the existing maintenance worker. Before wiring it in, the [worker
test](../../examples/store/replies_test.go) found the 31-day-old receipt still
delivered after restarting with a 30-day limit. Now redelivery after cleanup
creates a pending receipt and bounces against the new subscription.
[Schedule tests](../../examples/store/retention_test.go) advance only the worker
clock, force a DELETE failure, recover on the next minute and keep a retried
receipt through its new processing window. PostgreSQL supplies the cutoff.
The [strict comparison](../../mailbox/inbound_test.go) retains a receipt exactly
at the cutoff and removes it one microsecond later.

[Relay tests](../../mailbox/inbound_test.go) send repeated Authorization and
Content-Type headers over loopback TLS. Taking the first value returned
204 and left two distinct receipts and two routing jobs. Checking the
header count returns 401 or 415 before reading the body and leaves both
tables empty. This checks the values reaching Go. A proxy can discard
duplicates before forwarding. The Rails fixture supplies one value per
Rack key. Duplicate rejection is a Grail policy. Two conditions changed,
with no new API, generated code, caller changes or SQL on valid requests.
Build and allocation costs were unmeasured.

[Live Rails](../../mailbox/testdata/relay.rb) uses the actual InboundEmail enum,
callbacks, test job adapter and IncinerationJob with a frozen UTC clock.
It checks 30-day scheduling after delivery, bounce and exhaustion, disabled
scheduling, and skipping a receipt returned to pending. A manually invoked
job can delete at 01:00 on the date of a noon deadline because Rails checks
the end of that day. Grail waits for the elapsed interval and the next
sweep. The fixture substitutes a byte column for Active Storage and invokes
jobs directly to test the eligibility check.

The initial retention change added 50 application lines and one worker
setting. A single poll deleted all 1,001 expired receipts in the first
backlog test. [Bounded cleanup](../../mailbox/README.md#recovery-and-retention)
adds eight net application lines and 17 framework lines. It adds one
operation, `PurgeBatch`, and leaves generated code unchanged. Rails schedules
a job per processed receipt. Stockroom uses the existing worker rotation.

[Backlog replay](../../examples/store/retention_test.go) starts with 20,001
expired receipts and restarts after one page. Delivery runs with 19,001
expired receipts still present. The cleanup connection traces 43 statements,
two clock reads across the restart and 41 deletes. Idle polls add no SQL.
[Three PostgreSQL sessions](../../mailbox/purge_test.go) hold an operator retry
and two disjoint cleanup pages open in turn. The retry commits, one page
rolls back and a later pass recovers just those rows. The test retains a
receipt exactly at the cutoff. A forced generic plan over 20,000 expired
rows uses the processing-time index and primary key without a sort or
sequential scan. Locked rows can increase scan cost or defer deletion
until the next sweep. Build time, archive size and allocations remain
unmeasured.

#### Locked receipt backlogs

[Stockroom](../../examples/store/retention_test.go) holds the first 10,000 rows
in an audit transaction and retries the next failed receipt in a second
transaction. All 20,001 rows share a processing timestamp. A third session
runs 20 full pages of 500 and one empty page under a forced generic plan.
On PostgreSQL, `pg_stat_xact_user_tables` reported 230,021 heap visits
with the old poll restored via a Go overlay and 30,001 with
[the cursor](DECISIONS.md#d88-how-does-a-receipt-sweep-progress-past-locked-rows)
on the same index. The regression allows 40,000. These are row visits
inside one measurement transaction, not elapsed time or physical reads.
The first page still scans past all locks. After commit and audit release,
a fresh worker drains skipped rows in separate commits, retains just
the pending retry and delivers it.

[Page recovery](../../mailbox/purge_test.go) forces an error after deletion,
retries the page, crosses timestamp ties, revisits a late arrival on
restart and checks the exclusive cutoff. [CLI installation](../../cmd/grail/job_install_test.go)
rolls back the index with a live receipt and verifies that dropping the
receipt table still requires an empty mailbox. Rails
[rechecks eligibility](https://github.com/rails/rails/blob/72fd525d9c012ecfe8177eeeb7988000a7cd873b/actionmailbox/app/models/action_mailbox/inbound_email/incineratable/incineration.rb)
in a scheduled job per receipt. The concurrent sweep and its cost bound
are specific to Grail.

[Paired views](../../mailer/views_test.go) pin both formats during reload,
retain the last valid partials and layouts, and return no message when
either helper fails. [HTML entry points](../../internal/view/entries_test.go)
reject raw text bindings. [Stockroom](../../examples/store/inventory/mail_test.go)
decodes a product name with an apostrophe, ampersand and angle brackets
from both MIME parts. The [live fixture](../../examples/store/inventory/testdata/preview.rb)
uses Action Mailer's format lookup. Grail requires both files for a paired
action. A complete filename selects a single format.

[Relay requests](../../mailbox/inbound_test.go) accept HTTPS directly
and through a configured trusted proxy. A forwarded protocol alone cannot
authorize a plain connection. A proxied delivery followed by a direct
retry stores one receipt and one job. [Outbound encoding](../../mailer/message_test.go)
rejects malformed UTF-8 in the plain and HTML alternatives before emitting
bytes. Binary attachments remain byte-preserving. [Stockroom](../../examples/store/replies_test.go) exercises the public relay
with both TLS paths and the worker command. [Installation](../../cmd/grail/job_install_test.go)
covers reinstall, rollback refusal and reapplication. [Receipt races](../../mailbox/retry_test.go)
force both lock orders against purge and a second retry, with commit and
rollback. [Routes](../../mailbox/routes_test.go) compare a first-match Go switch
with Action Mailbox for To, Cc, Bcc and two forwarding headers. The
worker validates the top-level MIME declaration. Handlers own body decoding.

[Calendar attachments](../../mailer/message_test.go) preserve the method, charset,
quoted Unicode filename and original bytes. The [Ruby reader](../../examples/store/inventory/testdata/preview.rb)
compares the method and text with Action Mailer, normalizing calendar line
endings because Mail wrote LF. A separate assertion requires the original
CRLF bytes from Grail. [PostgreSQL capture](../../mailer/capture_test.go)
previously stored an empty attachment slice as a non-null array, blocking
rollback. Plain captures now allow rollback while a real file still blocks it.

### SMTP acceptance

[The loopback peer](../../mailer/smtp_test.go) records MAIL and each RCPT
independently of DATA. Grail and [Action Mailer](../../mailer/testdata/smtp.rb)
send the same six addresses in order and expose only four in To and Cc.
The peer checks the ID and reads through a line containing a single dot.
Refusing the fifth recipient stops both senders before DATA. A 451 after
DATA reaches both callers. The peer also disconnects before the final
reply and after acceptance during QUIT. [D77](DECISIONS.md#d77-when-has-smtp-accepted-a-message)
records why Grail distinguishes these cases.

Grail additionally exercises a malformed final response, invalid ID,
and a Unicode blind address with and without SMTPUTF8. A Go overlay
returning the raw error instead of ErrDeliveryUnknown failed the lost
and malformed reply checks. These tests cover plain loopback SMTP with
a controlled peer. They do not exercise relay credentials, TLS, mailbox
delivery or deduplication at a provider.

Replacing only smtp.go with an empty package file in a Go overlay removed
one dependency, net/smtp, from both mailer and Stockroom. A stripped
Stockroom build with VCS stamping disabled grew from 19,194,434 to
19,228,706 bytes on Darwin arm64 with Go 1.27.3. Stockroom still uses
HTTPS. No SQL or generated files changed. Build latency was unmeasured.

### Bounce notifications

[The live comparison](../../mailbox/testdata/bounce.rb) runs Action Mailbox
processing, a PostgreSQL receipt and an Action Mailer job using the
test adapter. Both paths defer one notice to the selected owner and
leave the receipt bounced. The Rails fixture stores raw bytes directly.
[The desk](../../mailbox/bounce_test.go) assumes ticket authorization. It
discards a rejected insert, ignores the supplied Reply-To, replays
the same receipt and routes the encoded notice back into the worker.
An overlay moving the marker check after the handler cleared the
headers left an extra pending job and failed TestBounceReply.

A mixed error takes the retry path. A PostgreSQL constraint then
rejects the notification insert. The receipt stays pending until
operator retry commits one notice with the bounce. [SMTP](../../mailer/smtp_test.go)
checks the null reverse path and visible sender. The [migration
test](../../mailer/capture_test.go) reads existing rows as ordinary mail and
refuses to lose the automatic marker on downgrade. The marker adds one
boolean to capture. Notification adds one enqueue to the terminal
transaction. No generated code changes. Throughput was unmeasured.
This covers marked mail and retained receipt identity. It cannot
prevent loops after markers are stripped or guarantee provider delivery.

### Threaded replies

[Five examples](../../mailer/thread_test.go) compare Grail's encoded headers
with [Ruby Mail reply construction and Action Mailer delivery bytes](../../mailer/testdata/thread.rb).
They cover missing IDs, a first reply, single and multiple prior parents
and folded References taking precedence. An overlay that copied the
inbound Reply-To passed the first version of TestThread. Comparing the
entire message after removing its thread fields caught that mutation.
FuzzReplyThread checks folding,
recipient isolation and ancestry after another generation. A 12-second
run with three workers and 200 ms minimization completed 478,481 inputs.
[Capture tests](../../mailer/capture_test.go) check legacy rows, conflicting
retries, invalid IDs and refusal to downgrade with thread data.

[The ticket trial](../../mailbox/thread_test.go) starts with authorization for
ticket 74. The inbound message references ticket 99 and asks for replies
at an unrelated address. A failure after enqueue leaves no response job.
Retry stores the body and enqueues once. After ownership changes the
worker captures for the new owner. Decoding that capture as MIME preserves
the asserted ancestry without granting it routing authority. The trial
assumes authorization and exercises PostgreSQL, with no external delivery.
The [migration](../../mailer/deliveries/migrations/postgres/004_delivery_thread.sql) adds text and
text array columns. Capture still uses one INSERT. Generated Go is
unchanged. Build and allocation costs were unmeasured.

### Shared ticket replies

[Recipient tests](../../mailer/recipients_test.go) compare Action Mailer's
SMTP envelope and decoded MIME recipients for a shared reply and a
blind-only reply. The Go matrix checks all seven nonempty To, Cc and
Bcc combinations, display names, invalid addresses and the single
recipient shorthand. It looks for blind names and addresses in the
encoded bytes as well as checking decoded public headers.

[The PostgreSQL trial](../../mailer/capture_test.go) interrupts a ticket job
after capture, removes one watcher before retry and replays the original
capture after commit. Only the retry's list survives. The terminal preview
shows public recipients. A downgrade with only Bcc data fails while an
empty optional list permits rollback. This adds three nullable JSONB
columns and keeps one INSERT per capture. No generated code changes.
The trial supplies the watcher list directly. It exercises local capture
and MIME encoding without an SMTP exchange or a live permissions query.
Build time and allocation costs were unmeasured.

### Single-format mail

Campfire invitations (`PG/invitation_test.go`) now render
the text template (`PG/chat/invitation_mailer/verification.text.grail`)
for existing members and new registrations. The worker captures only
plain text in both cases. [Reload tests](../../mailer/views_test.go) introduce
broken actions, partials and layouts in each format. Each failure keeps
the last good snapshot. Adding the other format cannot change the
selection. Empty rendered alternatives fail before delivery.

[Stockroom's comparison](../../examples/store/inventory/testdata/preview.rb)
passes Grail and Action Mailer messages through Ruby Mail. Their MIME
trees and decoded content agree for text, HTML, HTML with a download
and paired alternatives. Before this change, HTML alone encoded an
extra blank text part. [Go readback](../../mailer/message_test.go) also
checks HTML with inline media. [PostgreSQL capture](../../mailer/capture_test.go)
round-trips both single formats and their MIME types without a schema
change. The terminal mailbox prints a marker for HTML-only deliveries.

Three 300 ms runs of `BenchmarkMailFormats` with one processor on
Go 1.27.3, darwin/arm64 M5 Pro, gave median render times of 1.00 µs
for text, 1.12 µs for HTML and 2.14 µs for the pair. Allocations were
21, 27 and 48 respectively. The templates include a partial and a
layout. Other verification ran concurrently. These measurements exclude
compilation, encoding, capture and delivery. The change adds 35 net
framework Go lines and 21 Campfire Go lines plus five template lines.
Generated code and database statement counts are unchanged.

### Inline outbound mail

[Stockroom](../../examples/store/inventory/mail_test.go) renders an attachment
URL in a typed HTML view. [Ruby Mail](../../examples/store/inventory/testdata/preview.rb)
resolves the image URL before normalizing generated IDs. It compares both
trees to Action Mailer, including bytes, filenames and dispositions. An
ordinary download wraps the related group in multipart/mixed. Without a
download, multipart/related is the root.

[Go readback](../../mailer/inline_test.go) checks repeated encoding, same-name
images with distinct IDs, explicit overrides, invalid URLs and missing
HTML. [Capture](../../mailer/capture_test.go) checks validation before insert,
caller order and first committed contents after retry. Existing attachment
JSON needs no migration. Clients' image display policies, transport rewriting
and application errors such as omitting the referenced part remain outside
the comparison.

### Attachment filenames

[Stockroom](../../examples/store/inventory/testdata/preview.rb) sent
`Tea "large" + 50%.bin` and Ruby Mail kept the backslashes that Go
used to quote the name. The [encoder](../../mailer/message.go) now writes
an extended filename parameter for quoted names. Ruby Mail recovers
the name and all 256 byte values. [FuzzAttachment](../../mailbox/mime_test.go)
checks accepted names and bytes through the receiving ticket parser,
including empty files and names resembling encoded words. The latter
can still display differently in Ruby. Inputs stop at 1,024 name bytes
and 64 KiB of data. The encoder can reject long encoded headers.

Eight net production lines in the encoder. No caller, API, generated
code or SQL changes. On Go 1.27.3 darwin/arm64, three 250 ms runs of
[BenchmarkEncode](../../mailer/message_test.go) with HTML and a 64 KiB
attachment gave medians of 48.08 µs and 132 allocations for `stock.bin`,
48.34 µs and 129 allocations for the quoted name. Both used about
272 kB per message. Build cost was unmeasured.

### Ticket attachments

[Ticket delivery](../../mailbox/mime_test.go) sends a Grail message through the
authenticated relay and a real PostgreSQL routing job. The [application
handler](../../mailbox/tickets_test.go) replaces a raw body insert with one
ticket insert and one insert per decoded leaf. A ninth part, a truncated
final file or a NUL in a decoded filename produces a bounce with no
ticket. Before the filename check, the parser accepted the NUL. Tests
cut the wire at every byte from the final file through the required
closing delimiter. Containers count toward eight parts. A one-byte
body and 65,535-byte file fit the shared budget. One extra byte fails.

An injected error after six inserts leaves a pending receipt and no
ticket. After retry, redelivery and receipt purge, one ticket retains
the text, HTML and four ordered files. [Action Mailbox](../../mailbox/testdata/tickets.rb)
uses the same `Mail.from_source` as `InboundEmail#mail`. Plain and
alternative messages with and without files match on media type,
Unicode filename and decoded bytes. The Rails comparison covers valid
messages. The bounds and rollback policy belong to this Go example.

[The charset comparison](../../mailbox/testdata/tickets.rb) uses Mail's
`part.decoded` for bodies and `part.body.decoded` for attachments.
The original handler returned Latin-2 bytes for Czech text and accepted
invalid UTF-8. Rails' Action Mailbox relay test checks retention of
`invalid_utf.eml`, whose alternative part lacks its closing delimiter.
Ruby Mail recovers both Czech bodies. The ticket handler bounces the
truncated source. With that delimiter restored and CRLF framing, both
bodies match Ruby on both versions of the fixture. Latin-1 and Latin-2
conversion precedes the shared limit. 32,768 Latin-2 ž characters fit
exactly and one more ASCII byte bounces.

#### Ticket character sets

[The desk handler](../../mailbox/tickets_test.go) also accepts Windows-1251,
Windows-1252, Shift_JIS, EUC-JP, GBK, Big5 and EUC-KR. All seven valid
samples bounced before the change. [The comparison](../../mailbox/mime_test.go)
checks fixed wire bytes against the expected Unicode text and live
[Action Mailbox](https://github.com/rails/rails/blob/72fd525d9c012ecfe8177eeeb7988000a7cd873b/actionmailbox/lib/action_mailbox/mail_ext/from_source.rb)
with Ruby Mail. Identical Shift_JIS input becomes UTF-8 茶 in a body
and remains bytes 92 83 (hex) in a text attachment. After conversion,
21,845 Windows-1252 euro signs and one ASCII byte exactly fill the
64 KiB budget. A second ASCII byte bounces.

Ruby Mail substitutes U+FFFD for an undefined Windows-1252 byte or a
truncated Shift_JIS or GBK sequence. The desk rejects legacy decoder
substitution to avoid saving altered text. A literal UTF-8 U+FFFD survives.
A malformed second alternative rolls back the ticket and its already
inserted first part on PostgreSQL. [Chromium](../../mailbox/testdata/tickets.mjs)
reads the stored Shift_JIS HTML alternative after reassignment and sees
the same prose as the UTF-8 version. The sample set does not establish
full code page or alias equivalence. Unknown labels bounce. Charset
policy belongs to the application handler under [D51](DECISIONS.md#d51-where-does-inbound-delivery-commit).

[Inline files](../../mailbox/mime_test.go) match Mail on the HTML, filename,
content ID and bytes. A malformed or repeated ID header, an inline part
outside a related envelope or two files sharing one ID leave no ticket
or parts after a real routing job. Two separately assigned tickets reuse
the same ID. The lookup checks agent, ticket and reference together.
A wrong agent, empty or missing ID or remote URL yields no bytes.
The [support desk](../../mailbox/display_test.go) parses HTML and rebuilds
a page from escaped prose, line breaks and local references to inline
PNG parts. It checks assignment again on each image request and serves
only a decoded, re-encoded preview. The ordinary suite checks the exact
markup. [Chromium](../../mailbox/testdata/tickets.mjs) sees just the page
and one image request despite a remote base, tracker, source set,
style, script and same-origin URL. A fake PNG and a binary attachment
containing valid PNG bytes both return 404. The same browser loads a
different width for the same content ID after reassignment and gets
404 fetching the old image again as a subresource. Request interception
stays off to preserve normal HTTP caching. Both responses use private,
no-store. This checks subsequent requests, excluding pixels already
displayed and browser history restoration. The agent identity is fixed
by the test server. The Ruby comparison covers decoding the same mail,
while the display policy belongs to this application.

This remains an application example in tests. Stockroom routes by
recipient alone. No generated or framework code changed. Three 250 ms
samples of `BenchmarkTicketDecode` on darwin/arm64 with one processor
gave a median 10.90 µs, 45,346 bytes and 163 allocations for six leaves
including collection in memory. This measures ordinary UTF-8 mail and
downloads, excluding transcoding, inline lookup and SQL.

## Cache maintenance under load

[Solid Cache expiry](../../cache/testdata/expiry.rb) runs the upstream
track_writes and expire methods against PostgreSQL. The fixture executes
scheduled work inline. Four writes at a batch size of four schedule two
sweeps with no fractional probability. Three rounds leave 16, 8 and 0
old entries alongside 4, 8 and 12 fresh entries. Random victim identity
can vary. This checks scheduling volume and age selection, excluding Ruby
executor and job delivery timing.

[Both Grail stores](../../cache/maintenance_test.go) repeat those bursts with
one additional leased entry and an exact twelve-entry target. A fourth
burst evicts the four oldest eligible labels. Cancellation between full
pages stops further work and the protected loader publishes successfully.
PostgreSQL table contention produces a real lock timeout, first returned
to the caller and then retried after releasing the lock. The [SQLite
printer](../../examples/sqlite/maintenance_test.go) originally exited with
SQLITE_BUSY. A second connection holds the writer while virtual time
checks reporting, recovery, the four-batch bound and shutdown during rest.

[BenchmarkPruneFresh](../../cache/expiry_plan_test.go) measured one idle sweep
at 20,000 fresh rows with no concurrent writers. Medians of three 500 ms
runs on Apple M5 Pro, Go 1.27.3, in milliseconds per sweep.

| Store | Age only | 20,000 entry limit | 1 MiB limit |
| --- | ---: | ---: | ---: |
| PostgreSQL | 0.107 | 1.05 | 1.45 |
| SQLite | 0.037 | 3.71 | 4.75 |

## Exact capacity under writes

[Capacity tests](../../cache/capacity_test.go) keep the newest contiguous
suffix that fits both limits after excluding leased and expired entries.
The model predicts every deletion page and exact survivor keys on both
engines for 243 combinations of entry limit, byte limit and batch size.
These cover uneven values, version bytes, TTL, age and a leased old row.
A SQLite overlay changing the strict byte comparison to include equality
removed six rows instead of five in `bytes9-entries0-page8`. It lost
the newest value, which fit exactly. A second PostgreSQL connection
locks both an expired row and an excess live row. Skipping them must
leave the newest eligible entry intact even with space in the batch.

PostgreSQL locks expired victims first, then computes the live excess.
The FIFO walk counts locked rows toward the excess before skipping them
and rechecks the row revision. SQLite counts all eligible rows and
deducts expired victims first. Its single writer lets it calculate
running totals on just the first page. Both still scan the namespace.

[BenchmarkPruneWriting](../../cache/expiry_plan_test.go) replaces one key
continuously during 40 consecutive sweeps of up to ten entries each.
Start with 20,000 entries, payload lengths cycling from 0 to 256,
one lease every 101 rows and one expired row near the tail. Compare
`5d718f9` via Go overlay with the new statements in alternating pairs
(old/new, new/old, old/new). Values are medians of three runs in ms
on Apple M5 Pro, Go 1.27.3, PostgreSQL 18.7 and file-backed SQLite WAL.

| Store and byte limit | Sweep before | Sweep after | Longest write before | Longest write after |
| --- | ---: | ---: | ---: | ---: |
| PostgreSQL 4 MiB | 11.68 | 5.99 | 0.66 | 0.64 |
| PostgreSQL 32 KiB | 16.84 | 6.64 | 1.35 | 0.49 |
| SQLite 4 MiB | 35.03 | 5.73 | 1,361 | 192 |
| SQLite 32 KiB | 37.88 | 13.98 | 1,468 | 190 |

The tight loop omits Maintenance's rest interval. SQLite can still
delay a writer across multiple sweeps. Write counts vary with scheduling
and run length. The longest write is a contention example, not a bound.
Reproduce with `go test ./cache -run '^$' -bench '^BenchmarkPruneWriting$' -benchtime=40x -count=3`
with GRAIL_TEST_URL set.

## Loader-selected expiry

[The fetch tests](../../cache/write_options_test.go) compare Active Support
MemoryStore at Rails `72fd525d9c` with encrypted values over a local
view of one shard on PostgreSQL and SQLite. The trace changes the first
key's version and deadline, reads it under both revisions and switches
the second key back to a relative lifetime. Independent readers verify
the stored version and the tests inspect database microseconds directly.
The Ruby comparison covers visible reads. It does not simulate SQL leases.

An observer holds publication until the deadline passes. Invalid lifetimes
must release the claim. Moving a lease deadline into the past lets a
second loader publish an explicit empty version before its predecessor
returns. Three SQLite Go overlays dropped the absolute timestamp, ignored
the new version or removed the token predicate. The exact expiry check,
encrypted read and takeover assertion respectively caught the faults.
These cases do not model clock skew between hosts.

## Memory cache invalidation

[The memory tests](../../cache/memory_test.go) compare survivors with a live
namespaced Active Support MemoryStore for substring, anchored and
case-insensitive matches through a different version. One four-entry
budget checks recency and accounting after deletion and refill.
A channel barrier suspends matching while a writer inserts one key and
replaces another. Both survive. Rails snapshots keys and deletes by name,
so a replacement can be lost. Grail compares each original LRU element
under the lock. A Go overlay that deleted by name instead lost the later
write and failed the barrier test. The snapshot costs temporary space proportional to the
number of entries and can retain replaced strings until the sweep ends.
The comparison covers common patterns, with Go predicates determining
the actual matching language.

## Duration ordering

[Live Active Support](../../calendar/rails_test.go) compares every ordered
pair of fifteen durations by equality and ordering, including negative
weeks, mixed units and a rational nanosecond added to a thousand years.
[Boundary cases](../../calendar/conversion_test.go) perturb equal lengths in
both directions, check invalid operands on both sides and preserve
a nominally zero interval under JSON `omitzero`. A Go overlay comparing
through `Approximate` failed at a thousand years because the elapsed
total exceeded the timer range.

[Stockroom workers](../../examples/store/report_window_test.go) check the
decoded size and the actual closing time on PostgreSQL and SQLite. A
calendar day minus 24 hours compares equal to zero but moves an autumn
Toronto window forward one hour. This comparison uses Active Support's
calendar averages. It cannot predict elapsed time for a specific start.

## Weekday handoffs

[Calendar checks](../../calendar/day_test.go) walk 400 consecutive dates
one day at a time for all targets in both directions. Live Rails checks
cover the original Thursday fixture, leap day, Apia's skipped Friday,
Lord Howe's half-hour gap and both approaches to Toronto's repeated
hour. Overlays including today or advancing by elapsed 24-hour steps
failed on the first Wednesday and the skipped Friday respectively.

[Stockroom](../../examples/store/week_test.go) selects arrivals between Friday
handoffs at 17:00. Fixed UTC rows one microsecond either side of the
inclusion boundaries check the 167-hour week on both engines. The helper
selects a weekday without consulting holidays or opening hours.

## Weekend arrivals

[Calendar tests](../../calendar/day_test.go) compare adjacent weekdays with
an independent date walk and with Active Support across New Year,
Toronto's clock changes, Apia's missing Friday and Kathmandu's midnight
gap. Rails TimeWithZone delegates the operation to the local clock
before resolving the result. An overlay that checked the resolved
weekday instead moved Apia's Saturday result to Monday.

[Stockroom's Monday report](../../examples/store/week_test.go) includes Friday
closing time and both occurrences of 01:30 on Sunday. The PostgreSQL and
SQLite queries exclude arrivals immediately before Friday's close and
exactly at Monday's close. Neither case assumes a fixed weekend length.

## Local file delivery

[Fresh shops](../../cmd/grail/testdata/passwords.go) read a completed file
from the password worker callback on both engines. The test parses
the recipient and both MIME alternatives, follows the same reset link
in each and checks that a changed account emits no file. Chromium reads
the reset path through the same test inbox.

[Mailer tests](../../mailer/file_test.go) compare the visible headers and body
with live Action Mailer and Ruby Mail. Ruby writes two copies for a
visible and a blind recipient. Grail writes one. Tests race eight
publishers with a reader, check Unix file permissions and long IDs with
slashes, reject invalid and canceled deliveries, and force a rename
failure after the file has been written. Go overlays that randomized
the retry filename or disabled cleanup each failed the corresponding
file count assertion. This samples concurrent reads
on a local filesystem. It does not establish crash durability or
replacement semantics on network filesystems.

### SQLite mail capture

[Mailer tests](../../mailer/sqlite_test.go) compare the complete PostgreSQL
and SQLite messages and their text previews after reverse-order inserts.
A malformed attachment array interrupts full inspection without exposing
a partial list. Preview still works because its query omits the payload.
A SQLite trigger aborts job deletion only after seeing the captured row.
Retry after lease expiry must deliver the corrected recipient exactly once.
An upgrade with pending work and a refused downgrade protect both tables.

Live Action Mailer `capture_emails` and sequential SQLite workers agree
on recipients, subjects, bodies and repeated content after a prior
delivery. [Inventory](../../examples/sqlite/label_run_test.go) processes a
failed batch first and reads back in job order. These checks cover
local storage. SMTP delivery and arbitrary concurrent list offsets
remain outside the comparison.

### SQLite inbound mail

[Both engines](../../mailbox/relay_rails_test.go) replay the same HTTPS
requests as the Rails relay, including invalid UTF-8, missing IDs,
duplicates and changed bytes with a reused ID. Compare response codes,
exact sources and routing jobs. Rails runs on PostgreSQL in this check.
Its [receipt identity](https://github.com/rails/rails/blob/72fd525d9c012ecfe8177eeeb7988000a7cd873b/actionmailbox/app/models/action_mailbox/inbound_email/message_id.rb)
combines an extracted or generated ID with a checksum. Grail hashes
the source before parsing. Both engines run the same [receipt histories](../../mailbox/inbound_test.go)
and reject bad top-level MIME before invoking the handler.

The [local SQLite relay](../../mailbox/sqlite_test.go) rejects a routing job
with a trigger after the receipt insert. The request returns 500 with
both tables empty. Removing the trigger and posting the same bytes twice
returns 204 twice and leaves one receipt and one routing job.

[SQLite WAL tests](../../mailbox/sqlite_test.go) observe processing from a
separate reader, race eight callers for one job, interrupt notification
enqueue and recover the parked job. A competing writer gets a busy
error during purge. Replaying the same bytes after commit creates a
new receipt. Rollback preserves the duplicate barrier. Changing the
exclusive cutoff to inclusive in a Go overlay deletes a receipt at
the boundary and fails the success case. This tests recorded milliseconds,
without a fairness guarantee for writers.

The [SQLite desk](../../mailbox/sqlite_ticket_test.go) uses public packages.
An interrupted route loses the comment and reply job together. Retry
preserves the thread and delivery follows reassignment. The test assumes
an authorized ticket and ends at local capture.

### Original receipt source

[Live relay comparison](../../mailbox/relay_rails_test.go) calls Rails'
`InboundEmail#source` with a database-backed download stand-in and
requires both handlers to see each fixture byte for byte. This exercises
the model method, leaving Active Storage service behavior outside the test.
[PostgreSQL](../../mailbox/thread_test.go) and [SQLite](../../mailbox/sqlite_ticket_test.go)
archive the source inside a ticket transaction. Retry after interruption
must leave one copy under the correct receipt ID.

[Source isolation](../../mailbox/receipt_test.go) clears a returned buffer
and parsed headers before reading the body. Removing the clone in a Go
overlay breaks the check. On an M5 Pro with Go 1.27.3, three 300 ms
`BenchmarkReceiptSource` runs with a 1 MiB body used 4,696 bytes and
eight allocations for parsing and header lookup with context insertion
removed. The ordinary handler used 4,776 bytes and ten allocations.
Requesting one copy used about 1,061,560 bytes and eleven allocations.
The benchmark excludes database I/O and archive storage.

### Mailbox recipients

[Ticket routing](../../mailbox/routes_test.go) compares parsed recipient order
and first-match selection with [live Action Mailbox](../../mailbox/testdata/routes.rb).
The PostgreSQL handler originally selected tickets for two To fields
naming tickets then help. Rails selected help. Grail now bounces that
input. The matrix records other differences explicitly, including
malformed lists and named forwarding hops. A transient error in the
first matching desk retries that desk without falling through.

[Recipient fuzzing](../../mailbox/recipients_test.go) adds a valid field and
repeats the original one to check rejection, order and decoded text.
It bounds each input field at 4 KiB. [Stockroom](../../examples/store/inventory/mail_test.go)
posts a valid unsubscribe token through the TLS relay in X-Forwarded-To
alone, checks the subscription survives and then cancels through To.
The checks cover canonical net/mail headers. They establish neither
envelope recipients nor sender identity.

### Inline mail previews

[Preview checks](../../mailer/preview/preview_test.go) compare parsed image
sources with the live Rails interceptor for repeated CID references,
a missing part and an ordinary URL. Check display text separately.
The Go test verifies that delivery inputs stay unchanged, CID links
survive MIME encoding and simultaneous requests see the same snapshot
after the original image buffer changes.

[Chromium](../../mailer/preview/testdata/preview.mjs) decodes the two one-pixel
images, leaves missing and remote images unloaded, checks script blocking
and requests the plain alternative. Neither the preview server nor a
second local origin saw a tracking request. Allowing HTTP images in
a Go overlay failed the browser check. This covers development previews
of trusted messages. It does not establish how email clients render
the wire format or protect arbitrary inbound HTML.

### Scoped creation

[Active Record on PostgreSQL](../../record/creation_test.go) starts at stock 10.
An equality supplies 1, `create_with` replaces it with 2 and an explicit
draft or single insert takes 3. Clearing defaults restores 1. Bulk insert
takes 2 even with 3 in the row. An explicit lookup for 1 creates 1.

[Stockroom](../../examples/store/lookup_test.go) and [SQLite Inventory](../../examples/sqlite/lookup_test.go)
exercise conflicting owner defaults on exact lookups. Match keys win.
[Direct child writes](../../record/core/children.go) capture the owner before query
composition. For bulk creation, [subscriber](../../examples/store/bulk_test.go)
and [placement](../../examples/sqlite/bulk_test.go) inserts follow Rails even
when a later equality or creation default replaces the original owner.
SQLite additionally checks that changing the warehouse code preserves
the scoped region. [Builder checks](../../arel/creation_test.go) cover clearing
defaults and skipping nonliteral predicates. Only Rails runs the implicit
draft cases. These tests do not establish authorization for arbitrary scopes.

### Warehouse placement drafts

[SQLite Inventory](../../examples/sqlite/placement_test.go) and [Rails on
PostgreSQL](../../examples/sqlite/testdata/placement.rb) open the same product
twice in CA/B while it already occupies CA/A and US/B. Each editor sees
its suggested aisle. Saving the first draft to aisle 9 leaves the second
with a unique conflict. Subsequent opens ignore new suggestions and
return the stored aisle. Compare draft state, both owner columns, product,
aisle and total rows after each step.

SQLite enables query_only during each open on its single connection,
checks one query and propagates a canceled read. Removing the association
scope in a Go overlay returned CA/A instead of a draft and failed the
first check. The two editors follow a fixed interleaving. This covers
insert conflicts and leaves concurrent edits of an existing unversioned
row to the application. Build and allocation costs were unmeasured.

### Signed placement selectors

[SQLite Inventory](../../examples/sqlite/placement_links_test.go) signs a
warehouse pair and a product ID for [Active Record on PostgreSQL](../../examples/sqlite/testdata/signed_ids.rb).
Compare current and previous keys, expiration, warehouse and product
exclusions and deletion. Rails signs back with both JSON metadata
formats under SHA256 and URL-safe Base64. Grail uses separate purposes
and rejects malformed keys before SQL. An allowed pair takes two
membership probes and one placement read. Exercise the counted query
interface and a native transaction. Removing the warehouse scope in
a Go overlay returned an excluded placement. Allowing surplus key
components resolved a three-part key to the two-part warehouse.

The example assumes nonempty warehouse components and positive product
IDs. SQLite matches the stored lower-case region through NOCASE.
The comparison covers JSON with explicitly shared keys. It excludes
Rails key derivation, STI, non-JSON serializers and single-use links.
Build and allocation costs were unmeasured.

## Fresh Campfire

[Request IDs](../../examples/campfire/web/routes_test.go) were missing on rejected
forms. One middleware stack now covers dynamic browser and bot requests.
Before the fix, a controller panic behind form protection reported `/`
in `TestFilterReports`. It now reports the inner route even when a filter
changes the pattern on a derived request. [Bot authentication](../../examples/campfire/web/bot_messages_test.go)
against a closed database produces one report with the response ID and
no bot key in the fields. Once's log scrubber passed 33 assertions in
eight tests. Grail logs route patterns and omits concrete request URLs.

`TestHeadResponse` checks empty responses through dispatch, including
staged Location headers and rejection of invalid final statuses. Forcing
200 in an overlay failed the test. Campfire uses `web.Head` at 62 former
private helper calls and Stockroom uses it for a successful PATCH.

The [controller check](../../internal/testcases/controllers.go) scans example
web packages, direct HTTP handlers and both generated shops for SQL
statements and driver calls. It caught both queries when replayed against
the room controller from `01934bd`. It checks syntax and cannot follow
indirect calls or prove authorization.

Against that revision, separate setup and signup controllers, typed
forms, channel methods and domain reads took handwritten Go from 1,498
to 1,609 lines in Once. Routes went from 110 to 93 lines. Tests grew
from 707 to 775 lines. Generated records stayed at 1,537 lines. No public
framework API, runtime package or extra query was needed. The locked
upstream comparison passed 61 tests with 179 assertions.

With Go 1.27.5 on darwin/arm64, in-place overlays and `-buildvcs=false`,
the binary grew from 43,300,786 to 43,540,114 bytes. Three interleaved
route edits per version took 3.54–5.62s before and 3.45–9.40s after
during verification, too noisy to infer a speed change. Two 100-request
SQLite runs through webtest measured setup GET allocations at 209 before
and 225–226 after. A room GET took 362–364 before and 363–364 after.
A missing room took 155 in both.

The [SQLite port](../../examples/campfire/README.md) started from the generator.
In an isolated checkout of Once Campfire `8a58768a38d3` with its locked
Rails and Ruby 4.0.10, the [trace](../../examples/campfire/testdata/grail_setup_trace_test.rb)
followed the guest from `/` through 302 redirects to `/session/new` and
`/first_run`. The form returned 200. Setup redirected through `/` to the
room with two 302s. The room and first Turbo Stream post both returned
200. The [setup check](../../examples/campfire/web/first_run_test.go) checks the same
navigation and persisted Campfire, administrator, All Talk, Rooms::Open
and mentions defaults. Both send the same HTML and Turbo Stream Accept
header, sign out, try the wrong password and sign back in. The room must
show the original message exactly once. [Delivery](../../examples/campfire/web/messages_test.go)
separately checks sanitized payloads and rollback.

Rails integration tests combine parameters with request headers and
assert redirects on the last response. [webtest](../../web/webtest/README.md)
keeps the request and response explicit. Form replaces hand encoding
for POST and PATCH. AssertRedirect checks a single exact destination
on the committed response. Campfire uses it in 26 places. Inventory
shares the session cookie jar across HTML, JSON and multipart requests.

The upstream first-run, session, password reset, welcome, invitation,
user and room channel tests and one message create test passed locally.
The [Chromium flow](../../examples/campfire/web/testdata/room.mjs) uses two separate
browser contexts. At 390 and 1280 pixels wide the Rails setup screenshots
exposed missing screen-reader labels affecting button geometry. Both
widths passed after restoring them. Only setup was compared visually.

At `caba907` the new app has 1,498 handwritten or scaffolded Go lines,
1,537 generated record lines and 181 template lines. The first port has
6,575, 2,989 and 440 respectively. The Rails app directory has 6,369
Ruby and 2,793 ERB lines. These counts exclude tests and browser assets.
The [remaining workflows](../roadmap.md#campfire-replacement) preclude
a like-for-like size comparison or removal of the PostgreSQL example.

## Work remaining

The [application parity audit](../parity.md) distinguishes public paths,
application-owned solutions and internal trials. The [roadmap](../roadmap.md)
orders the next acceptance tests.

| Local source | Areas requiring implementation or verification |
| --- | --- |
| solid_queue and rails/activejob | Process administration and non-Unix service integration, remaining Fugit expressions and zone formats, remaining Active Job serialization semantics, remaining lifecycle semantics |
| solid_cache and rails/activesupport | Additional message serializers, date and time helpers, remaining duration arithmetic and other support facilities |
| solid_cable and rails/actioncable | [Per-viewer checks](#revocation-during-a-broadcast) now cover shared rendering. Outstanding work includes delivery guarantees and broader client interoperability. [Retained streams](../../cable/shared_test.go) resume from saved positions on both engines. [Campfire](../../examples/campfire/web/testdata/missed.mjs) catches up across 45 posts and preserves a draft when a moderator deletes a page boundary. |
| rails/activerecord and rails/activemodel | Continue the [Active Record ledger](ACTIVE_RECORD.md), native SQL support, transactions, associations, validations, errors and dirty tracking |
| rails/actionpack and rails/actionview | Routing, controllers, middleware, cookies, sessions, forms, rendering, helpers, streaming and request tests |
| rails/actionmailer and rails/actionmailbox | Provider-specific acknowledgements, other charsets, more inline file formats and lock fairness across repeated sweeps |
| rails/activestorage and rails/actiontext | Blob lifecycle, services, transformations, inline attachments and rich text beyond [Action Text fragment conversion](../../richtext/plain_text_test.go), [wrapper removal and edit stability](../../richtext/content_test.go) and [Campfire attachments](../../examples/campfire/web/attachments_test.go) and [media jobs](../../examples/campfire/chat/media_test.go) |
| rails/railties and rails/guides | Application lifecycle, configuration, generators, commands, testing support and documentation |

Run the root suite with GRAIL_TEST_URL pointing to a disposable PostgreSQL cluster. The root suite includes the SQLite example. Include vet, race checks, regenerated-source checks and adversarial integration cases for changed boundaries.

[Reference CI](../../.github/workflows/reference.yml) uses a [frozen bundle](../../tools/reference/Gemfile)
with Active Support loaded from the sibling checkout. The [continuation
comparison](../../job/continuation_test.go) also loads Active Model from that checkout.
To reproduce the bundle locally with the same sibling layout, run

```sh
export BUNDLE_GEMFILE="$PWD/tools/reference/Gemfile" BUNDLE_FROZEN=true
bundle install
bundle exec bin/verify external
```

See [browser setup](../../CORRECTNESS.md) for the Playwright environment.

For live counter comparisons, set `GRAIL_ACTIVE_SUPPORT_LIB="$PWD/../rails/activesupport/lib"` and `GRAIL_SOLID_CACHE_ROOT="$PWD/../solid_cache"` in the test environment. The Solid Cache comparison exercises its entry adjustment code with the Active Support coder.

## Campfire port verification

The locked Once run including verification, profiles, avatars and Cable
connections passed 118 tests (418 assertions). [Profile credentials](../../examples/campfire/web/profiles_controller_test.go)
checks rollback at session insertion, stale cookies and disconnect after
commit. Chromium exercised upload and removal with a second signed-in
user. The preview format and access policy are specific to this port.

The seven Once message cases for show, update and deletion brought the
same run to 125 tests and 447 assertions. [Message administration](../../examples/campfire/web/messages_test.go)
covers authors, administrators, ordinary readers and revoked membership.
Aborting the cable insert undoes edits and deletes. A second Chromium
session sees both changes live and reloads after deletion.

The Once comparison including the four index cases passed 129 tests
(466 assertions). [History](../../examples/campfire/web/history_test.go) adds an ID
tie-breaker for equal timestamps, checks rendered ETags and denies a
revoked reader even with a matching validator. In Chromium, delaying the
subscription across 45 posts lost the anchor and first five posts with
one page. Three runs recovered all 46 in order with bounded paging.
A Go overlay disabling the write permission check made an ordinary
reader's PATCH return 302 where the test required 403.

The [reference commands](../../examples/campfire/README.md#repeat-the-rails-comparison)
passed 168 tests and 666 assertions with the room controllers and four
Journey path checks. The original 45-message reconnect system test passed
six assertions in Chrome 159. Grail's browser test delays subscription
before confirmation. Once disconnects an established socket. Go 1.27.5
rejects overlapping GET patterns `/rooms/opens/{id}` and
`/rooms/{room}/messages` at registration. Journey chooses the message
index for `/rooms/opens/messages`. Matching that precedence remains open.

[Room precedence](../../examples/campfire/web/precedence_test.go) matches the four
Journey cases, HEAD and the 405 Allow union. Campfire uses a second
ServeMux as a fallback in the same route file. In a two-tree handler
trial the first match took 3 allocations, the fallback 12 and looking
up both patterns before dispatch 27 for the fallback path. The miss
handler knows the application's six resource verbs. This is local to
Campfire. The framework and public API are unchanged.

[Room management](../../examples/campfire/web/shared_rooms_test.go) rejected
direct-to-shared edits for the creator and an administrator. The
[Once route probe](../../examples/campfire/testdata/grail_room_routes_test.rb)
confirmed that stale room links and settings redirect home with an alert.
TestStaleRoomLinks caught a 404. Chromium followed a saved permalink
after revocation and checked the alert disappeared on reload. Nested
history and file requests still return 404 without exposing content. Six
SQLite requests converged on one conversation. Chromium followed a
revoked reader back to All Talk. Once's reference run including room
model tests passed 176 tests and 681 assertions. Grail refreshes a
user-specific list after a signal. Once broadcasts rendered entries.

Against `70513ce`, room management added 454 handwritten Go lines
and 7 generated lines (508 bytes). Go 1.27.5 darwin/arm64 in-place
overlays with `-buildvcs=false` took the binary from 44,042,418 to
44,222,834 bytes. Three interleaved route edits took 2.46–3.26s before
and 2.88–3.50s after. Two 100-request webtest runs measured allocations
for setup at 235–236 then 237–238, room at 413–417 then 420–421 and
missing room at 154–155 then 158. The room name remains one query.
The sidebar adds a request on subscription and refresh, with one list
query after authentication. The write reads memberships before and
after and broadcasts in one statement. Later measurements cover
[SQL per room visit](../research/builds.md#campfire-cutover) and
[delivery to up to 128 readers](../research/campfire.md#conversations).

[The room matrix](../../examples/campfire/chat/room_matrix_test.go) checks
membership, sidebar refreshes and disconnects for 504 writes across three
room types, seven starting sets, three actors and eight proposed changes.
[Sidebar identity](../../examples/campfire/web/messages_test.go) also checks
forged user and topic fields and subscription after logout.

### Campfire case inventory

Room navigation, suggestions, search and QR codes passed 72 Rails cases
(505 assertions) and 40 Go tests under race including Chromium.
Moving password recovery to `/account/recoveries` passed five Campfire
tests under an overlay and the reset flow in a separate SQLite shop.
Each needed one production edit. The shop rejected the old URL and
completed the reset using the captured email. TestNewApp also passed
on SQLite and PostgreSQL with the default URLs.

Previews and imports passed 104 Rails cases (336 assertions). Go race
runs passed 19 preview and transport tests, TestUnfurlLink and 28 import
tests including Chromium. Replacing the preview transport with a fixture
in a Go overlay verified the authenticated JSON response, including
stripped text, canonical URL, image, signed ID and rendered card.
TestImportHistory passed after two uploads of each export. Assigning every
boost to the post author in an overlay failed both Slack and Discord checks.

Room counts passed 17 Rails cases (84 assertions) and four Go tests
under race. They cover bulk writes, moves, rollback, snapshot reads,
concurrent repair and failure during recount. D118 explains the different
repair points after a table rebuild.

Sessions, users and account administration passed 153 Rails cases
(583 assertions). Two Go race runs passed 45 and 18 tests including
Chromium. A Go overlay changed only the production password reset segment
to `recoveries`. Four tests passed with independent URL expectations,
including the sign-in link, form action, mailed link and session transfer.

Rails passed 47 setup, avatar, emoji and attachment cases (146 assertions).
The three focused Go runs passed under race, including Chromium account
settings, bot editing and emoji retries. TestEmojiPicker checks the rendered
limit and order. TestImportAvatarSize checks the one MiB boundary and
portrait dimensions alongside TestAvatarVariants for landscape uploads.

Record and response caching passed 9 Rails cases (37 assertions) and
10 Go tests under race. TestLateMessageCard publishes the old render
after a foreign edit has warmed the new card. Omitting the body from
the key returned stale HTML on the third read and failed the test.

Bot messages and boosts passed 49 Rails cases (235 assertions) and 11 Go
tests under race. Compare both text and emoji replies with the stored
booster, message, content and millisecond timestamp. Attachments and video
passed 18 Rails cases (49 assertions) and 17 Go tests under race. Chromium
covered the composer and playback. Campfire prepares PNG posters in a
worker where Once builds WebP posters during posting.

`webtest.Session.GetToken` replaces 93 repeated form fetches in Campfire.
Both generated shops passed the login and stale-token checks on PostgreSQL
and SQLite. Tests still choose when to fetch or reuse a token.

All [68 required fixture comparisons](../../tools/testlog/testdata/campfire.txt)
have had an assertion review. The last 23 and their 41 distinct counterparts
passed under race. Rails passed 85 focused session, user, verification and
message tests with 412 assertions. The inventory still resolves 994 cases.

- Keep the verified address through form errors, check the invitation at
  delivery, refresh activity only after an hour and load the session and
  viewer together. TestSessionHandoff commits revocation and promotion
  between stepping the query and reading its result.
- Retire byte comparisons between the prototype’s two renderers at cutover.
  Keep room-scoped mentions, editor frames, head assets, failed Turbo
  renders and validators across nested partial reloads.
- Rails serializes direct lookup with SQLite’s writer reservation.
  TestDirectRoomOwner checks that boundary. TestJoinedLockScope separately
  proves PostgreSQL leaves the joined row unlocked. TestRecordScan checks
  generated vectors stay out of revisions. Keep stream shutdown, upload
  rollback, range reads and stalled transfers independent of storage layout.
- SQLite publishes rendered cards. Keep the PostgreSQL replay and lookup
  schedules in Action Cable. TestBrowserStreamRevocation also passed with
  Chromium while a render was in flight.

A generated shop returned to its filtered product list and fell back to
`/products`. Campfire’s profile returned to the directory or room and
fell back to `/`. Removing the origin check failed four TestBackPath
cases. The change removed 15 application lines and added 24 framework
lines and 24 test lines. One optional controller method replaces the
local helper. No generated code or queries changed. Build, binary and
allocation deltas were unmeasured.

[Room rendering](../../examples/campfire/web/history_test.go) took seven SQLite
statements on both reads at 1, 20, 40 and 41 messages with distinct emoji
shared by each message and its boost. Separate catalog lookups took eight
and failed all eight checks. Both apps rendered posts 2–82 around post 42
and 44–83 after its deletion. The permalink took seven statements and the
fallback took eight. Each visible boost carried its own post’s emoji.
Reducing the forward window by one failed the comparison at 80 cards.
The [Rails probe](../../examples/campfire/testdata/grail_room_queries_test.rb)
passed 51 assertions and counted 2, 21, 41, 41, 82 and 41 uncached emoji
queries on first reads. Rails served the smaller repeats without SQL.

The [Rails room probe](../../examples/campfire/testdata/grail_room_routes_test.rb)
and TestMessageDelivery compare an administrator’s live card with a
member’s history. Changing the author only during live rendering failed
the comparison even though HTTP and Cable still agreed. TestSharedMessageViews
rejects a viewer ID in a nested attachment on cache, append and replace
reloads. The prototype’s missing association check retires with its row
type. SQLite projects authors directly and loads boosts per page.
TestRoomPublication withholds the page when that read fails.

Two PostgreSQL prototype checks now run independently in
[TestAssociations](../../recordgen/testdata/preload_revision_test.go).
Copying a generated table and editing its column and relation left the
original SQL and arguments intact. A preloaded photo retained independent
bytes for the row, snapshot and returned original. The generated tests
passed under race. Skipping the nullable preview clone failed TestPhotoOriginal.

From Once Campfire at `8a58768a38d3`, run
`bundle exec ruby -Itest ../grail/examples/campfire/testdata/inventory.rb`.
The [inventory](../../examples/campfire/testdata/inventory.rb) checks the
[eleven case maps](../roadmap.md#campfire-replacement) against 994
registered cases in 146 files and the named Grail tests.

Rails passed 303 model tests (944 assertions), 375 controller tests
(1,938 assertions) and 92 system tests (694 assertions) without skips.
Before removal, the [combined check](../../examples/campfire/README.md#repeat-the-rails-comparison)
verified 310 mapped Go tests under race with Chromium. The first run
with `GRAIL_CAMPFIRE_ROOT` passed 1,169 requirements, including 96 Playwright
and 167 Rails comparisons. A truncated log, a simulated skip and a
second run missing TestAdminReset each failed verification. The maps
check case coverage. The assertion reviews record behavioral differences.

The [68 required](../../tools/testlog/testdata/campfire.txt) and
[137 supplementary](../../tools/testlog/testdata/campfire-reference.txt) cases
name the PostgreSQL prototype at `516acf76`. All 251 distinct live targets
passed. Replaying the log with any one of TestStreamReplayPostgres,
TestForwardPostgres or TestBrowserStreamRevocation renamed failed the
replacement verifier even though dependency counts were unchanged.

After the `692b3384` rehearsal, the removal at `4fb5b07d` passed
`bin/verify full` (1,046 requirements, maximum CRAP 29.2), all 49 fuzz
targets, both linters and formatting. Without Playwright the external
run passed 1,075 requirements. With Playwright and the Once inventory,
`8dc84926` passed 1,101 requirements and all 310 mapped tests. That run
included PostgreSQL, SQLite, 71 Playwright and 158 Rails comparisons.

The final 59 Rails controller cases passed 297 assertions.
The maps describe differences in the assertions, including whole-page
caching and masked tokens. Device and provider checks remain separate.

The [fixture comparison list](../../tools/testlog/testdata/campfire-reference.txt)
covers all 137 tests outside the required set. The 104 additional fixture
tests and their 129 candidate counterparts passed under race without skips.
The inventory rejected a missing password reset test and a nonexistent
cookie test. All 137 pairings have had an assertion review against Rails.

The 24 browser comparisons passed under race with Chromium alongside all
34 Campfire web browser tests, worker push delivery and the related HTTP
and framework checks. After command and package timeouts under load, the
rerun used groups of six with unchanged deadlines. Rails passed 28 focused
tests (124 assertions). A deliberately unfiltered directory failed at the
20-person picker boundary. The boost test checks that Turbo sends the CSRF
token only in the header and keeps it out of the other viewer’s markup.

Keep the framework checks for mid-render revocation and recovery after a
bad template edit. The development server keeps the last valid page. The
prototype’s 422 response and its file reply action are specific to that
implementation. Rails offers download and share for files. Native share
sheet behavior still needs a device check.

The nine Rails comparisons cover setup, session lookup, room subscriptions,
membership changes, photo orientation, inline references, routes, appearance
and permalinks. All nine fixture tests and 22 distinct counterparts passed
under race without skips on PostgreSQL, SQLite and Chromium.
Rails Campfire’s session, connection, room channel and
mention tests plus the [setup](../../examples/campfire/testdata/grail_setup_trace_test.rb)
and [room probes](../../examples/campfire/testdata/grail_room_routes_test.rb)
passed 54 tests with 291 assertions. The single-query session handoff and
atomic rejection of invalid grants are additional Grail guarantees.

[The browser](../../examples/campfire/web/testdata/room.mjs) checks that the
client forgets the revoked room on reconnect and keeps the same subscription
to All Talk. TestMessageDelivery covers revocation without a disconnect
notification and logout with an event pending. Omitting Action Cable’s
`forget` call in a test build failed the browser check with “retained Library”.

[Verified signup](../../examples/campfire/accounts/verification_test.go) follows
Rails Campfire’s stateless email proof. A session failure or a duplicate
address inside a trigger rolls back the user, avatar and memberships. Two
concurrent links for the same address yield one session and one duplicate.
The Rails users controller passed 13 tests with 38 assertions.

[Setup](../../examples/campfire/web/first_run_test.go) follows Rails Campfire’s
five-client race. Only the winning administrator gets a usable cookie.
Issuing a cookie on repeat setup failed TestFirstRunVisitors. A failed
membership grant returns 500 and the same form can retry with its avatar.
The five Rails setup tests passed with 16 assertions.

All seven setup and credential fixtures and their 17 counterparts passed
under race. Grail rejects blank registration fields and overlong passwords
before writing. It reports one registration error. The prototype’s exact
field messages and one-use verification rows were implementation choices.
[Stockroom](../../examples/store/web/rollback_test.go) injects a PostgreSQL rollback failure
and checks both causes in one report. Campfire checks stale credentials
and transaction rollback on SQLite.

The nine invitation and request limit fixtures and their 21 counterparts
passed under race. The Rails controllers and mail probes passed 28 tests
with 119 assertions. New members join only open rooms. Rails Campfire limits
verification requests by IP and normalized address. The prototype’s separate
signup throttle and per-recipient queue lock were local choices. Grail
rechecks the join code and policy at delivery. Links expire 24 hours
after the worker issues them. [Recipient tests](../../examples/campfire/accounts/account_mailer_test.go)
cover a 980-byte address and overflow after case conversion.

The 11 recovery and return path fixtures and 16 counterparts passed under
race. Rails session, transfer, reset and mail tests passed 145 assertions
in 36 cases. Rails stores the return URL in the session. Grail remembers
a local destination in the requesting browser and ignores background
requests. [Delivery tests](../../examples/campfire/accounts/account_mailer_test.go)
change the address or password during a send. The first link stops
working and the worker skips the second message. Removing the credential
check failed both cases.

The ten profile and avatar fixtures and 15 counterparts passed under race.
Rails ran 28 tests with 136 assertions. [Profile tests](../../examples/campfire/web/profiles_controller_test.go)
follow the signed portrait URL rendered by the form. Restoring the separate
GET for `/users/me/avatar` failed the invalid token check. A failed session
insert rolls back the avatar replacement. An old form in another tab fails
after password rotation. [Generated record tests](../../recordgen/testdata/index_test.go)
check both engines for changes from concurrent writers. Campfire rejects
the second credential edit from the same snapshot.

The two proxy and origin fixtures and seven counterparts passed under
race. The [Rails trace](../../examples/campfire/testdata/grail_setup_trace_test.rb)
and sessions suite passed 26 tests with 139 assertions. Both apps stored
the first untrusted client address and preserved port 8443 in invitations.
[Campfire](../../examples/campfire/web/sessions_test.go) also checks cookie
rotation through logout. Account mail uses a configured HTTPS origin.

The six directory and emoji fixtures and 16 counterparts passed under
race. [Rails directory probes](../../examples/campfire/testdata/grail_directory_test.rb)
and upstream controller, helper, model and folding tests passed 35 cases
with 138 assertions. Four wildcard searches failed in Grail before the fix.
The [Go matcher](../../examples/campfire/chat/mentions_test.go) agreed with SQLite
LIKE on 968 pairs. Campfire folds names in Go to avoid registering a global
SQLite function. Equal names sort by ID across pages. Emoji searches keep
punctuation literal, as in Rails CustomEmoji.

The room trace and sidebar fixtures and six Go counterparts passed under
race, including 504 membership transitions and two Chromium tests.
Rails passed 74 room and sidebar cases and two [browser probes](../../examples/campfire/testdata/grail_people_test.rb).
The prototype puts shared rooms first. Rails puts recent pings first and
sorts shared rooms in the browser. Before the fix Grail showed HQ before
Édition club in English. Both apps now show Édition club first in Chromium.

Four required search checks, TestListDocuments, two supplementary search
fixtures and 14 counterparts passed under race. Rails ran 36 cases with
346 assertions, including [browser history](../../examples/campfire/testdata/grail_search_browser_test.rb).
Keep the ten-term history, literal operators, membership checks and Unicode
reindex cases. Retire the prototype’s room filtering by `q`, 1,024-byte
cap, rejection of blank submissions and old template byte comparisons.
The [Rails probe](../../examples/campfire/testdata/grail_room_routes_test.rb)
matched the standalone card to live delivery and history. Dropping boosts
only on the standalone page failed TestMessageCards.

Eleven required room, message, settings and reporting checks and 18
counterparts passed under race. Rails passed 45 focused cases with 261
assertions. TestDirectRoomOwner guards missing members. TestInvolvementRace
checks that two tabs hiding a room publish one refresh. Keep both alongside
the concurrent lookup and rollback checks. Preserve access checks before
304, edit frame selection, error attribution and indexing after edits.
Rails shares rendered cards. Retire the prototype’s viewer-specific validator
and room-scoped search expectations.

Seven required attachment checks and 12 counterparts passed under race.
Rails passed 41 tests with 224 assertions covering messages, attachments,
ranges and video. Keep exact byte ranges, original downloads when previews
fail, rollback of rejected uploads and room isolation. On replacement,
SQLite triggers in TestAttachmentPartReuse catch rewrites of identical
chunks while the file identity changes. Retire the PostgreSQL row version
check and prototype reference endpoint. Imported replies quote the escaped
filename and link to the source, as in Rails `accounts/imports/_quote`.

The media, emoji scalar and single-upload fixtures and ten counterparts
passed under race, including Chromium playback. [Rails](../../examples/campfire/testdata/grail_attachment_edit_test.rb)
displays the attachment alone and searches its caption until clearing it
switches search to the filename. Retire the prototype’s visible caption.
[Grail](../../examples/campfire/web/attachments_test.go) also checks deletion
removes the preview, original chunks and index row. Ruby 4.0.10 accepted
2,880 emoji scalars. Removing one failed TestEmojiScalars. Rejecting a file
exactly at the limit failed TestSingleFile.

The [Rails probe](../../examples/campfire/testdata/grail_room_routes_test.rb)
showed that adding and removing boosts refreshes direct room recency
without changing unread status. TestSidebarOrder failed until both writes
used the message change helper. [TestBoostTransaction](../../examples/campfire/chat/boosts_test.go)
checks rollback and one ordered event per boost. Retire the prototype’s
single combined replacement. The Rails comparison ran 32 cases and 291 assertions.

Five message fixtures and 13 counterparts passed under race. Rails ran
44 cases and 356 assertions. Both apps ignore submitted creator and import
flags. A live Rails probe skipped the other post at an equal timestamp in
both directions. Grail keeps the ID tie-breaker and uses Cable visits for
read state in place of the prototype’s last-ID endpoint.
[TestMessageWriteDuringRemoval](../../examples/campfire/chat/reachability_test.go)
checks post and edit after membership deletion commits or rolls back.
Bypassing the membership lookup failed both commit cases.

Two delivery fixtures and eight counterparts passed under race, including
two Chromium workflows. Rails ran 28 cases with 228 assertions. Its update
accepts a replacement client ID. Changing the ID on edit left the original
post marked failed after reconnect in [Grail](../../examples/campfire/web/testdata/delivery.mjs).
Keep the original ID. The composer generates at most 43 ASCII bytes.
TestClientMessageIDs checks the 128-byte input limit, duplicate IDs and
independent defaults. Retire the prototype’s 255-byte boundary.

Three inline and timeline fixtures and nine counterparts passed under
race. Rails ran 16 cases with 62 assertions. TestMovedMention follows
membership after a room change. TestRoomMentions checks stale edits and
search privacy. SQLite serializes writes and rejects unavailable references
(D107). Retire the prototype’s emoji row lock and replacement on write.
TestRoomQueries holds at seven statements for one to 81 cards and eight
after deleting the anchor.

Nine rendering and error fixtures and 19 counterparts passed under race,
including Chromium moderation. Rails ran 89 cases with 538 assertions.
[Edit access](../../examples/campfire/testdata/grail_room_routes_test.rb) checks
authentication before ID lookup and rejects a message in another room.
Keep the failed rollback check in TestMessageEditRollback. Retire the
prototype’s missing association checks because cards use projected posts.
TestRoomQueries checks the populated card and query count. Replacing the
argument-count diagnostic with a generic error failed TestPartialHelperDiagnostics.

Sixteen stream fixtures and their counterparts passed under race with
Chromium. Rails ran 31 channel cases with 53 assertions. Keep mid-render
revocation in Action Cable. Retire the prototype’s triggers for arbitrary
SQL edits. Rails and SQLite publish through application writes.
[TestRemoteCheckBeforeWelcome](../../actioncable/remote_test.go) received welcome
before D133. TestAlertRetry now maps to unread delivery. Ignoring the
sidebar batch error failed [TestMessageCreation](../../examples/campfire/chat/creation_test.go).
The flash checks still run separately.

Rails passed 57 message model, controller and cache cases (340 assertions).
All 40 mapped tests passed under race. [TestMessageRemovalStream](../../examples/campfire/web/messages_test.go)
checks the author and administrator each receive exactly the removal sent
to the room. Dropping only the HTTP body failed both cases.

The 15 worker, recovery and persistence fixtures and their counterparts
passed under race. Rails room counts and user mail ran 19 cases with 98
assertions. Keep trigger repair in Campfire (D118) and verification link
creation at delivery. The prototype’s recurring cleanup and blocked claims
belong to job tests. Stockroom exercises native constraint attribution.
The generated [photo tests](../../recordgen/testdata/association_test.go)
cover table copies and independent original byte slices.

[Shared rate limits](../../cache/counter_test.go) admitted three of twelve
concurrent requests per store. Changing the comparison to reject
the third request failed on memory, SQLite, PostgreSQL and sharded stores.
Live Rails counter and Solid Cache expiry comparisons passed.

All 47 Once helper tests passed.
Both signup actions passed 12 race-enabled checks including two Chromium
flows. Rails ran 58 cases with 250 assertions. Permitting submitted email
on verified signup made TestVerifiedSignup fail on repeated addresses.

The 29 Once setup, signup and invitation cases passed. With verification
enabled, Grail reads the invite, branding and policy in one statement
(previously three) and rechecks code and policy together at write time.
A verified signup excludes the email field even if the client repeats it.
All 32 Once session controller cases passed. Grail injects a failed session
insert during reset and transfer, checks the reported route for secrets
and retries the reset with the original link. Both generated shops exercise
the same session cookie as Campfire.
The 44 Once bot controller tests and the JSON fragment case passed.
Grail checks edits without timestamp changes, changing origins and key
rotation on repeated reads. It still rebuilds the JSON on each request.
Grail links URLs and email addresses only on display. A SQLite post
checks the original source in storage and in the editor. A direct SQL
edit without a timestamp change replaces the cached link and changes the
page ETag. Allowing signed slots into the cache in an overlay failed
`TestPresentationReuse`. On an M5 Pro, `BenchmarkPresentation` measured
3.9 µs for the linking pass and 37 ns on a hit. Parsing, permission
checks and emoji resolution still run before that pass.

Once passed 31 tests for fragments, message caching and complete responses.
Grail shares ordered message cards across readers after membership checks.
An ID-only key in a Go overlay returned a false 304 after a body edit
and kept the old booster name. Forty mixed-media messages took two
reads including boosts. Both generated shops rendered repeated cards in
order. Whole-response caching and bot JSON reuse remain open.

### Campfire script policy and upload responses

All 11 upstream script policy and five upload guard tests passed.
TestUploadTypes checks GET and HEAD for the 17 script declarations and
five media and document types. Campfire serves originals as downloads,
rejects multiple ranges and uses multipart forms. TestDirectPhoto checks
the JSON reservation response in SQLite Inventory.
Chromium loaded the composer
and worker and blocked inline and attachment scripts. Removing the page policy in an overlay failed
`TestPagePolicy` on sign-in.

### Campfire boot and operator recovery

Once passed six boot tests on macOS. All seven passed on Linux
(69 assertions) using the pinned boot script and test file with a
standalone Ruby 3.4.13 Minitest harness supplying Rails.root and the
test DSL. The [Linux probe](../../examples/campfire/README.md#check-container-shutdown)
confirmed orphan adoption, reaping and clean shutdown with Docker's
`--init`. Omitting it left the orphan unreaped in the probe container.
[TestServerGroup](../../cmd/grail/server_test.go) checks
both child process groups before sending signals. Removing group
isolation in an overlay failed the terminal case. Campfire served
`/up.json` with all four SQLite processes registered and none left
after Ctrl-C. Both generated shops rejected a worker without an outbox.

TestAdminReset runs the console entry point with a 72-byte password
on stdin and compares stdout with Once's exact success line.
Aborting push deletion restored the password and sessions. Removing the
digest comparison in an overlay failed `TestSessionCredentialFence`.

Once passed 53 channel assertions. Grail
checked silent session loss on PostgreSQL and SQLite and direct-message
isolation on SQLite. Bypassing the minute interval with a Go overlay failed
`TestSessionCheckInterval` on the first heartbeat. Serving originals as JavaScript in an overlay
failed `TestUploadTypes` on the first GET. Removing a case in memory
failed the comparison. All 16 mapped Grail tests passed in Chromium.
The inventory itself runs no tests. A mapping can cover only part of a case.
The TSV SHA256 is `7d1addcfd45ac46594daca765c20602e27c9d6d26615906daac8d5f4e7a1f314`.

Six Once cases passed 51 assertions for Trix edits, browser isolation
and push resync. Chromium retained a signed mention alongside a preview
after editing and reloading, isolated both storage areas and cookies,
and posted the browser subscription once after a real password change.
Only the initial 503 is intercepted. Chromium reads the device ID
through the subscription list before and after rotation. The same
endpoint resolving to a link-local address gets 422. A simulated
PushManager and per-application DNS keep the test off provider networks.

[Optimistic sends](../../examples/campfire/web/testdata/delivery.mjs) hold a
POST before delivery and reuse its client ID from another account.
Dropping the creator check in a Go overlay lost one of two pending
posts. The browser checks replacement metacharacters, ordered delivery,
late acknowledgement and recovery of a formatted draft after a 503.
Five upstream sending and ID collision cases passed (61 assertions).
The existing header query now supplies the viewer name. The queue is
tab-local and times out a request after ten seconds. Delivery after a
timeout remains ambiguous. No automatic retry or exactly-once guarantee.
Three more upstream cases passed (23 assertions) for ordering, room
deletion and expired sessions. Chromium forces sidebar removal before
the POST reaches the server. Removing the navigation guard lost the
failed message. Grail gives deletion and revoked membership the same
notice because the membership check cannot distinguish them.

Rails scaffolds and Once’s bot controller load records in a before action.
[WithID](../../web/resource_filter_test.go) passes a positive path ID to a
method after filters. A query override failed both the malformed-ID
matrix and the protected action test. The domain still owns access and
transactional reads. No SQL changed.

The follow-up bot change shares one template between new and edit.
Once passed eight bot and key tests with 39 assertions. Campfire passed
administration, partial edits and Chromium under the race detector.
Binding Update to Create made the zero-ID test redirect instead of
returning 404. A member without admin access still gets 403 first.

Against `b7e195b9`, the initial binding change in `e1b4ed55` removed
11 lines across Campfire and Stockroom.
Web adds six production lines and replaces a method and controller field
with one function. A generated Product controller with one name field
went from 108 lines and 3,086 bytes to 102 and 2,970. On Go 1.27.3
darwin/arm64 with GOMAXPROCS=3, the Campfire web archive grew 609,716
bytes (0.3%) and the binary grew 1,696 bytes. BenchmarkRouteFilter
still used 600 bytes in 12 allocations on success and 1,323 in 18
allocations on failure. Build time remains unmeasured.

Campfire's `RoomScoped` filter replaces five parent ID parses across
messages, attachments, mentions and involvement. Once loads membership
in its filter. Grail checks access in each domain operation so writes
see revocation. `TestInvolvement` checks login precedes ID parsing on
all four routes. Defaulting a malformed ID to a room the user had joined
returned 200 instead of 404.

[Room preferences](../../examples/campfire/web/involvements_test.go) cover the
20 shared and direct transitions, repeated writes, competing tabs,
revocation and rollback on a failed broadcast. Broadcasting every shared
change failed mentions → everything. Chromium hid and restored the
sidebar link without replacing the timeline. Once’s involvement, mention
and push suites passed 111 assertions in 19 cases.
[Two Chromium tabs](../../examples/campfire/web/testdata/memberships.mjs) exposed
a stale room bell after a profile change. With push disabled, opening
the room now needs zero bell requests. A change in either tab refreshes
only the matching control in the other and preserves unsaved profile text.
Live push provider delivery remains open.

[Presence](../../examples/campfire/chat/presence_test.go) checks 96 unread
transitions across room types, notification modes, senders, prior state
and the microseconds around expiry. Expiring at equality broke the
boundary cases. [Chromium](../../examples/campfire/web/testdata/presence.mjs)
checks hidden startup, reconnects, overlapping tabs and sidebar updates. The
[Once badge probe](../../examples/campfire/testdata/grail_badge_test.rb) passed
nine assertions. Grail initially left the badge untouched on load.
Both apps now count unread rooms and clear the badge on the last
read. Chromium also checks the mobile menu dot and accessible name.
Both 390 px captures show the dot on the menu.
These tests intercept the badge API. OS icon display remains unverified.

The room header now groups the logo, title, settings and bell like
Once. Tests caught the missing logo and detached controls before the
change. The header query reads the logo version without fetching image
bytes. Chromium checks long names and custom logos at 320, 390 and
1280 px. A live Once system test used its moon fixture at the same widths.

Once used the escaped room name or the other participant's name as the
tab title in live Chromium. TestRoomPublication caught a fixed title and
still counts six calls including the room header. TestBrowserCampfire
caught a duplicate heading during navigation and checks a rename in a
second tab. TestBrowserPresence checks the full direct chat title.
PostgreSQL's TestDocumentHead compares two template engines. SQLite's
required counterpart compares the room metadata with the rendered account
layout before and after reload. The [shared head](../../examples/campfire/web/views/shared/_head.html.grail)
yields once for page styles before Turbo tracks assets and the session.
Session tracking uses a digest
and forms carry their own CSRF tokens.

Once passed 33 model/channel cases and six sidebar cases. The presence,
unread room and notification suites passed 65 assertions across 11
system tests with no skips. TestSidebarOrder checks direct recency through repeat
posts, edits and deletes. Chromium checks the live order and reload.
Rails sends unread events to connected members too. Without that refresh,
[TestBrowserPresence](../../examples/campfire/web/testdata/presence.mjs) left a
self conversation below an older direct. Both open tabs now see each
conversation move to the top without an unread badge. Shared posts still
take 11 database calls for one or 1,025 recipients. The remaining channel
and room suites passed 40 Rails cases (84 assertions) and 23 distinct Go
tests under race, including the 96 unread and 504 membership combinations.

After a hidden reconnect, returning within five seconds keeps the visit
active. TestBrowserPresence saw the 50-second refresh and subsequent
absence. Removing the visibility guard sent a duplicate `present` that
failed the frame check even though SQLite still counted one visit.
The tab uses an extended Cable timeout while its clock advances.

Once’s `unread_rooms_test.rb` orders notices by read time. Grail
refetches the authorized sidebar. TestBrowserPresence waits for the first
badge update and holds an unread response until another tab clears the
badge. Removing the revision check restored the dot. With a controlled
clock, TestUnreadAfterReadInSameSecond reads at 100 ms and posts at
300 ms. Truncating the read event to seconds failed the test.

The [31 channel cases](../../examples/campfire/testdata/channel-cases.txt) and
Once’s unread and notification system suites passed 38 tests with 103
assertions. All 14 mapped Grail tests passed under race, including
the [browser replay after removal](#room-delivery-and-reconnects).
TestPrivateRoomStreams rejects presence for a user who never joined.
TestPresenceIdentity closes one tab before revocation and one after.
Skipping Leave in an overlay left two visits after the first close.
In Chromium, 20 invalidations start two concurrent sidebar reads and
one follow-up. When the second read finished first, it briefly published
an obsolete sidebar. Advancing the revision when the notice arrives
keeps both stale responses off screen. Checking the revision only after
redirect handling reloaded the room and lost the notification stub.
Nine PostgreSQL stream and session tests and seven SQLite delivery,
restart and presence tests passed under race. PostgreSQL renders a
retained reference on delivery. SQLite shares the published HTML and
rechecks the recipient’s access. These runs establish separate contracts.

Once’s `closing_notifications_test.rb` and Grail’s Chromium test supply
a simulated notification list. Opening a room here or on another device
closes only older notifications for that room, even after a reconnect
with no badge. TestRoomRead rejects the broadcast and checks that the
read rolls back. These checks do not exercise push delivery.

[Subscription registration](../../examples/campfire/accounts/push_test.go) checks
concurrent tabs, revocation during DNS, password rotation and deactivation.
Moving the session check before DNS let a signed-out request succeed and
failed TestPushRegistration. Once passed 147 assertions in 45 subscription
and session cases. [Chromium](../../examples/campfire/web/testdata/push.mjs) stubs
the browser subscription and registration response, then submits a real
logout. Synchronous resubmission after an immediately resolved unsubscribe
lost that request. [HTTP tests](../../examples/campfire/web/push_test.go) cover device fields,
account scoping and deletion. Signing out during DNS returns 401 on both
insert and refresh. Returning 422 or retaining two expired devices in a
mixed delivery failed the respective tests. Once passed 62 push and bot
cases with 195 assertions. Grail passed 28 targeted tests under race. At 1280 and 375 pixels, Chromium checks
keyboard focus and long endpoints. The Once and Grail panels show the
saved browser and version. Grail labels Macintosh as macOS to match
installation help. TestWelcome checks return links after access changes.
[Moderation](../../examples/campfire/web/moderation_test.go) preserves subscriptions
through ban and unban. Once passed 64 assertions across 15 room push and
ban cases.

[Offline delivery](../../examples/campfire/chat/notifications_test.go) exercises
the SQLite worker with a capture callback. Removing the ban check in
an overlay delivered two unwanted notifications. Removing the renewal
check deleted a resynced device. Both regressions failed as expected.
[Web Push](../../webpush/request_test.go) matches RFC 8291 Appendix A and
verifies ES256 signatures. A [local TLS service](../../webpush/send_test.go)
received six requests over two connections across two approved addresses.
Two ten-device batches to one host opened 10 connections, down from 18
with Go's default per-host idle limit. At the same 150 idle slots, the
sender retains 15 address pools instead of 30. A different hostname at
the same IP failed TLS before delivery. Dropping replies after reading
the POST on fresh and reused connections produced no duplicates. An
overlay adding an idempotency key caused four requests for three sends
and failed the check. Once's `test/lib/web_push/connections_test.rb`
passed 51 assertions in 14 cases.
[Chromium](../../examples/campfire/cmd/worker/testdata/delivery.mjs) generates its own
P-256 key pair and decrypts the worker’s encrypted test and room payloads
with Web Crypto. A synthetic PushEvent reaches the installed service worker.
Opening the room in another browser clears its unread dot and removes only
that room’s notification from getNotifications. DNS, provider transport
and the app badge method are simulated. Live vendor delivery and OS badge
display remain outside this check.

[Bell and worker](../../examples/campfire/web/testdata/bell.mjs) use an installed
Chromium service worker. Stubbed PushManager and HTTP responses cover
missing push service, Brave guidance, denied permission, refused new
subscriptions versus background resync, and loading the preference frame.
Synthetic push and click events check notification contents, badge count,
focused navigation, opening a window and rejecting another origin.
Once’s permission and resync system suites passed 25 assertions in four cases.

[Typing](../../examples/campfire/web/testdata/delivery.mjs) follows Once’s Lexxy
change event, one-second throttle and five-second expiry. The upstream
send-to-stop case passed eight assertions. Two Chromium contexts check
literal names and stop before expiry. Removing membership checks in an
overlay let a nonmember subscribe and failed TestTypingIdentity.
The same test revokes a member between publication and delivery.

The table paste and two Trix editing cases passed 32 assertions in
Once. Grail’s Chromium test reloads the saved table, lists, link,
heading, quote, code lines and mention. Without the Lexxy content
class, table borders computed as separate. The stored Trix fixture
uses a Grail-signed user reference. TestArchivedPreviews edits archived
Open Graph cards. The framework comparison uses matching verifier
settings. Migrating an existing Campfire installation's signing keys
and record IDs remains unverified.

Once passed [47 helper cases](../../examples/campfire/testdata/helper-cases.txt)
with 192 assertions. All 25 mapped tests passed under race. Once keeps
Lexxy's table wrapper class. Grail strips incoming classes. At 375px
Chromium could reach column 16 after reload only once the enclosing
figure allowed horizontal scrolling.

Once passed 17 reconnect, presence and channel tests (48 assertions).
The [membership](../../examples/campfire/chat/presence_test.go) and
[presence channel](../../examples/campfire/web/messages_test.go) comparison
passed 22 Rails cases (44 assertions) and nine Grail tests under race.
Extending presence to 61 seconds failed the unread check one microsecond
after expiry. Routing refresh to present cleared an unread post and
failed the channel test.

TestBrowserDelivery reproduced a tab waking just before a terminal
disconnect. Action Cable’s queued 200 ms visibility check restarted the
stopped monitor. [Room and import pages](../../examples/campfire/web/assets/connection.js)
check retry permission when the timer fires. Chromium also checks early
recovery, duplicate disconnects and the five-second offline grace period.

[Custom emoji](../../examples/campfire/web/emoji_test.go) covers permissions,
normalization, file bounds, GIF bytes, duplicate forms and concurrent
inserts. Changing the unique conflict to an overwrite gave four winners
instead of one. Chromium caught a lost preview after Turbo replaced the
form. It now checks a second submission, duplicate-name recovery and
removal. The catalog and deletion share the creator-or-admin rule from
Rails Campfire’s User#can_administer?. Removing the admin branch failed
TestEmojiCatalog after the creator left. The Rails model, controller,
autocomplete, helper and browser suites passed 140 assertions in 30 cases.
The live Once model and Grail in Chromium returned
the same two-frame WebP unchanged. Before [frame validation](../../storage/webp.go),
Go read its dimensions but rejected the image. [Storage tests](../../storage/file_test.go)
cover truncation, corrupt later frames, alpha and the frame limit.

[Signed emoji](../../examples/campfire/chat/mentions_test.go) shares one lookup
with mentions per page. Swapping the emoji verifier for the user verifier
accepted a forged type and failed the test. Deletion followed by name
reuse leaves a missing attachment. The [gallery](../../examples/sqlite/gallery_test.go)
also checks that missing references become plain text in the editor.
Once’s composer system test passed eight assertions. [Chromium](../../examples/campfire/web/testdata/composer.mjs)
checks prefix order, Tab selection, accessible image text, posting,
reloading and editing. Without Once’s hidden shortcode Lexxy used the MIME
type as the image description. A live Once reply to “Time to :campfire:”
kept only “Time to” in the editor and stored blockquote. Grail copies
the visible shortcode into the quote so a reply to an emoji-only message
keeps its meaning. The browser checks image revalidation (304 then 404)
and reconnect after deletion. The original signed slot shows ☒ and the
quote shows the literal name.

[Literal shortcodes](../../examples/campfire/chat/shortcodes_test.go) follow the
current name on reload. Both ports use [ReplaceText](../../richtext/replace.go)
to keep attributes and code intact. Allowing replacement inside code
failed both the framework and SQLite regressions. The display fuzzer now
checks that decoding and re-escaping text preserves sanitized markup.
Once’s helper and room controller passed 21 assertions in seven tests.
The SQLite port generates the emoji ranges from Once’s String#all_emoji?
on Ruby 4.0.10. Chromium clicks a suggestion and compares the resulting
image height to an inline emoji. [Boost writes](../../examples/campfire/chat/boosts_test.go) check revoked access,
owner-only deletion and rollback on failed append and removal broadcasts.
[Room cleanup](../../examples/campfire/chat/destroy_room_test.go) checks the boost
count after each interrupted delete and retry. [ScanRow](../../examples/sqlite/scan_row_test.go)
covers the pool and the managed savepoint whose QueryRowContext methods
return different types. The shared read removes manual cursor handling
from message detail lookup.

### Bound renderers

[Renderer tests](../../web/views_test.go) cover concurrent reuse through reload,
escaping and failure after partial output. Adding a viewer ID to the helper
failed compilation at all four bindings. Campfire rolled back deletion on
a missing template. Chromium exercised bots, delivery, editing, boosts
and Inventory locations. The locations differential passed with PostgreSQL.

Against `524081a5` on Go 1.27.5 arm64, three interleaved Campfire web
rebuilds under load took 7.66–8.47s before and 7.76–9.04s after.
Combined archives for internal/view, web, Campfire web and Inventory
fell from 303.83 to 302.42 MB. Two 5,000-iteration runs per case kept
the small card at 440 B and 12 allocations, the 1 KiB card at 2,736–2,737 B
and 13 allocations. Failure allocations remain unmeasured.

### Campfire message actions

Once’s menu, boost and offline removal suites passed 10 tests with
80 assertions. Its file
menu at 390 and 1280 CSS pixels used eight reactions and New boost in
three columns, then download, share and copy. Grail keeps visible labels.
Comparing viewer screenshots at both widths exposed white text on white
buttons. At 320px a failed share also overlapped Close. TestBrowserMessageFiles
caught both and checks that closing the menu aborts a download and clears
a pending retry. Rails Campfire passed 15 menu, upload and sharing tests
(85 assertions). Both browsers used a simulated share sheet.
[Holding a download open](../../examples/campfire/testdata/grail_share_test.rb)
kept Share at 42px in Rails. Campfire grew to 150px. Chromium, Firefox
and WebKit now check fixed bounds at 50%, on failure and on retry, plus
a visible progress label with reduced motion. Native phone sharing remains open.
Following Rails Campfire’s `web_share_controller.js`, a second refusal
shows failure and cancellation restores Share. Chromium caught an
unlimited retry mutation and verified a fresh download after cancellation.
The old Quick boost control
failed the first Message options click. Chromium checks lazy creation,
reopening, dismissal, clipboard contents, editing permissions and file
bytes delivered to a simulated share sheet. TestBrowserComposer caught
a late clipboard write changing a reopened menu to “Copied”. It also
checks that clipboard denial offers the same permalink for manual copy
and that a late rejection cannot open a prompt in the new menu.
Like Rails Campfire's CopyToClipboardController, [copyButton](../../examples/campfire/web/assets/copy.js)
also handles invitations, sign-in links and bot commands. TestBrowserTransfers
reproduced an older success overwriting “Copy selection” after a second
attempt failed. Only the latest click now controls feedback.
Search and standalone pages expose no options button.

Rails passed 31 message, menu and attachment cases (248 assertions).
Chromium resolved a relative link through `copyButton` with both default
ports and explicit ports 38683 and 8443. Hardcoding the sender’s origin
broke TestMessageDelivery and TestMessageFiles. Both compare HTTP with
the retained event. Chromium, Firefox and WebKit captured the file menu’s
clipboard argument before and after reload.

A live Chrome check could close
the last message’s menu with the same button at 320×568, 667×320 and
1280×844. Once clipped the top 15px in landscape. TestBrowserSearch caught
Grail covering the button in landscape and clipping the menu in portrait.
CSS now tries both sides if the full menu cannot fit above or below.

Once’s single-line posts measured 69px on mobile and 66px on desktop.
TestBrowserSearch caught a 92px post with a separate row for actions.
It checks menu placement, keyboard access, local day headings after
deletion and navigation without JavaScript. A native popover holds
Grail’s standalone message link and the edit shortcut. The room supplies
one menu template. Cards, attachments and forms share a message path
through web.Paths.Nested. The denser timeline needs twelve later posts
in TestBrowserCatchUp to exercise edits below the viewport.

[Boost frames](../../examples/campfire/web/boosts_test.go) cover forged authors,
CSRF, hidden messages, redirects and removal. Chromium checks selection,
Escape, quick reactions and append and removal in a second session.
Only the author can reveal deletion. Enter focuses the button, clicking
again collapses it and deleting from a standalone page updates the room.
The Once controller and two picker system tests passed 102 assertions.
All four Once boosting system tests passed 37 assertions. At 390px
Chromium preserved draft text and selection across remote edits, reactions
and removals and focused deletion on tap. Resetting the form on replace
lost both text and selection and failed the browser check. Typing in
the frame insertion microtask reproduced a lost emoji lookup with
`turbo:frame-load`. Binding on first focus passed both repeated runs.
Disconnecting the mobile reader during an edit and a quick reaction
lost the boost form. [Reconnect](../../examples/campfire/web/testdata/boosts.mjs)
now checks the missed edit and reaction alongside the draft and selection.
With touch emulation, the [Rails composer probe](../../examples/campfire/testdata/grail_composer_test.rb)
typed `:wri` into the temporary field. The loaded field was empty.
Grail kept the text but moved selection 1–3 to 4–4 and missed the emoji
lookup. TestBrowserComposer holds back both boost forms, checks the
selection and completion, retries an aborted request and submits the draft.
With Chromium composing `に` as the form arrived, choosing `日` produced
`日` in Rails and `に日` in Grail. Deferring Turbo replacement until
composition ends or the field loses focus preserved the chosen character.
Shrinking the viewport from 390 × 844 to 390 × 430 left a focused field
at y=574 or hid the last 13px of an open list behind the composer.
TestBrowserBoostPrompt checks placement across resize. Real phone
keyboards remain unverified.

The [Rails browser probe](../../examples/campfire/testdata/grail_scroll_test.rb)
checked both ends of the boost suggestion list and placement below the
field. TestBrowserComposer caught Arrow Up wrapping to the last option.
[TestBrowserBoostPrompt](../../examples/campfire/web/testdata/boost-prompt.mjs)
checks both edges and Escape in isolation.
In a 390 × 430 Chromium viewport with the field at y=30, the old menu
started at y=−34. It now starts at y=51 and flips above the field near
the composer. The focused test, RoomPeople and Search passed with
`-race`. TestBrowserComposer exceeded the 30-second browser deadline
under load. Its three isolated SQLite scenarios passed in Chromium
with the same deadline per script. They retain all 88 assertions and
72 explicit waits. [Rich messages](../../examples/campfire/web/testdata/rich-messages.mjs)
also checks the signed user reference and Campfire content type in the
submitted fields after insertion, reload and recovery of a Trix mention.
Once passed the three mention, edit and reply cases in Chrome (25 assertions).

[Once](../../examples/campfire/testdata/grail_scroll_test.rb) resumed a desktop
draft at the end without a click (10 assertions). TestBrowserComposer
caught missing focus on return. Grail resumes a draft on a normal desktop
visit while preserving permalink position and leaving touch focus alone.
Once also focused an empty editor on entry. Grail keeps the first Tab
available for the skip link when there is no draft.

In [Rails Campfire](../../examples/campfire/testdata/grail_profile_navigation_test.rb),
Tab after the skip link reaches settings or search content. Grail panels
collect navigation before main, like Rails `content_for :nav`. Rooms and
search put navigation inside main, so their links target the message list
and results directly. TestBrowserComposer, TestBrowserAccountSettings and
TestBrowserSearch failed without the links. Search exercises ten recent
queries at 375, 639, 640 and 1280 pixels.
[Portraits](../../examples/campfire/web/portraits_test.go) cover signed links,
initials, bot fallback, PNG replacement and conditional reads. Omitting
the version change failed the second upload. Chromium decodes the live
portrait in a second session. The four Once avatar tests passed 12
assertions. On Once’s moon.jpg, black_hole.jpg and campfire.png fixtures,
dimensions matched at 512×512, 512×288 and 128×128. Once served 3,364,
9,452 and 2,076 bytes of WebP. Grail’s PNG sizes were 67,767, 213,546
and 22,347. [WebP](../../examples/campfire/internal/webp/thumbnail.go) produced 2,620, 9,590 and
1,804 bytes. ImageMagick PSNR against the fitted PNG was 44.1, 35.8 and
29.9 dB. The small icon loses edge detail. A white-background overlay
failed the [alpha regression](../../examples/campfire/internal/webp/thumbnail_test.go). Chromium
decoded a profile upload and checked its MIME type. A fresh SQLite shop
served a 40×50 preview from an 80×100 PNG through public imports.
Both ports use a per-room stream. Grail commits the event with its boost.
[Permalinks](../../examples/campfire/chat/history_test.go) read the anchor and
boosts in two queries on one WAL snapshot. Bypassing sqlite.Snapshot
lost both boosts during a concurrent deletion and exposed a later rename
in [Inventory](../../examples/sqlite/snapshot_test.go). [Ban cleanup](../../examples/campfire/web/moderation_test.go)
rolls back boost deletions on broadcast failure and preserves the banned
user’s reactions on other people’s messages across retries.

[Logo tests](../../examples/campfire/web/logos_test.go) check public PNGs, 304s
without cookies, administrator writes and preservation on bad uploads,
including Once’s 16,000-pixel-square fixture. Seven Once tests passed 27
assertions. Chromium checks upload and deletion against the browser cache.
Forcing the large variant on small requests failed the size assertion.
Once falls back to stock for an untransformable attachment. Grail rejects
unsupported images before storing either preview.

[Multipart requests](../../web/webtest/README.md) replace three handwritten
request builders in Campfire and SQLite Inventory. The same tests still
send files under scalar names. Session tests preserve repeated values
and file order.

[Account settings](../../examples/campfire/web/verification_test.go) checks rename
validation and the resulting verification subject. Chromium saves a name
from a stale tab after enabling verification in another. Stockroom’s
PostgreSQL patch test and Campfire’s SQLite forms share the same parsed
body selection. [Multipart tests](../../web/upload_test.go) compare both web
entry points with the lower-level selection. Dropping multipart file
information in an overlay accepted a colliding name and failed the test.

[Account membership](../../examples/campfire/web/moderation_test.go) checks role
changes, rollback on losing the last administrator, session revocation,
direct history and reuse of a removed member’s email. The Rails account
and membership controllers passed 13 tests with 65 assertions. Grail
rejects unknown roles and protects the last administrator. The
[directory](../../examples/campfire/web/views/account/people/_directory.html.grail)
checks loaded lists with `len` for the divider and headings. Chromium
checks one administrator and 1,001 distinct members across three lazy
frames. The same HTML supports ordinary links without JavaScript.
Counting administrators toward the 500-member limit in a Go overlay made
the first page lose one member and failed TestPeopleVisibility.

[Moderation](../../examples/campfire/web/moderation_test.go) covers address scope,
session revocation, 502 directory entries and rollback on enqueue or
broadcast failure. The Once models, controllers and disconnected-reader
cases passed 87 assertions across 18 tests. Chromium checks live and
reconnected readers. Grail denies self-bans and deletes up to 50 posts
per transaction through the last message ID at ban time.

The [delayed cleanup probe](../../examples/campfire/testdata/grail_moderation_test.rb)
signed the member back in after unbanning and posted before the worker
ran. Once deleted both posts because the job loads the user’s messages
at execution time. TestBrowserModeration checks that Grail preserves the
new post for both readers and after reload. Removing the cutoff in a Go
overlay failed that check.

[TestModerationRecovery](../../examples/campfire/web/moderation_recovery_test.go)
exits a worker during continuation enqueue and again just after commit.
After lease expiry and restart, each of 51 posts across two rooms had
one removal in its room log. Substituting Poll for PollTx committed
50 premature deletions and left two jobs at the first exit.

The Once moderation suite checks five member requests with invalid targets
or missing fields. TestAccountMembers caught a 404 on a malformed ban
target. Controller
filters now return 403 before ID and form validation. The domain still
checks administrator rights inside the write transaction.

[Layout-free pages](../../web/views_test.go) follow Action View’s
`layout: false` for the Once autocomplete response. One optional
`WithoutLayout` method adds seven framework lines. The [emoji picker](../../examples/campfire/web/controllers/autocomplete/custom_emojis_controller.go) uses it directly.
Once’s user picker negotiates HTML and JSON on one route. Grail now
does the same with Controller.Negotiate and a layout-free view. Invalid
query encoding fails before the directory lookup, since URL.Query
silently drops malformed room IDs. A live Once probe with 21 matches
returned 20 and one, a JSON total on both pages and a next link only
on the first. HTML skips counting past the page. Grail rejects invalid
page numbers like its people index. Once falls back to page one.

A fresh SQLite
shop opted its product index out while New retained the layout and CRUD
passed. No generator or SQL changes. Against b493397, two interleaved
500-request runs per build on Go 1.27.5 darwin/arm64 measured 289
allocations per match (23.1–23.3 KB) and 149 per denial (14.8–15.0 KB)
in both versions including the client. The binary grew from 47,075,890
to 47,136,450 bytes. Build time remains unmeasured. The HTTP regression
also checks an identity signed before a server restart and access after
membership removal.

[Room mentions](../../examples/campfire/chat/mentions_test.go) check forged,
cross-room and revoked references, Unicode matching and renames.
Removing the room predicate in an overlay allowed a cross-room write.
Seven upstream autocomplete and composer tests passed (35 assertions).
The Grail browser selects, saves, reloads, edits and quotes a name
containing literal HTML. A textarea needs the HTML source as a string
to preserve entities. [EditorWith](../../richtext/editor_test.go) replaces
client-side DOM reconstruction and handles a second app’s
[Trix gallery](../../examples/sqlite/gallery_test.go). Campfire owns the
mention type, signing key and room policy. Plain pages avoid both
queries. Pages with references read the key once and resolve active
members in one query. The picker scans sorted names until 20 match.
Large-room cost and allocations are unmeasured.

[Inline attachments](../../richtext/document_test.go) take their context from
the repaired tree. Chromium covered quoted files and link previews.
Before the fix a repeated file showed a thumbnail outside its quote
and a card inside a link emitted a second anchor. TestHistoryPreviews
checks 40 inline images and videos with and without prepared previews
in two reads. Disabling quote detection failed TestInlineContext.
The Once messages and rich text helpers passed 22 tests with 97 assertions.
The [Inventory gallery test](../../examples/sqlite/gallery_test.go) renders
one Trix photo inside and outside a link.

[Quoted replies](../../examples/campfire/web/testdata/composer.mjs) retain emphasis,
author and permalink. Without Campfire’s Lexxy citation node, sending
dropped the cite. Once's two reply tests and room draft test passed
31 assertions. Grail confirms before replacing a draft and quotes
mentions as literal text. Rails Campfire’s MessageMenuTest excludes Reply
on file posts. After removal, [Rails keeps Download until reload](../../examples/campfire/testdata/grail_attachment_test.rb).
[Grail’s second reader](../../examples/campfire/web/testdata/file-changes.mjs)
can immediately quote the caption. Reattaching the file restores Download
and hides Reply. The original code left the stale menu open.

[Composer](../../examples/campfire/web/testdata/composer.mjs) and
[delivery](../../examples/campfire/web/testdata/delivery.mjs) cover per-account
and per-room drafts, denied storage, touch and desktop Enter, formatted
edits, failed sends and a late acknowledgement. An overlay clearing the
editor unconditionally lost “Next draft”. Four upstream composer tests
passed in Chrome (32 assertions). Screenshots at 390 and 1280 px showed
the bottom composer and sidebar layout. Search, media controls and
message styling still differ. Lexxy adds 675,313 JS bytes before
compression. Both forms use the same named input and server validation.
Keyboard shortcuts and draft lifetime belong to Campfire. No new Go
API or database query was needed.

[Inline editing](../../examples/campfire/web/testdata/missed.mjs) exercises cancel,
invalid input, keyboard save and confirmed administrator deletion. All
four upstream `catching_up_test.rb` cases passed in Chrome (30 assertions).
Paging forward from a permalink left its old anchor active. Reconnecting
with a draft open then missed the latest page. TestBrowserMissedMessages
checks all 85 arrivals in order, focus, selection and scroll after that
sequence and two drafts after another 220. Refreshing only the first
draft’s page lost the second editor. A separate disconnect checks that
deleting a neighboring post preserves the reader’s scroll position.
Five more upstream system tests (41 assertions) covered Arrow Up, editing,
deletion and two offline removals. The Once composer probe also opened
the last edit from the page. Grail scopes the shortcut to the page and
composer so other controls keep their arrow keys. The previous handler
opened an edit on Shift+Up in TestBrowserComposer.
TestBrowserModeration replays ban cleanup while a reader is disconnected.
Go overlays discarding the editor or skipping the second window each lost
the textarea.

A [delayed Cancel](../../examples/campfire/testdata/grail_composer_test.rb)
restored an older message in both applications after a live edit reached
the open editor. [Two readers](../../examples/campfire/web/testdata/concurrent-edits.mjs)
now check that the moderator keeps the draft until Cancel returns. Grail
compares the frame and Cable markup before local formatting. Chromium,
Firefox and WebKit each made one extra read for the conflict and none for
the author's matching save. The room owns this check because it knows
which presentation a frame temporarily removes and which stream updates it.

The room query also returns the viewer’s role. Shared articles carry the
author ID and no viewer token. The bundled script grew from 14,813 to
105,543 bytes before stripping the source map reference. Compile and
allocation changes are unmeasured.

[Permalinks](../../examples/campfire/web/history_test.go) cover tied timestamps,
missing anchors and both ends of a room. All four Once catching-up
cases passed in Chrome (30 assertions). Separate Go overlays removing
`NOT INDEXED`, reducing the forward limit to 40 or appending across a
gap failed TestPermalinkPlan, TestMessageHistory and TestBrowserMissedMessages
respectively. The browser observes the socket frame before checking the DOM.

The [room probe](../../examples/campfire/testdata/grail_room_routes_test.rb)
rendered 81 messages around a permalink and the newest 40 after deletion.
[TestPermalinkWindow and TestRailsPermalink](../../examples/campfire/chat/permalink_test.go)
compare the author, message, boost and booster IDs with IDs running
backward in time. SQLite used two reads inside one transaction. Ordering
boosts by ID alone reversed the first pair and failed both the offline
check and the PostgreSQL Active Record comparison.

The [Rails scroll probe](../../examples/campfire/testdata/grail_scroll_test.rb)
confirmed that reconnecting after both viewport edges disappear keeps
surrounding posts. Opening a deleted link loads the latest page.
TestBrowserMissedMessages lost the reader's post over 220 messages back
with a single anchor and with a retry at the opposite edge. Chromium
checks the position within two pixels after one and two deletions.
SQLite selects the first surviving candidate in the room within the
existing range query. TestTimelineAccess checks the query budget.
Like Rails Campfire’s Message::Pagination, chat owns one page size.
The bot lookahead, permalink ranges, cursor limit and room script use it.
Advertising 41 for a 40-row page in an overlay lost the anchor and five
posts in TestBrowserMissedMessages. TestMessageHistory also exercises a
full list of 40 candidates with only the last one still present.

Rails Campfire refreshes messages in place. Its refresh and pagination
tests passed 195 assertions. TestBrowserMissedMessages deletes the next
page's cursor between reads. The original SQLite client reloaded the
document and restored the draft text from local storage. The test checks
that the same editor survives and the deleted post disappears.

TestMessageReachability replays five membership states on both engines.
SQLite follows Once by paging the room independently of search results.
Removing the room predicate from the cursor lookup returned a page for
another room's cursor in both browser and bot requests. TestHistoryCursorReads
checks indexed ranges in both directions. A populated plain-text page
dropped from three reads to two, including boosts or the bot room count.
The Once message, bot, room and pagination suites passed 71 tests.

[TestBrowserCatchUp](../../examples/campfire/web/testdata/catch-up.mjs) sends from
a permalink during a forward read and during the initial subscription
read. The original client dropped the confirmed post in the first case.
Waiting for history before treating Cable as subscribed failed the second.
Once resets to the last page before inserting a pending post. Grail's
outbox stays outside the timeline, so the client reads the last page
after confirmation, discards the older response and checks for open
drafts before moving. Each race added one GET. A subsequent send at
the live edge added none.

Once’s three dropped-connection cases passed 45 assertions in Chrome.
Its refresh controller uses timestamps and shown IDs. Campfire compares
the authorized window against the original body markup before browser
enhancements. Cable can replace the presentation separately, so each
direct child of the body frame keeps its own markup in a WeakMap.
TestBrowserCatchUp checks sends during an outage, a live arrival during
the history read and consecutive live and missed edits to one post.
[TestBrowserHistoryMerge](../../examples/campfire/web/testdata/history-merge.mjs)
checks 20,736 four-post histories in Chromium, Firefox and WebKit. Each
post starts absent, displayed, being edited or awaiting a boost. The
server omits it, returns it unchanged or edits it. Discarding a draft
on a remote edit failed state 10. Rails Campfire’s MessagePaginator
also preserves open editors. Its four catch-up tests passed 30 assertions.
TestBrowserMessageMedia caught the previous client discarding a freshly
transcoded player on reconnect. Chromium, Firefox and WebKit now retain
the player and the paused audio position. Once’s playable video suite
passed six tests covering conversion, broadcast and original retention.
After pausing an MP3 and pressing Home, Grail displayed the duration
while the slider announced zero. All three browsers now show and announce
`0:00`, matching a live Rails Campfire playback probe.

[OrderedRoutes](../../web/routes_test.go) removes Campfire’s verb list and
catch-all. Four GETs matched live Journey recognition. Reversing the
groups via Go overlay failed both TestOrderedRoutes and TestRoomPrecedence.
An external shop also selected nested product reviews before sale SKUs.
Ordering applies between groups only. ServeMux still owns specificity
within each group and supplies wildcard captures on dispatch.

Against ad54c54, the route file shrank by 26 lines for one new public
function and 42 framework lines. No SQL or generated code changed.
Go 1.27.5 arm64, two 100-request samples with the same SQLite harness,
showed one more allocation per room GET (419–421 to 420–422) and
unchanged setup allocations. The executable grew by 48 bytes.

### Room deletion in the SQLite Campfire port

The upstream room model, room controllers and welcome controller passed
51 tests with 235 assertions. [Room management](../../examples/campfire/web/shared_rooms_test.go)
checks the direct-only permission exception and the empty welcome page.
[Chromium](../../examples/campfire/web/testdata/room.mjs) cancels a deletion, accepts
it, then checks both the sender and a connected reader leave the room.

[Cleanup](../../examples/campfire/chat/destroy_room_test.go) injects failed enqueue
and second-message delete errors. With the writer released between deletes,
the retry has two messages left. Three temporary Go overlays broke the
tests as expected. Keeping the room open admitted later signups, treating
a shared room as direct removed a protected room, and batching the deletes
left all three messages after interruption. The retry also clears the matching
search entries, file metadata and file parts.

The domain owns room policy and per-message cleanup. SQLite now shares
PostgreSQL’s error-only TransactionFunc convention. Three callers across
the two SQLite apps drop dummy callback results. The helper delegates to
Transaction with an empty struct and adds no SQL or generated code.

### Public HTTP destinations

[Redirect and deadline tests](../../publichttp/transport_test.go) connect to
a local fixture through a recording dialer. The same name returns a
public address then loopback. Replacing the pinned IP with the hostname
in a Go overlay failed on the first dial. A generated SQLite shop used
the transport with a private DNS answer. No external server was contacted.

[Campfire previews](../../examples/campfire/opengraph/fetch_test.go) use fixture
responses and virtual time. The Once reference run covered Open Graph,
unfurling, content filters and attachment rendering (56 tests, 341
assertions). The separate Once browser case passed all seven assertions on
retry after timing out during sign-in.

[Chromium](../../examples/campfire/web/testdata/preview.mjs) intercepts the unfurl
response with a real signed fixture and serves a local image. It checks a
quoted image attribute, posting, reload, card width and reply text.
[SQLite](../../examples/campfire/chat/preview_test.go) rejects a changed token
and checks that a submitted caption cannot replace the signed title.
The generated shop used WithPlainText for a catalog photo caption.
These tests do not contact public sites or compare screenshots pixel by pixel.

Archived Trix fields, Trix figures and Lexxy HTML survive SQLite history
reads without changing the stored row. Chromium edits and reloads both
Action Text formats. A Go overlay enabling archive conversion in
`prepareBody` failed `TestArchivedPreviews` on the first unsigned post.
The generated shop imported a Trix catalog photo through the public API.

### Campfire navigation during delivery

[TestBrowserDelivery](../../examples/campfire/web/testdata/delivery.mjs) disconnects
Cable, withholds HTTP confirmation and changes rooms. Chromium lost
the interrupted submission before the fix. Now a committed post appears
once and an unsent post remains recoverable alongside a separate draft.
Once keeps pending messages in the page. Campfire adds tab-local recovery
on pagehide. It cannot guarantee recovery after a crash, denied storage
or a full quota. The check covers the visible history only.

When the POST committed but its reply was lost, reconnecting left an
already delivered draft ready to send again. TestBrowserDelivery reproduced
the same failure on a fresh room visit. Chromium checks untouched, replaced
and retyped drafts, plus a warning after revisiting a failed send.
With a 503 held while a second tab typed, reloading that tab showed the
failed post in place of its newer draft. The same two-window Rails probe
kept the new text. TestBrowserDelivery checks the recovered copy in the
sending tab and the newer saved draft after both tabs reload.
Switching rooms with two posts queued and dropping the first request
left only that post recoverable. The second reached the original room.
An overlay that compared only the final text erased the retyped
draft and failed the test. TestBrowserMessageFiles caught a size refusal clearing
an earlier upload warning. The Once sending and composer suites passed
23 cases with 198 assertions. Once reconciles pending elements without restoring text
into the composer. The Rails composer probe kept strikethrough on an
offline send. The previous Grail build lost it even before the response.
TestBrowserDelivery checks both states and tab-local previews. The
PostgreSQL fixture’s login-only draft lifetime and combined file/text
retry can retire. Rails keeps drafts by room across logins and sends
files separately. Grail also scopes drafts to the signed-in user.

Rails Campfire’s ComposerController starts text separately from its
file loop. [Holding the first upload](../../examples/campfire/testdata/grail_composer_test.rb)
let text through while the next file waited. Grail’s single queue
blocked the text. With separate queues, [Chromium](../../examples/campfire/web/testdata/files.mjs)
confirmed the post, recovered a failed follow-up draft and observed
the pasted and dropped files upload in filename order. TestBrowserDelivery
held both requests across room deletion and saw both fail. The Rails
upload and sharing suites passed 11 cases with 59 assertions.

Rails Campfire simulates a refused share. The [touch test](../../examples/campfire/web/testdata/touch-sharing.mjs)
waits for Chromium, Firefox and WebKit to expire the first tap. All three
shared join and sign-in links immediately and retried the picture on a
second tap with one download. Substituting an empty file on retry failed
the byte comparison. The native sheet still needs device verification.

Rails Campfire resets its layout-level share controller on close or file
change. Grail ties the viewer to the message so a live replacement also
cancels a pending download. TestBrowserMessageFiles held the request
across both close and replacement. Removing the disconnect cleanup left
only the replacement request running and failed the Chromium test.

Switching rooms during a two-file upload saved both files in the original
room in both apps. Rails Campfire showed the second filename in the new
room because the old composer found the new messages outlet. Grail keeps
progress with the submitting form. TestBrowserMessageFiles caught an
overlay that used the visible form’s destination for the queued file.

### Compressed assets

Rails' ActionDispatch::Static served the original Lexxy script for
absent and identity encodings and its .gz sibling for `br, gzip` and
`gzip;q=0`. Grail honors the explicit exclusion. TestAssetEncoding
checks logical and fingerprinted URLs, byte equality after decoding,
weights, ranges, HEAD, 304, 406 and 412. Sharing a strong ETag between
encodings in a Go overlay failed the test.

Both Campfires use [LoadAssets](../../web/README.md#public-assets) unchanged.
On an M5 Pro with Go 1.27.5, 45 SQLite app assets totaled 1,012,157
original bytes and 366,754 gzip bytes. The PostgreSQL app had 13 files
with 78,822 and 30,921 bytes respectively. The snapshot retains both
copies. Middle load times across twelve reads per directory rose from
6.52 to 11.86 ms and 0.33 to 1.04 ms respectively. No per-request
compression or database work. Build size, peak memory and browser
load times remain unmeasured. These totals exclude unchanged files.

### Private HTML revalidation

Once's `MessagesController#index` renders before Rails' `fresh_when`.
Its cached response suite passed 17 tests and 94 assertions. Grail's
sidebar and history now each replace eight lines of rendering and
response handling with one [typed return](../../web/README.md#private-conditional-responses).
Both still authorize and render each request. There is no extra query
or retained page. Allocation and build costs remain unmeasured.

TestRoomManagement checks a sidebar frame before and after revocation.
TestMessageHistory checks a creator rename and loss of access. Replacing
the HTML digest with a constant made TestPrivateView fail with a false
304 on a changed price. A separate generated SQLite shop returned escaped
HTML then an empty 304. These tests do not establish gzip or server-side
page reuse.

### Generated template formatting

Rails' ERB scaffold writes indented view templates. Grail formats the
expanded HTML and text with the same formatter as the editor. A new
SQLite shop with Product, Review and authentication failed `bin/grail
fmt --check .` before this change and passed after it. TestNewApp checks
the generated scaffold and authentication files before application edits.

### SQLite checkpoint ownership

Once's `test/lib/sqlite_wal_checkpoint_test.rb` passed 16 tests and 55
assertions. Its fork and leader handoff tests exercise Ruby process
management. Grail's [pool tests](../../record/sqlite/open_test.go) check three
physical connections per mode, a pinned reader, an occupied application
connection, surviving another process exiting without Close, final flush
and retry timing. Replacing PASSIVE with NOOP left two frames uncopied
and failed TestPassiveCheckpoint.

On an M5 Pro with Go 1.27.5 and SQLite 3.54.1, each fresh file took
2,400 sequential 64 KiB autocommit inserts on one connection with FULL
synchronization. In automatic, background, background, automatic order,
p99 was 3,682, 290, 317 and 4,044 µs. Background medians rose from
89–91 to 136–141 µs and one write took 29 ms. Background WAL reached
171 MiB versus 4 MiB automatic. All 43,502 frames had copied 600 ms
after the burst. Shortening the interval to 25, 50 or 100 ms in the
prototype did not reduce peak size. This measures one synthetic workload.

### Repeated form IDs

TestRailsFormIDs matched Action Dispatch on 16 checkbox combinations,
including omissions, duplicates, a maximum int64 and a query parameter
with the same name. TestBrowserRoomCreationPolicy caught a missing
New filter and checked that a stale draft failed while pings still worked.

Both Campfires replaced their membership loops with [FormIDs](../../web/upload.go).
The apps shed 13 lines for one optional helper (24 framework lines, 35 test
lines). The SQLite app now rejects padded IDs like the PostgreSQL app.
No generator or statement changes. TestFormIDs caught a Go overlay
repeating the first ID for every element. On Go 1.27.5 darwin/arm64,
two 50,000-iteration samples against the old SQLite loop kept one ID
at 8 B/1 allocation and cut ten from 248 B/5 to 80 B/1. A bad fifth
value went from 112 B/5 to 115 B/4. Build time and size unmeasured.

### Campfire sidebar and pings

The [sidebar probe](../../examples/campfire/testdata/sidebar_test.rb) passed 46
assertions in Once. One settings link follows the current room type.
Campfire maps its three room types to Grail resource paths in routes.go.
This removes per-row edit choices and the creator lookup from the list.
Chromium checks a second tab through both type changes and tests title,
settings and bell spacing at 320, 390 and 1280 px.

The Once sidebar controller reserves a slot for the viewer and
counts distinct direct participants, including the viewer. This gives
19 suggestions initially and 16 after a first three-person ping.
TestSidebarPings also covers overlapping groups, unavailable accounts
and the zero limit. Removing the participant exclusion failed the test.
The [picker probe](../../examples/campfire/testdata/grail_ping_test.rb) and Once’s
ping, sidebar and direct-room tests passed 60 assertions in 14 cases.
A separate Chromium comparison caught Grail highlighting Alex Jason for
“Jas” where Rails selected Jason’s ID. The ping picker follows Rails
Campfire’s autocomplete collection by ranking name prefixes ahead of
later words. It retains interior matches such as Ajas last so people
remain searchable by fragments, including names containing markup.
Rails Campfire’s BaseAutocompleteHandler has no request error UI.
TestBrowserRoomPeople caught a silent network failure. Chromium now
checks the retry message after both disconnect and HTTP 503, keeps
the first recipient through recovery and reopens the same group from
the full list with JavaScript disabled.

Once keeps pings and suggestions in one scrolling row. Campfire replaces
the contents of that row and the shared rooms separately. The scroll
container, picker and form token survive. TestBrowserRoomPeople checks
scroll offset, focus, selections and the unfinished query through a
second tab starting a ping. It caught the old page navigation and a
16 px vertical offset on suggestions. TestBrowserPresence checks that
a message refresh picks up another user's name and uploaded avatar.
A profile edit alone does not broadcast to every account member.

The [sidebar](../../examples/campfire/chat/shared_rooms.go) uses two reads in one
snapshot. The second read combines suggestions with direct participants.
TestSidebarParticipants checks self pings through six other people.
The Rails probe caught uppercase initials “Ǆß” for “ǆuro ßeta” in Go.
Unicode title casing gives “ǅSs”. The link keeps its aria-label.
Rails’ visually hidden prefix changed innerText in TestBrowserRoomPeople.
The Chromium check caught group portraits rendered at 48 px instead
of 20 px when the picker stylesheet was absent. SQLite autoincrement IDs
stand in for Once's creation timestamps. Rails' SQLite adapter iterates
results for callers of select_all. Grail’s [SQLite row helpers](../../record/sqlite/README.md#reading-custom-sql)
close the cursor before another query uses the connection. Dropping
`Rows.Err` after a successful row followed by integer overflow failed
both TestCollect and TestForEach. TestRowTo rejects borrowed bytes.
[D144](DECISIONS.md#d144-close-sqlite-results-before-the-next-query)
compares the bot page and a missing cursor.

The [Rails search probe](../../examples/campfire/testdata/grail_search_test.rb)
and TestRoomSuggestionPages followed a room filter across 22 active
matches with identical names. Grail returned 404 before the explicit
`.json` route. The same Index action now serves both URLs. Only the
unsuffixed route negotiates Accept. Grail breaks ties by ID and checks
membership again on page two.

StartingPingsTest
timed out at sidebar sign-in twice and passed with a diagnostic 15-second
Capybara wait. Grail's TestBrowserRoomPeople failed on the missing
combobox before the port and passed twice after. TestPingSuggestions
checks the result cap, Unicode, revoked access and directory fallback.
Live Once requests confirmed that blank room IDs and blank search terms,
including Unicode whitespace, use the directory. Before the fixes Grail
returned 404 for a blank room and no matches for a blank fallback query.
Duplicate IDs still fail. TestChatDirectory caught inactive viewers receiving
global suggestions. Checking access in the directory query also cut room
lookups from three reads to two, including the signing key.
The JSON client inserts names as text instead of parsing HTML entities.
Both pickers share keyboard and request handling in Campfire. The normal
ping form skips the directory query. Each search returns up to 20 people
but can scan every active name to match Unicode in Go.

### Campfire closed-room membership

Once's `test/system/filtering_people_test.rb` passed 22 assertions.
[Chromium](../../examples/campfire/web/testdata/room-people.mjs) first failed to
find the search box. It now checks the same name fragments, punctuation
and digits, Cyrillic case matching, and saving two selections across
filters. [Rails](../../examples/campfire/testdata/grail_people_test.rb) and Grail both
saved a grant and a removal on Enter with zero visible matches. Reloading
the Grail editor also confirmed that an empty submission preserved
the stored membership after a 422. Both PostgreSQL browser leads
(TestBrowserClosedRoomFilter and TestBrowserDirects) passed under race.
TestRoomPeople checks the 20/21 boundary for both access modes
and the fixed creator. Chromium switches modes twice with an unsaved name.
Once’s open, closed and direct controller suites passed 24 tests (98 assertions).
At 1280×844 and 375×720, both new-room panels keep the access list
within half the viewport and the save button below it. Chromium checks
avatar loading, translation and keyboard focus. TestChatDirectory compares
room and mention results, including photo versions. Dropping the active
user predicate from the view failed the test.
TestRoomManagement caught both the original guest edit links and an overlay
that bypassed the permission recheck at insert. The session read now
supplies menu and filter permissions, saving two reads on shared room
creation requests. The transaction still checks current policy.
Campfire owns the threshold and membership policy. One projection replaces
two full-record reads on edit. Filtering sends no requests and still
requires rendering the entire active directory.
[Rails Campfire](../../examples/campfire/testdata/grail_people_test.rb) partitions
closed room members before rendering. Grail orders the same groups in SQL.
TestBrowserRoomPeople caught the missing divider and checks it follows the
visible groups. Both browsers retained a selection made by filtering for RENÉE.

### Campfire sounds

[Once](../../examples/campfire/testdata/grail_sound_test.rb) passed 75 assertions
on the catalog, Action Text whitespace and file precedence. Its
[browser](../../examples/campfire/testdata/grail_sound_browser_test.rb) passed 12
with two automatic plays for one send. [Grail Chromium](../../examples/campfire/web/testdata/sounds.mjs)
checks one attempt per reader, real MP3 playback after a simulated
autoplay denial, image decoding and silent history and edits. Removing
the live play call in a Go overlay produced zero attempts instead of one.

The single app catalog replaces Once's separate Ruby and JS lists.
The 56 MP3s and 15 WebPs match upstream byte for byte. Against a
1019233 overlay on Go 1.27.5 arm64, the binary grew from 84,315,554
to 91,380,978 bytes, including 6,914,079 bytes of media. Two 20-request
samples of BenchmarkMessagePages added 419 HTML bytes per room, about
17 KB allocated per 40-post room and 16 KB per search. Build timing was
inconclusive under load. No framework, generator or SQL changes.

### Campfire message files

Five live Once size-limit cases passed 18 assertions. TestMessageFiles
caught a 400 for a parsed oversized file. TestLargeMessageFile caught a
413 with a full caption and an allowed file. Allowing 64 KiB for the
caption in addition to multipart framing fixes that boundary. Chromium
lost the server's 422 explanation when the tab had an older limit.
The composer now shows it as text beside the rejected filename.

Bot uploads and webhook replies share the attachment limit formatter.
The [Rails bot probe](../../examples/campfire/testdata/grail_bot_upload_test.rb)
confirmed that Once accepts an oversized attachment on edit. Grail keeps
the same disk budget for creates and edits. TestBotEdits checks the
previous file and caption after rejection. TestBotMessages and
TestOverlappingImports caught reads of bot uploads that the declared
length or a full processing pool already ruled out. The 31 Rails bot
controller tests passed (105 assertions).

Rails let a bot replace a deeply nested import and kept its boost.
[TestBotEditPresentation](../../examples/campfire/web/bot_messages_test.go)
first got 422 because Grail rendered the old editor before writing the
replacement. Reusing the new presentation and checking room access with
the message cut the emoji edit from 16 statements to 11. Comparing the
reply with history also caught a signed preview image that should disappear
on the current host. Only stored messages may supply unsigned archive cards.

The Rails probe and TestBotBoosts check that a cross-room message returns
404 before decoding a malformed body. Grail first returned 400. Rejected
edits and boosts now use two database calls. The race checks passed for
both handlers. With Chromium, `go test -race -count=1 ./examples/campfire/web
-run '^TestBrowser(Bots|Campfire)$'` remains unresolved. The bot test
timed out clicking “Chat bots” and the room test timed out loading `/`.

The [Rails probe](../../examples/campfire/testdata/grail_bot_upload_test.rb)
accepted a blank editor paragraph on upload and whitespace on edit.
TestOptionalAttachment and TestReplaceMessageFile first returned 422.
Both now check filename search. TestWebhookCaption caught an empty
delivery for a stored nonbreaking space. Rails uses the filename before
removing the recipient, so a mention-only caption still delivers empty text.

Go stops parsing at the closing multipart boundary. An oversized streamed
epilogue previously reached the browser handler (204) and created a bot
message (201). [Whole-request checks](../../web/upload_test.go) now reject
both (413 and 422), accept the exact limit and check slot and temporary
file cleanup. The generated shop exercised authorization, 503, 413, a
separate file limit and successful retry. All 170 web tests passed under
race, along with Campfire's upload, concurrency and Chromium checks.

TestAttachmentSize caught scientific notation, ties rounded down, a
missing PB unit and “1 bytes”. Of 164 live Active Support comparisons
from 1 KiB up, 163 matched. One byte below 1 PiB, Rails' logarithm
selects PB early. Grail changes units at exact powers of 1024. The
composer uses IEC labels and sub-KiB messages keep lowercase byte names.

The [Rails upload probes](../../examples/campfire/testdata/grail_upload_test.rb)
passed 32 assertions. Grail queued a file dropped on Search and missed
a paste on Attach. Both composers now accept drops on history and the
composer, preserve the draft and display `history<b>.txt` literally.
Grail also prevents an outside drop from navigating away.
At 390px the [picker test](../../examples/campfire/web/testdata/file-picker.mjs)
caught clipped extensions on otherwise identical CSV and PDF names.
Chromium also caught missing local thumbnails and a
disconnected voice player after a second pick. It checks filename order
and blob URL release on removal and send. Grail keeps existing players
and skips decoding oversized images. Once rebuilds the list on each pick.

The PostgreSQL upload fixture’s fixed 5 MiB limit, eight-item rejection
and Restore button for files can retire. Rails Campfire checks each file
against the configured limit and marks failed uploads. Grail likewise
continues the batch and requires picking the file again. The fixture’s
image reply is also specific to that port. Rails MessageMenuTest and
TestBrowserMessageFiles both exclude Reply on files.

Rails Campfire and Grail kept the draft when a remote edit added a file.
Closing the editor revealed the file. Deleting the post removed the
open editor. Giving the editor the presentation’s stream target erased
the draft and failed the [two-reader test](../../examples/campfire/web/testdata/file-changes.mjs).

Once’s uploader checks the media type and the controller reconciles pending
items as posts appear. Grail cleared a pending file on an empty 200
stream. The [mixed batch test](../../examples/campfire/web/testdata/files.mjs) checks
that the next file arrives after a rejection. The [failure test](../../examples/campfire/web/testdata/upload-failures.mjs)
checks empty and stale replies, membership removal, room deletion and
logout during upload in a separate SQLite database. The
[delivery test](../../examples/campfire/web/testdata/delivery.mjs) keeps the draft
when the client ID matches but the room or author differs. Removing
the author check lost the draft in Chromium. Campfire owns these
checks because its message template defines the identifiers.

Once hides Download in its installed iOS layout. TestBrowserMessageFiles
forces the two CSS conditions in Chromium. It caught a visible Download
in the viewer and now checks both the viewer and menu. Grail keeps the
link for an unsupported file type. Native device detection and sharing
remain unverified.

[Once attachment edits](../../examples/campfire/testdata/grail_attachment_edit_test.rb)
passed 24 assertions. Uploading the same image again creates a fresh blob.
TestAttachmentPartReuse caught SQLite deleting identical chunks and an
overlay rewriting them. It checks changed and shortened files and webhook
cancellation. TestQuotedFileIdentity checks that old links expire even
when the bytes match. Both ports rebuilt a stale 533×800 preview from
Rails’ rotated JPEG and served a 16,385-pixel banner without a preview.
The two Rails attachment probes passed 51 assertions. Once retains
the body after a file edit but shows only the file. TestReplaceMessageFile
checks storage and display separately for omitted, changed and
cleared captions, filename indexing, permissions and rollback on broadcast
failure. The [Rails probe](../../examples/campfire/testdata/grail_bot_upload_test.rb)
distinguished an empty multipart picker from an explicit URL-encoded
attachment deletion. Grail returned 400 on deletion before the fix.
Chromium verified both readers saw the caption and a subsequent upload.
Rails also allowed clearing both fields. Campfire keeps its text-or-file
rule so a blank edit cannot erase the only content and leave an empty post.

TestMessageEditFrame returned 500 for a reader when an imported file
caption exceeded the rich text depth limit. Rails and Grail now return
403 to the reader and show the author file controls without parsing the
caption. TestMessagePrivileges counts one lookup between begin and commit
for a plain editor. Only the display page needs boosts and shortcode expansion.
The standalone message returned 500 on that same caption before the fix.
The Rails probe and TestMessageEditFrame check the file on its own, in
history, in the room and in search. TestHistoryPreviews checks one report,
two reads and both neighboring emoji captions across 40 files.

Chromium caught an open text menu surviving a streamed file edit.
The Once browser check passed 11 assertions. At 390 and 1280 pixels,
both editors show the file with close and delete controls. Grail's
Chromium check caught an empty text editor and a stale delivery warning
covering Delete. It checks button size, clickability and keyboard focus.
Room styling and control placement still differ.

Direct navigation to an image edit URL opened the viewer in Once (four
assertions). Grail only supplied it through the room. TestBrowserMessageFiles
timed out on the standalone dialog before the fix. It now checks Escape,
the download name and a single viewer after a frame edit. The standalone
file editor loads the viewer and confirmation scripts without Lexxy.
In both apps a confirmed delete left the standalone editor open. Once
rendered a removal for the absent message card (six live assertions).
Grail imported Turbo through boost controls. Loading just the viewer
lets the form follow the room redirect. Chromium timed out before the
split and then verified cancel, return to room, removal in a second
tab and a 404 on the original file.

Once's size parser, attachment model and upload browser suites passed
19 tests with 70 assertions, including video cases still open in Grail.
[Chromium](../../examples/campfire/web/testdata/files.mjs) exercises selection,
paste, drop, mixed failures, progress completion, download, filename
replies and layout at 390 and 1280 pixels. [SQLite](../../examples/campfire/web/attachments_test.go)
checks fallback, ranges, rollback and revocation. Replacing the room
membership join with an unrestricted join in a Go overlay failed on
the revoked reader's GET with 200 instead of 404. Room and ban cleanup
tests count surviving files across retries. TestRoomPush checks the
filename fallback and caption precedence. A generated SQLite shop
accepted a photo-only form using a typed multipart header. It also
accepted 2 MiB with a 3 MiB multipart budget and rejected a 129-byte
ordinary body under a 128-byte limit. [File parts](../../examples/campfire/chat/files_test.go)
cover second-insert failure, exact reads across boundaries and revoked
membership between reads. With one database connection, TestLargeMessageFile
revoked access during a slow HTTP write and stopped at 1 MiB. Bypassing
the viewer check in an overlay sent all 2.5 MiB and failed the test.
SQLite 3.53.1 preserved empty and binary
originals across two migration round trips and rejected a downgrade
above 1 MiB.

Live Once paused a 25 MiB Disk service download after Rack's first
8 KiB, committed another post and verified the final digest (9 assertions).
In [TestStalledTransfers](../../examples/campfire/web/attachments_test.go), Grail
paused a 25 MiB download during a second 25 MiB upload. After 2 MiB of
multipart input no connections were held. A text post committed and a
truncating WAL checkpoint completed before either transfer resumed.
Three in-process M5 Pro runs took 134–142 ms for the first upload,
0.61–0.63 ms for the post and 188–198 ms for the byte-checked download
including the second upload. These are handler timings without network
latency. Holding a connection across delivery failed the test under a Go
overlay. The unmodified code passed under race detection.

[TestOpenUpload](../../storage/upload_test.go) checks memory and disk parts
at a nonzero offset. A generated shop identified an MP3 signature and
read the original bytes from the start. Replacing the 512-byte probe
with a full read failed TestAttachmentProbe with EOF.

### Reading small uploads

Rails ActionDispatch exposes UploadedFile#read. Grail keeps the standard
multipart header for streaming. [ReadUpload](../../web/upload.go) adds one
optional function and 23 framework lines. Both Campfires and the shop
drop 24 net lines. No added SQL or scaffold code. Allocation, build and
binary changes are unmeasured. TestReadUpload covers disk and memory,
a changed length and a removed temporary file. TestNewApp passed on
SQLite and PostgreSQL with authorization before reading the draft.

### Campfire attachment layout

At 390 and 1280 CSS pixels wide, Once and Grail both display the 284 × 312
Campfire icon at 142 × 156. Chromium screenshots exposed extra padding
around Grail's image. TestBrowserMessageFiles checks the card width and
holds the preview request open to check the reserved space (previously
0 × 0). A wider clock made the card 143.27 pixels wide. The test checks
both the live clock and a two-digit hour. Paired captures use a focused
composer, dark mode at 390 and light mode at 1280. Both viewers center
the original with Share and Close above and Download below. Room content
differs. TestMessageFiles checks dimensions
in the live response, room and permalink. TestRepairPreviews measures an
older poster with its original removed. TestBrowserMessageMedia holds a
64 × 64 poster and checks the 32 × 32 player in Chromium, Firefox and WebKit.

### Campfire video playback

Once's playback, playable video and audio suites passed 36 assertions in
eight tests. TestVideoPlayback resumes at the second MiB after two virtual
hours, then repeats the request after revocation. A Go overlay omitting
the membership join returned 206 where the test requires 404.

At 390px the [Rails player](../../examples/campfire/testdata/grail_player_test.rb)
gave seeking 335px. Campfire’s inline slider had 151px and failed the
300px minimum. [TestBrowserVoiceNotes](../../examples/campfire/web/testdata/voice.mjs)
checks the full-width slider stays put during playback, the filename
and controls remain accessible and a playback error restores the text link.

[Media tests](../../examples/campfire/README.md#check-media-playback) play the
worker's MP4 in Firefox and Playwright WebKit. A Web Audio tone exercises
native recording, draft playback and replay after posting. WebKit exposed
an ISO5 recording classified as a download, then failed playback without
a typed source and explicit load. Chromium caught the WAV regression
when the player trusted every type. Original responses stay binary.
Once's five recording tests passed 48 assertions with a synthetic tone
and 300 ms permission delay. The stock fake device failed four cases,
and immediate synthetic permission failed the pending double-click case.

[Chromium](../../examples/campfire/web/testdata/media.mjs) plays a WebM, receives
the replacement without a reload and requests the poster and an MP4
byte range. It checks the original bytes twice and reloads the room.
A generated shop used Once's clip.mp4, clip-hevc.mov and alpha-centuri.mov.
The MP4 needed no copy, ffprobe found H.264 and AAC after conversion,
and remuxing preserved the encoded video checksum. A playlist failed.

[SQLite](../../examples/campfire/chat/media_test.go) covers edits and deletion
during conversion, failed rendering, revocation between parts and
competing deliveries. Removing the final preview guard in a Go overlay
replaced the winning poster and rendered twice. The regression failed.

Once’s attachment, video, representation and message helper suites passed
42 tests with 140 assertions. Grail originally lost both outputs when
one codec step failed. With Once’s HEVC fixture, a generated shop kept
a 64 × 48 PNG after a forced conversion failure. After a ten-second
poster timeout, ffprobe identified H.264 and AAC in the completed MP4.
Chromium, Firefox and Playwright WebKit checked the initial player
without a poster and its live update. TestPlaybackWithoutPoster caught
a second delivery overwriting a completed copy and broadcasting again.

### Campfire mention editing

The external run at 986cb4b7 failed TestBrowserInlineEditor. After
End and Left, Backspace sometimes selected the mention. Chromium
showed `node--selected` and all three original references. [Rails](../../examples/campfire/testdata/grail_composer_test.rb)
and [Grail](../../examples/campfire/web/testdata/inline.mjs) now select the
second mention explicitly, delete it with one Backspace and undo.
Rails resolves one recipient. Grail checks the signed references
around a custom emoji through save and reload. Changing only the
last signature in the edit response failed that comparison.

### Campfire recent searches

Live Once displayed signed portraits linking to profiles in room and
search results. TestMentionPortraits checks two reads for both 2 and
100 cards, room-specific visibility and avatar updates in the editor.

Once’s MessageFormatter looks for a numeric ID in the avatar URL.
Live room and search cards used signed URLs and neither highlighted
the reader’s mention. Campfire renders the visible member ID once and
lets each browser match its reader. Before the fix both mentions had
the same background. TestBrowserSearch checks opposite highlights for
two readers, reduced motion and the latest page after a hit is deleted.
Chromium captures at 1280 × 844 and 375 × 720 showed one tinted card.

Once links directly to the last accessible room. The old welcome redirect
sent Chromium to room 1 instead of room 3 after a second tab changed the
cookie. `TestBrowserSearch` covers both tabs, revocation and the empty
state. Against Once with the same recent query, the icon matched in size
and position at 1280 × 844 and 375 × 720. Full-page normalized RMSE was
0.038 and 0.077 respectively, with differences in controls and spacing.

This adds one read to search. On SQLite with Go 1.27.5 on an M5 Pro,
three 400 ms trials of `LastRoom` preferring the final room gave median
times of 42 µs for two memberships and 41 µs for 10,000. Ordering by
preference took 40 µs and 1,432 µs. Restoring that order by overlay
failed `TestSearchPlan` on a temporary sort.

[TestRecentSearches](../../examples/campfire/chat/search_test.go) reproduces the
ten entries returned by a live Once transaction after 13 submissions
including repeats. Once's search controller, searchable message and user
tests passed 113 assertions across 33 tests. The SQLite regression also
checks per-user clearing, rollback and deactivation. Removing the active
account predicate with a Go overlay let a late request save a search
after deactivation and failed the regression.

Once keeps ten recent terms and moves a repeated search to the front.
TestSearchHistory checks this after 16 concurrent submissions. SQLite
replaces the private row ID. The [Once probe](../../examples/campfire/testdata/grail_search_test.rb)
saved a 1,025-byte Unicode query through the form and redirect. TestSearchLength
caught the prototype’s 1,024-byte cap returning 422 in the SQLite port.
TestBlankSearchSkipsDatabase needs no connection.

Live Once saves blank and punctuation-only terms and moves repeats to
the front. TestBlankSearchHistory caught Grail dropping those entries.
It runs with the search index unavailable. Removing the blank-query
guard returned 500. Chromium checked the saved link and empty results.

### Campfire message search

TestSearchFilteredMarkup checks word boundaries across removed nodes
after publishing and editing, plus a SQLite index rebuild. SQLite rejects
unsigned attachment tags at write time (TestRoomMentions), so its
filtered example uses a comment and a script.

Both ports' TestRichMessageText and the [Once probe](../../examples/campfire/testdata/grail_search_test.rb)
check nested list indentation and quotation marks, then replace the post
with a caption. Searching for the old terms returns nothing. An overlay
that indexed the edited HTML still found the caption but failed SQLite's
exact text check. Once passed 10 tests with 44 assertions.

[TestMessageSearch and TestSearchPlan](../../examples/campfire/chat/search_test.go)
check the last 100 reachable matches, an older filename behind 1,100
private hits, revocation, rollback, replacement text and literal operator
words. SQLite used an ordered FTS5 scan, covering membership index and
primary-key lookups without a temporary sort. Removing the membership
join returned 100 private messages instead of the single visible file
and failed the regression. [Mentions](../../examples/campfire/chat/mentions_test.go)
check label privacy before and after reindexing. [Ban cleanup](../../examples/campfire/web/moderation_test.go)
checks the index count at failure, retry and completion.
TestReindexBatches measured 414 SQLite statements for 201 signed
messages before batching and 15 after. It checks every indexed row
across sparse IDs and a final one-message page.

### Campfire editor readiness

The external presence test failed twice in five replays with shuffle
1797476590954530000. Chromium delivered all six letters of Direct before
Lexxy initialized and submitted a blank draft. Keeping the field inert
until initialization passed 15 consecutive replays. [TestBrowserComposer](../../examples/campfire/web/testdata/composer.mjs)
tries to focus the editable node before the first animation frame.
A Go overlay removing the guard failed that assertion.

[Message repair](../../examples/campfire/web/testdata/repair-messages.mjs)
starts with an empty editor. Delaying the first animation frame showed
the keystrokes arriving while the field was still inert. Waiting for
Lexxy to enable input passed three delayed runs, including live updates
and deletion in the second browser.

The [Once editor probe](../../examples/campfire/testdata/grail_code_test.rb)
checked Stimulus modifier matching in both message and CSS forms. Both
Grail editors saved on three extra key combinations before the fix.
They now share [one listener](../../examples/campfire/web/assets/edit-keys.js)
for exact Ctrl or Command plus Enter. Both ignore input method composition.
The composer keeps its separate touch and formatting rules.

The same probe checks
Go tokens, line breaks and mixed markup. TestBrowserMessageCode failed
on unformatted room output, then passed in Chromium, Firefox and WebKit
for live and reloaded posts, reconnects and a blocked script. Both apps
restore an unsent code quote after a room switch. Lexxy keeps the source
and line breaks while discarding display spans before submission. The 63,332
byte module bundles Once’s highlight initializer with esbuild 0.25.12
in minified ESM format, resolving the core and twelve languages from
Once’s vendor/javascript and exporting hljs instead of setting a global.
Search uses Once’s unthreaded formatting. Its controller and model
suites passed 53 assertions and TestBrowserSearch checked back navigation
after the reader lost membership.

At 375×720 dark and 1280×844 light, Once labels the editable node
“Edit message” and places save and delete beneath it. Chromium found
an empty label and white text on a white canvas after Grail replaced
the textarea. Strikethrough survived saving but rendered as plain text
until both editors used Once’s lexxy-content class. TestBrowserComposer
checks the computed decoration, label, focus, theme and control positions.
Opening an edit URL directly used to leave the textarea showing markup.
The same test opens that URL with Lexxy blocked, then enabled, and checks
formatting, focus, suggestion dismissal, cancellation and saving. The
rejected source stays editable as text after a 422, even when Lexxy
loads on retry. Both editors expose the alert as the field description.
TestMessageEditFrame compares the script-free frame with the full page
on success and rejection after masking the request token.
The [script-free detail page](../../examples/campfire/web/testdata/search.mjs)
returns to the message anchor. [Attachment editing](../../examples/campfire/web/testdata/files.mjs)
checks cancellation inside a Turbo frame. A document listener in the
bubbling phase missed the confirmation because Turbo stopped propagation.
Once passed 34 message system and controller tests
with 268 assertions.

### Campfire search page

[Rails](../../examples/campfire/testdata/grail_search_browser_test.rb) and
[Grail](../../examples/campfire/web/testdata/search.mjs) submitted twelve terms,
opened the fifth and submitted it again. Both retained ten terms and
promoted the fifth only on submission. Updating the existing SQLite row
in place left it eighth and failed TestBrowserSearch. The PostgreSQL
fixture's room filters, 1,024-character limit, collapsed whitespace
and rejection of punctuation-only terms retire with it. [Rails](../../examples/campfire/testdata/grail_search_test.rb)
and TestSearches return both posts when a room or timeline URL includes
a search term. Only the search page filters by that term. Restoring the
timeline filter in an overlay failed TestSearches. Grail replaces each
non-word character with a space and rejects malformed request text (D128).

[HTTP and Chromium](../../examples/campfire/web/searches_test.go) cover saved and
unsaved queries, Escape, a canceled and confirmed clear, the last-room
return and removal from a closed room by a second browser. Reloading
removes all 12 hits. An HTTP request with If-None-Match after revocation
returns fresh HTML. The page uses no-store. A live Once system test
submitted the same query and found 12 messages at 1280 and 375 pixel
capture widths. Comparing captures exposed missing room links, local
times and avatars. Room and search now share one author partial.
Ordering direct participants by the membership index removed the
temporary sort from the new title lookup.

In Toronto at 390 and 1280 pixels, live Once grouped one author's posts
across midnight and at five minutes, then split them at 301 seconds.
The [browser replay](../../examples/campfire/web/testdata/search.mjs) checks both
day breaks, removal of the midnight post before Cable catches up, and
ungrouped search hits in the room's palette. The browser owns local
time and grouping. Campfire selects portrait metadata with the author
and keeps signing keys out of rendered posts. The [permalink checks](../../examples/campfire/chat/history_test.go)
still require an indexed lookup and two reads in one snapshot.
Single-line results measured 87 CSS pixels apart in Once at both
375 and 1280 pixels. The replay failed at 78 in Grail and now checks
within four pixels of Once, long query counts and keyboard clearing.
The Rails search probe shows the room on the left for the author's own
posts. TestBrowserSearch caught the reversed order and checks both
sides with a long room name, full accessible label and visible author.
The [Once browser probe](../../examples/campfire/testdata/grail_search_browser_test.rb)
checks the sidebar transition at 639 and 640 CSS pixels. Grail showed
the mobile menu through 768. Rooms and search now switch at 40em with
the composer. At 640 both captures reserve 224 pixels for the sidebar.
Grail truncates long room links inside the bubble to keep the author
readable. Once clipped the link at the edge of the results pane.
At 375×720 dark and 1280×844 light both showed the newest hit above
the input, with recents above on mobile and beside results on desktop.
Fixtures differ in authors, timestamps and reactions. Both show the
desktop brand link. After 11 searches both kept the newest ten in order.
Tab reached Clear at 375 and 1280 pixels. TestBrowserSearch caught
Grail hiding the mobile search icon after focus left the input.
Chromium followed a result to the highlighted post,
returned after removal and exited to the first accessible room. Trusting
the stale last-room cookie broke that final navigation.

The seven Once SearchesController cases map to TestSearches and
TestBrowserSearch. The [direct link probe](../../examples/campfire/testdata/grail_search_test.rb)
keeps punctuation in the input and replaces it with spaces in the heading.
TestSearches caught both the raw heading and an extra punctuation-only heading.
TestSearchDocuments replays the PostgreSQL search cases with zero, one
and 40 hits, including escaping a saved term in a link, label and input.
Without scripts Chromium restored the bookmarked query on reset. The
Once template links to the empty search, which now clears both the
field and results in Grail. Escape and Space activate the same link.
The eight Message::Searchable cases and MessageTest
line 102 map to [TestMessageSearch and TestSearchPlan](../../examples/campfire/chat/search_test.go).
Rails and Grail both keep a caption searchable after a file-only edit,
even when it matches the old filename. TestMessageSearch caught a stale
name on restored blank HTML. Grail now reindexes that case in the edit
transaction. Ordinary captions and empty strings still take ten driver
calls each. SQLite’s rename_indexed_file trigger covers empty strings
even on direct SQL renames. Renaming the FTS table during
boost writes checks that text and file reactions leave the index alone.
An overlay reading the index during a boost failed TestMessageSearch.
TestReindexRecovery first reported only “invalid message body”. It now
identifies message 306 in the second batch, keeps the first 100 rows
committed and finds both a newer edit and repaired Unicode text on retry.
The compiled reindex command reported only the ID and cause, then
indexed all 103 messages after repair.
An external shop used richtext.ScanError to locate one bad product
description. Forcing every index to zero failed TestScanFailure.
The same shop used LinkPolicy.ScanEach to keep the products on both
sides of that error visible. Clearing the verification cache between
documents doubled verifier calls and failed TestScanEach.
The [reference commands](../../examples/campfire/README.md#repeat-the-rails-comparison)
passed 21 tests including the five boost controller cases. On-screen
keyboard behavior on real touch devices remains unverified.

At 375 and 1280 pixels, live Once showed **Add a boost** only beside
existing reactions in rooms and search. The replay submitted from search.
Grail's browser test failed at the missing room link. The same Turbo
frame now serves both pages with one link and a CSS visibility rule.
Chromium adds and deletes reactions without replacing the search form.
The [bot replay](../../examples/campfire/web/testdata/bots.mjs) removes the last
reaction during a draft. Canceling then hides the link. This adds no
script, controller, framework API or database read to page rendering.

TestBrowserComposer held the Cancel response while another tab deleted
a boost. Replacing the whole frame restored the deleted reaction. Letting
Turbo target the inner editor preserved the live list. Once passed four
boost system cases (37 assertions). A live Once check also accepted
`Longer :campfire:` after completion bypassed maxlength. Grail checks
the completed text in the form because the server rejects 17 characters.

TestBrowserBots delayed frame responses past live additions and removals.
The old frame lost a newer reaction. Resetting every editor also discarded
a draft during deletion. The replay checks both races, edits during submit
and deletion with Cable disconnected. Removing the reconnect guard in a
Go overlay let a delayed redirect erase the newer reaction in Chromium.
Once passed 18 browser and bot controller cases with 130 assertions.

### Campfire message page costs

On an M5 Pro, five samples of 30 authenticated in-process GETs each
rendered 40 plain posts in a closed room. Median sample means in ms
include the respective test clients. Page sizes and surrounding markup
differ. These are local observations under concurrent verification.

| Path | [Once](../../examples/campfire/testdata/message_pages.rb) after clearing response cache | Once warm | [Grail](../../examples/campfire/web/searches_test.go) before | Grail after | Grail allocated bytes before → after |
| --- | ---: | ---: | ---: | ---: | ---: |
| Room | 19.31 | 1.02 | 1.26 | 1.24 | 1,086,471 → 879,696 |
| Search | 16.52 | 0.84 | 1.08 | 0.94 | 817,217 → 610,432 |

Once rendered 150 times per cold path and zero on warm requests.
Clearing also closes its SQLite version observer. Grail renders the page
on each request. TestSearches exercises independent browser secrets and
a membership deletion between reads.

Once uses Action View collection caching and hides message actions in
search CSS. Grail omits those controls from the search fragment. Room
and search fragments share a 32 MiB cache and the complete post key.
On an M5 Pro, five 500 ms trials with 100 plain hits reduced median warm
request time from 1.48 to 0.73 ms and allocations from 21,814 to 5,078
at about 1.71 MB per request in both cases. BenchmarkFullSearch exercises
that page. The [Once search probe](../../examples/campfire/testdata/grail_search_test.rb)
confirmed that direct results name every participant. TestDirectSearchCards
caught the personalized title leaking into search. It checks both readers,
a rename without a message edit and the author tooltip on live and cached
posts. TestMessageCards caught a stale 304 after a bio change. The existing
author joins now supply that field without another query.

The same Rails probe checks the profile titles on author, boost and
mention links. TestBrowserSearch caught the missing mention title and
TestMessageCards caught a stale 304 after the booster edited their bio.
TestRoomMentions keeps bios out of editor markup and plain text.
TestMentionPortraits still resolves 100 cards in two reads.

On that warm path, the Go allocation profile attributed 494 MiB over
1,000 requests to growing the fragment output buffer. Joining the ordered
bodies once, as in Action View's RenderedCollection, reduced allocations
from 1.71 to 1.32 MB per request across five paired 1,500-request trials.
Timings overlapped. A 40-message room went from 969 to 769 kB in three
400-request trials. Reversing the pieces failed TestFragmentCollection.

For four simultaneous reads of the same URL and session, each post
included emphasis, an entity and a list. Median times in ms per burst
of four, five samples of 30 bursts on the same machine, Go with four
logical processors. Once rendered once per cold burst and zero times
per warm burst. Ruby starts four threads per burst. Go starts three
goroutines and uses the caller for the fourth request.

| Path | Once cold | Once warm | Grail one connection | Grail four connections |
| --- | ---: | ---: | ---: | ---: |
| Room | 31.02 | 6.50 | 4.12 | 3.12 |
| Search | 27.22 | 4.88 | 3.70 | 2.98 |

Grail served 71/51 kB versus 188/169 kB in Once. These timings include
different clients, thread costs and response sizes. They don't establish
production throughput. The four-reader benchmark passed under the race detector.

Two members posted while reading the same room and searching 40 stable
hits. Both apps checked rich HTML and 1,000 committed posts per run.
Times below are p50 / p95 / p99 in ms from the start of each burst of
four, including scheduling. Grail used four logical processors and
reports the median of five 500-burst runs. [Once](../../examples/campfire/testdata/mixed_pages.rb)
ran once with caching enabled and passed 4,007 assertions. Its fixture,
thread creation, request protection and background work differ.

| Request | Once | Grail one connection | Grail four connections |
| --- | --- | --- | --- |
| Room | 25.66 / 62.76 / 90.08 | 1.77 / 2.27 / 2.66 | 1.28 / 1.56 / 1.69 |
| Search | 47.16 / 69.30 / 80.18 | 1.16 / 1.93 / 2.33 | 0.98 / 1.18 / 1.38 |
| Post | 32.51 / 59.84 / 78.01 | 1.07 / 1.69 / 2.13 | 1.11 / 1.71 / 2.06 |

Use four connections in the Campfire web process. Both reads improved
at p99, post timings overlapped and allocations stayed near 2.2 MB per
burst. This adds up to three SQLite page caches. Leave worker and
generator defaults alone. The Once port suite passed with a four-connection
test pool overlay. Returning success HTML without publishing failed the
count check at both sizes. The mixed benchmark passed under race detection.

HTML5 fragment parsing accounted for 22% of allocated bytes in a combined
500-request-per-path profile. Plain runs without tag or entity openers,
CR or NUL now skip tokenization and still use HTML escaping. The
[fuzzer](../../richtext/content_test.go) compares against the parser before
canonicalization. Letting ampersands through with a Go overlay doubled
the escape in `&amp;` and failed seed 2. No new public API, generated
code, query or application cache. Build and binary costs unmeasured.

### Campfire bot access

The [Rails profile probe](../../examples/campfire/testdata/grail_bot_profile_test.rb)
checked bot pings and removal as a member and administrator (22 assertions).
TestBrowserBots originally followed a message avatar to a missing profile.
It now opens the ping, checks its sole other participant and revisits the
profile after removal. TestBotAdministration keeps bots out of the people
directory and checks that their profiles omit account controls.

Like Rails `render plain:`, [RenderText](../../web/controller.go) preserves
the exact string. A live Action Controller matched the empty, token and
Unicode cases in TestRenderText. An extra newline failed the test.
Campfire quote tokens and bot errors drop two writer closures. Stockroom
keeps its error newlines and drops its local wrapper. One function adds
13 framework lines and removes 15 net application lines with no generator
or query changes. Build and allocation costs remain unmeasured.

[Chromium](../../examples/campfire/web/testdata/bots.mjs) reads four commands from
the administrator page and runs curl with explicit arguments against the
test server. Both text and file posts work with a bearer header or a URL
key. The room shows four posts by the bot. The editor checks both translation
menus, a rejected avatar and the save control at 375 and 1280 pixels.
Editing without a webhook clears it, as in Once.
[TestBotRotationDuringPost](../../examples/campfire/web/bot_messages_test.go)
rotates the key on the first body read. An overlay trusting the original
identity returned 201 instead of 403. Removing the second administrator
check independently exposed credentials after demotion in TestBotDirectory.
Once shares Room.without_directs between bot destinations and deactivation
via Membership.without_direct_rooms. The live bot, ban and user suites
passed 33 tests and 132 assertions. TestSharedRoomScope caught SQLite
materializing all memberships. Joining memberships by user before the
accounts-owned shared_rooms view uses memberships_user. With 1,000 people
in 100 rooms each and one bot in one room, SQLite 3.54 reported 5,096 VM
steps instead of 3,405,137 for the same listing. Substituting rooms for
the view exposed a direct conversation and failed the test.

TestOverlappingImports holds two slots and checks that a stream, form and
bot upload all receive 503 with Retry-After. Giving bots a separate limit
by overlay returned 201. In a generated shop a browser upload blocked an
import with 503 and the next import returned 201. UploadLimit.Try returns
the same busy response as the middleware. Once checks attachment size
and Rails offers request rate limits. Grail bounds concurrent file work
after CSRF validation for forms and after authorization for streams and
bots. This needs no timer, counter store or extra database calls.

[Bot history](../../examples/campfire/web/bot_history_test.go) walks 82 messages
with identical timestamps in both directions. Grail breaks ties by ID.
Removing the extra row from the query lost the next link and failed the
test. Like Once's ByBotsController, reads and writes load the room through
the current user's memberships. Using its count inside the credential
snapshot keeps an empty page at five SQLite calls, down from seven.
Removing the active-user check in an overlay let a banned viewer with a
retained membership see the count again. TestHistoryAccess caught it.
Even with a bad cursor, nonmembers get 404 and missing credentials get
a login redirect.
[A second WAL connection](../../examples/campfire/chat/history_test.go)
deletes a post between the count and page reads. The first snapshot sees
both and the next sees neither. Once's bot controller, message pagination
and room counter suites passed 38 tests with 134 assertions.

[TestReplacedVideo](../../examples/campfire/chat/media_test.go) swaps a same-size
attachment while the codec runs. Before checking file identity, both the
download and the codec read replacement bytes and the old poster attached
to the new file. All three operations now stop at the replacement.

[TestBotEdits](../../examples/campfire/web/bot_messages_test.go) forces broadcast
failure on edit and deletion. Both leave the caption and file intact.
Trusting the bot identity from before the body read in a Go overlay
returned 200 after key rotation, where the test requires 403. Chromium
observed the replacement and removal in an already open room.

[TestBotBoosts](../../examples/campfire/web/bot_boosts_test.go) uses two rooms
the bot can read. Removing the room check accepted the wrong URL with
201 instead of 404. Chromium saw the boost appear and disappear without
navigation. Once’s bot message, boost and webhook suites passed 56 tests
with 182 assertions.

[SpoolUpload](../../storage/upload_test.go) reads one byte past the limit,
propagates source errors, rewinds and leaves no temporary directory entry.
A generated shop imported a seven-byte HTTP recording, identified it
without consuming it and rejected the same response at six bytes.

[Webhook delivery](../../examples/campfire/chat/webhooks_test.go) checks signed
mentions, direct rooms, HTTP replies, file limits and eight cancellations
during a request with one database connection. Dropping the message and
attachment triggers let a late reply through after a move and sent a
second request after file removal. Replacing the consuming
DELETE with a SELECT produced three messages on replay instead of two.
SQLite looks up mentions by both membership keys. Shared posts without
references skip the lookup. Once’s message, bot and webhook checks passed
44 tests with 139 assertions.

TestWebhookReplies caught two spurious posts for blank file replies,
one below the limit and one above it. Once's WebhookTest plus eight live
probes passed 20 cases with 39 assertions. Both workers preserve leading
spaces and non-ASCII bytes and flag late data after a long blank prefix.
The same test caught a spurious failure message on a 70 KiB blank text
reply. Once ignored it and posted a reply with a final nonblank byte
(23 bot and webhook cases, 77 assertions). Grail ignores the blank
reply and applies the same 64 KiB limit to nonblank webhook text as
to browser and bot API messages.
The [bot file probes](../../examples/campfire/testdata/grail_bot_upload_test.rb)
check filenames and bytes. Host MIME lookup lost Markdown and chose
`.m2a` for MP3. Six cases failed before switching to Once’s registry.
For unregistered types Grail keeps the bytes and uses `.bin` in place
of Once’s trailing dot. Regenerate from the pinned Once checkout with
`RAILS_ENV=test bundle exec ruby ../grail/examples/campfire/testdata/webhook_types.rb | gofmt > ../grail/examples/campfire/chat/webhook_types.gen.go`.

TestWebhookRecovery forced a broadcast failure and then a failed queue
acknowledgement. The bot received two POSTs for the same message.
The room received one reply and one broadcast of that reply.
Chromium selected a bot in the composer and saw the worker’s reply
arrive in the open room without a reload.

### Campfire custom styles

Rails Campfire’s styles and avatar suites passed 12 tests with 39 assertions.
[Chromium](../../examples/campfire/web/testdata/styles.mjs) saved two revisions
by keyboard, checked computed colors and inert markup, then cleared the
stylesheet. [HTTP tests](../../examples/campfire/web/styles_test.go) cover public
revalidation, member denial and the write guard. Authenticated layouts
read the digest with the session. Guest forms add one scalar lookup.
Bot administration and logo uploads save one user lookup each.

Rails combines `stale?` with `expires_in`. [PublicCache.Bytes](../../web/content.go)
removed two handlers for CSS and SVG (14 fewer Campfire lines, 14 added
to web, 38 test lines, unchanged SQL and generated code). Campfire sets
the SVG sandbox policy. Raster previews keep their own range checks via
`Serve`. Disabling cookie checks failed both public regressions. Writing
bytes unconditionally failed TestPublicCacheBytes on revalidation.
A generated shop served CSV via GET, HEAD, 304 and 206. With an 896-byte
body both APIs used 29 allocations for 200 and 22 for 304 on Go 1.27.5.
Build time and binary size changes remain unmeasured.

### Campfire invitations and directory

Once’s join-code and membership suites and two browser probes passed
seven tests and 33 assertions. Compared both roles at 390 and 1280 CSS
pixels. The invitation and sign-in screens share one partial. Chromium
checks clipboard denial, QR contents, simulated share payloads, rotation
and reuse of the replacement link. [Rails](../../examples/campfire/testdata/grail_settings_test.rb)
kept Share ready after cancellation. A rejected share in Campfire widened
the 42px button to 260px and removed its name. TestBrowserTransfers
holds a share open, checks repeated activation, then retries with Enter
after rejection. TestBrowserBots copies commands from opposite ends of a list.
TestBrowserTransfers opens a direct
conversation from a profile. TestPortrait compares signed URLs across
the directory, profile and boosts after each photo change. Directory
pages join version metadata after pagination and load portraits lazily.
TestBrowserModeration promotes and demotes a member without JavaScript.
The [Rails directory probes](../../examples/campfire/testdata/grail_directory_test.rb)
passed 28 assertions across three tests. Opening settings on page two
initially returned page one in Grail. TestBrowserModeration now checks
that page two includes administrators once across the next lazy load.
TestPeopleVisibility checks both roles at the same offset.
An overlay exposing profile email to members failed TestPeopleVisibility.

### Campfire account settings

Once’s account, room and logo suites and a browser probe passed 38 tests
and 196 assertions. The voice switch measured 358 and 438 CSS pixels wide
in both apps at 390 and 1280. TestBrowserVoiceNotes checks the default,
an unsaved name, reload, playback and text posting without microphone
access. TestAccountMembers rejects a member’s update and caught a Go
overlay resetting room restrictions when voice notes changed. The room
header reads the flag without another query. One typed loop renders all
four settings, including the conditional email switch.

TestBrowserAdminHandoff used two Chromium sessions. The former administrator’s
open form received 403, but they could still see the renamed account and
connect to the room. Removing the directory’s administrator check exposed
two forms after reload and failed the test. Once’s account, member and
autocomplete suites passed 18 tests with 83 assertions.

Rails Campfire’s audio recorder discards on Stimulus disconnect and releases
late microphone grants. TestBrowserVoiceNotes switches rooms during both
recording and permission lookup. Removing the abort listener left a track
live after the first switch in Chromium.

### Campfire profile photos

Once’s profile and avatar suites plus a live upload probe passed 29 tests
and 143 assertions. Both apps save the photo independently. Once lost an
unsaved bio on redirect. Grail refreshes only the avatar frame.
TestBrowserCampfire checks that only the avatar field travels with the
upload, draft edits survive rejection and removal, and reload restores
the saved bio. TestBrowserLogin checks that a rejected password change
clears both password fields. TestBrowserAppearance checks each user's
name in the title. At 390 and 1280 CSS pixels the camera and
portrait match Once’s circular controls. The fixtures and themes differ.

### Campfire profile memberships

Once’s involvement controller suite and a live profile probe passed six
tests and 64 assertions. TestBrowserProfileMemberships cycles all four
shared and both direct states without losing unsaved edits. It checks
reload, both participants’ stored choices and zero per-room HTTP requests
on entry. The All Talk row measured 318 and 398 CSS pixels wide at 390
and 1280 in both apps. The Grail crops were one pixel taller.
With JavaScript disabled, the [Rails browser probe](../../examples/campfire/testdata/grail_involvement_test.rb)
and Grail cycle all six settings through native submissions. The first
Grail POST returned an untitled fragment. Page.InFrame now keeps the
layout for document visits and skips it on a matching bell refresh.
TestBrowserProfileMemberships checks both responses and a return to the
profile. The PostgreSQL prototype’s separate select can retire.
TestDirectNames checks the viewer fallback and English list separators.
TestSearchPlan caught temporary sorting in the first participant query.
Ordering the window by membership key kept the indexed search plan.

### Campfire appearance

Once’s profile controller and color scheme system suites passed 26 tests
and 142 assertions. TestBrowserAppearance checks device changes, explicit
overrides, cookie reloads, another tab, theme-color media and rendering
without JavaScript. The controls matched the reference arrangement at
390 and 1280 CSS pixels. The fieldset widths were 354 and 434 pixels
in both browsers. The crops differed in vertical padding. The original sidebar link failed Once’s
same-document check. Chromium now clicks HQ after a theme change in
another tab and follows Back and Forward. It checks document identity,
draft isolation and all four Cable subscriptions. Switching accounts
forces a fresh document and composer.

### Campfire device transfers

Once’s transfer, profile and QR suites passed 38 cases with 156 assertions.
[Transfer tests](../../examples/campfire/accounts/transfers_test.go) replay a ban and
password change after lookup. Removing the expiry check after session
creation let a four-hour-old link commit. A forced insert failure
[reported the route pattern](../../examples/campfire/web/transfers_test.go)
without the token. The application uses the account secret with a
separate derived encryption key and reuses the password session write.
Issuance costs one lookup. Redemption reads the key and user before
the transaction. No framework API or generated record changed.

[Chromium](../../examples/campfire/web/testdata/transfers.mjs) opened an administrator
recovery link in another browser context. macOS Vision decoded both
rendered invitation and sign-in QR screenshots to the original URLs.
The example uses go-qrcode for the modules. Only coordinates enter SVG.
Once caches every QR image for a year. Campfire excludes invitation and
session links from storage. Browser sharing used a stub. Physical scans,
native sharing, build size and allocations remain unmeasured.

### Campfire export discovery

Once at 8a58768a38d3 passed 59 import tests (204 assertions, zero skips).
Grail replays its two original ZIP fixtures for Slack room and day order,
Discord thread parents and bundled assets. Discovery reads at most 64 KiB
per Discord JSON file. Full entry reads enforce 512 MiB and asset callers
can lower that bound. Removing the extra byte check by Go overlay made
TestArchiveBounds accept an understated stream. These are per-entry limits.
Discovery does not validate message bodies or write rooms.

The message readers replay Once’s six Slack general posts and three
Discord channel posts plus a thread reply before attachment expansion.
The example owns both export formats. It uses the same source keys for
replies, preserves decimal Slack timestamps and sorts a day or channel
at a time. Disabling the sort by overlay failed TestMessageOrder and
TestSlackResume. The latter verifies interruption and replay of the
reader only.

Once’s Slack and Discord text suites passed 11 tests and 18 assertions.
TestImportMarkup replays the 18 comparisons with deterministic local
tokens. TestImportMentions checks signed identities and revoked visibility
through richtext.Scan. Campfire opts into mail links for display.
FuzzImportMarkup checks tags and signer counts before sanitization
(8 KiB input cap, 682,422 executions in 30s).
Removing escaping by overlay failed four seeds including a forged slot.

SQLite replay of the same fixtures produced ten Slack messages and five
Discord messages including file rows. A second pass fetched no files.
The Slack download was stubbed. Discord read its bundled attachment.
A trigger aborting the final origin insert rolled back people, posts,
attachments, boosts and search rows. Removing the locked lookup by overlay
made TestImportAtomicity fail with a duplicate key after two downloads
crossed the same barrier. TestResumeHistory interrupts between commits,
replays and recreates a deleted room. Source keys cascade on deletion.
Quotes only copy same-room text. Accounts without an address keep a NULL email.

The [Slack probe](../../examples/campfire/testdata/grail_slack_direct_test.rb)
ran with the upstream import suite (7 tests, 59 assertions). Before the
fix, TestSlackDirectMembers lost Otto from a direct room, created another
room for the reversed pair and reused the first room for Jason alone.
Lookup and creation now preserve the pair without admitting Otto to a
private channel or allowing his deactivated account to open the room.
Existing import origins are unchanged.

TestQueuedImport races two submissions by one admin and forces enqueue
failure to check rollback of the receipt and archive. TestStalledImport
expires a processing attempt, retries it and rejects late progress and
completion. Removing the attempt predicate by overlay lets the old worker
write. TestWaitingImport and TestImportFailures cover serialization and
archive retention on failure.

TestImportRedelivery aborted archive deletion after five messages committed.
The next poll used to acknowledge the job and strand the import. Recording
the job ID lets redelivery finish with five messages and no archive.
TestImportTakeover rejects stale writes and caught a competing job when
an overlay removed the ID check. The migration preserved an older processing
run and its archive across downgrade and upgrade. Once’s import and retry
suites passed 13 tests with 53 assertions.

TestImportStorageFailure removes a SQLite chunk from the ZIP directory or
a bundled attachment. Both polls previously reported success. Restoring
the chunk and retrying now preserves one message and both attachment parts.

TestImportHistory checks WebP portraits from stubbed Slack downloads and
Discord files bundled with backslash paths. TestImportAvatar interrupts
after posts commit, resumes with a single SQLite connection and changes a
password and profile photo during downloads. Removing the final eligibility
check by overlay caused a duplicate avatar insert. Grail applies the same
1 MiB input and 512 pixel bounds as profile uploads. Live CDN delivery
remains unverified.

TestImportAdministration covers multipart forms, duplicate requests,
retry, stalls and access. TestImportUpload streams a 2 MiB export past
the 1 MiB attachment limit. Rejected streams leave the body unread.
Once redirects to Room.original on completion. TestImportUpload caught
a redirect to a room the administrator had left. Grail picks the first
accessible room regardless of the last visit, or home with no memberships.
TestBrowserImports reproduced a second tab stuck on an unreadable archive.
Both Chromium tabs now follow a retry through processing and failure.
TestStalledImport aborts enqueue to prove the refresh rolls back, then
checks two retry requests publish once. The 390px browser run also covers
failed upload, replacement JSON export, room redirect and imported message.
Removing delivery authorization by overlay let TestImportSubscription
receive a queued refresh after
demotion. The import channel carries no record data.

TestBrowserImports and a live Once system test uploaded the same Discord
ZIP with bundled avatars. Both workers completed two channels, redirected
to the original room and removed the archive. The general room matched
on five authors in order and the attachment bytes. Once caches Otto on
his first mention without a photo. Grail also collects the avatar from
his later post so replay can resume interrupted downloads. TestImportAvatar
checks recovery and account ownership. Disabling archive deletion by
overlay left runs 1, 2 and 3 in storage and failed the browser test.
The normal deadline rules out timer-driven success. A separate Chromium
probe disconnected the consumer before polling the worker and reached
the same room through the 60-second HTTP refresh (62.13 seconds overall).

Once's live system test uploaded the Discord ZIP, marked the run
unreadable and retried. With dark mode and reduced motion, the picker,
reading and stopped screens matched Grail's six Chromium captures
at 390 × 844 and 1280 × 844 (ImageMagick RMSE 0). Run TestBrowserImports
with ONCE_CAPTURE set to a file prefix to capture the Grail side.
It also checks all seven menu languages, mobile bounds and Escape.
Registration shares the menu and document head. The comparison excludes
open menus, animations and the two different upload protocols.

Once redirects completed imports from Show. Grail's Show now chooses the
redirect or a typed `RenderView` in one action. Passing `run.ID` in place
of `run` via a build overlay failed compilation with the expected
`int64` versus `domain.ImportRun` diagnostic. TestRenderContract checks
layout, escaping, status and content type. Stockroom reuses the response
after staging notices. The two apps lost four lines, web gained ten
and one public function. No generated code or database calls changed.
Three 1,000-request samples of BenchmarkCreateRejected on Go 1.27.5
darwin/arm64 held at 295 allocations per request. Median bytes rose
from 16,226 to 16,242 and median time from 18.1 to 19.2 µs under
concurrent verification. These samples cannot establish a timing trend.

Once's Discord, Slack and profile suites passed 40 tests and 225
assertions. TestImportHistory first found synthetic addresses for three
Discord accounts and a Slack guest. Both exports now preserve missing
addresses as SQL NULL across replay. Replacing `IS` with `=` in the
session credential check made TestImportedSignIn reject the transfer.
TestBrowserImports opens the administrator's link in a second browser
context and saves a bio with no email. The optional email migration
round-trips on an empty database. Restoring NOT NULL requires every
account to have an address.

Once uses Action Text's attachment text for mentions and falls back to
the filename on an empty message. Quoting now shares the webhook text
policy while retaining the room check. Restoring the previous writer
by overlay dropped the @ in both TestImportHistory fixtures and the
escaped filename in TestImportedFileQuote.

The live Once Action Text sanitizer kept a room citation and a mail
link and removed a JavaScript URL. The reference importer passed 25
tests and 120 assertions. TestImportedFileQuote initially found both
links stripped on write. TestBrowserImports follows a Discord citation
in Chromium. TestGalleryProseBoundary keeps local links alone.
TestLinkPolicy checks all four combinations through archive conversion,
storage, display and editing. FuzzLinkPolicy checks the additional
destinations after HTML decoding. Three 5,000-iteration BenchmarkParse
reply samples on Go 1.27.5 darwin/arm64 held at 35 allocations and
6,272 bytes per operation with the default policy.

### Sign-in panel

[TestBrowserLoginTabs](../../examples/campfire/web/testdata/login-tabs.mjs)
opens two protected pages in one Chromium context. After a failed
attempt and a second navigation in the other tab, sign-in kept the
first path and encoded query, cleared the saved destination and let
both tabs use the session. Reading the query on retry lost the path.
Once passed 15 session tests with 48 assertions. Generated PostgreSQL
and SQLite shops passed with the destination read directly in the view.

TestBrowserLogin exercises both translation menus, a failed login and
return to the original query after success. With matching contact, version,
mail and account settings the dark Chromium captures matched Once at
390 × 844 and differed at two pixels at 1280 × 844 (normalized RMSE
0.0000721). All six import captures still matched. Once's Turbo reload
cleared both credentials after a 401. Grail retains the email and clears
the password. TestAccountLogo checks the public logo revision and the
absence of implicit administrator contact details.

The reset request and change forms matched Once pixel for pixel at both
sizes in dark mode with reduced motion. TestBrowserLogin follows the
SQLite worker’s email link in another browser context, changes the
hidden username and checks the token owner signs in, the old session
expires and replay fails. Removing the verified username failed
TestPasswordRecovery. The Once controller and browser run passed
12 tests with 52 assertions.

The sign-in GET reads branding and setup state in one query, down from
two for styles and setup alone. The named layout adds one PageAction
method and 11 framework lines. Both generated shops used it for New and
rejected Create while Show retained the default. Ignoring the override
by overlay made TestPageWithoutLayout load the broken default. Build
and allocation deltas unmeasured.

### Browser compatibility and sign-in

The Rails setup trace supplied cache counts 10 and 11 to exercise both
sides of the sign-in limit with the test environment’s null cache.
TestSessions caught the missing email on HTTP 429. Campfire retains one
escaped address, omits the password and gives a distinct retry hint.

The same trace found a one-shot checkmark on both email request forms.
TestPasswordRecovery and TestVerifiedSignup failed without it. Chromium
decoded the icon and found one confirmation status. The initial request,
verification and password entry screenshots at 390 and 1280 pixels stayed
byte-identical to the previous Grail captures.

Rails signup and verification passed 22 tests with 75 assertions.
Grail requires one value per scalar. TestVerifiedSignup caught a GET
accepting the first of two verification tokens. Both GET and POST now
request a fresh link, and repeated email fields enqueue no mail.

Once's session suite and a frozen-clock probe at one hour and one second
later passed (5 runs, 13 assertions). TestSessionActivity replays the
PostgreSQL refresh, rollback, revocation and ban outcomes on SQLite,
plus expiry and the microsecond boundary. Removing the timestamp guard
in a Go overlay let the losing request overwrite the device and failed
the competing refresh case.

A generated portrait shop used a Before filter only on Edit. All 45
user agents matched the locked Rails modern browser check and all
remained free to use Show. [TestUpgradePreview](../../examples/campfire/web/browser_gate_test.go)
and the [Rails trace](../../examples/campfire/testdata/grail_setup_trace_test.rb)
compare five iPhone preview requests. Before the fix, treating every
`bot` substring as a crawler returned Sign in for three upgrade pages.
The original 45 agents and four extra product and comment cases matched
Rails after the change. TestUpgradePage pins Once’s Opera 104 minimum,
the guest redirect before browser rejection, and version headers on both
responses. The Once session and setup suites plus the version trace passed
21 tests with 73 assertions. Chromium with a Firefox 114 user agent matched
the dark upgrade page pixel for pixel at 390 and 1280 × 844. This tests
the response, not rendering in Firefox 114.

[TestInstallHelp and TestNotificationHelp](../../examples/campfire/web/browser_gate_test.go)
and [TestPushSubscriptions](../../examples/campfire/web/push_test.go) caught
Opera labeled Chrome and missing Linux and ChromeOS names. Once identified
Opera via OPR and Linux via X11. Two external shop tests encoded a saved
Opera label as JSON without the private comment. Campfire drops 34 lines, web adds
60 and exposes ParseBrowser and BrowserInfo. No SQL or generated code
changes. Build and allocation costs are unmeasured.

TestBrowserPushBell showed Safari installation help in Chromium 159.
Once’s ApplicationPlatform also returned Safari for the captured
HeadlessChrome agent. Grail labels it Chrome for display. TestUserAgentInfo
keeps Rails’ minimum version behavior. A separate shop verified the
browser, version and system using the same agent.

TestSessionCredentialFence changes the password, email, status or role
after fetching the candidate. No stale candidate replaced an existing
session. Removing the digest condition by overlay admitted the stale
password and failed the test.

### Invitation signup

TestBrowserInvitationRenewal rejected an open form after rotation and
sent the second device to sign-in when the first took the address.
Dropping query escaping changed a plus to a space and failed the test.
Once’s users and join-code controllers passed 15 tests with 45 assertions.
First run, open and verified signup matched the previous template pixel
for pixel at 390 and 1280 after two frames for resize. All three use the
same upload partial as imports.

TestBrowserVerificationRetry followed worker mail after invitation
rotation and retained the verified address after a rejected name.
TestRailsMailLimits matched 20 decisions from Action Controller with
MemoryStore. Sharing the recipient counter across both controllers
incorrectly blocked the first three reset requests and failed the test.
Once’s verification, signup and reset suites passed 33 tests with
116 assertions.

Once’s users and verification controllers plus a Chromium signup probe
passed 23 tests with 84 assertions. In both apps, enabling verification
while a guest filled out the open form required email confirmation on
submit. With matching support and version settings, dark 390 × 844
screens matched for open signup, the email prompt and verified signup.
At 1280 × 844 normalized RMSE was 0.000059, zero and 0.000005 respectively.
TestVerifiedSignup covers retries, forged addresses, replay from a
second client and rotation before mail delivery. Restoring the error
flash for a successful request by overlay failed that test.

Rails defaults to `strict-origin-when-cross-origin`. Four Campfire
controllers and generated password resets use [web.SensitiveHTML](../../web/README.md#response-formats)
to suppress even same-origin referrers and set `no-store` before dispatch.
This replaces two local wrappers and per-action edits in the generator.
Removing the referrer header failed `TestSensitiveHTML` on 406 and 500.

The [Rails mail probe](../../examples/campfire/testdata/grail_account_mail_test.rb)
moved a user to an address with a pending invitation. Once delivered the
reset and reminder to the new address and still sent the join link
there. TestAccountMailAddressChange
checks Grail’s deliberate difference. A reset belongs to the original
account revision. Signup requests belong to the submitted address and
use current membership, so a new member gets sign-in instructions.
Bypassing the membership check sent a join link and failed the test.

All three Rails messages used the current account name, small logo,
dark mode and the same action URL in both parts. TestAccountMailLayout
caught the missing shared layout on all three Grail messages before the
port. Both apps preserved a plus address and the first name A&B in the
reminder. TestVerifiedSignup follows the link to the prefilled form.
Joining the three view errors removed six lines from worker setup.
An overlay breaking all three HTML templates reported all three paths
before polling. No new API or database calls. Build cost was unmeasured.

The Rails probe also delivered the original, unusable join URL after
rotation. Campfire drops that mail. TestAccountMailAddressChange caught
direct requests bypassing the controller’s address normalization.
TestLongRecipientLink checks the MIME round trip at the address limit.

Once selects the mailer action before enqueue. Rails renders it at
delivery. After a two-day queue delay, Once and Campfire both gave
recipients 15 minutes to reset and one day to join. A 30-minute policy
overlay caught stale text and HTML notices in Campfire. Generated shops
exercise a one-hour policy on both engines. Campfire rechecks the
recipient on every attempt. In
`TestAccountMailRecovery`, a failed SQLite acknowledgement after send
replayed the same message ID, switched a new member to sign-in mail,
and suppressed stale resets and retired invites. Disabling verification
also stopped redelivery. Removing either the reset revision check or
the verification policy check sent stale mail and failed the test.
Once's two mailer and two controller suites passed 23 cases with
100 assertions.

Shared web and worker settings passed ten race-enabled tests including
Chromium imports. TestWorkerCheck rejects a bad reset key before opening
delivery and ignores it when mail is off. Rails email and size tests
passed 12 cases with 50 assertions. `go list -deps` confirmed backup and
password recovery import neither chat nor the new settings package.

Before the fix, TestWorkerCheck accepted a sender with a non-ASCII Message-ID domain
and one with an oversized display name. Both fail encoding. Campfire
and generated password workers now use mailer.ParseSender once at startup.
Campfire lost seven application lines. Both generated shops delivered
with a display name and preserved the ID on retry. The change adds one
function and no database calls. Build cost was not measured.

### Account settings and logo variants

Once's account, logo and account user suites passed 19 tests with 88
assertions. Chromium checked that keyboard toggles preserve a draft name
and the saved settings survive reload. Grail refuses to remove the last
administrator. An unreadable preview header falls back to the stock
icon for that size. Restoring the second resize from the large PNG by
overlay failed `TestAccountLogo`. For Once's `moon.jpg`, generating
both sizes from one decode took 4.22 MB and 73 allocations per pair
versus 5.34 MB and 190 allocations through the intermediate PNG
(medians of three five-iteration runs on Go 1.27.5, darwin/arm64).

### Bot edits, imports and room navigation

Once passed 42 controller tests with 211 assertions. Grail previously
rejected avatar-only bot edits and sent both the home page and room
index to the remembered room. The index now selects the newest accessible
room in one query. A fault that queued the wrong import ID passed the job
count check and failed the new second-attempt assertion.
Seven user agents exercise notification instructions. Chromium opened
Chrome settings help after a simulated denial. The browser and OS steps
are Campfire copy, separate from Grail's browser version gate. Native
settings screens and delivery remain unverified.

### Profile updates

The Rails SQL trace omitted unchanged name and credential columns on
a bio edit. The handwritten SQLite update fired an unrelated trigger.
Using `Users.Save` adds 12 lines to profile editing and preserves a
concurrent edit to another field. A bio edit uses five driver calls
including begin and commit. Repeating it skips the write and uses four.
The session read checks the original
credentials inside the same SQLite transaction. Removing the address
comparison failed TestProfilePartialUpdate. TestProfileEmailConflict
distinguishes a submitted duplicate from a trigger hitting the same index.

TestBrowserProfileEmail and a two-session Rails probe kept both devices
signed in across an email change. A stale bio form would restore the
old address, so both applications rejected the whole edit. Requiring a
password whenever the form included an address broke the fresh retry.

Once permits uploaded files and multi-parameter attributes through strong
parameters. Grail accepts flat form keys. Before `TestProfileParameterShapes`,
a name paired with `user[password(1)]` could redirect as a successful edit.
Both form encodings now reject the whole edit with 400. The profile route
also rejects JSON, where Once redirects with a missing-challenge alert.
`TestProfileRotation` replaces the digest with a trigger before the new
session insert, then separately aborts the disconnect broadcast after
commit. Only the second case leaves the new password and session in place.
Removing the digest check from the insert by overlay let a superseded
password start a session and failed the test.

### Campfire installation

Once’s profile and avatar suites passed 28 tests with 136 assertions.
`TestInstallHelp` replays the Edge user agent from Once. `TestAccountLogo`
checks the public manifest before setup and after branding changes.
A Rails probe and six logo tests passed 38 assertions. Both head icons
follow the logo across upload and deletion. Grail uses the image revision
instead of the account timestamp. The session query supplies both icon
and stylesheet versions, keeping logo SQL out of chat.
`TestBrowserProfileMemberships` uses synthetic install events in Chromium
to check prompt consumption and dismissal after installation. It does
not install a native app. A compiler overlay treating string equality as
an emptiness check failed both branches of `TestStringConditions`.

### Overlapping archive uploads

Once's import controller and model passed 10 tests with 41 assertions.
Once and SQLite Inventory authorize a direct upload with a signed grant.
Campfire streams a session-bound POST with CSRF protection. Keep that
route in the app because only administrator archives may exceed the
form limit. TestImportUpload checks both form encodings and unrelated
POSTs. TestOverlappingImports changes roles after the first byte. This
reproduced a 500 before the controller reused its moderation response
for a 403. With two uploads in progress a third gets 503 without a body
read. The first commit wins the archive, job and both redirects.
Disabling the in-transaction check by overlay sent the slower tab to
`/account/imports/2` and failed the test.

### Controller form helpers

In six live Action View cases, a file field in the current or nested
builder set multipart encoding on the outer POST or PATCH form. Text
alone left it off. Chromium sent the file on click but dropped it on
`requestSubmit()` with a button-only override. The [generated shop](../../cmd/grail/testdata/scaffold.mjs)
now saves the uploaded review body both ways on SQLite and PostgreSQL.
Both also exercised the [portrait guide](../../examples/guides/web/content/portrait.md).
Campfire’s signup, logo, bot and import browser tests passed under race.

`Submission.WithFiles()` and the `Multipart` flag let one form partial
serve both cases. Campfire deletes one four-line partial. The scaffold
adds 62 bytes on one existing line. Web gains 11 lines, the web and
browser tests gain 24, and no SQL changes. Build time, binary size
and allocation deltas remain unmeasured.

TestRailsButtonTo compares all five verbs with Action View.
TestControllerSubmissions checks local actions, rejection and the current
request token. TestNewApp exercised generated shops on both engines.
Stockroom's status fixture initially supplied neither a subscription
action nor a request. TestStockStatusAcrossPages now checks each form's
token count and the delete override.

In three 500-iteration BenchmarkBoostButtons samples on Go 1.27.5
darwin/arm64, 50 custom buttons took 137 µs and 1,775 allocations with
the partial, 237 µs and 3,969 with a Go block capturing HTML and executing
a second template. Direct controller methods replace Forms() with two
net additional exports and ten Go lines. Generated templates lose one
call per submission. Stockroom's BenchmarkCreateRejected (three samples
of 4,000) went from 295 to 290 allocations and 16,242 to 16,106 bytes.
Median time rose from 22.7 to 23.6 µs under concurrent verification.
No SQL changed. Build time and binary size were not measured.

### Retained topic authorization

Once checks membership on subscription. Its 31 channel tests passed
(53 assertions). Rails defers confirmation until subscription succeeds.
Grail also authorizes each delivery. TestForward and TestForwardPostgres
revoke access after the first of three queued messages. Removing the
delivery check by overlay leaked subsequent messages in TestForward and
TestStockChannel and a refresh in TestImportSubscription. Chromium passed
composer, presence and import workflows. A check cannot retract a frame
already authorized for sending.

TestStreamReplayPostgres resumes one retained ID during another
reader’s lookup. It checks current author visibility, edits, attachment
removal, deletion and revocation before transmit. An overlay that sent
a rendered value despite a delivery error leaked “hello photo” to the
revoked reader and failed the test.

[TestBrowserStreamRevocation](../../actioncable/revocation_test.go) blocked two
PostgreSQL lookups during replay, replaced one membership without a
notification and resumed both. The Rails client in Chromium received one
caption on the retained subscription and one rejection on the old one.
The same faulty delivery overlay sent the caption to both. Three race
runs and the original PostgreSQL browser check passed.

[TestBrowserRoomResubscription](../../examples/campfire/web/testdata/room-resubscription.mjs)
connects the Rails client to two SQLite rooms. Replacing one membership
without a disconnect rejected the old subscription. Subscribing anew
succeeded. Removing that membership while offline made Rails’ automatic
replay fail for that room alone. Only the other room delivered frames.
Ignoring the membership ID produced a message instead of a rejection.
Once passed eight channel tests with ten assertions.

Four Campfire channels traded a local wrapper for `Forward` (16 fewer
application lines, 21 more framework lines, one public function, no
generation changes). Subscription and each message still call the
same policy once. The web archive grew 1,634 bytes over 222,713,212.
Four 200-iteration SQLite samples per version on Go 1.27.5 darwin/arm64
measured 195 allocations per subscribe, broadcast, receive and close
before and after, 9,348–9,386 bytes and 143–149 µs across both.
Edit time and production binary size remain unmeasured.

### Campfire file and request access

Once passed 24 controller tests with 85 assertions. Grail checks the
session on multipart writes and membership on each range read. The
[case map](../../examples/campfire/testdata/controller-cases.txt) records the
differences in token handling, file URLs and range delivery. Chromium
saw a missing poster before the video worker and a PNG afterward.
Bypassing the IP ban for POST in a Go overlay made TestBannedAddress
return 200 where the test required 429.

### Ambiguous flat controls

FuzzFormControls found `item[active]0&item[active]=0`. The partial edit
rejected the suffix but the complete form accepted it. The independent
oracle now requires both to reject it. The saved input failed against
the old binder. The shared key check passed 10,672 fuzz executions,
multipart field attribution and Stockroom's product editor. Rails
Strong Parameters permits numbered components for multiparameter
assignment. A flat Go control has no such assignment.

### Once message delivery and cached reads

Once's messages and cached responses suites passed 42 tests and 280
assertions. Before the fix, posting to a deleted room returned a plain
404 for both HTML and Turbo. The typed responses now explain why the
composer is unavailable without revealing whether the room still exists.
Chromium's delivery test keeps failed text and file entries visible.
The [controller inventory](../../examples/campfire/testdata/controller-cases.txt)
now checks all 375 cases, including the differences in whole-page reuse
and compression described under private HTML revalidation.

The upload regression caught a second plain 404 before file decoding.
Both Chromium delivery tests passed with the original deadlines. A
cached shortcode revalidated after emoji creation and removal while
literal CSRF names survived unchanged.

### Once library comparisons

Across the [library inventory](../../examples/campfire/testdata/lib-cases.txt),
Once passed 118 of 119 cases with 471 assertions on macOS. The remaining
case passed separately on Linux. All 47 mapped Grail tests passed
under race, including Chromium. Two checkpoint child startups previously
missed the one-second deadline under load. Replaying seed 42498 passed
all 16 checkpoint tests.
Removing the join closed the maintenance pool during an active tick.
Before scrubbing malformed names, a search for the replacement character
missed the corresponding imported name.

A fresh SQLite shop and Campfire checked local and SMTP worker setup.
The five Action Mailer comparisons passed. Returning the QUIT error
after successful submission failed the loopback test with EOF.
No live provider or inbox was involved.

Once image loaders (config/initializers/vips.rb) passed 16 cases.
`bin/rails test test/lib/vips_loader_policy_test.rb -v` skipped NIfTI
because Homebrew libvips lacks niftiload. In a Debian container, build
libvips 8.16.1 with `-Dnifti=enabled` and libnifti-dev. Confirm
`vips -l` lists niftiload, then run the original test with `-n /NIFTI/`.
A standalone Minitest harness supplied the Rails test DSL and ran the
two Vips.block calls from Once's initializer with ruby-vips 2.2.5.
All three assertions passed. Before explicit codec selection, importing
BMP and TIFF enabled both and a foreign header parser ran on uploads.

The media worker uses a specific FFmpeg demuxer and decoder list for
each additional still format. A separate Go module passed libvips
8.18.7 TIFF, AVIF and HEIC samples through Upload.MediaType and Prepare
with FFmpeg 9.0.2. All three returned 128 × 64 PNGs. Chromium posted
TIFF as scan.bin, saw the preview arrive and downloaded the unchanged
original. Opening that search result failed with EncodingError. Rails
Campfire’s lightbox loads the original. Grail retries once with the
processed preview. TestBrowserMessageMedia checks the 128 × 64 viewer
and original download URL in Chromium, Firefox and Playwright WebKit.
TestBrowserMessageFiles checks that PNGs open at the original URL.
TestRepairStillImage rejected a partial output and
rebuilt the missing preview after a simulated decoder upgrade. Selecting
TIFF for HEIC in an overlay failed TestStillImage.

Four tiled HEIC samples originally returned only the first tile. The
external module now checks six HEIC files, including a cropped grid,
embedded thumbnails and a 1920 × 1280 grid scaled to 1200 × 800.
HEIC and AVIF grids made with `heif-enc --cut-tiles 64` preserved a
blue first tile and red last corner at 190 × 122. Forcing the first
stream in an overlay failed TestTileGrid. HEIC and AVIF add a probe
before decoding and a second for grouped streams. Metadata rotation
on tiled images remains unverified. Once passed 26 attachment, avatar
and custom emoji cases with 61 assertions. The mapped Go tests passed
under race with Chromium.

Campfire adds 20 net production lines and reuses the video job,
publication transaction and one original read per MiB. Each eligible
still adds one enqueue and a worker pass. The framework adds 71 net
production lines and one optional predicate, media.StillImage. Tests
add 127 lines. Generated code is unchanged. Build time, artifact size
and allocations were not measured.

Once's two audio analyzer tests passed. The external shop measured
2.008 s for voice-note.webm and 2.024 s for tone.mp3 and rejected a
playlist. Removing the container fallback failed TestAudioDuration.
TestAudioPublication replaces a file during analysis on a one-connection
pool and checks that the late duration never appears.

Once's private network guard passed 24 tests and 51 assertions.
Before the fix, a one-second lookup ran to the caller's one-minute
deadline, an empty reply looked blocked, IPv6 won on dual-stack hosts
and the public NAT64 fixture failed. The OpenGraph deadline test also
caught a seven-second default overriding the caller's ten-second budget.

Once's two Action Text extension suites passed 14 tests and 171
assertions. The archive matrix checks both encodings with independent
image and link failures. Chromium opened archived previews. HTTP tests
verified the Rails 7 signature exception in D107.

Once's generate-secrets produced padded keys that failed the original
Grail decoder. The worker accepted the pair after the fix and Ruby
validated a Grail pair. [TestVAPIDKeys](../../webpush/key_test.go) failed
with the old decoder. A generated shop matched the web and worker
identities. Chromium passed registration, bell and delivery checks.

Once Web Push passed 22 tests and 70 assertions. Ten race runs covered
pinned reuse, disconnects, wrong certificates and lost replies. Removing
idle cleanup saved one dial and failed TestPushReconnect. The generated
stock shop checked cancellation. Two and four devices each required one
badge read. On macOS a standalone Chrome 159 worker returned no native
notifications with permission granted. Chrome's own notification backend
passed three delivery runs. Chromium passed twice.

TestPushDeviceFailures reproduced a worker crash on a provider panic
and one report for two devices returning the same error. Like Once’s
WebPush::Pool, Campfire isolates each send. Both failures reach the
reporter and the healthy device receives one delivery. The worker
keeps the panic value out of reports.

TestPushWorkerShutdown stopped the worker inside the final device send.
The original poll acknowledged the job and lost the notification.
After grace expiry the worker now releases the claim with its attempt
budget intact. A provider timeout on restart still finishes the job.

Once push models passed 30 tests and 99 assertions. A separate delivery
probe returned “David: Hi @Kevin”. TestRoomPush caught the missing @
and a payload built for an empty audience. It now passes with the
plain-text path shared by quotes and webhooks. The worker rechecked
stored endpoints and changed DNS answers under the race detector.
Zeroing the post time for direct messages alone failed TestRoomPush.

Rails Campfire passed all three notification dismissal cases and a
[probe without the read broadcast](../../examples/campfire/testdata/grail_notification_test.rb).
With a stalled WebSocket, Chromium timed out waiting for Grail to close
the opened room’s notification. TestBrowserPresence checks the server
timestamp just before the room snapshot, a post one microsecond later
and another room. Remote reads still use the committed read time.

A 1,500-rune author and “hi” exceeded the push record in Once (4,647
bytes direct, 4,658 shared) and Grail (4,631 direct). TestPushPayloadSize
now encrypts notifications with 200 code points each for room, author
and excerpt, including JSON escapes. [Truncate](../../richtext/README.md)
also replaces the separate preview and imported quote implementations.
A fresh SQLite shop used it for product summaries. Unlike Rails it clips
a marker longer than the limit.

Once bot and webhook models passed 20 tests and 43 assertions.
TestWebhookFailureLog reproduced identical error types for four
transport failures. The allowlisted worker field distinguishes six
outcomes without the test credential. TestBlankWebhook checks both
room types with delivery disabled.

Once record and response caches passed nine tests and 37 assertions.
TestMessageSnapshot warmed a card, committed an edit on another WAL
connection without changing the timestamp and verified the next HTTP
read. The snapshot, fragment, access and memory tests passed under
the race detector. See D60 for the difference in caching strategy.

Once room counter suites passed 17 tests and 84 assertions. With the
insert trigger missing, startup left one stale room and two triggers.
TestCountRecovery checks the SQL restore before boot and the repair
after a foreign write. TestCountRepairTransaction caught an overlay
that checked names alone. Five race runs and three after tightening
the restore check passed, along with the server and worker boot tests.

[TestBackupRecovery](../../examples/campfire/backup_test.go) restored a
queued Discord import from a copy taken by `bin/grail db:backup` during
an uncommitted deletion. The restored worker
imported both rooms and found no second job. A plain file copy missed
the WAL and failed the poll. With a previous database’s WAL beside the
destination, reopening a successful backup returned “previous” instead
of “current”. TestBackupStaleWAL places that WAL after the first path
check and verifies refusal, cleanup and unchanged WAL bytes.
Once's prepare-backup script preserved
room, user, message and migration counts and passed integrity_check.
[TestRestoredMailIdentity](../../examples/campfire/backup_mail_test.go)
replayed a queued reset and issued new resets and invitations on both
sides of a restore. Job numbers left three files for five deliveries.
Random IDs stored at enqueue preserved all five, including one copy of
the replay. Once also gave two separate resets distinct message IDs.
Fresh PostgreSQL and SQLite shops preserved IDs across retries and
changed them for new resets. Stockroom passed its PostgreSQL restock
and acknowledgement tests under the race detector.
Offsite durability and provider reconciliation remain untested.

[TestRepairPreviews](../../examples/campfire/chat/repair_test.go) resumed across
two pages after a failed write and skipped damaged originals. Removing
the file ID check put the old preview on a replacement. The [Once probe](../../examples/campfire/testdata/grail_variant_repair_test.rb)
ran both image maintenance scripts with a reduced pixel limit and again
generated the missing thumbnail after restoring the limit.

### Campfire link previews

Once passed 33 Open Graph tests with 89 assertions. Without a charset
its document parser reduced `café 茶 🐦` to `caf` plus spaces. Grail
keeps the text. TestPreviewDocument caught the malformed description
from Once before cleanup. TestPreviewResponseLimits rejects one byte
over the limit even when the server advertises one byte.

### Campfire account access

Once passed 35 account, session and user cases with 82 assertions.
TestBanAddresses reproduced nine unwanted bans from directly stored
sessions and a missed IPv6 match. Rechecking addresses during session
deletion fixed both. TestBanRollback aborts the subsequent insert and
checks that status and session survive. Both passed twice under race.

### Campfire password changes

The Rails setup trace and TestBrowserLogin both left the profile unchanged
when another tab signed out before submission. Rails integration redirected
to sign-in. Chromium received 403 for the stale Grail form. A fresh visit
and emailed reset in another tab restored the exact profile query despite
a background fetch, then cleared the destination cookie. Forcing reset
to redirect home sent Chromium to `/rooms/1` and failed the check.

Rails Campfire’s [live reset probe](../../examples/campfire/testdata/grail_setup_trace_test.rb)
accepted an issued link after an email change. Active Model checks the
password salt. Grail also checks the recipient so the previous mailbox
cannot read the new address or reset the account. Omitting the email
from `resetFor` failed TestSessionCredentialFence at address lookup.
TestPasswordRecovery checks all four routes with mail disabled and a
valid outstanding link. Ten account and web tests passed under race.

Rails Campfire limits invitation email requests in
`Users::EmailVerificationsController`. Its signup action has no separate
ten-attempt quota. With a memory store, three malformed addresses cost
no attempts, the fourth request for one mailbox was blocked and the
eleventh valid request from one IP was blocked (39 assertions).
TestVerifiedSignup matched both thresholds and checked the queued mail.
TestSessionQueries counted two statements on oversized ASCII and multibyte
passwords versus three on a normal failed login. Both passed under race.

Rails Campfire with a memory cache and TestResetAccess both blocked the
fourth mail request for one address and the eleventh combined request
from one IP. Excluding updates from the IP limit failed on attempt 11.
Grail also trims address whitespace before counting. Loading branding
only for rendered forms cut SQLite statements from 3 to 2 for unknown
addresses, 4 to 3 for known addresses and 10 to 9 for a successful reset.
Ten focused tests passed under race, including Chromium login.

Once passed 20 user and password reset cases with 64 assertions.
TestResetRace releases both requests after both lookups. Removing the
digest predicate from the update let both resets commit and failed the
test. Two race runs passed with the predicate restored. Registration
accepted an all-whitespace password before sharing the reset check.
Once disables model password validations. Grail enforces the 72-byte
bcrypt limit on the server even for multibyte input.
[Campfire](../../examples/campfire/web/testdata/reset-retry.mjs) and both
[generated shops](../../cmd/grail/testdata/passwords.mjs) reject 73 bytes in
Chromium, show the reason, clear password fields and accept 72 bytes
through the same form. TestNewApp reports one Playwright comparison
after the generated password, session and scaffold flows pass.

Rails Campfire checks token expiry at lookup. TestResetExpiry holds
SQLite’s only connection between lookup and replacement until the exact
15-minute deadline. Moving the final check ahead of the wait committed
the late reset. With the check inside the transaction the password and
original session survived. Expiry and competing resets passed three
times under race. Rails passed four model cases with ten assertions.

### Campfire room membership

Once passed 31 room and membership cases with 75 assertions. Before D119,
TestMembershipRevocation timed out waiting for an idle socket reset.
Two race runs now verify two sidebar refreshes and one reconnect, room
deletion rollback, concurrent visits and one read for direct lookup.
PostgreSQL and SQLite socket tests exercised mixed reconnect flags.
Chromium passed moderation, delivery, presence and room membership.

### Campfire emoji and attachment lookup

Rails Campfire shares upload previews across avatars, logos and emoji
and supplies the image limit from CustomEmoji. Its model, account
controller and browser suites passed 22 cases with 114 assertions.
Before sharing previewImage, Chromium could still fetch the emoji blob
after decoding. TestBrowserCampfire checks release, fallback on decode
failure and retaining the selected image after a name conflict.

Once passed 11 cases with 30 assertions. A whitespace-only filter
returned zero suggestions before the fix and 20 afterward. Two SQLite
race runs checked catalog changes on existing messages, creator removal
and D107's rejection of unverified references. Upload and duplicate name
tests passed under race. The older 14b7f40 external run failed on push
delivery and involvement. The current push browser check passed twice.

### Composing SQLite writes

Once passed ten creation, mention and pagination cases with 60 assertions.
Replacing the nested savepoint with a direct callback left one message,
file, part, search row and counter increment after the unread write failed.
TestMessageCreation detected all five before the parent committed. The
unmodified run also verified rollback after successful release. Both
engine histories, SQLite inventory, schema, record and job suites passed
under race. Chromium recovered missed messages and paged across reconnects.
The involvement check that failed at 14b7f40 passed on the current tree.

### Campfire search across rooms

Once passed 18 search and message tests with 62 assertions. TestSearchRooms
measured five SQLite reads across 20 rooms, down from 62. Removing the
room predicate exposed Grace in the second room and failed the test.
TestSearchPlan confirmed indexed membership, file and emoji lookups.
Chromium search and the Rails plain text comparison passed.

### Campfire video tracks and posters

Once passed 18 cases with 49 assertions. Before the fix, TestVideoTracks
accepted cover art alone and skipped conversion for H.264 4:4:4. A separate
Go client ran FFmpeg on Once’s MP4 and two MOV fixtures. Only the MOVs
needed copies. A black-to-white 4:4:4 clip produced a white poster and
a playback copy. Deadline, pixel, upload, edit, publication and Chromium
media tests passed under race.

### Campfire import comparisons

Once passed 51 cases with 170 assertions. TestDiscordAccess first found
no account for a person listed only in mention metadata. Both apps grant
new accounts membership in open rooms. The regression verifies that
account and excludes it from the imported rooms. The race run covered
separate channel uploads, thread visibility, mixed-case Slack identity,
broken downloads, retries and Chromium progress. The [inventory](../../examples/campfire/testdata/inventory.rb)
checks all 994 case locations across 146 files against named tests.
Behavioral comparisons still require reading the assertions on both sides.

### Direct room cutover

Once passed 13 direct room checks with 42 assertions, including two
probes confirming it reopens a group after a ban or deactivation.
Grail keeps history available but rejects stale selections. Before
the fix TestStalePingSelection got 302 instead of 422. Counting all
requested IDs and matching active IDs separately preserves the group
identity. Counting only active IDs redirected to a smaller group and
failed the test. SQLite probes account primary keys. Chromium exposed
Turbo reloading the old room on a 422 when the layouts tracked
different session metadata. TestBrowserRoomPeople now checks the
remaining selection and opens the new ping after confirmation.

The [Rails picker and settings probes](../../examples/campfire/testdata/grail_ping_test.rb)
passed 50 assertions. In both apps the two recipients saw their own
group labels without leaving the room. TestBrowserGroupPing passed
three times under race and missed Jason’s A+D link when an overlay
skipped his directory broadcast. TestStalePingSelection caught the active directory
dropping a participant after both ban and deactivation. Existing pings
now read retained memberships in the same snapshot as viewer access.
New pings still require active recipients. At 1280 and 375 px Chromium
showed the same two names and centered Delete Ping button in both apps.
Avatar colors and initials differed, and Grail’s mobile cards were 6 px
shorter. Dismissing the confirmation preserved the group after reload.

The PostgreSQL port passed TestDirectConcurrency and TestDirectRoomLock. Their
replacements keep twelve competing writers in TestDirectRoomRace and
check exact participants and missing IDs in TestDirectLookup and
TestDirectRoomOwner. Accepting sqlite.DB in RoomChange.Save lets the
caller roll back room creation with related work, without a second API.
SQLite reserves the writer even on a hit. A deferred transaction let
a second writer in and failed TestDirectRoomOwner. PostgreSQL retains
row-level concurrency. Removing LockOf from arel.TestJoinedLockScope
locked the joined row too. Both unmodified runs passed under race.

### Account settings cutover

Rails Campfire's browser saved each of four switches independently
(`grail_settings_test.rb`). TestBrowserAccountSettings exercised all 16
combinations, checked submitted checkbox values and kept an unsaved name.
Before restoring focus at frame replacement, Tab skipped Voice notes.
TestBrowserSettings and TestSettingPairs also passed on PostgreSQL.

Once passed ten controller cases with 52 assertions. Before the fix,
TestAccountSwitches received 302 for a lone checked value. URL-encoded
and multipart failures now leave all settings intact, including when a
file shares a switch name. Chromium, the external listing editor and
verified signup passed. TestRequestReport preserved request correlation
and excluded a private query token on database failure.

### Campfire process shutdown

The PostgreSQL TestShutdownEndsEvents and TestWorkerReport passed under
race. In Once, TestServerLifecycle verifies Rails' server_restart frame,
reconnect flag and normal socket close on SIGTERM. TestWorkerReport
checks that the SQLite worker parks the failed job, logs its request ID
without the payload and unregisters. Both passed under race. Removing
socket shutdown produced a remote disconnect. Removing request_id from
the log failed the correlation check.

### Campfire attachment streams

The [Rails viewer probe](../../examples/campfire/testdata/grail_attachment_test.rb)
and [Grail browser test](../../examples/campfire/web/testdata/files.mjs) use the same
284 × 312 PNG at 390 and 1280 CSS pixels. Both show a 142 × 156 thumbnail.
Grail's 173px Close button wrapped on phones. The viewer now uses the
Campfire icons with accessible names and keeps progress and retry text visible.

Once uses blob URLs for downloads and shares. Chromium reproduced a
stale Grail link returning a replacement under the previous filename.
The room now links to the displayed file ID. [TestBrowserMessageFiles](../../examples/campfire/web/testdata/files.mjs)
checks the old links, the new bytes and the unavailable quote on reload.
Removing the ID predicate returned 200 instead of 404 in both
TestReplaceMessageFile and TestVideoPlayback. Playback passed in
Chromium, Firefox and Playwright WebKit.

Once ranged downloads and message creation passed 10 tests with 47
assertions. The six required PostgreSQL file cases passed under race.
SQLite TestLargeMessageFile reproduced a rejoin completing all 2.5 MiB.
Pinning the membership with the file stops rejoin, replacement, removal
and purge at the next part. SQLite buffers 1 MiB where PostgreSQL starts
with a 512-byte sniffing prefix. TestAttachmentAccess checks ranges and
revocation. TestMessageCreation reads an upload inside the transaction
while a second connection sees neither file nor side effects. Both
passed under race, as did stalled transfers. A populated rollback and
rebuild kept the visit, unread timestamp and involvement with no FK errors.

### Campfire account and directory authorization

Rails Campfire scopes directory listings with `visible_to` but looks
up profiles with `User.find`. The [profile comparison](../../examples/campfire/testdata/grail_member_profile_test.rb)
passed 40 assertions as administrator and member. TestBrowserModeration
formerly reached a 404 from a retained post. A departed author's profile
now shows their name and portrait. Grail keeps banned profiles admin-only
so a direct link cannot resurface a banned bio to other members.

Once's account, session and user controllers
passed 38 cases with 138 assertions. SQLite TestSessionSnapshot reproduced
a member request gaining controls and email access after revocation
and promotion. Viewer reads now require both the authenticated role and
the live role in the same queries. Demotion, promotion, session activity,
directory and Chromium moderation and account settings passed under race.
The PostgreSQL session tests remain required for joined record revisions
and statement counts. The SQLite viewer is a read-only projection.

Rails Campfire's SessionLookup checks the cached session owner's active
status. The prototype's single eager load is specific to its PostgreSQL
implementation. Both applications redirect a previously successful sidebar
request to sign-in after a ban or deactivation with the cookie still set.
Rails passed 15 session tests (48 assertions). Removing the active status
predicate in SQLite made TestResetAccess return 200 instead of 302.

At 1280×844 and 375×720, Once fills the profile panel with the ban
and unban controls and insets the message button. TestBrowserModeration
caught a 115px desktop ban button against Once’s 438px. It checks both
widths and verifies that banning removes messaging and account recovery.
The Once user, profile and ban controllers passed 45 tests (199 assertions).
With a text POST held until member removal, both browsers stopped Cable
retries, redirected to sign-in and left history unchanged. Requesting
reconnect on either ban or deactivation failed TestBrowserModeration.
In both apps a disconnected reader recovered an edit alongside two
removals and retained an untouched message. Grail also discarded an
unsent edit on a removed message. The [Rails probe](../../examples/campfire/testdata/grail_moderation_browser_test.rb)
and MessagesRemovedWhileAwayTest passed 31 assertions.

The [Rails navigation probe](../../examples/campfire/testdata/grail_profile_navigation_test.rb)
returned both roles from settings to their profiles and preserved a search
query with punctuation. TestBrowserTransfers previously returned admins
to `/`. Only the edit link now sends a same-origin referrer. Settings still
send none. TestBrowserModeration and TestBrowserSearch follow Back without
JavaScript to directory page two and the original bookmarked search.
TestProfileBackPath checks the fallback for a self-reference or foreign origin.

### Message administration

The 375 and 1280 pixel comparisons covered active and banned profiles,
inline edits and search results. Both apps remove transfer and messaging
controls on ban. The Rails fixture’s one-line bio adds 22 pixels.
Grail keeps Discard between Save and Delete so the same link works in a
standalone editor. Rails places it beside the bubble and adds a hidden
Cancel link. Both show 12 results for `salt AND` with the latest at the
bottom. Grail’s long room names truncate inside the card.

Once checks Current.user.can_administer? before processing edits
(56 message and bot controller cases, 291 assertions). Before the fix,
TestBotEdits read rejected bodies and TestReplaceMessageFile returned
400 for duplicate captions from a reader. Browser forms now check edit
permission before field binding and bots before reading the body.
This costs one permission query per update, replacing the membership
query on browser file edits. Moderators need both the authenticated
and current roles. Removing the writer check let unauthorized updates
and deletes reach the renderer in TestMessagePrivileges.

Rails ParamBuilder kept the last repeated message body. Both Grail ports
reject duplicate scalars and file collisions on create and update. Running
TestMessageParameterShapes with last-value binding produced 303 instead
of 400. Once has no format or remove_attachment field from the prototype.
Browser and bot writes share the upload lifetime around the draft save.

Once denied an edit after demotion in an open room (seven live
assertions). TestBrowserModeration checks 403 on open, delete and save,
preservation of the draft and continued access to the member's own
editor. Chromium caught a stale Edit link when the administrator flag
survived denial and a misleading “Could not save” on refused deletion.

### Editor frame selection

TestMessageEditRollback is required on both engines. PostgreSQL cancels
ROLLBACK. SQLite loses its reply after rejecting an invalid reference and
undoing the file write. Both return 422 on clean rollback and a generic
500 with one report containing both causes on failure. Removing the
single-cause check in Messages.Update returned 422 and failed the SQLite
test. Once's 25 message controller tests passed 186 assertions.

Rails checks message administration before rendering. Grail's editor
reads permission and content together. The typed page and invalid draft
now use the same read without a filter or controller field. Rooms,
moderation and messages share the 403 decision. Replacing `report.IsOnly`
with `errors.Is` hid a failed rollback on a denied editor GET.
TestMessageEditRollback saw 403 where it expected 500 and both causes.

At 640 pixels, Rails Campfire's More options overlapped the upload
controls. Enter opened the menu but a click missed. TestBrowserComposer
opens it by click and checks the center of each visible tool against
the browser's hit target. Grail uses Campfire's compact buttons and
caps spacing by editor width so Lexxy can manage overflow. The 375,
640 and 1280 pixel captures also show save, discard and delete.

Both Campfire TestMessageEditFrame cases and PostgreSQL's 16 TestEditDocument
cases passed under race. SQLite checks text and attachment GET and 422
responses with five frame IDs including no header. It checks CSRF, Vary,
escaped input and filenames, and the original preview after a rejected
replacement. Removing the standalone viewer failed the direct GET.
The Rails composer probe and Chromium agree that focusing a narrow draft
hides Search and the hint, and desktop formatting opens below the text.
The previous Grail build failed the focused Search check. Moving the
voice preview on focus broke the Play click in TestBrowserVoiceNotes.
Anchoring the preview fixed it. Chromium also
passed message identity. An external shop rendered a basket by itself or in a
layout. An overlay accepting any nonempty ID failed web.TestPageInFrame
on item_01. The live editor keeps its draft when a Turbo save fails.

The Rails composer probe and TestBrowserMessageIdentity check bold and
emphasized text, literal angle brackets and a quoted client ID on live
append and edit, room history and the standalone page. Rails hides the
standalone edit frame. Grail shows the message. Removing emphasis only
on live replacement failed the Chromium check for `message-content em`.

The Rails composer probe and TestBrowserComposer check Escape from Save
and Delete. Grail previously ignored Escape on both. With Delete focused,
Ctrl+Enter still saves the text edit. The tests also check separation
between Close and Delete at 375 and 1280 pixels. Grail keeps Close below
the text to preserve editing width on narrow screens.

In a 24-post room, opening Post 12 near the top left the Grail editor
centered at y=145 on a 720px screen. Rails scrolls it into the middle.
Both browser probes now check the editor at 1280×720 and 390×430.
Grail centers within the room’s scroll padding and skips animation when
the reader requests reduced motion.

### Deleting a message

Once destroys the message and broadcasts its DOM target. Five Once
controller cases passed for member, administrator and bot access
(21 assertions). TestRemoveUnrenderableMessage reproduced a Grail bug
where loading the editor blocked both permission checks and deletion
for a deeply nested message. Removal only needs the ID.

A [forced presentation failure](../../examples/campfire/testdata/grail_presentation_test.rb)
left a blank card in Rails and kept both neighbors and the editor available
(30 assertions). TestUnreadableMessage first returned 500 on history.
Campfire shows **Message unavailable** so readers can distinguish a
damaged import from an empty post. It preserves the source until an
authorized edit or deletion. [Two Chromium sessions](../../examples/campfire/web/testdata/repair-messages.mjs)
saw one replacement and one deletion without reloading.

SQLite renders inside the write transaction. TestTurboChangeRenderFailure
checks that a missing template leaves the response untouched for a
generic 500. The test caught an overlay that committed
the deletion despite returning the render error. A clean retry deletes
the row and broadcasts exactly one copy of the HTTP response body.
Chromium passed remote deletion during editing, file selection and upload
failures. The upload-and-manage process was killed in the combined run
and passed alone with the same binary and timeout.

### Campfire history access and revalidation

Eight required web checks and 15 counterparts passed under race. Rails
passed 41 route, profile and sidebar tests with 276 assertions. Keep the
page and cookie staging failure, snapshot and route precedence cases.
TestAssetSnapshot now sends a real validator between two builds at one
logical URL. Forcing a constant tag returned 304 for changed CSS and
failed the test. This guarantee lives in `web` after fixture removal.

TestHistoryAccess checks active membership in all five history snapshots.
[Rails Campfire](../../examples/campfire/testdata/grail_room_routes_test.rb) and
TestMessageCards reuse the author's ETag for a second member, refresh
after an author edit and reject a revoked member. The prototype's
viewer-specific validators retire with its per-viewer menus.
TestMessageHistory caught an overlay hashing only the first byte across
cursor pages. TestTimelineDuringReload caught one that changed templates
mid-request. SQLite and PostgreSQL timeline tests passed under race.

### Room grants and cleanup

Fourteen required room checks and 18 counterparts passed under race.
Rails passed 63 focused cases with 308 assertions. Keep room type and
grant checks, rejoin and rollback schedules, and staging of the visit
cookie until the page succeeds. SQLite serves an empty index directly
when no rooms remain. Keep bounded retention and idle read checks.
The PostgreSQL fixture’s recurring trim job is specific to its scheduler.

When closing an open room, [Rails Campfire](../../examples/campfire/testdata/grail_room_routes_test.rb)
and [Grail](../../examples/campfire/chat/membership_test.go) preserve unread
state and notification preferences and grant a repeated new ID once.
Updating involvement on conflict failed TestRoomMembershipRevision.
Rails filters missing IDs through User.where and commits the remaining
edit. Grail rejects the whole edit so a stale selection cannot silently
revoke access. This includes banned users with retained memberships.
Omitting user_ids cleared the last membership in Rails Campfire.
Grail returns 422 and asks for at least one member so someone can
still open the room. TestRoomGrantRollback counted eight SQLite driver calls
before rejecting an empty edit. RoomChange now rejects it before opening
a transaction. TestRoomFormSubmissions still requires permission to see
the rejected form and checks that a blank name takes precedence.
Both ports passed grant rollback and 65,536-member edits under race.
SQLite also passed 504 room transitions. The live Once room model and
closed controller passed 20 tests with 73 assertions.

Both ports retried a room deletion blocked by a boost foreign key
with the original HTTP request ID. PostgreSQL rolled back both deletes.
SQLite followed Once Room#destroy_one_message_at_a_time, committing
the first delete and resuming at the blocked message.

TestRoomCleanupDuringRejoin covers a committed and rolled-back rejoin
on both engines. PostgreSQL waits for the membership writer. SQLite
checks membership inside each delete. Before the fix a Discord import
restored membership but cleanup erased all six messages. Restoring a
member with the first deletion also lost the four remaining messages.
Removing either delete guard independently failed the regression.
Once's room and Discord import suites passed 21 tests with 85 assertions.

### Campfire worker recovery

TestRoomCleanup, TestImportRedelivery and TestMediaJobRecovery abort
queue acknowledgement after local changes commit, then expire the lease.
Redelivery leaves the room deleted, keeps five imported messages after
archive removal and publishes one poster update even with the codecs
removed. A missing original chunk used to acknowledge the media job.
The worker now reports unexpected EOF and resumes after repair.
Once's room and playable video tests passed 58 assertions in 17 cases.

TestModerationRecovery exits the process on either side of a page commit.
TestControlRetention restarts maintenance at expiry. These checks cover
local SQLite state. They cannot establish offsite backup durability or
reconcile delivery with external mail, push and webhook providers.

### Room navigation and notification settings

TestHistoryAccess reproduced post-ban room IDs from both redirects
and a successful shared-room lookup. A single active-membership
relation now scopes all three. TestRoomPublication failed the boosts
read and observed neither the visit cookie nor the private article.
SQLite made six driver calls on success and on rollback. The PostgreSQL
publication test passed too.

TestRoomTimelineSnapshot committed a rename and a post between reads.
The old controller showed the new post under the old title.
History.Timeline reads both in one SQLite snapshot. Removing that
transaction failed the stale permalink check. Once passed 17 room,
welcome and pagination tests with 103 assertions.

SQLite TestTimelineAccess counted five calls including BEGIN and COMMIT
for one plain post and for 40 posts with 40 boosts. Editing skips boosts
and takes four calls, including when access is revoked. A per-post boost
lookup overlay raised both the 200 and 304 paths to 44 calls. Membership
removal returned 404 without an ETag even with the last valid tag.

SQLite matched the PostgreSQL two-read session and settings path.
TestInvolvementCommit observed the refresh inside a caller transaction
only, then rolled back the preference and refresh together. The Once
welcome, room, involvement and bot controllers passed 28 tests with
175 assertions. TestBotAdministration verifies HTTP deactivation,
rejection of a human target and invalidation of the old key.

### Room forms and route precedence

TestRoomSettingsSnapshot removed a member and renamed the room between
reads. The old editor showed the new name to the former member. The
editor now reads access, the avatar key and the directory in one snapshot.
That replaces five SELECTs with three plus BEGIN and COMMIT. Bypassing
the transaction failed the regression. Writes check access in one SELECT
under the writer lock. Chromium passed TestBrowserRoomPeople.

TestBrowserRoomSelfRemoval closed an open room, removed the editor and
submitted the old open form from another tab. The remaining reader saw
the new name and membership. Chromium caught a deliberately restored
redirect through the inaccessible room. Once’s open and closed controller
suites passed 18 tests with 70 assertions.

The SQLite room editor returned an empty 422 even for a forbidden
blank rename. It now rechecks edit permission and renders the same
typed page with the submitted name and valid choices. Chromium kept
two checks and the fixed creator through rejection and resubmission.
Malformed UTF-8 and NUL remain 400 input errors. The live Once open,
closed and direct controllers passed 24 tests with 98 assertions.

Room links passed 16 race-enabled tests including four Chromium workflows.
Rails ran 65 cases with 316 assertions. A Go overlay changed only
`paths.Rooms` in production and updated expected URLs in tests. All six
checks passed for precedence, bot history and posting, imported quotes,
push and webhook delivery. Existing stored links were unchanged.

TestRoomPatterns and grail_room_routes_test.rb replayed 26 common
verb and path cases against Grail and Once Journey. TestRailsRoomCaptures
also compared the room, record and anchor values with the Rails router
before controller validation. An extra decode changed `@%2540` from the
expected `%40` to `@`. Encoded slashes, plus signs and query keys that
match path names also have cases. TestRoomMethods
checks the Allow union, including DELETE on shared-room members.
The full router also sees bot routes. Before the fix, a member reading
`/rooms/1/messages/messages` got a login redirect. Rails Campfire looks
up a message and returns 404. TestBotMessages checks GET and HEAD through
the browser stack and POST through the bot API. The live Journey comparison
checks the winning actions for all three methods.

### Room delivery and reconnects

TestBrowserDelivery dispatched a persisted `pagehide` during the room’s
retry delay. Chromium restarted Cable within six simulated seconds.
Ending the visit before disconnect now cancels that retry, saves the
outbox and releases the microphone through the same handlers as Turbo
navigation. Chromium, Firefox and WebKit checked recording cleanup.
Rails Campfire passed 14 reconnect, catch-up, removal and recording cases.

Rails Membership resets connections after removal. RoomMessagesChannel
checks membership again on subscribe. All eight Rails room stream tests
passed. In Chromium, TestBrowserCampfire kept All Talk open while Cable
automatically replayed both subscriptions on a new socket. Library was
rejected there and on manual replay after reload. Both tabs received
the next All Talk post. Disabling reconnect produced a terminal close.
Skipping only Forward’s initial check accepted Library.
TestRailsReplay verified on PostgreSQL and SQLite that the Rails client
reloads the surviving subscription after a gap and rejects a stale cursor
again when explicitly retried.

TestControlRetention reproduced 501 visits surviving session expiry.
Once stores connection counts on memberships. SQLite keeps each tab
until disconnect or session expiry so a paused tab can still refresh.
The migration preserved both deadlines across rollback and reapply.
SQLite used the retirement index. A 501-row sweep failed the 500-row
page check. TestIdleTrimSchedule runs SQLite with query_only enabled.
Once passed 22 membership and presence tests (44 assertions).

TestVisitCannotSurviveRejoin passed on PostgreSQL and SQLite under
-race. Before pinning the membership, old SQLite subscriptions could
send typing events and receive typing and messages after rejoining.
Presence already expired by cascade. Chromium passed presence and
catch-up. Once passed 18 presence and room message tests (29 assertions).

TestRoomSession interposes logout and a new membership grant between
two reads. The split-read overlay accepted the socket even though the
permissions never overlapped. One SQLite snapshot rejects it. The focused
domain and channel tests passed under -race, and Once passed 31 channel
tests with 53 assertions.

TestConcurrentMessageDelivery opens 128 SQLite room subscriptions before
publication. The 32 active readers received the original render. Losing
64 sessions and 32 memberships stopped delivery. Omitting the delivery
check in an overlay failed all 96 denials. A new socket received only
the next post. Chromium passed TestBrowserCatchUp and all seven
PostgreSQL message stream tests passed under -race. PostgreSQL resolves
queued IDs against current state. SQLite follows Once's rendered events
for live sockets and refreshes history over HTTP on reconnect.

TestQueuedMessageEdits held delivery across a create, edit and deletion.
The live reader got all three renders in order. A reader reconnecting
after the edit saw the edited page and only the removal on the stream.
Revoking membership after the first send stopped the second. An overlay
checking only the first send leaked the edit and failed the test.

Distinct message callbacks caught seven fixtures that published removals
on creation. TestQueuedMessageEdits also checks the Turbo action and target.
Binding the removal template to Append in an overlay failed that check.
Once passed 25 message controller tests with 186 assertions.
The two ports passed 17 focused race checks. Once passed 33 message
controller and room channel tests with 196 assertions.

Chromium TestBrowserDelivery held a successful POST across deletion
and reconnect. Before the fix the late response restored one deleted
article. The composer now checks the room generation at confirmation
and refreshes a changed window. TestBrowserCatchUp checks that sending
in a connected room still avoids an extra GET. Once's dropped connection
and removal system suites passed 5 tests with 62 assertions.

### Computed search revisions

TestRecordScan now repeats Campfire's TestMessageRevision on generated
PostgreSQL records after Find and Save. The public vector changes with
the title and explicit Diff sees it. The revision omits it and Changes
stays empty. Retaining search_document in an overlay failed the check.
The original Campfire revision and session query tests also passed.

### Session request costs

Once SessionsController checks setup on new and renders rejection on
failure. The SQLite login previously loaded account branding even on
success. TestSessionQueries counted six statements before and five
after deferring that read, including the address check, credential
lookup, BEGIN, guarded insert and COMMIT. The form uses one statement,
a rejected login three and the signed-in account two. Once passed
19 session tests with 59 assertions.

TestSQLiteQueries counts each transaction boundary when it runs,
prepared executions, failed writes and 32 concurrent reads. TestStockQueries
observed four calls on commit and three on a stale edit. Omitting rollback
in an overlay failed both tests. TestReleasedShop ran the SQLite guide
twice and passed the PostgreSQL rehearsal too.

TestSQLite checks that SQLitePath still selects the main file after
attaching a second database. The generated SQLite shop reopens that
file for a competing writer. TestWorkerReport and TestModerationRecovery
pass the same path to a child process.

TestBoostQueries caught five database calls when opening the boost form.
The form now uses two for the session and authorized message with the
current user's avatar. A third boost from another author leaves the index
query count unchanged. A connected room's boost write used seven SQLite
calls instead of twelve with the redirect and list read. Both frames
and the minimal delete request return 404 after membership removal.
In both live apps, Left then Tab after “Yes :ca” produced “Yes :campfire:a”.
TestBrowserBoostPrompt verifies that changing the selection dismisses
the menu and Tab moves focus. With the caret in place, Tab still accepts
the suggestion. Rails Campfire’s boost controller, boosting and custom
emoji browser suites passed 160 assertions in 15 cases.

TestMessageFanout counted 11 SQLite calls to post with either one or
1,025 recipients. Replacing the directory batch with individual writes
raised the latter to 1,035 and failed the test. One push job delivered
once per remaining device and skipped a membership removed during the
first batch. Once passed 21 push, creation and mention tests.

Once’s Room::MessagePusher merges User.active into its subscription
query. Chat shares that rule across room and test sends through
active_push_devices (51 generated lines). Bypassing the view sent two
room notifications and one test to a banned user. TestRoomPush and
TestDeviceExpiry caught both. SQLite kept the membership range scan
and per-user device sort. Once’s push, pool and persistent request
suites passed 20 tests with 72 assertions.

[Rails Campfire’s delivery pool](../../examples/campfire/testdata/grail_push_test.rb)
invalidated the device on HTTP 410 and raised on 404 and 429 against
a local provider (7 tests, 19 assertions). Grail reports those failures
and keeps the device. TestPushProviderResponses caught deletion on 404.
The focused race run passed, including Chromium delivery.

TestPushRevocation removes a member during the first ten sends.
Restoring the 100-device snapshot sent a later device the message
and exposed the removed name to another member. Checking ten at a
time raised worker calls from 50 to 418 for the 1,025-recipient case.
The membership cursor avoids a room-wide sort on each read. Once's
push, mention and pool suites passed 77 assertions in 16 tests.

TestServerRestart reproduced a lost flash and a rejected room subscription
across two web instances. With a shared SECRET_KEY_BASE the alert appears
once and the stream reconnects. Rotation and membership removal each
reject the old stream. Once passed eight room channel tests.

FuzzLinkPolicy found that a second render linked the suffix of
`0@0.0'@0.0`. Keeping the fragments together lets address validation
reject the whole candidate. The minimized seed, 1,210,317 fuzz executions
and 18 Once message helper tests passed.

Tagged message inputs passed the composer and upload browser cases.
Once passed 25 message controller tests (186 assertions). Both selection
styles ran the same 42 scalar combinations. A fallback to database
tags let a forged admin checkbox through and failed TestTaggedForm.
TestRailsCheckbox compared nullable settings with Action View and Action
Dispatch. TestBrowserTaggedEdit caught a rejected pair of ones rendering
as checked on retry. A valid check survives a sibling conversion error.
The [default control](DECISIONS.md#d139-render-a-bound-fields-default-control-once)
passed Stockroom’s 32 editor comparisons, Inventory’s product and gallery
forms, and both generated shops under race with Chromium. The shop’s
textarea check caught an extra space in the opening tag.
An independent shop using public guides passed four multipart cases
including invalid redisplay. Its initial Valid(nil) compile error led
to a typed empty-errors example in the params guide.

[JSON and form binding](DECISIONS.md#d116-how-does-a-write-accept-json-and-forms)
passed 27 application race tests, including four Chromium cases.
The generated shop passed on both engines. Once’s push registration and
unfurl controllers passed 24 tests with 96 assertions. Applying JSON
to a zero record erased an omitted count and failed TestJSONOrFormEdit.
