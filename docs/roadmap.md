# Grail roadmap

Make a Rails application straightforward to port, operate and upgrade in Go.
**v0.1 is an external shop milestone.** A developer using public guides
can create, test and upgrade a shop on PostgreSQL and SQLite. Sections
1–4 prepare that workflow. [Section 5](#5-v01-release-checklist) defines
the release checks. [Further parity](#6-after-v01) continues independently
of permission to publish.

Use the [documentation layout](../DESIGN.md#where-to-record-the-work)
from the first change. Link evidence once, keep the [audit](parity.md) explicit about who
owns each behavior and remove completed work from this list. Run the first
[independent onboarding pass](#first-independent-onboarding-pass) as soon
as the Section 3 shop works, even if unrelated investigations are open.

## 1. Check the review against current code

- [ ] **Protect query results and writes first.** Reproduce the review of
  `dc6d5c1` against HEAD. Start with `None()` and ungrouped aggregate
  `HAVING` in direct and nested queries, discarded order expressions,
  empty SQLite queries and grouped write rechecks. Compare actual rows
  and affected IDs on PostgreSQL and SQLite. Include concurrent changes.
- [ ] **Check request and rendering failures.** Exercise the pinned WebSocket
  handshake and shutdown, inherited filters on partial controllers, canceled
  writes, asset cache headers and HTML5 repair around signed rich-text slots.
  Check the parsed DOM in a browser and verify authorization after repair.
- [ ] **Check persistence and recovery.** Rehearse migration failures with
  useful diagnostics and no leaked secrets, duplicate reversions, catalog
  fidelity, transaction callback panics, database cleanup, worker retries,
  cable retention and cache expiry under load. Verify failure reporting on
  both engines, including what an operator can recover.
- [ ] **Count retained topics and cold cache writes.** Create and expire
  many `RemoteID` sessions. Count topic rows after trimming and check
  replay gaps and cursor reuse before pruning. For N cold `FetchMulti` keys,
  count claims, publishes and round trips on each engine. Test the reported
  2N sequential writes against mixed hits and lease loss. Try a public
  database-backed `web.FragmentStore` with `cache` from an external app.
  Check whether private `valueStore` or the synchronous fragment API blocks
  it. Preserve cancellation, error reporting and trusted HTML isolation.
- [ ] **Finish review triage.** Include CLI, validation, calendar zero
  values, signing, mail and test infrastructure. Record a reproduction,
  counterexample or unresolved condition for each material claim in
  [the audit](parity.md#review-of-dc6d5c1). Add failing regressions before
  fixes. Block v0.1 on correctness risks in the release checklist. Assign
  remaining findings to a named follow-up with evidence and scope.

## 2. Make the application paths agree

- [ ] **Carry optimistic locking through forms.** Start with the reproduced
  upgrade failure. Adding a required integer `lock_version` with default
  zero to existing orders makes the generated `Destroy` require a version
  on both engines. Keep the compiler check. Prove fresh scaffolding and
  upgrading an edited shop without overwriting application code. Submit the
  version shown on edit and delete, preserve it on invalid input, and reject
  missing, malformed, duplicate and stale versions. Compare two browser
  sessions with Active Record, including unchanged edits and deleted rows.
- [ ] **Use Campfire to test the web conventions.** Port sessions, rooms
  and messages one flow at a time. Exercise controller filters, staged
  headers, flash, forms, layouts, partials, Turbo and route precedence.
  Measure application code, query count, allocations and reload time.
  Delete redundant templates and routing workarounds as their replacements
  pass. Keep streaming handlers explicit. Apply the [view checks](#evidence-required-for-the-view-layer).
- [ ] **Trace requests and transactions.** Compare generated startup with
  Stockroom, Campfire and SQLite. Exercise `record.rootHandle` with a traced
  pool, managed savepoint and wrapper hiding a transaction. Check exactly
  when `AfterCommit` runs and reject uncertain ownership. Follow
  `report.WithFields` from a controller filter through `web.Failure`,
  panic recovery and cancellation. Assert one redacted report carrying
  the request context. Check worker retry, delivery and shutdown.

## 3. Deliver reusable workflows

- [ ] **Upload and delivery.** Extract the local disk path for authorized
  upload, download, variants and cleanup. Test interrupted publication
  and concurrent purge. Queue and capture a message on both engines,
  including delivery failure and retry. Prove these paths in a fresh app.
- [ ] **Form errors.** Submit nullable fields, repeated values, JSON and
  file collisions. Make a broken `params.Permit` definition fail at setup
  instead of returning a client 422. Exercise one HTML and JSON error
  handler across models. Decide whether a non-generic `ValidationError`
  interface is needed to preserve codes, base errors and field messages.
- [ ] **Prove each promotion externally.** Apply the [delivery categories](parity.md#how-to-read-the-audit).
  Document the public imports, application policy and failure handling.

### First independent onboarding pass

- [ ] **Prepare the public path.** Shorten the root quickstart and link
  focused package guides for queries, schema, records, generation, params
  and rich text. Start with the steps needed for the shop.
- [ ] **Run the shop blind.** Have a fresh developer or agent build CRUD,
  authentication, file upload, a background job and email outside the repo
  using only public guides. Compare with the [maintainer run](../COVERAGE.md#product-to-password-reset).
  Record source lookups, glue code and edit-to-test time. Fix each blocker
  and repeat the affected steps before stabilizing the APIs.

### Package ownership before v0.1

- [ ] **Separate mail encoding and capture decisions.** Test pure MIME and
  SMTP imports without database adapters. Revisit [D95](../DECISIONS.md#d95-who-owns-local-sqlite-mail-capture)
  for ownership of delivery migrations on both engines. Compare fresh
  installs, job-only apps and upgrades with existing mail. Preserve atomic
  capture and retry identity. Record any change to the installer contract.
- [ ] **Settle time and worker boundaries.** Evaluate moving `ZonedTime`
  and Rails zone names to `calendar`, placing SQLite supervision with its
  adapter and aligning `job/sqlite` naming with `record/sqlite` and
  `schema/sqlite`. Compile external callers, replay stored job payloads
  and test supervisor recovery. Resolve ownership by API clarity, dependency
  direction and upgrade cost independently of build speed.

## 4. Scale across domain packages

- [ ] **Build a connected shop on both engines.** Follow
  [D100](../DECISIONS.md#d100-where-do-generated-associations-stop).
  Keep order lines local to fulfillment and foreign keys to accounts and
  catalog in SQL. Verify enforcement, rollback across packages, generated
  local preloads and absence of generated cross-package dependencies.
  Compare explicit batch reads, typed joins and a fulfillment-owned
  `order_summaries` SQL view. Assert bounded queries, tenant isolation,
  duplicate and missing targets, composite keys and database collation.
- [ ] **Verify generated view contracts.** Exercise ordinary views on
  both engines and PostgreSQL materialized views. Check nullability,
  inferred types, stable pagination, absent keys and explicit identity
  where needed. Prove read-only defaults through compile checks and
  attempted bulk writes against an updatable view. Rehearse migration,
  refresh, rollback and drift detection for output and definition changes.
- [ ] **Measure the full build.** Compare Campfire chat, a cohesive 40-table
  domain and the [connected 100-table trial](record.md#connected-roster-at-scale)
  in single and split layouts. Include batch and view reads. Measure cold
  builds, warm edits, peak RSS per compiler and across parallel processes,
  archives, linked bytes and query costs. Separate CLI tools from app
  binaries. Use measured costs to decide broader driver adapter splits.
- [ ] **Decide on method sets.** Keep [D23](../DECISIONS.md#d23-use-build-costs-to-guide-review)
  as the investigation rule. Compare a smaller `recordgen` or `arel` method
  set with unchanged package boundaries. Warm up, then interleave at least
  five paired runs per layout on the same host, toolchain and flags.
  Propose adoption only if median warm edit time or whole-build peak RSS
  improves by at least 10% on the cohesive 40-table case, the gain exceeds
  run variation and neither metric regresses by more than 5% on any
  measured layout. Require the same typed operations, negative compile tests
  and query plans. Otherwise retain the API and record the limiting cost.
  Apply these criteria to this trial only. Keep build costs out of CI gates.

## 5. v0.1 release checklist

- [ ] **External shop.** Repeat the guide on PostgreSQL and SQLite from
  clean modules. Require CRUD with stale edit and delete rejection, sign-in
  and password reset, authorized upload and download, queued mail and
  retry without duplicate capture. Run application tests and Chromium
  without private imports or source-only instructions. Resolve the
  form error, transaction wrapper and request reporting cases in Sections
  2–3. Repeat the independent walkthrough after fixes.
- [ ] **Upgrade and compatibility.** Settle the package ownership items,
  document supported engines, exported APIs and generated signatures.
  Rehearse an upgrade with edited files, existing data, captured mail and
  queued jobs on both engines. Verify [offline distribution](../COVERAGE.md#public-imports).
- [ ] **Evidence.** Close release-path correctness failures. Run
  `bin/verify full`, `fuzz` and `external` with pinned references. Verify
  the latest Go 1.27 patch on a supported platform. [Windows is outside
  the release scope](../DECISIONS.md#d101-is-windows-a-supported-platform).
  Record the scale decision, known limits and follow-ups.
  Once these checks pass, v0.1 is ready for review. Publishing requires
  explicit authorization. After publication, verify normal module checksum
  resolution and installation under D57.

## 6. After v0.1

- [ ] **Complete the upstream audit.** Reconcile [remaining scope](../COVERAGE.md#work-remaining)
  and the [Active Record ledger](../ACTIVE_RECORD.md) with implementations
  and tests in `../rails`, `../solid_queue`, `../solid_cache` and `../solid_cable`.
  Include workflows absent from examples. Use Ecto and Ecto SQL to
  challenge persistence choices. Explain intentional differences.
- [ ] **Expand application capabilities.** Cover association lifecycles,
  encryption, validation, localization, formatting, middleware, generators
  and tooling. Exercise nested forms, Trix galleries, mirror and multipart
  recovery, inbound MIME and charset limits, recipients and outbound
  headers. Test real services where available.
- [ ] **Close operational gaps.** Compare job administration, scheduling,
  retries and supervision across engines. Address idle polling, cache
  capacity, expiry and batching, retained topics, replay, revocation and
  shutdown under load. Compare hosted reference costs with the [local run](../COVERAGE.md#release-checks).
- [ ] **Audit completion.** Trace each claimed capability to a primary
  source, usable Go path, regression and remaining limits. Reopen gaps
  supported only by a prototype. Repeat independent onboarding and upgrade
  checks as workflows change.

## Completion standard

Stop porting a product feature once its reusable behavior has a regression
and a real caller. Keep [product integrations](../examples/campfire/PORT.md#campfire-product-backlog)
separate.

Use the [eight measures](../DESIGN.md#evaluating-a-change) and
[verification guide](../CORRECTNESS.md). Show the application before and
after, upstream behavior, intentional differences and a failing regression.
Mark unmeasured costs. Repeat the [direct import check](parity.md#what-was-compared)
and remove the workflow's private imports from shipped examples. Let
measured results decide conditional proposals such as D48 and D53.
Compile changed examples, remove superseded code and link the evidence
from its owning guide or audit entry in the same slice.
Before expanding generated APIs, repeat the [fixed build and application checks](record.md#build-and-application-check-before-controller-work).
Keep negative compile tests and measure projected reads and tracked writes separately.
Keep test counts in the runner. Reuse [formal models](formal.md) where
they can expose a schedule missing from Go tests. Escalate consequential
choices in the decision log and continue independent work.

### Evidence required for the view layer

Use the [generated shops](../COVERAGE.md#scaffold-onboarding) and
[upload flow](../COVERAGE.md#multipart-controls) as public application
checks alongside Stockroom and Campfire.

Apply [the view checks](../CORRECTNESS.md#verifying-views) to the shipped
paths. Keep the Rails fixtures, contextual escaping fuzzers, Chromium
form and Turbo round trips, reload barriers and query counts. Inject a
failure after staging cookies and a partial. The next request must see
neither stale content nor a consumed notice. Compare a shared layout with
two controller types and a standalone partial without request access.
