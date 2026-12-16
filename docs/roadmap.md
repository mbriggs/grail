# Grail roadmap

Make a Rails application straightforward to port, operate and upgrade in Go.
Work in order. Keep independent work moving while a check needs another
developer or environment. [Decisions](../DECISIONS.md) guide design,
[parity](parity.md) records what a port can use and [coverage](../COVERAGE.md)
holds the evidence. Remove completed work from this list.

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
- [ ] **Finish review triage.** Cover the remaining findings across CLI,
  validation, calendar zero values, signing, mail and test infrastructure.
  Record a reproduction, counterexample or explicit unresolved condition
  for each material claim in [the audit](parity.md#review-of-dc6d5c1).
  Add failing regressions before fixes. Preserve intentional contracts.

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
- [ ] **Share startup and reporting where it helps.** Compare generated
  boot code with Stockroom, Campfire and SQLite. Trace a failed request
  through SQL, a retry and delivery. Check correlation, redaction, shutdown
  and missing configuration using public APIs.

## 3. Deliver reusable workflows

- [ ] **Storage and rich text.** Start with SQLite disk publication, direct
  uploads, variants, authorization, orphan cleanup and Trix galleries.
  Extract reusable behavior into public packages. Check interrupted writes,
  concurrent purge, mirror and multipart recovery against real services
  where available. Verify a fresh shop and Campfire can use the shared paths.
- [ ] **Forms and mail.** Exercise nested collections, nullable fields,
  repeated values, JSON decoding and file collisions through actual forms.
  Carry inbound MIME and charset limits, recipient selection, outbound
  headers and delivery failures through a public mail workflow. Remove
  duplicated parsing when both the small and demanding callers pass.
- [ ] **Prove each promotion externally.** Use the [delivery categories](parity.md#how-to-read-the-audit)
  for each capability. A documented application solution can be final.
  Show the caller, what it imports and what remains its responsibility.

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
- [ ] **Measure the full build.** Repeat the [connected 100-table trial](record.md#connected-roster-at-scale)
  with the view and explicit batch paths. Report cold builds, warm edits,
  peak memory for one compiler and the whole build, archives, linked bytes
  and query costs. Measure single-engine applications separately from CLI
  tools. Change driver boundaries only where measured gains justify the API cost.

## 5. Close remaining Rails and Solid gaps

- [ ] **Reconcile upstream behavior.** Work through [remaining scope](../COVERAGE.md#work-remaining)
  and the [Active Record ledger](../ACTIVE_RECORD.md) against the implementations
  and tests in `../rails`, `../solid_queue`, `../solid_cache` and `../solid_cable`.
  Include workflows absent from the examples. Use Ecto and Ecto SQL to
  challenge persistence choices. Record intentional differences and limits.
- [ ] **Port missing workflows.** Include association lifecycles, validation,
  encryption, localization, formatting, middleware, generators and operational
  tooling. Compare SQLite and PostgreSQL job administration, scheduling,
  retries and supervision. Measure idle polling, cache capacity and expiry,
  and realtime replay, revocation and shutdown under backlog. Turn gaps
  into executable application checks and implementation work.
- [ ] **Audit completion.** Trace every claimed capability to a primary
  source, usable Go path, regression and remaining limits. Reopen gaps
  that only have a prototype or an unsupported claim.

## 6. Onboarding and release readiness

- [ ] **Make the guides usable independently.** Shorten the entry guide,
  add package guides for queries, schema, records, generation, parameters
  and rich text. Separate public examples from research and historical logs.
  Keep old links working. Explain database and application ownership.
- [ ] **Run independent onboarding.** Have a fresh developer or agent use
  only public guides to build CRUD, authentication, upload, background work
  and mail in an external app. Compare with the [maintainer run](../COVERAGE.md#product-to-password-reset).
  Record every source lookup, glue code and edit-to-test time. Fix friction
  and repeat affected steps.
- [ ] **Audit compatibility.** Review exported APIs, generated signatures,
  dependency boundaries and migrations. Rehearse upgrades from an earlier
  version with edited files, stored data and queued work on both engines.
  Remove superseded APIs and trials. Document compatibility commitments.
- [ ] **Verify distribution.** Confirm native Windows CI for the non-Unix
  supervisor and SQLite transactions on the latest Go 1.27 patch. Compare
  hosted reference checks with the [local run](../COVERAGE.md#release-checks).
  Complete the [offline rehearsal](../COVERAGE.md#public-imports) under D57.
  Publishing requires explicit authorization. After an authorized release,
  repeat installation and upgrade checks with normal checksum verification.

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
Compile changed examples, remove superseded code and update evidence and links in the same slice.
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
