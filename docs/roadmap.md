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

Use the [review results](parity.md#review-of-dc6d5c1) when checking the
release criteria. Reproduce any new release blocker before changing code.

## 2. Make the application paths agree

Recheck [request tracing and shutdown](parity.md#request-tracing-and-shutdown)
when changing startup or the worker boundary.

### Remove pre-release compatibility code

Before the first onboarding pass, give new apps one current path for
each workflow. Remove superseded APIs and their callers together.

- [ ] **Jobs.** Remove `Queue.WorkOne` and job-ID `Queue.Retry`. Prove
  a stale failure ID cannot retry a newer failure of the same job.
- [ ] **Views.** Port Campfire's emojis, invite, involvement, people and
  session pages and SQLite inventory's locations form to `.html.grail`.
  Remove `web.Templates` and duplicate rendering paths. Preserve escaping,
  form submission, CSRF, CSP, layout and browser regressions.
- [ ] **Dispatch tests.** Move the nine test files and fixtures from
  `internal/dispatch` to `web`. Update CI, required test names and evidence
  links. Run the finite histories and live Rails comparisons in their new home.
- [ ] **Addresses.** Give `mailer.Message` one representation for each
  address role. Exercise single and multiple recipients, display names,
  reply routing, Bcc privacy, capture and queued delivery on both engines.
- [ ] **Paths.** Compare numeric form and redirect callers of `web.Paths`
  with `web.Routes` helpers for nested and named segments. Remove overlap.
  Keep distinct helpers only for demonstrated differences in caller needs.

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

- [ ] **Clean public surface.** Audit exports, generators, examples and
  guides for deprecated methods, compatibility shims, duplicate APIs and
  pre-release migration prose. Document current usage. Keep upgrade
  evidence in tests and engineering notes.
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
- [ ] **Database operations.** Before offering configurable migration waits,
  test lock contention, cancellation and recovery on both engines. Require
  real deferred constraint and lost-commit tests for each additional SQLite
  driver before promising rollback callbacks. The v0.1 shop uses modernc.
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
