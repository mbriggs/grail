# Grail roadmap

The [design principles](../DESIGN.md#governing-principles) govern this
roadmap. Reviews suggest work. Prioritize it by the application behavior
at risk, the evidence we can establish and the complexity we can remove.

Start with the test runner. Work through both **Now** tracks before
expanding persistence APIs. Fix reproduced correctness defects as they
surface. Run the structural compile experiment before adding more generated
operations. Close items with evidence in the [coverage ledger](../COVERAGE.md)
or [record specification](record.md). Keep choices in the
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
  runs the root suite on minimum Go with PostgreSQL, both race suites on
  the newer toolchain, Windows cross-builds and pinned lint checks.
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
- [ ] **Generated record integrity.** [SQLite temporal keys](../recordgen/testdata/sqlite_test.go)
  now survive deferred touches and savepoint destruction. Resolve the
  [dirty accessor mismatch](../DECISIONS.md#d24-how-should-a-dirty-read-handle-the-wrong-field-shape).
  Require correct round trips or explicit rejection, including negative
  compiler tests where the types can enforce the rule.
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

- [ ] **Typed query compilation.** Compare the current value row tag with
  a pointer or distinct marker sharing a compiler shape. Keep column and
  row errors in the [negative suite](../recordgen/association_test.go).
  Measure the same Campfire build with [bench-compile](../bin/bench-compile)
  and repeat with 100 distinct table layouts. Report archive bytes, symbol
  families, linked size, cold compile and single-edit test time separately.
  Check query output and allocations. Compare against the
  [D19 baseline](record.md#direct-association-writes) and the earlier
  [method experiments](record.md#cost-of-shrinking-the-surface). Reject
  changes that only move compilation into other packages. Apply the
  [proposed cost review](../DECISIONS.md#d23-when-should-build-cost-block-an-abstraction)
  to D19 itself. Compare a cheaper implementation against the same
  owner-transfer race and compile-time rejection tests. Establish new fixed
  Campfire and 100-table baselines from the selected representation before
  tracking cumulative growth.
  [Field signatures](record.md#what-a-field-signature-pulls-in) exposed
  more cost than [repeated operations](record.md#sharing-generated-operations).
  [Method and alias trials](record.md#moving-methods-in-real-queries)
  and [100-table edit times](record.md#pointer-row-tag-experiment)
  are recorded. Resolve [D25](../DECISIONS.md#d25-should-explicit-arel-types-use-pointer-row-tags)
  before adopting a baseline.
- [ ] **Cost of tracked reads.** Compare full reads with an equivalent
  untracked projection of the same columns on a timeline and a large
  writable blob. Measure allocations, retained bytes and application code.
  Revisit D7 if a cheaper path preserves independent copies, dirty detection
  and protection against saving partial rows.
- [ ] **Stockroom index (principles 4 and 10).** The [controller](../examples/store/web/products.go)
  preloads full subscriber records for a [count](../examples/store/web/templates/products/index.html).
  Compare a grouped count using existing queries. Preserve search, ordering
  and products with no subscribers. Measure allocations with 0 and 10,000
  subscribers and verify statement count stays independent of product count.
- [ ] **Cold start.** From outside the checkout, use only README and public
  package docs to create a Stockroom-sized app with each database. Migrate,
  scaffold, submit invalid and valid input, edit a field and run tests.
  Record missing instructions, handwritten glue and time to first passing
  test and first edit. Feed failures into the module, D12 and scaffold trials.
  Inject scaffold failure and check for partial files.
- [ ] **SQLite module boundary.** Test a single module against a standalone
  consumer. Compare minimum Go version, driver compatibility, transitive
  dependencies, generated app builds and duplicated CI steps before deciding.
  Trace pgx via [record/sqlite](../record/sqlite/relation.go) with
  `go list -deps` before and after. Verify the app runs without a PostgreSQL server.

## Next · Settle persistence and input contracts

Use [the record audit](record.md) as the baseline. Keep simple writes
direct and pass context and the database explicitly.

- [ ] **Edits and forms (D12).** Permitted selections currently appear in
  [Stockroom tests](../examples/store/inventory/revision_input_test.go).
  Compare them with [production form binding](../examples/store/web/products.go),
  SQLite inventory and [Campfire profile parsing](../examples/campfire/web/profile.go).
  Test untracked input, concurrent
  edits, missing versus null versus zero, duplicate scalars, lists and
  invalid redisplay. The controller owns the permitted shape. The view
  owns presentation. Retire competing binding prototypes once production
  tests cover their useful properties.
- [ ] **Generated CRUD (principles 3–5).** The [scaffold](../cmd/grail/scaffold/model.tmpl)
  emits a second field-by-field diff. Compare using the loaded record's
  revision on both engines. Require the same validation for direct and
  browser callers, no update for unchanged input and no unintended writes
  after adding a column. Count generated branches and SQL statements.
- [ ] **Retire settled trials (principle 5).** Move revision checks and
  benchmarks from the [detached handle trial](../examples/campfire/chat/handles_experiment_test.go)
  onto generated handles. Replay the [edit histories](../examples/store/inventory/edit_experiment_test.go)
  through production operations before deleting the private implementations.
- [x] **Direct association writes.** [Race a transfer](../examples/store/lookup_test.go)
  against Save and [check composite ownership](../examples/sqlite/lookup_test.go).
- [ ] **Nested writes.** Prove partial input cannot delete omitted children.
  Exercise rollback of nested edits, callbacks and dependent work. Extend
  the Rails fixture set to polymorphic targets sharing an ID, singular
  through paths, autosave and dependent destruction.

## Then · Verify Rails application capabilities

The [scope proposal](../DECISIONS.md#d20-which-rails-capabilities-should-grail-own)
distinguishes framework work from application policy. These are acceptance
scenarios. A working library integration can satisfy one.

- [ ] **Sessions and controllers.** Sign in, rotate a session, revoke it in
  another tab and retry a protected request. Check redirects, CSRF, scoped
  flash and method errors across overlapping room routes.
- [ ] **Views, Turbo and assets.** Render the same form as a full page and
  a partial. Verify escaped invalid redisplay, a live update, ordinary HTML
  fallback and asset invalidation after deployment.
- [ ] **Storage and rich text.** Upload, authorize, stream and purge a file.
  Check revocation and abandoned uploads. Compare inline references with
  Action Text and a second attachment type before deciding D13.
- [ ] **Outbound and inbound mail.** Go beyond PostgreSQL delivery capture.
  Deliver MIME to a local test server, inject a transient failure and
  unsubscribe before retry. Route a duplicate inbound message twice and
  verify a single domain effect.
- [ ] **Solid Queue.** Exercise enqueue, rollback, concurrent claims and
  crash recovery on SQLite with native writer serialization. Compare
  observed and unobserved PostgreSQL polling against scheduled backlogs.
  Identify any users who need pre-release upgrades before choosing a
  [single install baseline](../DECISIONS.md#d22-how-should-new-installs-acquire-the-job-schema).
  Verify fresh installs and subsequent upgrades with queued work in place.
- [ ] **Solid Cache and Cable.** Inject connection loss and timeouts.
  Compare Solid Cache Failsafe returns and reports per operation. Keep
  caller cancellation and failed invalidations observable. Measure exact
  versus sampled eviction and cable fan-out under slow consumers.
- [ ] **Advanced persistence.** Exercise encryption, custom types and
  multiple databases with upstream scenarios beyond Campfire. Track
  [remaining gaps](../COVERAGE.md#work-remaining).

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
