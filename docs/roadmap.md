# Grail roadmap

**First deliver a shop that can use the same controller and rendering
conventions as Stockroom from outside this repository.** Then follow
real messages, credentials and attachments through those public paths.
The [parity audit](parity.md) explains the order. [Design](../DESIGN.md)
governs scope and [decisions](../DECISIONS.md) record the contracts.
A checked item moves to the [coverage ledger](../COVERAGE.md) with its
regression and limits. Earlier trials remain in the [view study](view-study.md),
[record study](record.md) and [formal investigation](formal.md).

## Now · Ship one request end to end

1. [ ] **Public failure handling.** Port Stockroom's stale edit and Campfire's
   duplicate address to a fresh module. A clean rejection can become 409
   or 422. The same error joined to failed rollback must reach reporting.
   Cover singleton joins, nested failures and cycles. Remove direct example
   imports of `internal/errtree`. Share traversal with `jobrun` only if
   matching an outer attempt still stops before its inner causes.
2. [ ] **Dispatch with ordinary handlers still available.** Move the minimum
   shared controller behavior into `web`. Use typed Show and explicit Create
   in the shop. Repeat Campfire preparation, authorization and halt paths.
   Exercise redirects, middleware header replacement, flash, 204 and 304
   through a real server. Leave SSE and range responses on direct handlers.
   Remove the application adapters this replaces.
3. [ ] **Views and helpers ([D48](../DECISIONS.md#d48-infer-scaffold-views-and-let-responses-choose-a-body)).**
   In the same shop, infer Show, render New on failed Create without running
   New, and reuse a standalone card through ApplicationHelper. Resolve
   `show.html.grail` by format and handler. Pin one snapshot across Go calls.
   Compare all CRUD screens, forms and layouts against [the old shop](view-study.md#fresh-scaffold-helper-trial).
   Remove the screen switch and template bridges if the whole path wins.
   If it grows application complexity, revisit the view surface independently
   of dispatch.
4. [ ] **Generated app acceptance.** Run [TestNewApp](../cmd/grail/new_test.go)
   for PostgreSQL and SQLite. Add a second resource, regenerate after a
   schema change and preserve edited handlers. Use only public docs and
   imports for a new app, including its request tests. Exercise unsupported
   formats, malformed values, conflicting checkbox submissions, file inputs
   and secret redisplay. Scaffold a boolean and a foreign key on both
   engines and test partial-write recovery. Compare markup edit latency and Go rebuilds.

### Evidence required for the view layer

Apply [the view checks](../CORRECTNESS.md#verifying-views) to the shipped
paths. Keep the Rails fixtures, contextual escaping fuzzers, Chromium
form and Turbo round trips, reload barriers and query counts. Inject a
failure after staging cookies and a partial. The next request must see
neither stale content nor a consumed notice. Compare a shared layout with
two controller types and a standalone partial without request access.

- [ ] **Fragment identity.** Cover two processes, colliding Go type names,
  template and helper revisions, binary caller keys and changed membership.
  The [current cache](view-study.md#shared-message-fragments) is process-local.
  Establish a stable explicit identity before promising replica reuse.
  A text-backed key must encode the entire key, including Campfire's digest.

## Next · Deliver and receive mail

- [ ] **Outbound ([D50](../DECISIONS.md#d50-what-should-an-outbound-message-own)).**
  Send a plain reset and a templated Stockroom restock from one message type.
  Share the renderer with web, including layouts, previews and HTML escaping.
  Verify Reply-To, display names, MIME alternatives, binary attachments and
  UTF-8 rejection. Read old and rich rows through both mailbox commands.
  Retry after a lost acknowledgement and after unsubscribe. Remove the
  trial Letter wrapper and direct imports of `internal/outbound`.
- [ ] **Inbound ([D51](../DECISIONS.md#d51-where-does-inbound-delivery-commit)).**
  Install the schema and replay Stockroom replies through direct TLS and
  trusted proxies. Compare functions and embedded mailboxes, first-match
  routes, duplicate ingress, invalid MIME, bounce and transaction loss.
  Race operator retry with purge for a failed receipt. Recover a parked
  job separately. Replace the private relay path.
- [ ] **Generated authentication.** Deliver a reset through the public mailer
  after generating editable handlers. Reuse [Campfire's browser flow](../examples/campfire/testdata/password_reset.mjs)
  for throttling, safe return, expiry during lock waits, single use, rotation
  and revocation. Preserve edited files across regeneration. Repeat on
  SQLite once its worker is available.

## Next · Native worker and persistence boundaries

- [ ] **SQLite jobs ([D52](../DECISIONS.md#d52-how-should-a-sqlite-queue-fit-into-a-worker)).**
  Move [inventory labels](../examples/sqlite/queue_test.go) onto typed public
  queues with configurable attempts and delay, failure inspection and retry.
  Check delayed enqueue, malformed JSON, bounded diagnostics, busy writers,
  heartbeat, drain, process exit and [lease fencing](formal.md#sqlite-lease-ownership).
  Keep external effects outside the writer. Test deferred commit rejection
  and redelivery in the transactional path. Compare ApplicationJob with
  ordinary functions before adding shared policy.
- [ ] **Backlog fairness.** Hold the oldest 32 IDs in the future and vary the
  due tail. Measure writer wait, query plans and ordering on two connections.
  A change to earliest-due order would alter which job executes. Require an
  explicit decision before changing oldest-eligible semantics.
- [ ] **Reliable SQL messages ([D53](../DECISIONS.md#d53-where-should-sql-failures-become-input-errors)).**
  Build an engine-by-engine matrix of proven field, record and native errors.
  Run [trigger counterexamples](../PERSISTENCE.md#constraint-attribution-costs)
  under old binaries with new schemas, concurrent writers, deferred checks
  and failed rollback. Prove message precedence only for eligible classes.
  Move the [prototype assertions](../examples/store/inventory/constraint_experiment_test.go)
  to production paths and delete the prototype. A demonstrated impossibility
  is a valid result for a class of errors.

## Then · Complete the Campfire workflow

- [ ] **Application Cable ([D54](../DECISIONS.md#d54-give-application-cable-a-connection-and-a-channel)).**
  Compare application bases with today's callbacks. Share one socket between
  two rooms, revoke one membership, reconnect and then revoke the session.
  Exercise the Rails JS client and retained replay during trim on both engines.
- [ ] **Attachment lifecycle.** Start with an authorized download and an
  avatar replacement. Share one blob across owners. Verify checksum failure,
  partial upload, rollback, abandoned uploads, concurrent variant generation,
  signed access after revocation and purge after the last reference. Compare
  native database rows with a service-backed application before extracting
  helpers. Keep provider choice in the application.
- [ ] **Inline references ([D49](../DECISIONS.md#d49-how-should-applications-resolve-inline-references)).**
  Replace the lookup trial with compose, edit, index, notify and replay.
  Test escaped labels and trusted fragments for the same slot. Reject
  ambiguous fields before lookup. Reauthorize at write time and after
  membership change. Compare revoked and missing targets, query counts,
  editor round trips and search word boundaries. Remove the trial bridge.

Stop porting a product feature once its reusable behavior has a regression
and a real caller. Keep [product integrations](../examples/campfire/PORT.md#campfire-product-backlog)
separate.

## Before 1.0 · Reduce persistence build costs

- [ ] **Connected packages.** Repeat the [package comparison](record.md#package-boundary-trial)
  with foreign keys crossing groups on PostgreSQL and SQLite. Include a
  cyclic schema, composite keys, inverse preloads and a through path.
  Compare explicit application joins with generation. Check wrong-owner
  compile failures, diagnostic quality, query count, regenerated code,
  peak memory and edit-to-test time. Keep the single-package control.
- [ ] **Large applications.** Run the fixed Campfire and 100-table workloads
  before expanding generated APIs. Keep [typed queries](record.md#pointer-tag-baseline)
  unless an alternative preserves their negative compile tests and meaningfully
  improves the full workload. Measure read-only projections and tracked writes
  separately. Revisit the row representation only with new evidence.

## Before release · Operate a port

- [ ] **Production failures.** Compare PostgreSQL worker recovery and admin
  actions with Solid Queue under process loss and sustained contention.
  Exercise cache outage fallback with simultaneous misses, cancellation
  and uncertain writes. Keep [failure policy](../cache/README.md#when-the-database-is-unavailable)
  explicit. Test Solid Cable batching, shutdown and lagging readers against
  a pinned upstream run.
- [ ] **Application conventions.** Port a localized form, a job carrying
  locale and time zone, redacted request and job reports, and a rolling
  asset update with an old tab. Verify conventional behavior before adding
  helper families. Check native reads across independent databases under
  replica lag and rollback.
- [ ] **Distribution.** Install a versioned module outside the checkout.
  Generate, test and upgrade a shop using the public guide without local
  replacement paths or private test utilities. Verify both clean install
  and migration with queued work.

## Completion standard

Use the [eight measures](../DESIGN.md#evaluating-a-change) and
[verification guide](../CORRECTNESS.md). Show the application before and
after, upstream behavior, intentional differences and a failing regression.
Mark unmeasured costs. Check external imports, compile changed examples,
remove superseded code and update evidence and links in the same slice.
Keep test counts in the runner. Reuse [formal models](formal.md) where
they can expose a schedule missing from Go tests. Escalate consequential
choices in the decision log and continue independent work.
