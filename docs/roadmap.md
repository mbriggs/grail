# Grail roadmap

The [design principles](../DESIGN.md#governing-principles) govern this
roadmap. Reviews suggest work. Prioritize it by the application behavior
at risk, the evidence we can establish and the complexity we can remove.

Both **Now** tracks are complete. Finish the typed query baseline (D25)
and SQLite module merge (D21) before expanding public APIs. Then follow
Stockroom and Campfire requests through controllers, views and forms.
Fix reproduced correctness defects as they surface. Close items with
evidence in the [coverage ledger](../COVERAGE.md), [record specification](record.md)
or [view study](view-study.md). Keep choices in the
[decision log](../DECISIONS.md). Retire review claims that fail reproduction
and record the contrary evidence.

## Now · Make verification failures visible

Coordinate changes to the scripts and workflows with the ongoing
verification optimization. Preserve a short local feedback loop.

- [x] **Prove the test runner detects incomplete runs.** [Stream tests](../tools/testlog/main_test.go)
  cover package-qualified requirements, missing leaves, truncation, panics,
  package skips, packages without tests and cleanup after a skip. Injecting
  exit 17 after a complete passing stream also failed the external gate.
  A stream alone cannot reveal a package that never started.
- [x] **Run every reference comparison.** [External verification](../bin/verify)
  now runs both modules. A strict run passed the previously omitted browser
  tests for directs, closed rooms and emoji and the Rails polynomial delay,
  association join, bit, hstore and network comparisons. [Nightly CI](../.github/workflows/reference.yml)
  uses a frozen Ruby bundle and Playwright’s matching Chrome for Testing.
  [Local bounds](../internal/testcases/cases_test.go) reject missing or
  repeated cases on each invocation. The runner checks required tests by
  package and rejects skips.
- [x] **Make coverage changes reviewable.** [Scorer tests](../tools/crap/main_test.go)
  exercise real profiles, nested and package-level literals, stale exceptions
  and equal-sized changes to the zero-coverage set. The gate includes the
  scorer. [Review new gaps](../CORRECTNESS.md#running-the-checks) by identity.
- [x] **Check the supported build matrix.** [CI](../.github/workflows/verify.yml)
  runs both race suites on the shared Go 1.27 minimum with PostgreSQL
  and SQLite, Windows cross-builds and pinned lint checks.
  A local macOS run took
  7.2 seconds to install the frozen bundle and 15.3 seconds for a warm
  selection of Rails, LiveRails and Solid race tests. Measure cold Linux
  runs before adding a PR comparison job. Keep Chrome nightly.
- [x] **Exercise reachable failures.** [Boundary fuzzers](../COVERAGE.md#verification-boundaries)
  reached command dispatch, signed payloads and UTC timestamp overflow.
  Cache contenders synchronize after observing a miss. Replayed the
  minimized ISO 8601 precision failure from the checked-in corpus.

## Now · Reproduce the remaining correctness risks

Prioritize crashes, silent writes and data loss. Start with a failing
public operation on the affected engine or client. Keep this list bounded.
Route new persistence leads to the [record audit](record.md#audit-sequence)
unless a reproduced crash, silent write or data loss warrants interruption.

- [x] **Nullable PostgreSQL multiranges.** [Generated record tests](../recordgen/testdata/association_test.go)
  distinguish NULL, empty and populated values in text and binary formats.
- [x] **PostgreSQL draft defaults.** [Save a required empty string](../recordgen/testdata/index_test.go)
  under a typed NULL default and [compare numeric array casts](../recordgen/testdata/native_upsert_test.go)
  with a database insert.
- [x] **Generated record integrity.** [SQLite generated records](../recordgen/testdata/sqlite_test.go)
  preserve temporal keys through deferred touches and savepoint destruction.
  Minute-precision timestamp defaults now survive draft comparison so
  clearing them saves NULL.
  Copying a nullable dynamic field now preserves an empty BLOB through
  projection and save. SQLite BLOB drafts preserve explicit NULL and
  empty bytes over text and numeric defaults. SQLite numeric and boolean drafts preserve zero,
  false and NULL edits over exponent, quoted, binary and hexadecimal
  defaults, including [signed masks and digit separators](../recordgen/defaults_test.go).
  [PostgreSQL character defaults](../recordgen/testdata/native_upsert_test.go)
  preserve explicit blank and NULL edits across fixed-width scalar and array fields.
  Decimal literals on PostgreSQL integer columns now round before draft
  comparison, including bigint ties beyond float64 precision.
  [Campfire trials](record.md#reading-typed-changes)
  exposed a bypass in inferred field types. [Names-only diffs](record.md#keeping-only-changed-names)
  avoided copying untouched attachments. [Generated originals](record.md#generated-originals)
  replace the typed readers. [Both engines](../recordgen/testdata/index_test.go)
  exercise drafts, untracked inputs, computed columns and mutation isolation.
  [Compiler checks](../recordgen/association_test.go) reject foreign rows
  and columns in Original and Changed.
- [x] **Consistent query failures (principles 6–8).** [Both adapters](../record/empty_scope_test.go)
  already compiled empty reads. Grouped writes with a zero limit now
  validate without execution. [PostgreSQL statement triggers](../examples/store/none_test.go)
  distinguish skipping a write from executing one that matches no rows.
  [Write safety rules](../AREL.md#empty-scopes) still reject ungrouped pagination.
- [x] **Browser and request lifecycle.** [Chromium](../web/browser_test.go)
  verifies an external link preserves an open form and cross-site writes fail.
  [Flash expiry](../web/flash_store_test.go), [canceled requests and body limits](../web/report_test.go)
  and [failed field filters](../report/report_test.go) have regression tests.
  The installed websocket.Accept requires a successful Hijack. A plain
  [HTTP/2 GET](../actioncable/server_test.go) returns 426 before Connect.
- [x] **Cache and cable boundaries.** [SQLite bulk writes](../cache/lease_delay_test.go)
  retain a full TTL at writer unlock. [Rails imports](../cache/import_test.go)
  cover shared strings, truncation and both formats' framing limits.
  [Retention](../cable/messages_test.go) already respects strict age comparisons
  on either side of a database tick. [Listener cancellation](../cable/listener_test.go)
  closes both the original and replacement transports.
- [x] **Untrusted content.** [Campfire upload measurements](../examples/campfire/PORT.md)
  inform the [file handler limit](../examples/campfire/web/uploads_test.go).
  [Decoded dimensions](../storage/file_test.go), [avatar resizing](../examples/campfire/profile_test.go)
  and [rejected message and file writes](../examples/campfire/media_test.go)
  have regression tests. [Action Text comparisons](../richtext/plain_text_test.go)
  cover pasted wrappers while the [display allowlist](../richtext/content_test.go)
  remains unchanged.

## Next · Measure structural costs before growing the API

- [ ] **Typed query compilation.** Adopt [pointer row tags in arel](../DECISIONS.md#d25-use-pointer-row-tags-in-arel).
  Preserve value-based record types and query methods. Keep column and
  row errors in the [negative suite](../recordgen/association_test.go).
  Measure the same Campfire build with [bench-compile](../bin/bench-compile)
  and repeat with 100 distinct table layouts. Report archive bytes, symbol
  families, linked size, cold compile and single-edit test time separately.
  Check query output and allocations. Compare against the
  [D19 baseline](record.md#direct-association-writes) and the earlier
  [method experiments](record.md#cost-of-shrinking-the-surface). Reject
  changes that only move compilation into other packages. Apply the
  [build cost guidance](../DECISIONS.md#d23-use-build-costs-to-guide-review)
  to D19 itself. Compare a cheaper implementation against the same
  owner-transfer race and compile-time rejection tests. Establish new fixed
  Campfire and 100-table baselines from the selected representation before
  tracking cumulative growth.
  [Removing 42 redundant compiler directives](record.md#inlining-and-compiler-directives)
  left symbol counts unchanged on both workloads.
  [Field signatures](record.md#what-a-field-signature-pulls-in) exposed
  more cost than [repeated operations](record.md#sharing-generated-operations).
  [Removing 29 private methods](record.md#private-method-costs) saved 3.9%
  in chat at a cost of 54 net framework lines. Keep the existing methods.
  [Method and alias trials](record.md#moving-methods-in-real-queries)
  and [100-table edit times](record.md#pointer-row-tag-experiment)
  are recorded. [Application migration](record.md#migrating-explicit-row-tags)
  exercised both adapters and generated callers. Repeat the measurements
  on the shipped implementation before adopting a baseline.
- [x] **Cost of tracked reads.** [PostgreSQL measurements](record.md#cost-of-tracked-reads)
  cover a 40-row page and 5 MiB file. Keep full record tracking for edits.
  Campfire now uses a single-column avatar projection.
- [x] **Stockroom index (principles 4 and 10).** The [grouped query](../examples/store/web/products.go)
  preserves zero counts, search and ordering in one statement.
  [HTTP measurements](record.md#stockroom-subscriber-counts) compare
  preloading, a correlated count and grouping with 0 and 10,000 subscribers.
- [x] **Cold start.** [Standalone PostgreSQL and SQLite trials](../COVERAGE.md#scaffold-onboarding)
  exercised two resources, invalid and valid submissions and a validation
  edit. [Scaffold tests](../cmd/grail/scaffold_test.go) reproduce the partial
  write and check that repairing the directory permits a retry.
- [ ] **SQLite module boundary.** The [single-module and consumer trials](../COVERAGE.md#sqlite-module-trial)
  passed without PostgreSQL. Both module layouts compile pgx.
  [Merge the SQLite example into the root module](../DECISIONS.md#d21-use-one-go-module-for-grail-and-its-examples)
  and use one driver version. Remove duplicate verification steps. Confirm
  root tests run the required SQLite cases and standalone scaffold tests
  still exercise both engines.

## Next · Settle persistence and input contracts

Use [the record audit](record.md) as the baseline. Keep simple writes
direct and pass context and the database explicitly.

- [x] **Edits and forms (D12).** [Application checks](../COVERAGE.md#stockroom-edits)
  cover partial and full edits, stale versions, repeated scalars, lists
  and redisplay. [Compared request shapes](../PERSISTENCE.md#matching-forms)
  and retired the private Stockroom binder and renderer.
- [x] **Generated CRUD (principles 3–5).** The [scaffold](../cmd/grail/scaffold/model.tmpl)
  saves a loaded revision. [Two-engine checks and costs](../COVERAGE.md#generated-edits)
  cover direct and browser validation, unchanged input and a private
  column added after generation.
- [x] **Retire settled trials (principle 5).** Campfire now checks
  [generated handles](../examples/campfire/chat/handles_test.go) directly.
  The [48 Stockroom edit histories](../examples/store/inventory/product_edit_test.go)
  now run against PostgreSQL. Removed the private patch and revision wrappers.
- [x] **Direct association writes.** [Race a transfer](../examples/store/lookup_test.go)
  against Save and [check composite ownership](../examples/sqlite/lookup_test.go).
- [x] **Nested writes.** [Order, Stockroom and Rails sponsor checks](../COVERAGE.md#nested-writes)
  cover omitted children, callback and job rollback, singular through
  reads, overlapping owner IDs and explicit equivalents of autosave and
  dependent destruction.

## Then · Follow a request through controllers and views

Use Action Dispatch, Action Controller and Action View as the references.
Keep the trial internal until the public conventions work in both apps.
The open choices are [explicit formats, template syntax and one-button forms](../DECISIONS.md#pending).
Test the behaviors below independently of their spelling.

- [x] **Sessions and controllers.** [HTTP and Chromium checks](../COVERAGE.md#sessions-across-tabs)
  cover ambiguous credentials, rotation, revocation, protected retries,
  CSRF, destination notices and overlapping routes.
- [x] **Views, Turbo and assets.** [Campfire message checks](../COVERAGE.md#message-views-and-assets)
  cover a full page and frame, escaped redisplay, HTML redirects, live
  replacements and asset invalidation across deployments.
- [x] **Typed block callbacks.** [D42](../DECISIONS.md#d42-pass-typed-blocks-as-synchronous-go-callbacks)
  passes the [Stockroom form comparison](../examples/store/web/view_test.go)
  in the internal compiler. [Measure the overhead](view-study.md#compiled-stockroom-form)
  again as shared partials replace the test helpers.
- [ ] **Dispatch (D30–31).** Start with [Stockroom show](../examples/store/web/products.go)
  returning a product and Campfire returning several page values. Check
  implicit view lookup, explicit context cancellation and fresh controllers
  under parallel requests. Keep direct HTTP handlers usable. Through
  Stockroom create, verify 422 redisplay without a write and redirect with
  a notice. Inject load, action and nested render errors. No proposed
  redirect, success headers, flash or partial body may escape on failure.
- [ ] **Formats (D28, D29 open).** Replace the private comparison in Health
  and Campfire. Enumerate offers, missing and repeated Accept headers,
  weights, exclusions, wildcards, custom media, 406 and Vary. Compare
  routed formats with Rails under conflicting headers and dotted IDs.
- [ ] **View inputs and validation (D34–38).** Verify that loops retain
  `data`, partials receive their own input and `view` stays the controller.
  Reject shadowing, non-boolean conditions, bad fields, arguments and
  block types before publication. Test application extensions through
  the same mechanism as built-ins. Use source diagnostics, named capture
  and cached blocks to evaluate D35 against plain Go templates.
- [ ] **Partials and helpers (D39–40, D42).** Render the same named partial
  from a page, helper and action. Check isolated locals, caller scope on
  yield, skipped and repeated callbacks, typed parameters and errors.
  Scaffold an embedded ApplicationHelper. Render Campfire messages outside
  HTTP with that receiver. Reject nested viewer dependencies and test
  shared output across users with different permissions.
- [ ] **Layouts and named content (D32–33).** Exercise controller ancestry,
  application fallback, explicit overrides and layout-free message pages.
  Model nested contributions to the head, title and footer. Check append
  order, replacement, title escaping and default branding on cache hits
  and misses. Verify that a failed render cannot affect the next request.
- [ ] **Forms (D12, D41 open).** Compare the [helper inventory](view-study.md#action-view-helper-inventory)
  against Stockroom edits, Campfire sign out and a custom boost button.
  Submit actual markup through FormProtection. Check accessible labels,
  escaped invalid input, method override exactly once, token-free GETs,
  protected writes and no local token on external actions. Remove duplicate
  hidden fields as callers move.

### Evidence required for the view layer

Apply these checks as each behavior lands. Record the upstream test,
Grail contract, intentional differences and repeatable command in the
coverage ledger. Keep a local regression for each external comparison.

- [ ] **Reference and model tests.** Run matched Rails and Grail fixtures
  for lookup, capture, yield, forms and rendering errors. Compare parsed
  DOM, response metadata and submitted values. Exhaust small layout trees,
  capture sequences and nested scopes against independent Go models.
- [ ] **Escaping and parser tests.** Fuzz raw templates and valid nested
  templates with mutated data, helper results and block bodies. Compare
  escaping with equivalent hand-written html/template fixtures in text,
  attributes, URLs, scripts and styles. Check rendered DOM in Chromium,
  including cached fragments and Turbo replacements. Reject unsafe
  context transitions and verify diagnostics point into the source file.
- [ ] **Reload and isolation.** Under the race detector, pause concurrent
  renders at barriers, change a shared partial and inject parse, type,
  read and execution failures. Reject invalid startup, retain the last
  valid set on failed reload and recover on correction. Each render sees
  one version throughout, with its own receiver, buffers and named content.
- [ ] **Application and cost checks.** Exercise Stockroom create and edit
  and the full Campfire room, frame and stream in a browser. Extend the
  [rendering measurements](view-study.md#rendering-costs) to direct Go,
  standard templates and the candidate on identical output. Record cold
  validation, markup-save to browser time, Go rebuild time, generated code,
  archive size, allocations, retained memory, concurrent throughput and
  tail latency for warm and cold caches. Count queries as the timeline grows.

## Then · Verify remaining Rails application capabilities

[D20](../DECISIONS.md#d20-grail-owns-conventions-and-lifecycle) assigns
each lifecycle to Grail and leaves application policy with the caller.
A completed trial demonstrates the scenario. Shipping the convention
can involve a package, editable generated code or a library integration.

- [ ] **Retire legacy flash.** [Remove web.Flash](../DECISIONS.md#d26-retire-the-fixed-name-webflash-map)
  and migrate the [proxy test](../web/proxy_test.go) to FlashStore.
  Preserve cookie security and consumption checks behind trusted proxies.
  Recheck destination notices in both applications.
- [ ] **Generated authentication.** Build a fresh app with editable sign-in
  and password reset handlers. Verify rotation, revocation and expired
  links, then regenerate records and check that handler edits survive.
- [x] **Storage.** [Campfire attachment checks](../COVERAGE.md#attachment-downloads)
  cover upload, authorization, streaming, purge, revocation and rollback.
- [x] **Rich text.** [Compare user mentions and emoji](../examples/campfire/web/inline_test.go)
  with Action Text batch lookup.
- [ ] **Inline editing and rendering.** Follow [D13](../DECISIONS.md#d13-preserve-rich-text-references-and-let-applications-resolve-them)
  through a Campfire compose, save, edit and redisplay cycle. Check HTML
  and plain text, repeated slots, forged references and revoked access.
  Keep lookups bounded and skip them for plain messages. Use the trial
  to choose the public API.
- [x] **Outbound and inbound mail.** [Stockroom trial](../examples/store/inventory/mail_test.go)
  sends MIME to a local HTTP provider, unsubscribes after a 503 and
  suppresses the retry. Concurrent duplicate inbound deliveries commit
  one unsubscribe.
- [ ] **Mail integration.** Move outbound capture to `mailer`, exercise
  preview, delivery and retry through a configured transport, and route
  inbound mail through `mailbox` to an application handler. Repeat the
  unsubscribe and duplicate delivery checks.
- [x] **SQLite queue trial.** [Inventory label jobs](../examples/sqlite/queue_test.go)
  exercise transactional enqueue, rollback, process exit, concurrent
  claims and stale completion under native writer serialization.
- [ ] **SQLite worker.** Measure throughput, allocations and build cost
  against the trial. Repeat the inventory checks through a public worker
  and verify redelivery after a lease expires.
- [ ] **Solid Queue installation and polling.**
  [PostgreSQL polling](../job/poll_bench_test.go) measured three client
  statements without an observer and five with one, including under a
  backlog of 20,000 future jobs. [Migration 27](../job/migrations/027_job_poll_due.sql)
  reduced [candidate buffer accesses](../job/dispatch_plan_test.go) from
  408 to three without an additional index or client statement.
  [Blocked recovery](../COVERAGE.md#blocked-recovery-page-cost) now checks
  two holders to fill a two-job page with 2,000 expired keys. All-live
  backlogs still require checking every waiting key.
  [Scheduler pagination](../COVERAGE.md#scheduler-page-cost) reduced task
  rows visited from 20,070 to 76 for ten due tasks among 20,000 while
  retaining ID order and the original cutoff.
  [Dispatcher recovery](../job/dispatcher_test.go) now drains stalled
  callbacks across pages. With a page size of two, two rejected callbacks
  previously delayed three healthy ones until later cycles. One pass now
  reaches all five in three page queries without retrying either failure.
  [Worker recovery](../job/batch_test.go) also reaches later pages,
  rotating through delivery between pages and deferring new arrivals.
  [CLI installation and upgrade tests](../cmd/grail/job_install_test.go)
  cover a fresh app, locked work, retry and reinstall with local edits.
  Stockroom and Campfire both copy the current sequence.
  A [single-script trial](../COVERAGE.md#job-schema-baseline-trial)
  exercised both applications and a locked upgrade. [Existing histories](../COVERAGE.md#reinstalling-into-an-existing-application)
  rejected a renamed baseline on migration. The [current installer](../cmd/grail/install_test.go)
  checks the whole package against the timestamp cutoff before copying.
  [Squash all 27 scripts](../DECISIONS.md#d22-ship-one-pre-release-job-schema)
  and replace both example copies. Verify fresh install, reinstall with
  local edits, Stockroom delivery and Campfire on the shipped baseline.
  Test locked upgrades with queued work from that baseline.
- [x] **Cache failures.** [Compare Solid Cache Failsafe returns and reports](../cache/README.md#when-the-database-is-unavailable)
  with connection loss, timeouts and caller cancellation. SQLite labels can
  regenerate under contention. Failed invalidations remain observable.
- [x] **Solid Cache and Cable costs.** [Capacity sampling](../cache/README.md#capacity-and-sampling)
  reduced sweep time but missed targets in both directions.
  [Lagging readers](../cable/README.md#fan-out-with-lagging-readers)
  needed more cursor reads while fast readers finished independently.
- [x] **Advanced persistence scenarios.** Compare [private URLs and a
  custom attribute type](../ACTIVE_RECORD.md#private-values-and-custom-types)
  with Active Record on both Go adapters. Check [independent database
  commits](../record/multidb_test.go) against Rails. [Offline cutover](../record/encrypted_cutover_test.go)
  checks stale exports. [D27](../DECISIONS.md#d27-keep-encrypted-column-migrations-application-owned)
  leaves shared ciphertext optional and excludes a dedicated Rails codec.
  Track [remaining gaps](../COVERAGE.md#work-remaining).

Use [Campfire](../examples/campfire/PORT.md) when a feature exposes a
missing reusable behavior. Stop once that behavior has a regression and
a real caller. Product integrations and full importer parity have their
own backlog.

## Completion standard

Show the application before and after, the reference behavior, any
intentional difference and a regression that fails when the invariant
is broken. Use the [eight design measures](../DESIGN.md#evaluating-a-change)
and the [verification guide](../CORRECTNESS.md) to assess each change.
Move useful prototype assertions onto production paths and delete superseded
experiments and wrappers in the same slice. Update affected guides and
counts, check local links and anchors, and compile changed examples.

The current checkout already includes [checked relation SQL and predicates](record.md#query-composition),
[leaner computed-column revisions](record.md#tracked-saves),
[membership histories](record.md#associations) and
[restock commit failures](record.md#transaction-outcomes). Recent fixes
cover [direct conversation names and invalid product text](record.md#application-inputs)
and [PostgreSQL geometry upserts](../recordgen/testdata/native_upsert_test.go).
Keep those regressions when simplifying their implementations.
