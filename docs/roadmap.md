# Grail roadmap

The [design principles](../DESIGN.md#governing-principles) govern this
roadmap. Reviews suggest work. Prioritize it by the application behavior
at risk, the evidence we can establish and the complexity we can remove.

This is the work order after the December review, checked against
`83e644a`. Start the two **Now** tracks independently. Each checkbox is
a deliverable with a way to tell when it works. Close it with evidence
in the [coverage ledger](../COVERAGE.md) or [record specification](record.md).
Keep API choices in the [decision log](../DECISIONS.md). A review finding
is a lead until reproduced. Record a contrary result and retire the item
when the evidence rules it out.

## Now · Make verification failures visible

Coordinate changes to the scripts and workflows with the ongoing
verification optimization. Preserve a short local feedback loop.

- [ ] **Prove the test runner detects incomplete runs.** Feed
  [testlog](../tools/testlog/main.go) recorded and synthetic Go events.
  Two packages sharing a test name must satisfy separate requirements.
  Truncate a passing stream during a later package, panic during a test,
  skip a package in strict mode and log during cleanup after a skip.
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
public operation on the affected engine or client.

- [x] **Nullable PostgreSQL multiranges.** [Generated record tests](../recordgen/testdata/association_test.go)
  distinguish NULL, empty and populated values in text and binary formats.
- [x] **PostgreSQL draft defaults.** [Save a required empty string](../recordgen/testdata/index_test.go)
  under a typed NULL default and [compare numeric array casts](../recordgen/testdata/native_upsert_test.go)
  with a database insert.
- [ ] **Generated record integrity.** Check dirty accessors with mismatched nullability
  and SQLite temporal keys.
  Require correct round trips or explicit rejection, including negative
  compiler tests where the types can enforce the rule.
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

## Next · Settle persistence and input contracts

Use [the record audit](record.md) as the baseline. Keep simple writes
direct and pass context and the database explicitly.

- [ ] **Edits and forms.** Exercise the D12 selection in Stockroom,
  SQLite inventory and Campfire profiles. Test untracked input, concurrent
  edits, missing versus null versus zero, duplicate scalars, lists and
  invalid redisplay. The controller owns the permitted shape. The view
  owns presentation. Retire competing binding prototypes once production
  tests cover their useful properties.
- [x] **Direct association writes.** [Race a transfer](../examples/store/lookup_test.go)
  against Save and [check composite ownership](../examples/sqlite/lookup_test.go).
- [ ] **Nested writes.** Prove partial input cannot delete omitted children.
  Exercise rollback of nested edits, callbacks and dependent work. Extend
  the Rails fixture set to polymorphic targets sharing an ID, singular
  through paths, autosave and dependent destruction.
- [ ] **Cost of typed queries.** Use [the compile benchmark](../bin/bench-compile)
  and real application builds to compare one representation change at a
  time. Measure archive size and elapsed time independently. Preserve
  negative type tests and query semantics. Prior method removals yielded
  [small savings](record.md#cost-of-shrinking-the-surface). Require measured
  benefit before changing row tags, generated handles or tracking defaults.
  Include large writable blobs in read-path allocation measurements.

## Then · Expand verified application coverage

- [ ] **Web and onboarding.** Exercise shared request shapes across room
  resources, profile edits and generated CRUD. Check route precedence,
  method errors, redirects and validation in a browser. Generate both
  database variants, inject a scaffold failure, verify no partial files,
  and run migrations, regeneration checks and application tests.
- [ ] **Solid services.** Measure idle and busy workers with observation,
  scheduled backlogs, cache pruning and cable fan-out. Compare exact and
  sampled eviction guarantees before changing policy. Exercise fresh and
  upgraded job schemas, concurrent claims, retries and shutdown. Specify
  SQLite job guarantees separately from PostgreSQL locking.
- [ ] **End-to-end Rails flows.** Use D13 to connect rich text, authorized
  attachments and cleanup. Follow a real notification through enqueue,
  retry, delivery and unsubscribe. Extend encryption, custom types and
  multiple-database cases with upstream fixtures beyond Campfire. Track
  uncovered behavior in [work remaining](../COVERAGE.md#work-remaining).
- [ ] **Subtract as each slice lands.** Move useful assertions out of
  settled experiment files and delete the prototypes. Remove redundant
  wrappers and obsolete guides. Keep the README focused on the first
  working app. Check links and examples against generated code.

## Completion standard

Show the application before and after, the reference behavior, any
intentional difference and a regression that fails when the invariant
is broken. Use the [eight design measures](../DESIGN.md#evaluating-a-change)
and the [verification guide](../CORRECTNESS.md) to assess each change.

The current checkout already includes [checked relation SQL and predicates](record.md#query-composition),
[leaner computed-column revisions](record.md#tracked-saves),
[membership histories](record.md#associations) and
[restock commit failures](record.md#transaction-outcomes). Recent fixes
cover [direct conversation names and invalid product text](record.md#application-inputs)
and [PostgreSQL geometry upserts](../recordgen/testdata/native_upsert_test.go).
Keep those regressions when simplifying their implementations.
