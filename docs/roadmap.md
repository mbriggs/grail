# Grail roadmap

**Make a Rails application straightforward to port and operate in Go.**
Follow [DESIGN.md](../DESIGN.md) and the [settled decisions](../DECISIONS.md).
Start with correctness. Then make a generated shop, Stockroom and Campfire
teach the same conventions as application requirements grow. Use
[SQLite inventory](../examples/sqlite/README.md) to challenge assumptions
about PostgreSQL. Keep the [parity audit](parity.md) current throughout.

## 1. Now · Correctness and reliability

Start with the wrong-database write. The external review at `c98b242`
and `1cc7c4e` describes risks on an older checkout. For each finding,
record a reproduction and fix, a counterexample, or the precise condition
still untested. Link the regression in [coverage](../COVERAGE.md) or
[explain the disposition](parity.md#external-review-triage).
Move capability requests to the relevant workflow below. A proposed patch
in the review is a hypothesis.

- [ ] **Seed and restore the intended database.** Run PostgreSQL `db:seed`
  separately against a mismatched environment and a held migration lock.
  Assert no writes in either case.
  Exercise empty and comment-only seeds on both engines without accepting
  empty migrations. Interrupt schema load between restore and bookkeeping.
  Verify recovery, version rows and useful diagnostics without credentials.
- [ ] **Preserve the requested records.** Retrace a filtered or reordered
  association through its inverse on both engines. Compare membership,
  order, identity and query counts against independent reads and Rails.
  Check NULL payloads in dirty comparisons, draft foreign keys and
  deferred constraint failures with commit and rollback hooks.
- [ ] **Generate correct SQL and records.** Execute empty casts, custom
  ranges and mixed SQLite date expressions. Reject invalid writes before
  execution. Test catalog ordering with composite keys, pgx execution
  modes, typed NULL defaults, incompatible lock columns and generated
  name collisions. Exercise SQLite reference additions on empty and
  populated tables and authentication generation with aliased imports.
- [ ] **Exercise CLI failure paths.** Check database drop retries with
  competing connections and confirm environment protection on each retry.
  Exercise generator usage errors, module setup with a custom environment,
  server listen addresses and generated tests with multiple cookies.
- [ ] **Recover leases and queued work.** Fail renewal after a successful
  cache claim on each engine. Verify a successor can load and a late
  cleanup cannot release its lease. Cancel a SQLite job waiting for the
  writer. Check redelivery, invalid pollers and handler failures. Force
  batch serialization failure inside a PostgreSQL caller transaction.
- [ ] **Keep realtime delivery bounded.** Check SQLite batch timestamps
  for both input paths. Stall trim and socket writes during shutdown.
  Inject callback failures around confirmation and revocation. Assert
  disconnect policy, reader exit and no delivery after removal.
- [ ] **Separate rendering from delivery failures.** Fail a response
  writer after headers commit. Assert one status, no appended error page
  and appropriate reporting. Check invalid view inputs, derived parameter
  roots and invalid selections. Compare checked, omitted, repeated, null
  and file-colliding fields across supported request shapes.
- [ ] **Make failures visible.** Drive a relay database failure, a bounce,
  exhausted retries and a panic through real workers. Observe the final
  receipt, retry eligibility and redacted reports in generated apps and
  Campfire. Test canceled contexts and nil reporting middleware. Keep
  secrets, raw mail and job arguments out of logs.
- [ ] **Protect content across transformations.** Check thumbnail dimensions
  against integer ratios, concurrent uploads against memory limits and
  rich-text edits against reparsed HTML and visible text. Round-trip MIME
  IDs, media types, filenames and empty attachment lists through encoding,
  capture and rollback.

Close this phase when every high-impact finding has a disposition and
each confirmed defect has a failing-before, passing-after regression.
Keep unresolved risks visible. Run the full, external and fuzz checks
described in [CORRECTNESS.md](../CORRECTNESS.md) before closing the phase.

### Independent work · Inline mail

- [ ] **Follow an inline image through delivery.** Compare Action Mailer
  and Mail with [Grail attachments](../mailer/README.md) for a text
  alternative, HTML referencing a small embedded image and an ordinary
  download. Inspect the MIME tree, content IDs, dispositions and bytes
  seen by an independent reader. Check malformed and duplicate IDs
  before sending, retries and compatibility with existing messages.
  Exercise [D59](../DECISIONS.md#d59-how-should-a-mailer-refer-to-an-inline-attachment)
  with generated IDs, explicit overrides, same-name images and a
  rendered URL that resolves to the same part after delivery.

## 2. Next · Application cohesion

Work through these choices one at a time. Compare current application code
with the proposed port before expanding public APIs. Keep ordinary HTTP
handlers for streaming and other paths where they are simpler.

- [ ] **Boot and configuration.** Start a fresh shop and a worker on each
  engine. Trace configuration, credentials, dependencies, shutdown and
  startup errors. Delete repeated wiring where ownership stays clear.
- [ ] **Controllers and responses.** Follow a Stockroom edit and a Campfire
  message through routes, filters, authorization, flash, headers and
  cookies. Exercise early returns, conditional GET before expensive
  rendering, Turbo frames, redirects and failed writes.
- [ ] **Forms and errors.** Share permitted fields between the controller
  and view. Carry field codes through localized rejection and redisplay.
  Use a real partial edit to evaluate `Apply` and `ApplyJSON`. Compare
  list, checkbox, multipart and nested collection handling. Retire
  duplicate binding paths and unused surface where evidence supports it.
- [ ] **Views and helpers.** Compare layout selection, partials and helpers
  on the same screens. Remove unnecessary rendering bridges and measure
  the remaining application code. Apply the [view checks](#evidence-required-for-the-view-layer).
- [ ] **Public testing and development.** Build an external app from public
  docs alone. Isolate databases, submit authenticated forms and assert job
  and mail effects without private imports. Edit a template under
  `grail server`, introduce a syntax error and recover without rebuilding
  Go. Check asset invalidation with an older tab still open.
- [ ] **Observability.** Follow a request through SQL, enqueue, retry and
  delivery. Verify correlation, redaction and cancellation without
  weakening transaction ownership or requiring a global subscriber.
- [ ] **Storage.** Compare Campfire downloads and SQLite direct uploads
  with Active Storage. Exercise authorization, range handling, signed
  access, interrupted publication, variants and purge. Extract shared
  mechanics under [D20](../DECISIONS.md#d20-grail-owns-conventions-and-lifecycle).

Close with a fresh developer or agent building a working flow from the
public guides alone. Record glue code, edit-to-test time and every place
that required reading framework internals. Fix the guides or APIs and
repeat the affected steps.

## 3. Audit and close functional parity gaps

- [ ] **Map observable behaviors.** Expand [the audit](parity.md) against
  Rails, Solid Queue, Solid Cache and Solid Cable. Use Ecto and Ecto SQL
  to challenge persistence semantics. For each capability link upstream
  code and tests, Grail's intended expression, current status, application
  acceptance case, evidence and remaining limits. Distinguish a trial,
  an application-owned implementation and a public workflow.
- [ ] **Exercise missing workflows.** Reconcile the [remaining scope](../COVERAGE.md#work-remaining)
  and [Active Record ledger](../ACTIVE_RECORD.md). Include advanced
  associations and lifecycle behavior, native SQL, SQLite job operations
  and CLI recovery, cache expiry, realtime clients, internationalization,
  mail, rich text and attachments. Include upstream scenarios beyond
  Campfire. Preserve the behavior even when the Go implementation differs.
- [ ] **Turn gaps into work.** Order the next application tests by impact
  and dependency. Ship and verify each port. Keep open engine differences
  explicit and link closed items to evidence. A completed inventory alone
  does not establish parity.

## 4. Release readiness

- [ ] **Audit the public surface.** Review exported symbols, generated
  signatures and documentation from an external module. Separate getting
  started, contributor guidance and research. Retire obsolete examples,
  wrappers and trials. Define migration and API upgrade commitments.
- [ ] **Measure scale and packaging.** Compare tool dependencies, compiled
  imports and linked binaries for single-engine apps. Repeat the
  [connected schema trial](record.md#connected-roster-at-scale) with
  cross-package keys and query counts. Measure mixed-TTL pruning,
  idle worker statements and shutdown under backlog before changing
  eviction or polling semantics.
- [ ] **Release checks.** Confirm the first native Windows CI result
  for the non-Unix supervisor and SQLite transactions on the latest Go
  1.27 patch. Check hosted cost of the new pull request comparisons
  against the [local run](../COVERAGE.md#release-checks).
- [ ] **Public distribution (D57).** When a release is authorized, repeat
  the [offline rehearsal](../COVERAGE.md#public-imports) against a published
  tag with normal checksum verification. On the next release, upgrade from
  the previous tag with real queued work on both engines.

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
