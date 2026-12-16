# Grail roadmap

**Make a Rails application straightforward to port and operate in Go.**
Follow [DESIGN.md](../DESIGN.md) and the [settled decisions](../DECISIONS.md).
Make a generated shop, Stockroom and Campfire
teach the same conventions as application requirements grow. Use
[SQLite inventory](../examples/sqlite/README.md) to challenge assumptions
about PostgreSQL. Keep the [parity audit](parity.md) current throughout.

## 1. Correctness and reliability

The [review findings](parity.md#external-review-triage) have reproductions,
counterexamples and remaining limits. The [verification pass](../COVERAGE.md#correctness-pass)
covered both databases, upstream comparisons, browser workflows and fuzzing.
Keep this standard for each application change. Add a regression before
fixing a confirmed defect and record the boundary of the evidence.

## 2. Now · Application cohesion

Work through these choices one at a time. Compare current application code
with the proposed port before expanding public APIs. Keep ordinary HTTP
handlers for streaming and other paths where they are simpler.

- [x] **Boot and configuration.** [Generated shops and workers](parity.md#application-startup)
  share database setup. Both engines exercise startup failures, real
  process readiness and interrupt shutdown.
- [x] **Controllers and responses.** [Stockroom actions](../COVERAGE.md#controller-filters)
  stage flash and headers through render failures. [Campfire](../COVERAGE.md#controller-dispatch)
  keeps shared room guards and checks [private validators](view-study.md#timeline-revalidation)
  before rendering. Verification covers redirects, frames and failed writes.
- [x] **Forms and errors.** Stockroom shares permitted fields between the
  controller and view and [retains codes through localized rejection](../COVERAGE.md#regional-editor).
  [Product patches](../examples/store/README.md#partial-product-edits) use
  the same selection on locked rows across JSON and both form encodings.
  [Member lists](../COVERAGE.md#room-selections) and
  [indexed placements](../COVERAGE.md#nested-writes) preserve distinct
  omission rules and reject file collisions. Retired `Selection.Columns` (D12).
- [x] **Views and helpers.** [Stockroom](view-study.md#stockroom-field-rendering)
  shares a typed fields partial and keeps its measured page wrapper.
  [Campfire's layouts](view-study.md#campfire-document-head) share one head.
  [Search and single messages](view-study.md#campfire-search-and-single-messages)
  use the same layout as rooms. Keep the [view checks](#evidence-required-for-the-view-layer)
  for subsequent changes.
- [x] **Public application tests.** Generated shops use
  [request sessions](../web/webtest/README.md) for authenticated forms.
  [External shops](../COVERAGE.md#committed-application-tests) run the
  [delivery guide](../testdb/README.md) twice on each database engine.
- [x] **Development reloads.** [Running shops](../COVERAGE.md#development-reloads)
  pick up template edits, keep serving through a syntax error and recover
  without rebuilding Go. Production uses embedded files.
- [x] **Assets.** [Campfire](../COVERAGE.md#message-views-and-assets)
  revalidates scripts and CSS, reuses fingerprinted images and completes
  signup from an older tab during a rolling deployment.
- [x] **Observability.** [Stockroom](../COVERAGE.md#request-correlation)
  correlates HTTP, SQL, enqueue, retry and delivery. Tests check redaction,
  cancellation and nested attempts using pgx and scoped subscribers.
- [x] **Storage.** [Downloads](../COVERAGE.md#attachment-downloads) and
  [direct uploads](../COVERAGE.md#direct-browser-uploads) share HTTP
  behavior under [D65](../DECISIONS.md#d65-which-attachment-operations-belong-in-storage).
  Both stores exercise revocation, variants and purge. SQLite also covers
  [interrupted publication](../COVERAGE.md#interrupted-photo-publication).
- [ ] **Independent onboarding.** The [maintainer run](../COVERAGE.md#product-to-password-reset)
  caught checkout and import issues on the path to a working reset email.
  Have a fresh developer or agent build a flow from public guides alone.
  Record glue code, edit-to-test time and every place that required reading
  internals. Fix the guides or APIs and repeat affected steps.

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
  beyond [failure recovery](parity.md#failed-job-recovery), cache expiry, realtime clients, internationalization,
  mail, rich text and attachments. Include upstream scenarios beyond
  Campfire. Preserve the behavior even when the Go implementation differs.
- [ ] **Turn gaps into work.** Order the next application tests by impact
  and dependency. Ship and verify each port. Keep open engine differences
  explicit and link closed items to evidence. A completed inventory alone
  does not establish parity.
  [SQLite reservation transfers](../COVERAGE.md#sqlite-automatic-promotions)
  now cover worker polls, retries, acknowledgements and managed clears.
  [Cache maintenance](../COVERAGE.md#cache-maintenance-under-load)
  recovers from printer contention and bounds each run. [Exact capacity
  checks](../COVERAGE.md#exact-capacity-under-writes) reduce writer delays
  while preserving FIFO eviction. [Campfire delivery](../COVERAGE.md#revocation-during-a-broadcast)
  now covers fan-out and revocation during a shared render. [Slow readers](../COVERAGE.md#slow-socket-delivery)
  cover write deadlines, revocation and replay. [Queued business days](../COVERAGE.md#adjacent-business-days)
  cover missing and repeated midnights. [Shared ticket replies](../COVERAGE.md#shared-ticket-replies)
  cover visible and blind recipients through local capture and retry.
  [SMTP submission](../COVERAGE.md#smtp-acceptance) covers refusal and
  ambiguous acceptance. [Threaded replies](../COVERAGE.md#threaded-replies)
  preserve ancestry across inbound retry and a change of owner.
  [Bounce notifications](../COVERAGE.md#bounce-notifications) cover
  atomic enqueue, operator recovery and reply suppression.
  [Product galleries](../COVERAGE.md#product-galleries) cover repeated
  photos, quoted groups and revocation through Action Text and Trix.
  [Remote photo mirrors](../COVERAGE.md#remote-photo-mirrors) cover lost
  acknowledgements and deletion during transfer with a local primary.
  [Delayed singular deletion](../COVERAGE.md#delayed-singular-deletion)
  compares owner replacement, reassignment and retry on both engines.
  [SQLite worker supervision](../COVERAGE.md#sqlite-worker-registration)
  covers registration, drain, replacement and pruning after a crash.
  [Supervised SQLite scheduling and dispatch](../COVERAGE.md#sqlite-scheduler-and-dispatcher-supervision)
  cover replica startup, maintenance after replacement and shutdown behind a writer.
  [Targeted PostgreSQL locks](../COVERAGE.md#targeted-row-locks)
  leave joined memberships writable during a direct-room lookup.
  [Large room memberships](../COVERAGE.md#large-room-memberships)
  cover PostgreSQL bind limits, duplicate IDs and rejected grants.
  [Inventory windows](../COVERAGE.md#inventory-window-frames) distinguish
  individual readings, elapsed days and observed days on both engines.
  [Neighboring readings](../AREL.md#neighboring-readings) preserve NULL
  values and apply defaults only beyond a partition edge.
  [Reusing filtered readings](../COVERAGE.md#reusing-filtered-readings)
  compares CTE materialization hints and plans on both engines.
  [Data-changing CTEs](../COVERAGE.md#data-changing-ctes) cover
  Campfire membership grants, conflicts and atomic archive moves.
  [Delayed cleanup](../COVERAGE.md#delayed-singular-deletion) covers
  reused target IDs, retries and competing owner recreation.
  [Private remote reads](../COVERAGE.md#private-remote-originals) cover
  ranges, cancellation, missing objects and revocation in flight.
  [Remote publication](../COVERAGE.md#remote-publication) covers
  checksum mismatch, uncertain PUTs, rollback and abandoned originals.
  [Multipart snapshots](../COVERAGE.md#multipart-snapshot-recovery)
  cover interrupted parts, uncertain completion, aborts and restoration.
  [Trix form submissions](../COVERAGE.md#gallery-form-submissions)
  cover drag ordering, caption edits, revocation and stale writes.
  [Template handlers](../COVERAGE.md#template-handlers) cover Action
  View lookup, a generated shop, mail formats and reload failures.
  [Catalog revalidation](../COVERAGE.md#conditional-catalog-responses)
  covers dates and ETags, GET and HEAD, public and private cards and
  filter cookies in buffered responses.
  [Trix uploads](../COVERAGE.md#gallery-uploads) cover new photos,
  failed uploads, authorization changes, redisplay and cleanup.
  [Worker configuration checks](../COVERAGE.md#worker-configuration-checks)
  cover Solid Queue verdicts, startup before database access and generated
  password workers on both engines.
  [Private gallery uploads](../COVERAGE.md#remote-gallery-uploads)
  cover signed cross-origin PUTs, lost replies, verified previews,
  concurrent edits and last-reference cleanup.
  [Nested pack creation](../COVERAGE.md#nested-pack-creation) covers
  client-added rows, rejection, redisplay, omission, deletion, owner
  isolation and rollback across the stock update and its durable effects.
  [Permitted label arguments](../COVERAGE.md#permitted-label-arguments)
  cover rejected edits, stored fields, retry snapshots and encoding errors.
  [Bulk label runs](../COVERAGE.md#bulk-label-runs) cover both queues,
  Active Job and Solid Queue, including admission and late rollback.
  [Recurring enqueue callbacks](../COVERAGE.md#recurring-enqueue-callbacks)
  cover sold-out shelves, restarts, duplicate markers and failed hooks.
  [SQLite callback producers](../COVERAGE.md#sqlite-callback-producers)
  cover missing registrations, veto, pair rollback and concurrent recovery.
  [Individual hooks](../COVERAGE.md#individual-sqlite-job-hooks) cover
  rejected reprints, rollback, retries and callback order.
  [Job reference resolution](../COVERAGE.md#job-reference-resolution)
  covers changed stock, missing products, duplicate keys and retry.
  [Deferred enqueue](../COVERAGE.md#deferred-enqueue) covers nested
  rollback, mixed bulk timing, schedule capture and printer failure.
  [SQLite Unix supervision](../COVERAGE.md#sqlite-unix-child-processes)
  covers startup, replacement, graceful drain and abrupt parent loss.
  [Rosters during deletion](../COVERAGE.md#rosters-during-deletion)
  compare generated traversal and grouped lookups across a cyclic schema
  on both engines. [Collated channel keys](../COVERAGE.md#collated-channel-keys)
  cover duplicate requests, hidden targets, stored spelling and query
  counts across packages. [Singular through reads](../COVERAGE.md#singular-through-reads)
  cover a unique intermediate row, missing and filtered targets, repeated
  owners and ambiguous keys. [Through a shared parent](../COVERAGE.md#through-a-shared-parent)
  covers nullable references, shared rooms, collated channel keys and
  owner-scoped counts. [Signed report windows](../COVERAGE.md#signed-report-windows)
  cover subtraction, negation and scaling across job handoffs on both
  engines, including month-end clamping and fractional components.
  [Weekly product reports](../COVERAGE.md#weekly-product-reports) cover
  all seven week starts, year changes and midnight transitions.
  [Calendar product reports](../COVERAGE.md#calendar-product-reports)
  compare month, quarter and year boundaries with Active Support and
  query adjacent periods on both engines. [Report arguments](../COVERAGE.md#report-arguments-on-retry)
  cover exact decimal prices, open date ranges and SQLite operator retry.
  [Pruning during a live claim](../COVERAGE.md#pruning-during-a-live-claim)
  distinguishes registration loss from lease expiry and checks stale
  acknowledgements after slot transfer. [Barcodes within packs](../COVERAGE.md#barcodes-within-packs)
  cover two editable collection levels, parent-scoped IDs, sparse
  additions, removal, redisplay and rollback. [Indexed field grouping](../COVERAGE.md#indexed-field-grouping)
  bounds discarded rows and removes repeated scans in the shop. [Singular photo edits](../COVERAGE.md#singular-photo-edits)
  compare Rails `update_only` across creation, conflicting IDs, edits and
  removal. [Ticket character sets](../COVERAGE.md#ticket-character-sets)
  compare decoded text and file bytes with Ruby Mail through Action
  Mailbox. [Receipt sweeps](../COVERAGE.md#locked-receipt-backlogs)
  pass locked rows once, preserve operator retries and restart without
  a durable checkpoint. [Ordered action replies](../COVERAGE.md#ordered-action-replies)
  cover multiple messages, isolation, cancellation and backpressure.
  [Switching live sources](../COVERAGE.md#switching-live-sources)
  preserves unrelated subscriptions and checks revocation during cleanup.
  [Replacement schedules](formal.md#replacing-a-live-source) replay
  stale delivery and lost denial faults in Go.
  [Pausing a channel](../COVERAGE.md#pausing-a-channel) covers Rails
  `stop_all_streams`, repeated pauses, resumption and cleanup failures.
  [Shared identifiers](../COVERAGE.md#shared-action-cable-identifiers)
  cover a late Rails listener, duplicate commands, rejection and reuse.
  [Validation messages](../COVERAGE.md#validation-messages) cover
  Active Model field and base errors, JSON negotiation and failed rollback.
  [Indexed child errors](../COVERAGE.md#indexed-validation-errors)
  cover both Rails orders and correction after reordering and removal.
  [Loader-selected expiry](../COVERAGE.md#loader-selected-expiry) covers
  per-key versions, delayed publication and takeover on both engines.
  [Memory invalidation](../COVERAGE.md#memory-cache-invalidation) covers
  matching across versions, concurrent replacement and LRU accounting.
  [Duration ordering](../COVERAGE.md#duration-ordering) covers equality
  across units, long intervals and queued windows over clock changes.
  [Weekday handoffs](../COVERAGE.md#weekday-handoffs) compare the
  previous and next occurrence of a named weekday across clock changes.
  [Weekend arrivals](../COVERAGE.md#weekend-arrivals) check adjacent
  weekdays, a skipped date and both occurrences of a repeated hour.
  [Local file delivery](../COVERAGE.md#local-file-delivery) exercises
  password reset links from complete MIME files on both engines.
  [SQLite mail capture](../COVERAGE.md#sqlite-mail-capture) checks
  worker rollback, operator inspection and Action Mailer deliveries.
  [SQLite inbound mail](../COVERAGE.md#sqlite-inbound-mail) covers the
  Rails relay, transactional routing, bounce recovery, concurrent retry,
  retention and a threaded reply after ticket reassignment.
  [Original receipt access](../COVERAGE.md#original-receipt-source)
  covers ticket archives, independent copies and the ordinary handler cost.
  [Recipient selection](../COVERAGE.md#mailbox-recipients) compares
  first-match routing, forwarding hops and blind recipients. Stockroom
  separately requires one To address and an active subscription token.
  [Browser mail previews](../COVERAGE.md#inline-mail-previews) compare
  inline images with Action Mailer and check both alternatives in Chromium.
  [Scoped creation](../COVERAGE.md#scoped-creation) compares lookup and
  bulk defaults on both engines with Active Record. [Placement drafts](../COVERAGE.md#warehouse-placement-drafts)
  check read-only initialization, composite ownership and competing inserts.
  [Signed placement selectors](../COVERAGE.md#signed-placement-selectors)
  exchange scalar and composite IDs with Active Record and check current
  access. [Reset link revisions](../COVERAGE.md#reset-link-revisions)
  compare lifetime, purpose, rollback and changes to the account.
  [Subscription links](../COVERAGE.md#subscription-token-rotation) check
  token generation and concurrent revocation. [Email identity](../COVERAGE.md#email-normalization)
  checks normalized writes and queries, legacy rows and competing edits.
  [Order states](../COVERAGE.md#order-states) check integer and string
  codes, unknown values and NULL-aware negative scopes. [Order preferences](../COVERAGE.md#order-preferences)
  check JSON accessors, reversion and stale writes on both engines.
  Next exercise optimistic locking through scaffolded edit and delete
  forms. Compare stale submissions across requests with Active Record.
  Adding a required integer `lock_version` with default zero and regenerating
  both shops made `Orders.Destroy` require the submitted version. The old
  controller failed to compile on both engines. Keep that check. Prove the
  upgrade path for edited apps and keep stale edits from overwriting a
  newer row, including unchanged submissions.

## 4. Release readiness

- [ ] **Audit the public surface.** Review exported symbols, generated
  signatures and documentation from an external module. Separate getting
  started, contributor guidance and research. Retire obsolete examples,
  wrappers and trials. Define migration and API upgrade commitments.
- [ ] **Measure scale and packaging.** Compare tool dependencies, compiled
  imports and linked binaries for single-engine apps. Repeat the
  [connected schema trial](record.md#connected-roster-at-scale) with
  cross-package keys and query counts. Measure [expiry probe overflow](../COVERAGE.md#cache-expiration-and-listener-probes)
  on large backlogs with refresh leases. Measure idle worker statements and shutdown under backlog before changing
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
