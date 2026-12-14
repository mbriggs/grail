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

- [ ] **Prove the test runner detects incomplete runs.** Feed
  [testlog](../tools/testlog/main.go) recorded and synthetic Go events.
  Two packages sharing a test name must satisfy separate requirements.
  [Stream tests](../tools/testlog/main_test.go) now cover truncation and
  package panics. Still exercise a package skip in strict mode, distinguish
  packages with no tests and log during cleanup after a skip.
  Require a failing exit and useful package, test and failure diagnostics.
  Check the producer exit status too. A stream ending cleanly between
  packages cannot reveal a package that never started without an expected
  package set.
- [ ] **Run every reference comparison.** In [nightly CI](../.github/workflows/reference.yml),
  provision pinned gems and browser dependencies and run both modules
  with all references enabled and skips forbidden. Prove discovery with
  `TestBrowserDirects`, `TestBrowserClosedRoomFilter`, `TestBrowserEmoji`
  and the Rails polynomial delay, association join, bit, hstore and network
  comparisons. Remove the parallel external name list and file-specific
  scan. Keep a small package-qualified set of critical fast checks.
  Make each history assert its own independent state space. Delete a case
  and a whole required test in fixtures to prove both failures surface.
- [ ] **Make coverage changes reviewable.** Exercise the CRAP scorer
  before including it in its own gate. Cover top-level function literals
  and nested closures without double-counting their branches or statements.
  Use the existing `--zero-cov` report to flag newly uncovered production
  functions. Prove that deleting unrelated uncovered code cannot hide a new
  gap. Keep CRAP alongside behavioral checks. Avoid splitting code solely
  to meet a score.
- [ ] **Check the supported build matrix.** Run root tests on the minimum
  Go version with PostgreSQL, retain both race suites on the newer toolchain,
  and cross-build non-Unix packages for Windows. Start pinned lint checks
  with demonstrated defects and narrow exceptions. Measure Ruby setup and
  test time separately before adding a PR comparison job. Keep Chrome nightly.
- [ ] **Exercise reachable failures.** Fuzz raw image, WebSocket command,
  CSRF, proxy, signed message and job argument inputs. Pair malformed bytes
  with valid envelopes around mutated payloads. Assert bounds, rejection
  without side effects and valid round trips. Replace contention sleeps
  with barriers, database lock observation or virtual time. Replay a
  minimized failure from the checked-in corpus.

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
- [ ] **Generated record integrity.** Check dirty accessors with mismatched nullability
  and SQLite temporal keys.
  Require correct round trips or explicit rejection, including negative
  compiler tests where the types can enforce the rule.
- [ ] **Consistent query failures (principles 6–8).** In both
  [PostgreSQL](../record/relation.go) and [SQLite](../record/sqlite/relation.go),
  All short-circuits empty scopes before compilation while Count builds
  first. Compare None and Limit(0) with invalid predicates across reads,
  counts and bulk writes. Document which errors must surface and prove
  empty scopes issue no statements. Keep native dialect errors observable.
- [ ] **Browser and request lifecycle.** Open a form, follow an external
  link in another tab and submit the original form. Also verify cross-site
  writes fail. Check flash expiry under clock skew, disconnected requests,
  oversized bodies and panicking report middleware. Verify the installed
  WebSocket library's upgrade path before adding HTTP/2 workarounds.
- [ ] **Cache and cable boundaries.** Hold a SQLite writer lock across a
  bulk cache write and measure remaining TTL after release. Check retention
  just below, at and above each engine's clock resolution. Compare Rails
  cache imports with real Ruby bytes, including shared strings, malformed
  framing and size limits. Verify reconnect cleanup under cancellation.
- [ ] **Untrusted content.** Establish byte, decoded image and concurrency
  budgets using representative uploads. Compare benign wrapper text with
  Action Text and retain the HTML allowlist. Verify rejected inputs leave
  no stored attachment or partial message.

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
