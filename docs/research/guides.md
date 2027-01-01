# Grail Guides review

[Run the site](../../examples/guides). The [chapter list](../../examples/guides/web/catalog.go)
orders published tutorials. This inventory maps workflows to
the [capability map](../parity.md#v01-capability-map). A package link on
the API page does not count as a guide.

| Reader task | Public surface | Acceptance exercise |
| --- | --- | --- |
| Build a blog | CLI, migrations, templates, records, web | Publish a post, change its markup and check access as author and reader in the [browser walkthrough](../../examples/guides/web/testdata/tutorial.mjs). |
| Run a shop | CLI, routing, templates, records, web | Edit stock, reload the edit template and move the collection on SQLite. Repeat the first delivery on PostgreSQL. |
| Reject a stock adjustment | params, model, web | Preserve both fields and the original row on 422. Apply a partial JSON edit on both engines. Verify the translated count and untranslated name together. Optional uploads use params.TestFileField. |
| Evolve a live database | migrate, schema, schema/sqlite, recordgen | Check a nullable shelf on SQLite. Inspect a view and query it across a package boundary on both engines. Roll back reviews, check the pending file and restore the generated types on both engines. Restore a PostgreSQL custom dump into an isolated database and compare inventory in Chromium. |
| Find and update stock | arel, record, record/sqlite | Check the strict stock threshold, ties and cursor pages. Check nested imports and commit callbacks on both engines. Check ordered and filtered preloads with inverse pointers. Rank a left join with a window function on both engines. See inventory TestSQLiteThrough and Stockroom TestStaleRestockForm for through reads and conflicting edits. |
| Serve a browser and an API | web, web/webtest | Check signed-in nested review requests, negotiation, Vary and 404s. Removing the product predicate made TestReadReview return 200 for the wrong product. Check full and matching frame layouts in Chromium. Dropping the fragment digest returned 304 after a template change. Check asset URLs against edited CSS and browser cache policies. Stockroom TestConcurrentEditors checks English and French responses in parallel. |
| Protect accounts | CLI authentication, signed, web | Sign in on both engines. On SQLite sign out, run the worker, compare the two email links, change the password and check link invalidation. Exercise packing link rotation and expiry on a simulated clock. |
| Send and receive mail | mailer, mailer/preview, mailer/deliveries, mailbox | Preview both parts on both engines. On SQLite route, bounce, capture, deduplicate and purge a receipt. Rollback and retry PostgreSQL capture. TestSMTP covers refusal and uncertain delivery with a local peer. |
| Schedule a restock | job, job/sqlite, calendar | Check sale rollback and delivery. Compare a Toronto reminder with elapsed time, round-trip its zone and measure the 169-hour trading week. Retry a SQLite job and reject a stale discard. Check batch priority, a scheduled review and PostgreSQL failure recovery. TestConcurrencyAdmission and TestWorkerShutdown cover admission and drain. |
| Handle customer content | storage, storage/media, richtext | Test private portraits on both engines. Verify PNG previews and original bytes in Chromium. Repair a missing preview and retry a mirror copy. Check signed mentions, search text and withdrawn visibility. Check 206 and 416 ranges, a rejected replacement, offline reservation cleanup and a generated MP4 with a PNG poster. |
| Refresh a busy catalog | cache | Verify quote hits and revision changes on both engines. Verify fragment invalidation. Verify counters, sharding, encryption and an unavailable shard. Cache tests cover lease coordination, expiry and capacity separately in TestFetchLeaseEvents, TestCacheLifetime and TestCapacityVictims. |
| Deliver live updates | cable, actioncable, webpush, publichttp | SQLite sales publish in the write transaction. The packing desk checks rollback, reconnect and a trimmed position. Check a sale and two-tab logout with native WebSocket and Rails clients. Exercise expiry against a replacement subscription and bound a supplier download offline. |
| Run and upgrade the service | testdb, report, CLI | Test with isolated databases, verify request IDs and route patterns on failures, check trusted proxy responses and compiled web and worker configuration on both engines, restore SQLite and PostgreSQL stock (verified) and check module resolution, migrations, regeneration and tests on both engines. TestReleasedShop changes versions with queued work on a local module proxy. |

## Comparing the Rails index

The [Rails index at 72fd525d9c](https://github.com/rails/rails/blob/72fd525d9c012ecfe8177eeeb7988000a7cd873b/guides/source/documents.yaml)
lists 54 topics before its release notes. The table groups them by the
decision a reader faces. Names in backticks are Grail chapter slugs.
The [capability map](../parity.md#v01-capability-map) distinguishes
public APIs from application code.

| Rails topics | What the Grail reader does differently |
| --- | --- |
| Installation, Getting Started | Build a blog first. Choose a database for the shop. Introduce the worker when sending mail. |
| Active Record Basics, Migrations | Inspect generated fields, save a draft, lose an update and rehearse a rollback in `records` and `reviews`. SQL owns defaults and constraints. |
| Active Model, Validations, Callbacks | `forms` puts validation on the input. `transactions` and `restocks` distinguish a callback from a job that must survive a crash. There is no implicit model callback chain. |
| Associations, Querying, Composite Primary Keys | `reviews` preloads children. `queries` tests ambiguous results. `composite-keys` identifies one count. `review-report` uses SQL for a custom projection. |
| PostgreSQL, Multiple Databases, Active Record Encryption | `migrations` and `postgres-restore` cover setup and recovery. The [generator reference](../../recordgen/README.md) covers type mappings. `replicas` chooses the pool for a conflict reload. The [offline cutover](../../record/pg/encrypted_cutover_test.go) supplies no transparent column encryption API. |
| Routing, Action Controller overview and advanced topics, API apps | `routing` starts with the visible handlers. `nested-routes` combines lookup scope and format negotiation. `partial-updates` tests omitted and empty fields. The same server can serve HTML and JSON. |
| Action View, Layouts and Rendering, View Helpers, Form Helpers | Break and repair a typed page in `templates`. Share the form, change its layout for a frame and preserve invalid input in `forms`. Put a child’s form on its parent’s page in `questions`. Formatting is ordinary Go. |
| Assets, JavaScript, Hotwire | `assets` follows one stylesheet to its cache headers. `templates` and `stock-channel` show frames and live updates. The app chooses its JavaScript dependencies. |
| Active Support extensions, I18n | `calendar` tests elapsed and civil time across a clock change. `forms` translates a validation error. Applications choose a locale and supply translations. |
| Action Mailer, Action Mailbox | Follow a reset through preview and delivery in `password-reset`. Replay one relay request in `inbound`. Provider configuration stays outside the sample. |
| Action Text, Active Storage | Follow a reference from a note to an authorized rendering in `notes` and `photo-gallery`. `portrait`, its cleanup and mirror exercises and `product-video` separate file publication from retention. |
| Active Job, Action Cable, Caching | `recovery` retries a failed job. `live-stock` handles a missing message before `stock-channel` adds sockets. `cache-operations` takes one shard offline. |
| Testing, Debugging, Error Reporting, Instrumentation | `testing` reproduces a wrong response. `reporting` follows an error by request ID. [SQL tracing](../../testdb/README.md#count-sqlite-calls) and package observers cover specific operations without a global event bus. |
| Configuration, CLI, Initialization, Autoloading, Generators | `application-layout` traces one request across generated files. Edits exercise process replacement and view refresh separately. Go imports determine what loads. |
| Rack, Threading, Performance Tuning | Trace standard HTTP middleware in `routing` and `reporting`. `deployment` exercises the server and worker separately. Size the pool and worker count against the application workload. |
| Security | `authentication`, `packing-links` and `supplier` test access, expiry and outbound requests where those decisions arise. |
| Plugins, Engines | `stock-view` and `application-layout` teach package ownership. Grail has no engine loader or equivalent of Rails generator hooks. |
| Contributing, API documentation, Guide authoring, Development dependencies | Keep contributor instructions with [the site](../../examples/guides) and [verification](../../CORRECTNESS.md). Use Go documentation for symbols. |
| Maintenance, Upgrading, Release notes | `upgrades` rehearses a version change. A pre-release checkout has no stable maintenance series or historical editions to publish. |

## First reading path

Rails uses `guides/source/documents.yaml` for the index and navigation.
Its generator assigns heading IDs, checks links and selects edge or a
tagged version. The layout loads digest assets and clipboard support.
Grail uses one ordered list and explicit Markdown IDs. A heading edit
leaves the link intact. A Go overlay pointing at `#missing-requirements`
failed TestPublishedPages. The browser reads commands and code from the
rendered chapters. It substitutes temporary project destinations and
private database URLs. It uses the checkout under test instead of cloning.

Rails marks the current section in `guides/assets/javascripts/guides.js`.
Grail uses the same heading IDs for both menus. Chromium, WebKit and
Firefox followed a deep link, scrolled past it without changing focus
or history and reached a short final section. At 350 px high, the forms
guide also had to scroll its own menu to keep the label visible.

The application renders the catalog once at startup with Grail’s typed
standalone layouts and embedded files. It avoids a separate output tree
and per-request Markdown rendering. Development rebuilds from disk. Measure
that cost again as the catalog grows. No request needs a database. Goldmark
parses trusted repository content. Highlight.js runs locally in the browser.

Rails' scaffold hooks write the controller and templates. FormBuilder
derives a scope and URL from a model. In Grail the scaffold supplies the
collection, permitted columns and labels. The shop author needed one
domain method edit to handle a negative count. A second application may
allow backorders. Keep that rule local. The shelf walkthrough originally
asked the reader to replace generated SQL. The generator already emitted
the desired nullable column, so the guide now asks the reader to inspect it.

## First account

Rails Guides uses `User.create!` in a console. The authentication
generator supplies normalization and `has_secure_password`. Our CLI
guide left readers to write a setup command, including 13 lines for
validation, hashing and insertion. The generated shop now runs
`go run ./cmd/create-user seller@example.org` with no handwritten Go.
The editable domain function exposes the same operation to an invitation
flow. No registration endpoint or general console is required.

Rails' `AuthenticationGenerator` adds bcrypt and writes migrations.
At `f528066f`, Grail's generator installs the job migrations and tidies
the Go module. The blog and shop each dropped two setup commands. The
blog starts with no queue. The SQLite shop already has one. The
walkthrough checks that installing authentication keeps its migration
files and leaves both modules tidy. Applying migrations remains explicit.

The generator adds one file mapping and about 50 lines of template
source across the command and domain. Only the command needs
`golang.org/x/term` for hidden input. It shares the application database
check and performs a single insert. Generated tests check normalization
and rejection. The walkthrough supplies a line on stdin, leaving terminal
echo behavior outside browser coverage. Build time, artifact size and
allocation deltas remain unmeasured.

## Publication checks

Rails selects the checked-out commit for edge or a supplied tag for
versioned guides. Its version selector keeps the reader on the same topic.
Until Grail has a release, only the current catalog exists. At release,
pin a tested catalog per version. Keep the stable catalog at the root,
use the same slugs under the version prefix and keep chapter links,
search and canonical URLs within the selected edition. Check removed
topics before offering a version switch. Publish blog entries and release
notes only when there is material to read.

TestPublishedPages resolves API anchors with case-sensitive `go doc` against the checkout. A substitution of `Queue.MissingStats` for `Queue.Stats` failed. Removing the comment filter from the SQLite review example failed TestProductReviews on the extra row.

A misspelled test filter returned success with zero tests. The walkthrough now requires a passing result for each named test. Changing TestDockAlert to TestDockAllert failed this check.

The browser suite builds the site in place, starts the binary in an
empty directory with disk reload off and checks health before reading
the sitemap. Chromium visits every listed page at four widths. The
first keyboard run failed on the second Down key in search. It now
checks both directions, Escape, focus return, a mobile heading link and
the actual copied text. An axe-core scan of 23 pages found 38 breadcrumb link failures and 22
scrolling code blocks without keyboard focus across two layouts. Restoring
the underline and making overflowing blocks focusable cleared all reported
violations. The reference workflow scans light desktop, dark mobile and
the open search results. Automated checks cannot establish usability with a screen reader.

## Sales and jobs

Rails Active Job can defer submission through
`ActiveRecord.after_all_transactions_commit`. Solid Queue prepares
jobs in its own transaction. In the SQLite shop, the caller hands
the sale transaction to the queue. The chapter verifies the nested
rollback and crossing the threshold once in two sales from five
to three. Keep the stock rule local. The same transaction shape
works for other queues and for [inventory labels](../../examples/sqlite/stock.go).

## Concurrent startup

The external walkthrough on `bdd7f1b4` failed during
`bin/grail server --worker ./cmd/passwords` with SQLite extended
code 261 (busy recovery). Both binaries check the migration history.
Their read-only connections had zero busy timeout. Rails Campfire
sets a 5000 ms timeout in `config/database.yml` and the Rails SQLite
adapter applies it to the connection. Grail now uses the existing
read-only opener with the same timeout for startup and inspection.
TestSQLiteStartupLockPolicy failed twice on fresh reads before the
change and passed afterward. A competing migration writer still
fails immediately. No application configuration or new API is needed.

A local Go overlay launched 12 concurrent schema checks and pool opens
on the same cold WAL database in each of 40 rounds. Four of 480 opens
failed with the old reader. All 480 passed with the new reader. The
required PRAGMA check keeps the regression independent of scheduling.

## Mail preview

Rails’ [Action Mailer guide](https://guides.rubyonrails.org/action_mailer_basics.html#previewing-emails)
teaches previewing edits on refresh. Campfire’s `PasswordsMailerPreview`
uses the first human account. Grail’s `go run ./cmd/mailers` uses a
fictional seller. The preview reads the files on each request. The
worker embeds them at build time. Both use the same loader and lifetime.

With invalid database settings and no reset key, Chromium checked the
headers, link and expiry in both generated shops. Editing one part left
the other unchanged. An unknown field returned 500, named the file and
field in the terminal and recovered on refresh. The delivery exercise
still requires a real reset. Removing the worker’s custom header failed
the separate SQLite receiving test after the recipient check passed.

A fresh reader previewed both parts before creating a seller. That
prerequisite now appears at delivery. Rails links to the name of each
mailer action. Grail links directly to each part, so a list of three
messages repeated “HTML” three times. The browser test now finds “HTML
for Tea & coffee + milk” by accessible name, opens it by keyboard and
checks the tap targets at 320 px. The old list failed the name check.

## Standalone migration checks

The packing-list test could import `example.com/shop/db` on SQLite.
The PostgreSQL equivalent failed to compile. Rails reads the application's
migration paths. A Go server may ship as one executable. PostgreSQL now
shares SQLite's generated `database.Migrations` and checkout check.
The [generated test helper](#private-databases) passes that source to
`pgtest.Fresh` without a relative directory or extra URL setting.

Generated PostgreSQL boot replaces a ping and a separate
`Runner.Check` connection with `migrate.CheckPostgres` on the existing
pool. It reads the same two catalog queries on a migrated database.
The startup helper and shared source checks add 28 net migration library
lines. The empty PostgreSQL skeleton's boot and migration files total
41 lines and 908 bytes, previously 40 and 921. Go 1.27.5 darwin/arm64
`-trimpath` binaries linked against the same library measured 17,036,498
and 17,215,954 bytes respectively. Actual migrations add embedded bytes.
Compilation time and allocations are unmeasured.

Both generated workers started outside the checkout. Both still
refused a newer migration on disk. Omitting the embedded source in an
overlay failed TestCheckPostgres on the first unapplied version.
The packing guide verifies catalog columns and live view reads in each
engine. Rails' `activerecord/test/cases/view_test.rb` exercises reads
through a filtered view. Campfire assigns its chat directory view to
the consumer in the same way as the shop.

## Reuse scaffold writes inside an import

SQLite's generated `in.Save(ctx, tx, id)` failed to compile on create
and edit because it required `*sql.DB`. Using `sqlite.DB` matches the
existing PostgreSQL shape and SQLite inventory's UpdateStock. This
removes one import and changes no runtime operation for a pool. Nested
edits use the existing savepoint path. No new helper or generated method.
TestNewApp exercises both writes and cancels the outer import. The shop
guide checks that a bad second row discards the first callback, matching
Rails' transaction tests for transferring callbacks to the parent.

## Design pass before onboarding

Reading the Go application from a blank checkout exposed a collision.
The site and shop both bound port 3000. With a listener on 3000 the
Guides binary failed to start. The site now defaults to 4000. The same
test reached Getting started and a separate GRAIL_ADDR override still
worked. Keep the framework default for generated apps. A single example
can change ports without a port allocator, new configuration or a CLI flag.

The chapter index made a first-time reader choose among 39 topics.
The seven-step shop path now groups the working application separately
from task lookup. Authentication precedes nested review requests. The
API page gives a local go doc fallback for pre-release modules. The
browser checks every path link against rendered executable chapters.
Examples for advanced options link to existing, independently tested
applications where another shop scaffold would duplicate a workflow.

## Independent shop trials

Fresh readers used the running site, public API reference and the apps
they generated. They built and extended their shops without consulting
Grail source.

* SQLite exercised sign-in, local reset mail, link invalidation, isolated
  portraits, downloads, rejected replacements and transactional restocks.
  The compiled service ran outside the checkout. A new 500-unit limit
  rejected the generated 4294967296 fixture. The revised request test
  accepted 500, rejected both 501 and 4294967296 with the domain message
  and kept 500 in storage. The testing guide explains why to keep both
  rejection cases.
* PostgreSQL exercised review preloads, a missing comment, tied ranks,
  a shelf migration and standalone startup. Getting started now offers
  the database choice before creating the shop. Deleting a reviewed mug
  returned 500 under the generated restrictive foreign key. A second
  fresh app used the revised migration. Chromium saw 303 and PostgreSQL
  contained neither the mug nor its reviews. Removing the clause on
  SQLite failed TestReviewOwnership with constraint 787.
* A third reader combined the shelf and capacity exercises. The rejected
  count leaked into the next shelf request. Each snippet now clones the
  form. Both insertion orders passed and both still caught a missing rule
  or assignment. The reader added a Los Angeles opening and checked both
  time changes there and in Toronto. The same trial exposed Markdown in
  three summaries. The catalog now rejects formatted summaries.

Rails offers both association-dependent actions and foreign key
`on_delete` in migrations. The shop now writes `ON DELETE CASCADE`
once in SQL. Both engines apply the same rule to all writers. This
adds no runtime dependency, callback, configuration or extra application
query. A generator cannot infer whether customer records may be erased.
Keep its restrictive default. The guide calls out archival as an
alternative when the application must retain reviews.

A third reader started with no history and repeated the SQLite setup,
rollback, forward migration, both review filters and both rankings. A
new isolation test deleted one product with two reviews and retained
another product's review. Deleting through the browser returned 303
then 200. The remaining review matched its owner and
`PRAGMA foreign_key_check` returned no rows.

A fresh blog reader tested a guest and a signed-in author, loaded the
post view from `web/controllers/posts` with `webtest.Files` and imposed a
48-character title limit. A 49-character edit first returned 303. With
validation it returned 422 and the other reader saw the original post.
An assertion for the email alone failed on the full sign-in sentence.
The test guide and failure message now explain the complete text match.

## Deployment rehearsal

At 82fb9964 a Go 1.27.5 darwin/arm64 build with `-trimpath` measured
17,202,962 bytes. Outside the checkout the first health response took
379 ms. Three more starts on the same machine took 21, 22 and 23 ms.
All four processes exited cleanly on SIGTERM.

The 47 HTML responses totalled 610,842 bytes. The browser fetched the
249,675-byte search index on demand. Compressing each response separately
with gzip gave 220,317 bytes of HTML and 75,068 bytes of JSON.

Startup rendering keeps the routes, assets and catalog in one binary.
A static export would need a second deployment path for caching,
redirects and content types. Per-request rendering would repeat work
for identical responses. Revisit that choice if the site needs
personalized pages or the catalog outgrows the startup budget.

A loopback TLS proxy with a temporary certificate forwarded a browser
request to the production binary. Chromium checked the canonical URL,
ETag revalidation, the heading link in the accessibility tree and a
search for the deletion clause. No hosted certificate, DNS or public
deployment was involved.

## Guides audit

TestPackageDirectory compares the API index with `go list ./...` at
the module root and requires a guide for every public package.
TestPublishedPages checks the catalog and its links. The walkthrough
reads every fenced example from the rendered pages. It checks the
clone instruction against the checkout command and uses that checkout
for generation. It never clones a second copy, sends live mail, contacts
a push provider or performs a public release. In addition to the broken
API link and test filter above, an overlay changing the warehouse resume
link to `#no-such-step` failed the repository heading check.

The [Rails Guides](https://guides.rubyonrails.org/) group topics by
subsystem. [Getting Started](https://guides.rubyonrails.org/getting_started.html)
uses one evolving store. Grail keeps both routes through the material.
The short shop sequence stays visible as a next step on each chapter.
The independent readers reached deployments and new domain rules without
a framework source lookup. The warehouse guide separates application
policy from shared job mechanics, following the Active Job guide and
Solid Queue's recurring task implementation.

TestBrowserTutorial passed at `8ceca3d5` in 736 seconds with a SQLite
blog and PostgreSQL and SQLite shops and depots. At the earlier
[shared verification run](campfire.md#verification-across-revisions),
all 21 measured Guides functions had coverage. The highest CRAP score
was 14.7 against a ceiling of 15. Adding a cookie only on revalidation
of `syntax.js` failed TestPublishedPages.

At `bd15a1f3`, Chromium, WebKit and Firefox checked 53 pages, including
themes with scripts disabled. Chromium ran axe-core in light desktop and dark mobile
layouts. At 125% text size, a 761-pixel window exposed a navigation
overflow. The regression checks the header bounds. At 360 pixels,
allowing breaks after directory separators kept `products_controller.go`
on one line. Removing the breaks split it in two. The reading check
compares inline and fenced code with the original HTML. Chromium also
copied all 215 blocks by keyboard.

Chromium's accessibility tree repeated 199 section titles because each
heading contained a second label for its link. Like Rails Guides, Grail
now links the title itself. All 237 article headings had the
expected accessible name and fragment. Bookmarks work without JavaScript. Manual
screen reader and hosted checks remain open.

An independent blog reader found the routing chapter 21st for `web`
and no match for `webtest.Session`. Search now indexes rendered text
and public package ownership. The reader reached the correct section
for all six queries on retry and ran the guest test verbatim. The
browser check also covers the plural `request tests`.

## First application and request tests

Rails’ [first application](https://guides.rubyonrails.org/getting_started.html)
introduces the directory structure, then follows requests through routes,
controllers and views. The [blog](../../examples/guides/web/content/getting-started.md)
starts with a working post. The first rejected form points to validation.
The first edit explains why a redirect separates the write from a reload.
The next page adds sign-in, and a test checks that one author can’t change another’s post.

Rails’ scaffold checks the update redirect in
`test_unit/scaffold/templates/functional_test.rb.tt`. Its testing guide
also demonstrates DOM assertions. Changing a generated Grail blog title
from `<dd>` to `<h2>` broke the update test with a false persistence error.
The scaffold now checks a complete HTML text node with `webtest.AssertText`.
The generated shop and blog keep their own markup. Removing the title
assignment in the blog failed the test. A text match cannot establish
visual placement or visibility, which the browser checks separately.

ONCE’s custom emoji test uses `assert_field` to check a draft. A fresh
reader testing a [parcel scan](../../examples/guides/web/content/product-forms.md)
had to search the response for a value and initially required an explicit
`type="text"`. The server can omit that attribute. `webtest.AssertValue`
replaced the import and three-line check with one named field assertion.
The reader reran the exercise, caught a truncated timestamp and restored
it. Stockroom now checks which field retained each rejected value. Its
raw HTML checks still test escaping. Four mutations caught wrong names,
duplicates, trimmed spaces and hidden inputs.

At `bcd4eb82`, the optional assertion added 47 net framework lines and
59 test lines. The generator, request count and SQL stayed unchanged.
The test helper archive grew from 304,278 to 318,012 bytes. Four
alternating warm parcel test edits had medians of 1.24 and 1.05 s on
a shared machine. Parsing four controls cost 80 allocations (7,400 B)
on a match and 83 (7,464 B) on a mismatch. The old substring check
used one (224 B) but accepted the right value in the wrong field.
This cost is confined to tests.

### Request isolation

Rails’ `ActiveRecord::TestFixtures` wraps tests in transactions. ONCE
shares that setup in `test/test_helper.rb`. At `501bfca2`, Grail’s
generated request and sign-in tests share `db := requestDB(t)`. Two
guide examples lost six lines. The helper uses a temporary SQLite file
or a dedicated PostgreSQL transaction. Workers on separate connections
still need committed data. [pgtest.Tx](../../testdb/pg/postgres.go) added
35 lines and 43 test lines. Omitting rollback, committing instead or
leaving the connection open each failed the PostgreSQL regression.

| Generated web tests | One resource, lines / bytes | Five with sign-in, lines / bytes | Warm edit and test | Test binary growth |
| --- | --- | --- | --- | --- |
| PostgreSQL | 84 / 2,016 → 72 / 1,871 | 536 / 14,261 → 399 / 11,924 | 1.13 → 1.07 s | 18,064 B |
| SQLite | 65 / 1,552 → 63 / 1,620 | 424 / 11,712 → 373 / 11,166 | 1.31 → 1.33 s | 48 B |

Four alternating edits against `9e82682c` used Go 1.27.5 and two CPUs
on a shared Mac. The table reports medians. Across 11 trials including
the test harness, a complete request test added 37 allocations (3,560 B)
on PostgreSQL and nine (33,584 B) on SQLite. Stopping after an invalid
form added 45 (40,784 B) and seven (32,320 B) respectively. The SQL
and request counts stayed the same. The changes affect test binaries only.

A fresh PostgreSQL reader found that Go printed PASS after skipping
the requested test. The [rate exercise](../../examples/guides/web/content/product-testing.md)
now distinguishes the named result and gives each clerk a separate
form token. The reader reproduced the skip, ran the test and changed
one UUID digit. The second quote succeeded, failing the 422 assertion.

Rails’ `open_session` starts a separate integration session. In the blog
and both shops, `client.NewSession()` replaces a second
`webtest.New(t, handler, origin)` when only the visitor changes.
Campfire uses it in 12 places across seven tests. Reusing `signedIn` and
`socketFor` as well took those edits from 24 lines to 14. The optional
method and its shared constructor added 11 net framework lines and nine
test lines. Generated code, production binaries and query counts stay
unchanged.

Against `5555c0b4`, opening the second client took three allocations
(144 B) instead of four (288 B). Five alternating blog test edits on
Go 1.27.5 with two CPUs rebuilt in 1.65 s versus 1.72 s median. Both test
binaries were 35,279,090 bytes. The HTTP and HTTPS tests caught a shared
jar, lost original cookies and a changed origin. The guest exercise
caught a signed-in reader and a request carrying the author’s form token.

### Private databases

Rails’ generated `test/test_helper.rb` loads application test support
once. Campfire shares setup there too. In Grail, replacing
`testdb.SQLite(t, database.Migrations)` with `testapp.Database(t)` in
[a domain test](../../examples/guides/web/content/save-records.md) removes
driver registration and two imports. The same code works on PostgreSQL.
Use the private database when another connection must see a commit.
The cheaper `requestDB` still rolls back PostgreSQL request tests.

At `15983fff` the generator gained seven net Go lines and a 28-line
template. Its test and fixture changes removed 26 net lines. The
application owns one internal package. No public framework API changed.
The walkthrough lost four fences and 42 lines of guide text.

| Trial with three domain tests | Test lines / bytes | Added helper lines / bytes | Warm test build | Test binary growth |
| --- | --- | --- | --- | --- |
| SQLite | 160 / 3,930 → 154 / 3,714 | 17 / 393 | 4.97 → 5.45 s | 64 B |
| PostgreSQL | 160 / 3,987 → 154 / 3,720 | 22 / 597 | 4.84 → 4.72 s | 16,576 B |

Four alternating edits on Go 1.27.5 with two CPUs gave overlapping
build times on a shared host. The table reports medians. PostgreSQL
still needs `CREATEDB`. The SQLite password reset race now pays for
a private database instead of using development data.

Campfire repeated the same setup in 66 tests and a benchmark. Sharing
it removed 36 lines across 41 files and added a 19-line helper and a
20-line isolation test. Omitting the migration source failed on the
missing accounts table. The schema repair test still migrates from
scratch.

Rails reconstructs a schema per parallel worker. At `bd15a1f3`,
[SQLiteTemplate](../../testdb/testdb.go) runs migrations once per test
process, checkpoints the WAL and keeps the file in memory. Every call
opens a private copy. This shares the existing seeded fixture code.
Use `testdb.SQLite` for time-dependent migrations or large databases.

| SQLite setup, median | Migrate each time | Build template and open first copy | Open another copy |
| --- | --- | --- | --- |
| Two migrations | 2.04 ms, 52,734 B | 2.75 ms, 109,877 B | 0.70 ms, 12,072 B |
| Shop, 22 migrations | 26.22 ms, 484,319 B | 26.32 ms, 705,663 B | 0.80 ms, 12,066 B |
| Campfire, 62 migrations | 77.25 ms, 1,308,803 B | 83.35 ms, 1,730,956 B | 1.32 ms, 12,072 B |

Five eight-operation runs included pool close. Campfire allocations
fell from 24,614 per migration run to 187 per additional copy. The
first copy took 24,848. Each template adds one checkpoint and avoids
subsequent migration queries. Application statements are unchanged.
The framework gained 21 Go lines and 74 test lines. Generated SQLite
setup gained two lines and 39 bytes. Six alternating edits rebuilt
the Campfire helper test in 0.772 s before and 0.763 s after. Its binary
grew by 51,408 bytes. The server imports no test helper.

The race tests exercise parallel copies, committed WAL data, cleanup
after an interrupted seed and a fresh template after a schema change.
Forcing a remigration on every call or bypassing the seed failed
`TestSQLiteFixture`. Both engines passed the default and compact edit
loops and the local module release rehearsal.

## Saving one record

Rails’ Active Record Basics walks through creation, retrieval, updates
and deletion. Its `Dirty#attribute_names_for_partial_updates` chooses
the changed columns. A live comparison with Rails `72fd525d9c` on both
engines retained seven mugs when the first clerk saved only a new name.
Rails’ object still held five until reload. Grail’s returned row held
seven immediately. Rails marks the destroyed object. Grail leaves Go
values alone, so the [exercise](../../examples/guides/web/content/save-records.md)
checks the deletion with a fresh lookup.

The test rejected an untracked literal. Setting both fields and submitting
the original full form each restored five. The name-only assignment and
the partial save preserved seven. A PostgreSQL reader confirmed all four
counts with separate SQL reads. Their trial moved the PostgreSQL setup
link to the start and made the required database privilege explicit.

## Choosing a single row

Rails’ querying guide distinguishes `first` from `take`. Campfire’s
`Room.original` supplies its own creation order. Rails’ `FinderMethods#sole`
calls `take(2)`. On SQLite and PostgreSQL, Rails and Grail agreed on
zero, one and two jars. With two jars and a limit of one, Rails still
reported ambiguity. Grail kept the requested page. The [label exercise](../../examples/guides/web/content/find-records.md#one)
failed on that limit. Reversing the ID tie-breaker and changing the export
batch size failed separately on both engines.

A fresh SQLite reader extended the lookup to choose the highest count,
breaking ties by ID. All six cases passed, but `go doc arel.Number.Desc`
missed the promoted method. The guide and `Number` now point to
`Column.Desc`. The reader verified both entries, caught the reversed
tie-breaker and passed the restored tests and lint.

## Composite primary keys

The Rails guide moves from one key to a list of tuples. In the
[warehouse exercise](../../examples/guides/web/content/composite-keys.md)
the warehouse and product ID identify one count. On PostgreSQL and
SQLite, Rails `72fd525d9c` inferred both key columns from the same
table definition, returned south and north in the requested order
with counts of five and three, and left five in south after deleting
north. Grail takes separate typed arguments for one key and groups
each pair with `Key` for `FindMany`. Both generated shops matched
the counts and preserved the product’s listed stock. Switching the
correction to south failed the test on both engines. This covers
record access. The shop still uses single IDs in scaffold routes.

A new reader added west in a fresh SQLite shop, corrected one count
and checked the two other warehouses and a second product. The guide
now points to one method among 24 generated matches. The reader saw
the incorrect counts by name after editing the wrong warehouse, then
restored the tests. All seven tests, regeneration check and lint passed.

## Reading from a replica

Rails’ Multiple Databases guide and `DatabaseSelectorTest` use the
last write in the current session. With Rails `72fd525d9c` and two
SQLite files, the author read East from the writer at zero and one
second. At two and 30 seconds the resolver chose the stale copy and
returned West. A separate session saw West throughout. Updating the
old version raised `StaleObjectError`.

Grail already lets the caller pass the writer to the conflict reload.
The [parcel test](../../examples/guides/web/content/replicas.md) holds
the copy one edit behind. Both generated shops detected a reload
from the stale copy. A fresh SQLite reader saw West again, restored
the writer and confirmed East. [Stockroom](../../examples/store/replica_test.go)
pauses and resumes PostgreSQL replay. The [inventory printer](../../examples/sqlite/snapshot_test.go)
uses a read-only SQLite backup.

## Application layout and routing

Rails' model generator writes `app/models` and a migration. Its querying
guide separates record selection from calculations. The
[stocktake](../../examples/guides/web/content/stocktake.md)
uses a collection to list the empty shelves and one checked SQL query to
count products and units. A validation edit changed the build ID of
`domain/product` and left `domain` unchanged. On PostgreSQL and SQLite,
removing the zero for an empty sum, excluding empty shelves from the
total or changing the filter each failed the stocktake. The ordinary
shop keeps its generated preloads. See the [build comparison](ergonomics.md).

Rails’ Getting Started explains the directory tree. Its Routing guide
pairs each HTTP method and path with an action and a named helper.
The Grail layout chapter follows an edit from the URL through
`BindActions` to the template. The shop and the compact depot call
`products.Actions`. Both share the collection
path between the router and controller. The browser edits only the save
label, then moves the collection to `/catalog` and follows a save
through its redirect. The old URL, a malformed ID and a missing row
all return 404 for different reasons.

Rails reloads application constants in development. Grail rebuilds the
program. The tutorial waits for the replacement listener after changing
the blog’s read policy, moving and restoring the shop’s routes, editing
labels and translating a field error. It keeps the same server command
running through each exercise. Template edits take effect on refresh.

Rails Guides uses Rouge and recognizes commands such as `bin/rails`.
Grail’s browser highlighter recognizes `bin/grail`, Go calls and fields,
and switches between markup and Grail expressions inside attributes.
The reading check compares every highlighted example to the server HTML.
Letting the operator rule consume the percent sign in `%}` failed the
stock warning check in Chromium. The clipboard kept the exact source.

## Forms, templates and portraits

- Rails’ Form Helpers and Active Record Validations guides separate
  field conversion, model rules and object errors. The shop submits a
  word and a negative count to the same form. The translator matches
  the generated column and issue code with `Issue.Matches`. A nil field now
  records a base issue. The previous implementation panicked in
  `TestNilFieldsAddBaseIssues`.
- Rails’ uniqueness validation still needs a unique index. In the
  [parcel exercise](../../examples/guides/web/content/migrations.md)
  the generated model translates that index conflict. On both databases,
  the browser got 422 on duplicate creation and on an edit. The form kept
  the unsaved weight. A reload showed the original barcode.
- Rails maps `StaleObjectError` to 409. Live on both engines, Rails
  rejected a stale update and delete. A fresh edit kept the new weight.
  Grail’s empty 409 left Chromium showing its own error page. Following
  Stockroom, versioned editors show the submitted fields and a link to
  the latest version. Both shops kept the first packer’s weight when
  the second reapplied the depot. Bypassing the access check failed
  `TestFormPageAccess`. Joined failures still reach the error handler.
  The controller and unversioned form stay unchanged. The framework
  adds ten lines and `Form.Stale`. The generated editor adds nine lines
  (337 bytes). In a SQLite shop, three runs of 400 updates kept four
  driver calls and about 30 KB per success. On conflict the access
  check added one call to three, and rendering took allocations from
  278 to 728 (23 to 48 KB). The binary grew by 18,528 bytes. Five
  alternating heading edits and request tests took a median 5.46 s
  before and 5.06 s after on a busy host. The timings overlap.
- Action View’s `DatetimeLocalField` formats wall time with optional
  seconds. Grail labels the generated control UTC and displays finer
  fractions in a text box. With Chromium in Toronto, both generated
  shops kept a scan at 14:30 UTC and converted a second scan across
  midnight. Editing and resaving preserved all six fractional digits.
- Action View Overview and Layouts and Rendering explain which data
  a partial receives. Follow the shop’s product, form, submission and
  rendered page through their templates. Campfire’s three frame IDs
  depend on page data, so the shop’s constant ID alone does not justify
  a second frame API.
- Rails invalidates the template cache in development. Grail checks
  a controller’s pages together. With a misspelled field at startup,
  Chromium got 503 on products and 200 on parcels. Correcting the field
  restored products without a restart. Repeating the typo kept the good
  page. The same session verified a label edit and both frame layouts.
- Active Storage Overview’s authenticated controllers and
  `DiskService#download` separate authorization from missing files.
  Removing the shop preview used to return 500. Both generated shops
  now check for 404 while the original is still downloadable. The
  operator supplies an absolute directory. Each request closes its own
  root handle.
- Campfire analyzes an avatar on upload. Rails can process a variant on
  demand. The shop makes its preview before reserving storage and uses
  the same function to repair one offline. The PostgreSQL and SQLite
  walkthroughs checked byte-for-byte recovery and rejected invalid images
  without leaving a directory. The abandoned upload sweep runs on SQLite.
- Rails’ `MirrorService#mirror` skips an existing key. In the SQLite
  inventory race both workers tried the PUT and neither checked the
  winner. `Bucket.Copy` verifies size and checksum on conflict. The
  inventory dropped 13 lines, storage gained 27 and its tests gained
  101 at `47967e1e`. This optional method adds no SQL or generated code.
  The 64 KiB disk-to-transport trial went from 41 allocations (140,485 B)
  to 42 (140,660 B). A retry took 57 allocations and one HEAD. Storage
  archive size rose from 1,207,718 to 1,225,126 bytes. Concurrent edit
  rebuilds took 188 and 171 ms respectively. Both shops caught a
  different four-byte object behind the same ETag on a local TLS
  endpoint. Provider signing and retention policy stay with the app.
- Action Text’s `Content` test resolves a gallery in one query. Campfire
  preloads message embeds. The [packing note](../../examples/guides/web/content/photo-gallery.md)
  repeats one photo with two captions. The SQLite inventory used to
  align query rows with token positions by hand. Now `draft.Verify`
  binds the positions and `VerifiedGallery` takes previews by photo ID.
  The app still checks access in document order. A collision across the
  two source tables now fails the save. Both upload tests recovered a
  claimed grant after a later reference failed.
- The change removed five SQLite lines, added 42 rich text lines and
  added 109 test lines in total. Generated code and the single bulk query
  stayed the same. Six alternating warm app edits on a shared machine
  had medians of 7.83 and 7.94 s. The app archive shrank 2,730 bytes and
  the rich text archive grew 38,500. Rendering three positions for two
  photos took 540 allocations (54,177 B), up from 538 (53,672 B).
  With one photo hidden, allocations went from 341 to 343. Both shop
  tests caught a preview keyed by token and a missing revocation. A
  generated shop rejected `Stored`, `Display` and `Editor` on a draft
  at compile time. Rails and the three Trix browser tests passed.
- *Caching with Rails* covers low-level data, fragments and conditional
  GETs. The quote and card exercises now isolate each cache decision.
  Reusing the shipment revision returned 750 cents instead of 1050.
  A second browser without an ETag reused the server fragment. Omitting
  the template digest returned 304 after the markup changed. Both
  restored examples passed in external SQLite apps. The shared cache
  guide distinguishes an expired quote from one for a different weight
  (TestRefreshVersionIsolation).
- *Active Record Associations* resolves models across namespaces with
  `class_name`. The [stock list](../../examples/guides/web/content/stock-view.md)
  contrasts a local preload, a view for packing and an explicit call
  to reserve stock. In the generated SQLite shop, selling the last tin
  emptied the list. Leaving one tin made the final assertion fail.
  Campfire uses all four views in production SQL. Chat reads
  `chat_directory`, `room_presences` and `active_push_devices`.
  Accounts reads `shared_rooms`. Those reads do not exercise the
  generated Go relations for the views.
- *Active Record Migrations* and *Active Record Querying* introduce
  migration status, batching, preloads and left joins. The shop checks
  shelf migration status and reopens the mug after migrating. A direct
  review preload already fills the product pointer. Removing the nested
  preload kept both engine tests green. Adding the third row before
  filtering exposed the distinction between reviews and comments.
- The ranking report uses the [typed SQL generator](typed-sql.md).
  One query file produced the same rows as the Arel projection in
  fresh PostgreSQL and SQLite shops. On both engines, switching to
  `rank()` tripped the stale-file check and then ranked the cup and
  plate third after regeneration. Applying the stock filter only to
  the relation removed the mug before ranking.
- *Active Record Callbacks* and Campfire’s password changes put local
  work on the transaction that commits it. Counting immediately in the
  SQLite import test left a count of one after rollback. Restoring
  `AfterCommit` kept it at zero.
- *The Asset Pipeline* follows a stylesheet from source to a digest
  URL. Campfire already calls `Assets.Path` in templates. Using it in
  Guides removed a forwarding method. The browser checks both cache
  policies and the reload test checks the URL after a CSS edit.
- *Action Controller Overview* and *Action Text Overview* prompted two
  shop exercises. On both engines the count test caught a deliberate
  change from zero to −1. A stored mention followed a rename, then
  lost its display name when the reader lost access.
- Rails’ authentication generator saves the return URL in the session.
  Grail carries a local GET path through the sign-in form. The shop
  follows a guest from the mug to sign-in and back. The nested review
  lookup checks both IDs and propagates a missing row before reading
  the finder result.
- Active Storage checks attachment references when purging old blobs.
  The portrait exercise separates the directory cutoff from the
  account lookup and excludes concurrent attaches during cleanup.

## Jobs and scheduling

Rails Campfire starts imports in `after_create_commit`. Grail’s
`queueImport` writes the job in the import transaction. The shop checks
both stock and queue depth after each sale. In a generated SQLite shop,
changing the threshold to `< 5` queued a second review. Skipping batch
maintenance left two completed reviews without a summary. Discarding
the current failure succeeded where the older selection failed.

Solid Queue’s worker claims from configured queues and posts each
execution to a pool. The shops register typed handlers before polling.
With `Handle` the SQLite test retried the same warehouse request after
an outage. With `HandleTx` the PostgreSQL test rolled back a captured
message and committed one on retry. A separate SQLite shop ran the
receipt, router and alert test without installing authentication.

Active Support and Grail agreed on the Toronto weekends of March 8 and
November 1, 2025. Advancing one calendar day kept 09:00 after 23 and 25
hours respectively. Substituting 24 hours failed the spring assertion
at 10:00. All five restored shop tests passed.

Solid Queue's `limits_concurrency` can group jobs across classes.
The [warehouse exercise](../../examples/guides/web/content/warehouses.md)
puts two queues on two printers. Removing the shared group freed a
printer too soon. A fresh shop ran this and TestRestock with only the
queue installed. Its web files were unchanged. Adding authentication
afterward reused all 14 job migrations.

The [Active Job guide](https://guides.rubyonrails.org/active_job_basics.html#recurring-tasks)
introduces the schedule alongside the queue. Solid Queue starts with
`RecurringTask#next_time`. Grail retains an overdue time across restarts.
Both engines queued one job for a year of missed ticks by default.
Inventory’s label test opts into replay. In the shop, replacing 09:00
Toronto with 14:00 UTC missed Sunday’s opening by an hour.

## A channel with a fixed topic

Solid Cable’s listener polls for committed messages. The shop sells
from a separate command, so its web server must poll too. Campfire
can also wake local listeners on commit. In the [desk exercise](../../examples/guides/web/content/live-stock.md),
a rollback left the listener quiet and two sales took one refresh
signal. Removing the hub from the writer’s context failed the check.

Rails Campfire selects a room from subscriber input. Rails
`Channel::Streams#stream_from` waits for a working subscription before
confirmation. The shop's sales feed and Campfire's sidebar and imports
already know their topic at connection time. Their handlers used to
accept JSON just to ignore it and call `Forward`. Now they register
`actioncable.SubscribeTo[string](listener, topic, check)`. Room selection
and per-message filtering still need application code.

| Measure | Before and after |
| --- | --- |
| Application | Shop channel 39 to 36 lines. Campfire connection and two channel files 107 to 83 lines in one file. |
| Framework | Nine production lines and 52 test lines added. |
| Public concepts | One function returns the existing subscription type. Fixed feeds need no identifier parser. |
| Generation | No change to generated files. |
| Build | Combined Action Cable and Campfire channel archives grew 3,352 bytes. Median channel compile 121 to 126 ms across 40 alternating pairs on a busy M5 Pro with Go 1.27.5. No whole-build estimate. |
| Allocations | Median of three 300-iteration SQLite runs with three Go processors. A connection went from 78 allocations and 3,836 bytes to 80 and 3,854. With sidebar, 127 allocations both times and 5,757 to 5,694 bytes. Missing cookie stayed at zero. |
| Statements | Both versions issued zero for a guest, two for login and two per sidebar or import subscription. |
| Correctness | Two subscribers start at separate heads. Switching the topic or skipping the delivery check failed TestSubscribeTo. Moving the recovery read after the next sale lost it in TestPackingDesk. |

An independent reader used the guides and public API docs to build a
30-line sales channel and verify delivery to two live clients. The
first test took 5.8 seconds. A 38-line replay extension checked the
saved position and revocation within a batch. The reader needed clearer
seller setup, standalone SQLite migrations and cursor semantics. Those
now live in the [channel guide](../../examples/guides/web/content/stock-channel.md),
the [cable README](../../cable/README.md#retained-messages) and Listener docs.

## Accepting a request and finishing work

Rails’ [error reporter](https://guides.rubyonrails.org/error_reporting.html)
marks reported exceptions and their causes. Grail scopes those identities
to a request or job and lets a later unhandled failure through. In both
generated shops, moving the tracking warning above the fallback decision
produced a warning and an error with one request ID. The test rejected
the second log record. Restoring the early return passed.

Rails' [Action Mailbox guide](https://guides.rubyonrails.org/action_mailbox_basics.html)
separates ingress, routing and retention. Its `InboundEmail` tests
redeliver sources with and without a Message-ID. The shop sends three
HTTPS requests with one ID to the generated server, routes two receipts
and captures one alert. Changing a byte produced a third receipt.
Ignoring the recipient produced a second alert.

A fresh reader built the shop, signed in, tested the relay and printer
and added a second dock in about four minutes with a warm build cache.
Eight recipient cases passed with no source lookup. A copied invoice
exposed an application decision about which address takes priority.
The guide now asks readers to make that choice.

Rails Campfire’s Opengraph tests cover missing and inaccurate lengths.
The supplier exercise uses the same client as Grail Campfire, with
`MaxRedirects: -1` for one fixed address. The SQLite and PostgreSQL shops
accepted exactly 1 MiB and discarded partial bytes on overflow. Allowing
one extra byte accepted a bad feed. Restoring the default redirect limit
imported the login page.
Deleting the replacement push subscription instead of the expired one
failed TestPushExpiry. These checks use local responses.
