# Grail roadmap

The [design principles](../DESIGN.md#governing-principles) govern this
roadmap. Reviews suggest work. Prioritize it by the application behavior
at risk, the evidence we can establish and the complexity we can remove.

The verification and build baselines are in place. The scaffold, inline references,
both mail directions and the SQLite worker need public integration.
Prove automatic SQL input attribution under [D53](../DECISIONS.md#d53-where-should-sql-failures-become-input-errors).
Use the [fixed workloads](record.md#pointer-tag-baseline)
to assess the cost of new public APIs.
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
  runs every package. A strict run passed the previously omitted browser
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
  runs the race suite on the Go 1.27 minimum with PostgreSQL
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

- [x] **Typed query compilation.** [Pointer row tags](../DECISIONS.md#d25-use-pointer-row-tags-in-arel)
  preserve record values and [compile-time checks](../recordgen/association_test.go).
  The [new baselines](record.md#pointer-tag-baseline) cover Campfire and
  100 tables, including edit time, symbol families, linked size, query
  output and allocations.
  [Large schemas](#before-10--reduce-persistence-build-costs) remain open.
  Compare cumulative costs under [D23](../DECISIONS.md#d23-use-build-costs-to-guide-review).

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
  write and check that repairing the directory permits a retry. Reject
  ambiguous route markers and mismatched generated database handles
  before creating the migration.
- [x] **SQLite module boundary.** [One module](../DECISIONS.md#d21-use-one-go-module-for-grail-and-its-examples)
  keeps the SQLite example checks in the root gate.
  [The example and standalone apps](../COVERAGE.md#sqlite-module-trial)
  exercise the checkout CLI and generated app wrapper respectively.
  SQLite record builds still include pgx.

## Next · Settle persistence and input contracts

Use [the record audit](record.md) as the baseline. Keep simple writes
direct and pass context and the database explicitly.

- [x] **Permitted edit trial (D12).** [Application checks](../COVERAGE.md#stockroom-edits)
  cover partial and full edits, stale versions, repeated scalars, lists
  and redisplay. [Compared request shapes](../PERSISTENCE.md#matching-forms)
  and retired the private Stockroom binder and renderer. The production
  HTML path still uses web.Form. Shared conversion remains open below.
- [x] **Generated CRUD (principles 3–5).** The [scaffold](../cmd/grail/scaffold/model.tmpl)
  saves a loaded revision. [Two-engine checks and costs](../COVERAGE.md#generated-edits)
  cover direct and browser validation, unchanged input and a private
  column added after generation.
- [x] **Retire handle and revision trials.** Campfire now checks
  [generated handles](../examples/campfire/chat/handles_test.go) directly.
  The [48 Stockroom edit histories](../examples/store/inventory/product_edit_test.go)
  now run against PostgreSQL. Removed the private patch and revision wrappers.
- [x] **Direct association writes (D19).** Keep one accessor after the
  [transfer and cost trials](record.md#direct-writes-after-the-cost-review). [Race a transfer](../examples/store/lookup_test.go)
  against Save and [check composite ownership](../examples/sqlite/lookup_test.go).
- [x] **Nested writes.** [Order, Stockroom and Rails sponsor checks](../COVERAGE.md#nested-writes)
  cover omitted children, callback and job rollback, singular through
  reads, overlapping owner IDs and explicit equivalents of autosave and
  dependent destruction.

## Then · Follow a request through controllers and views

Use Action Dispatch, Action Controller and Action View as the references.
Keep the trial internal until the public conventions work in both apps.
The [decision log](../DECISIONS.md) records the agreed contracts. Examples there illustrate the direction until the applications exercise them.
Test each slice as it lands. Follow Stockroom Products through dispatch, then
Campfire Messages. Require a browser pass on both and a fresh generated
application before promoting shared controller and form conventions.

- [x] **Sessions and controllers.** [HTTP and Chromium checks](../COVERAGE.md#sessions-across-tabs)
  cover ambiguous credentials, rotation, revocation, protected retries,
  CSRF, destination notices and overlapping routes.
- [x] **Views, Turbo and assets.** [Campfire message checks](../COVERAGE.md#message-views-and-assets)
  cover a full page and frame, escaped redisplay, HTML redirects, live
  replacements and asset invalidation across deployments.
- [x] **Typed block callbacks.** [D42](../DECISIONS.md#d42-pass-typed-blocks-as-synchronous-go-callbacks)
  passed the original Stockroom comparison. [Typed helper tests](../internal/view/view_test.go)
  retain the contract. [Shared partials](view-study.md#partial-scope)
  removed the callback from the Stockroom editor.
- [x] **Retire legacy flash (D26).** Removed the user-editable code map.
  The [proxy boundary](../web/proxy_test.go) now exercises FlashStore
  through an encrypted round trip and checks cookie scope on deletion.
- [x] **Response negotiation (D28).** [Health and Campfire](../COVERAGE.md#message-views-and-assets)
  use the same selector. Compare both Action Dispatch profiles, explicit
  exclusions, wildcards, precision, aliases and Vary.
- [x] **Explicit formats (D29).** [Routed format checks](../COVERAGE.md#routing-and-request-preparation)
  cover conflicting headers and the Rails filename fallback.
- [x] **Request preparation (D30, D47).** [Campfire guard checks](../COVERAGE.md#routing-and-request-preparation)
  cover edit access, sign-in and guest redirects, session cleanup and
  saturated uploads. Keep these tests through the controller migration.
  Invalid route IDs now return sql.ErrNoRows.
- [x] **Internal dispatch (D30–31).** [Stockroom and Campfire](view-study.md#request-dispatch-trial)
  exercise typed actions and staged responses. [Fault tests](../internal/dispatch/dispatch_test.go)
  check cancellation, overlapping requests, embedded controller isolation
  and nested failure. [Stockroom member routes](view-study.md#stockroom-member-routes)
  share request setup. [Typed pages](view-study.md#stockroom-page-rendering)
  replaced Stockroom’s manual screen adapters. Check the scaffold separately in D48.
- [x] **Response boundaries (D45).** [HTTP and Chromium](../COVERAGE.md#response-boundaries)
  cover redirect methods, local destinations, frame variation, notices
  and conditional responses. Compare staged headers with a live Go
  server and reject bodies on 204, 205 and 304 before sending cookies.
  Streaming and range handlers remain direct.
- [x] **Entry points (D43).** [Typed registrations](view-study.md#typed-view-entries)
  cover implicit actions, explicit errors and helper calls. Shared layouts
  and standalone partials have separate receiver checks. Reject
  [implicit calls through hidden fields](../internal/view/entries_test.go)
  during reload. Keep the trial
  internal while measuring the extra rendering and adapter costs.
- [x] **Loop scope (D36–38).** [Campfire profile links](view-study.md#room-list-loops)
  retain the action input and controller. Nested blocks capture iteration
  values. Check escaping in the loop body and empty branch.
- [x] **Boolean conditions (D37).** [Go comparisons](view-study.md#checked-conditions)
  cover branch selection, lazy calls, explicit presence tests and invalid
  reloads. Keep domain predicates in Go.
- [x] **Partial scope (D36, D38–39).** [Stockroom and Campfire](view-study.md#partial-scope)
  use isolated inputs, a shared receiver and caller scope on yield.
  Check page, helper and action calls against the same partial and
  compare contextual escaping with handwritten templates.
- [x] **View inputs and validation (D34–38).** [Helper diagnostics](view-study.md#helper-validation-and-renames)
  compare Go renames and inactive branches with plain templates. Check
  application callbacks during named capture and fragment reuse.
  [Loop tests](../internal/view/loop_test.go) reject shadowing and
  [block tests](../internal/view/view_test.go) reject invalid signatures.
  Keep complex predicates in Go.
- [x] **Callback lifetime (D42).** [Barrier tests](../internal/view/callback_test.go)
  cover overlapping calls, reentry, helper exit during a call and late
  invocation after success, error or panic. [Costs and limits](view-study.md#callback-lifetime)
  include the requirement that a running body eventually returns.
- [x] **Standalone helpers (D39–40).** [Campfire message views](view-study.md#request-free-message-rendering)
  share article and file partials across HTTP and broadcasts. Tests reject
  nested viewer dependencies and compare output across permissions.
- [x] **Scaffold browser baseline.** [Fresh shops](../COVERAGE.md#scaffold-onboarding)
  exercise rejection, correction, edit and deletion in Chromium on both
  engines. Keep this flow when replacing the generated page.
- [ ] **Scaffold helpers (D39–40).** The [fresh shop trial](view-study.md#fresh-scaffold-helper-trial)
  compared three render paths. [Reload across Go calls](view-study.md#passing-a-live-template-set)
  requires one shared snapshot. Apply [D48](../DECISIONS.md#d48-infer-scaffold-views-and-let-responses-choose-a-body)
  in a fresh app without internal imports. Replace the page struct with
  `.html.grail` views and ApplicationHelper. Exercise implicit Show,
  Create rendering New on rejection, and a standalone partial. Compare
  the complete scaffold with the existing renderer before promotion.
- [x] **Layout selection (D32).** [Campfire and Rails comparisons](view-study.md#controller-layout-selection)
  cover controller ancestry, application fallback, explicit overrides and
  layout suppression. Message fragments skip lookup.
- [x] **Page and layout snapshots (D32–33).** [Campfire's profile](view-study.md#named-content)
  sets a plain-text title and uses a typed layout. Compare nested captures
  with Rails and a backwards history model. Pin one render across layout
  addition and test failed reloads, removal and response isolation.
- [x] **Shared message fragments (D46).** [Campfire article rendering](view-study.md#shared-message-fragments)
  bypasses private controls. Compare section order, replacement, title
  escaping, branding and token isolation on misses and hits. Check nested
  edits against Rails and invalidate on helper version changes. Keep
  [same-named Go types](../internal/view/fragment_test.go) isolated in one store.
- [x] **Application sections (D33).** [Campfire's room and editor](view-study.md#room-and-editor-sections)
  contribute ordered scripts to the layout. Frames omit both layout and
  scripts. Compare output with the previous pages and check the browser's
  script order and form ownership. Profile navigation stays inline.
- [x] **Invitation checkboxes (D44).** [Campfire settings](../examples/campfire/PORT.md#account-settings)
  use hidden-first pairs. Confirm all combinations in Chromium and reject
  malformed pairs before writing any settings.
- [x] **Scalar form binding (D5, D12, D44).** [Stockroom and scaffolds](view-study.md#scalar-form-binding)
  share conversion and permitted keys with partial edits. Verify rejected
  input and protected fields on PostgreSQL and SQLite.
- [x] **Multiline text (D44).** [Textareas](../COVERAGE.md#multiline-text)
  preserve initial blank lines and escape rejected input. Compare Rails,
  submit in Chromium and edit a generated record on both databases.
  [Measure the shared template](view-study.md#multiline-fields) on Stockroom.
- [x] **Lists and selects (D44).** [Campfire room selections](../COVERAGE.md#room-selections)
  compare a list presence marker with a hidden fallback, reject malformed
  values and exercise every notification choice in Chromium.
- [x] **Files and passwords (D44).** [Campfire multipart controls](../COVERAGE.md#multipart-controls)
  enforce distinct upload limits and clear sensitive fields after rejection.
- [x] **Radio groups (D44).** Compare [Campfire appearance](../COVERAGE.md#radio-groups)
  with Rails and exercise default, explicit and absent choices in Chromium.
  The browser owns this preference. Server choices use the scalar rule above.
- [x] **Local forms (D41, D45).** [Stockroom edits and Campfire sign out](../COVERAGE.md#local-form-submissions)
  share action validation, token and override handling. Compare Action View
  button submissions and replay rendered forms through FormProtection.
- [x] **Custom buttons (D41).** [Compare a boost delete button](view-study.md#repeated-buttons)
  with the live client, check accessible labels and proxied destinations,
  and keep shared message cards independent of the viewer.
- [x] **Document metadata (D41).** [Compare CSRF and CSP tags](../COVERAGE.md#document-metadata)
  with Rails. Check browser enforcement and send Campfire's masked token
  once per JavaScript request.

### Evidence required for the view layer

Apply these checks as each behavior lands. Record the upstream test,
Grail contract, intentional differences and repeatable command in the
coverage ledger. Keep a local regression for each external comparison.

- [x] **Reference and model tests.** Run matched Rails and Grail fixtures
  for lookup, capture, yield, forms and rendering errors. Compare parsed
  DOM, response metadata and submitted values. Exhaust small layout trees,
  capture sequences and nested scopes against independent Go models.
- [x] **Escaping and parser tests.** Fuzz raw templates and valid nested
  templates with mutated data, helper results and block bodies. Compare
  escaping with equivalent hand-written html/template fixtures in text,
  attributes, URLs, scripts and styles. Check rendered DOM in Chromium,
  including cached fragments and Turbo replacements. Reject unsafe
  context transitions and verify diagnostics point into the source file.
- [x] **Reload and isolation.** Under the race detector, pause concurrent
  renders at barriers, change a shared partial and inject parse, type,
  read and execution failures. Reject invalid startup, retain the last
  valid set on failed reload and recover on correction. Each render sees
  one version throughout, with its own receiver, buffers and named content.
- [x] **Application checks.** Exercise Stockroom create and edit and the
  full Campfire room, frame and stream in Chrome. Count queries as the
  [timeline grows](../examples/campfire/timeline_queries_test.go).
- [x] **Rendering costs.** Extend the
  [rendering measurements](view-study.md#campfire-render-measurements) to direct Go,
  standard templates and the candidate on identical output. Record cold
  validation, markup-save to browser time, Go rebuild time, generated code,
  archive size, allocations, retained memory, concurrent throughput and
  tail latency for warm and cold caches.

## Investigate formal verification

Use [rails-formal](https://github.com/rafaelfranca/rails-formal)
and its [Action Cable study](https://github.com/rafaelfranca/rails-formal/tree/main/action_cable/pubsub)
as references. The question is whether TLA+ and TLC can expose a reachable
interleaving that our existing Go tests miss or make a redesign easier
to verify. Map each model action to code and reproduce a counterexample
against that code before calling it a Grail defect. Keep the smallest
regression that catches it. Record the bounds of every successful check.

- [x] **Calibrate.** [Pinned TLC and Ruby replays](formal.md#rails-calibration)
  reproduced duplicate confirmation and isolated the atomic claim fix.
- [x] **Model one Grail socket.** [Lifecycle mapping](formal.md#one-grail-socket)
  covers two identifiers, one reuse, unbuffered events and serial cleanup.
- [x] **Check the contract.** [Replay and limits](formal.md#replay)
  separate safety, shutdown progress and five reachability checks.
- [x] **Compare with Go.** [Early cleanup](formal.md#comparing-the-fault-with-go)
  failed in TLC and a WebSocket overlay. No new defect surfaced. Keep
  the Go regression and use TLC selectively for protocol redesigns.
- [x] **SQLite worker leases.** [TLC and two WAL connections](formal.md#sqlite-lease-ownership)
  caught all three weakened ownership checks, including a delayed renewal
  when graceful release lets the next claimant reuse the attempt number.
- [x] **Interrupted PostgreSQL commits.** [Six reply histories](formal.md#interrupted-postgresql-commits)
  compare callbacks with durable rows after savepoint release. The Go
  regression covers every modeled outcome and catches both injected faults.

## Then · Verify remaining Rails application capabilities

[D20](../DECISIONS.md#d20-grail-owns-conventions-and-lifecycle) assigns
each lifecycle to Grail and leaves application policy with the caller.
A completed trial demonstrates the scenario. Shipping the convention
can involve a package, editable generated code or a library integration.

- [x] **Storage.** [Campfire attachment checks](../COVERAGE.md#attachment-downloads)
  cover upload, authorization, streaming, purge, revocation and rollback.
- [x] **Rich text.** [Compare user mentions and emoji](../examples/campfire/web/inline_test.go)
  with Action Text batch lookup. [Clipboard and edit checks](../examples/campfire/PORT.md#clipboard-and-edit-round-trips)
  preserve leading blank lines in code blocks across repeated saves.
  [Search](../examples/campfire/searches_test.go) uses the saved fragment
  so filtering markup keeps word boundaries stable across edits.
- [x] **Inline editing trial (D13).** [Campfire](../examples/campfire/PORT.md#inline-reference-trial)
  checks PostgreSQL, Chromium and Action Text, including repeated slots,
  forged references, canonical storage, per-room visibility, cached
  articles and search after revocation. Check [deletion and undo](../examples/campfire/testdata/inline.mjs)
  for one of two mentions of the same person. [Lookup memory](../examples/campfire/PORT.md#inline-lookup-memory)
  compares retaining parsed nodes with reparsing the source.
  [Reader trial](../examples/campfire/PORT.md#inline-readers) compares
  a callback, independent documents and a batch scan in two rooms.
  [Private documents](../examples/campfire/PORT.md#signed-document-trial)
  bind verified IDs to the source across storage, editing and display.
- [x] **Notification eligibility trial.** [Campfire](../examples/campfire/PORT.md#inline-reference-trial)
  distinguishes mentioned members from push candidates. Recheck account
  status, presence, room membership and preferences after lookup.
- [x] **Inline write timing trial.** [Compare lookup order](../examples/campfire/PORT.md#inline-write-timing)
  during membership changes and [emoji deletion](../examples/campfire/PORT.md#concurrent-emoji-removal).
  Keep the [author revocation tests](../examples/campfire/messages_test.go)
  on the shipped post and edit operations.
- [x] **Broadcast trial.** Compare [replay strategies](../examples/campfire/PORT.md#replaying-a-mention)
  when a mentioned member leaves and the subscriber keeps access.
- [ ] **Inline integration.** Apply [D49](../DECISIONS.md#d49-how-should-applications-resolve-inline-references).
  Compare escaped labels and trusted partials for the same authorized slot.
  Exercise compose and edit through authorized message operations, search,
  notifications and broadcasts. Preserve [message input checks](../examples/campfire/media_test.go)
  before resolving slots. Check cache isolation across membership
  changes and replace the test-only lookup path.
- [x] **Local delivery (D20).** [Outbound capture](../mailer/capture.go)
  moved to `mailer`. Both mailbox commands read captured text and report
  failures when the output pipe closes.
- [x] **Outbound mail trial.** [Stockroom](../examples/store/README.md#preview-and-delivery)
  compares a database-free preview with Action Mailer, including ordered
  binary, empty and Unicode-named attachments. A local HTTP transport
  exercises retries and unsubscribe. [Subscription checks](../examples/store/inventory/subscriber_test.go)
  and [Campfire registration and profile checks](../examples/campfire/PORT.md#invitation-recipients)
  reject recipients the encoder cannot represent before saving them.
  Interrupt queue acknowledgement after a successful send and compare
  redelivery for an unchanged subscription and a replacement.
- [x] **Capture storage trial.** [PostgreSQL comparison](../DECISIONS.md#d50-what-should-an-outbound-message-own)
  checks legacy rows, rich parts, rollback and first-commit semantics.
  Both [text commands](../internal/outbound/mailbox.go) preserve job order
  and plain bodies with optional HTML and files in a test schema.
- [ ] **Outbound API.** Apply [D50](../DECISIONS.md#d50-what-should-an-outbound-message-own).
  Exercise plain messages and conventional text and HTML views through
  Stockroom and Campfire. Verify Reply-To, display names, attachment
  capture and rejection of invalid UTF-8 before delivery.
  Check both mailbox commands and read legacy and rich deliveries together.
- [x] **Inbound trial.** [Stockroom](../examples/store/inventory/mail_test.go)
  routes duplicate replies through a local TLS relay. [PostgreSQL checks](../internal/mailbox/inbound_test.go)
  cover authentication, size limits, enqueue failure, processing, retries,
  bounce, exhaustion and retention. [Action Mailbox replay](../internal/mailbox/relay_rails_test.go)
  compares 11 HTTP responses, four stored messages and their routing jobs.
- [x] **Inbound recovery trial.** [Terminal faults](../internal/mailbox/inbound_test.go)
  park the job while preserving the pending receipt. Retry by failure ID
  after repair. [Stockroom](../examples/store/inventory/mail_test.go)
  replays an old unsubscribe after purge against a replacement subscription.
  [Stockroom](../examples/store/inventory/mail_test.go) delays a failed
  unsubscribe while preserving the subscription. Check exhaustion on
  the first attempt and recovery on the third with the same router.
  A concurrent duplicate waits for the purge to commit or roll back.
  After a lost commit reply, sender retry leaves one receipt and one
  routing job whether PostgreSQL committed or rejected the first attempt.
  [Drop the routing commit reply](../examples/store/inventory/mail_test.go)
  and check the unsubscribe, receipt and acknowledgement together. Purge
  must spare pending work through the retry.
- [ ] **Inbound integration.** Apply [D51](../DECISIONS.md#d51-where-does-inbound-delivery-commit).
  Exercise the installed schema, public relay, worker and cleanup together.
  Compare ordinary handlers with an embedded ApplicationMailbox. Test
  direct TLS and trusted proxies, first-match routing, concurrent receipt
  retries against purge and recovery of parked jobs through the public path.
- [ ] **Application Cable.** Exercise [D54](../DECISIONS.md#d54-give-application-cable-a-connection-and-a-channel)
  in Campfire and a fresh app using public imports. Compare application
  code with the callback version. Check two rooms on one socket, removal
  from one room, reconnect after removal and session-wide revocation.
- [x] **Return after sign-in (D45).** [Campfire](../examples/campfire/PORT.md#returning-after-sign-in)
  checks local return paths through Chromium and a trusted proxy, including
  failed sign-in, background requests, invalid signatures and expiry.
  [Concurrent refresh](../examples/campfire/PORT.md#session-activity)
  checks session ownership and device updates after a row lock wait.
- [x] **Campfire password resets.** [Request and worker tests](../examples/campfire/password_reset_test.go)
  cover throttling, capture rollback and retry, single use and session
  rotation. [Existing-account mail](../examples/campfire/PORT.md#invitation-recipients)
  includes a recovery link and preserves the sign-in address through MIME wrapping.
  [Chromium](../examples/campfire/testdata/password_reset.mjs)
  follows the link back to the requested profile and checks cookie cleanup.
  [Concurrent email changes](../examples/campfire/credential_rollback_test.go)
  invalidate sign-in and reset attempts. [Late redemption](../examples/campfire/PORT.md#password-resets)
  rejects a link that expired during a token lock wait. [Delivery races](../examples/campfire/PORT.md#reset-delivery-order)
  cover email changes and bans before and during capture. Distinguish failed rollback
  from ordinary rejection on both routes.
  [Hourly cleanup](../examples/campfire/invitation_test.go) resumes the
  same job when expired invitations, resets or schedule history fill a page.
- [x] **Editable sessions trial.** [Two fresh apps](../COVERAGE.md#editable-session-handlers)
  exercised login, session binding, revocation, expiry and throttling.
  [Scaffold tests](../cmd/grail/new_test.go) preserve controller edits
  through a second scaffold and schema regeneration.
- [ ] **Generated authentication.** Use the mail integration to deliver
  password resets. Exercise throttling, return paths, rotation, revocation
  and expiry. Regenerate records without overwriting editable handlers.
- [x] **SQLite queue trial.** [Inventory label jobs](../examples/sqlite/queue_test.go)
  exercise typed scheduled enqueue, rollback, process exit, concurrent
  claims and stale completion under native writer serialization.
  [Backlog measurements](../examples/sqlite/README.md#claiming-from-a-backlog)
  compare oldest-first selection across ready and scheduled queues.
- [x] **SQLite worker trial.** [Inventory shutdown](../examples/sqlite/README.md#queue-a-label-after-a-stock-edit)
  and [WAL checks](../internal/sqlitejob/worker_test.go) exercise scheduling,
  contention, retries, exhaustion, renewal and drain. [Delay a renewal reply](../internal/sqlitejob/heartbeat_test.go)
  past the last confirmed deadline and verify handler cancellation
  before releasing the reply. [D52](../DECISIONS.md#d52-how-should-a-sqlite-queue-fit-into-a-worker)
  compares storage and worker costs.
- [x] **SQLite attempt reporting trial.** [Inventory](../examples/sqlite/queue_test.go)
  runs a valid label immediately after parking a malformed one.
  Check exhaustion, correction and retry by ID. A stale worker reports
  the lost claim and gets no credit for progress.
- [x] **Typed SQLite trial.** [Inventory](../examples/sqlite/queue_test.go)
  uses typed enqueue and polling through the existing runner. Check
  [one decode failure versus five handler attempts](../internal/sqlitejob/typed_test.go),
  shutdown on the last attempt
  and [redelivery with the same ID](../internal/sqlitejob/typed_test.go).
  [Process exits around commit](formal.md#sqlite-lease-ownership) verify
  that a label row and its acknowledgement survive together.
  [Transactional polling](../internal/sqlitejob/transaction_test.go) checks
  ownership before dispatch and distinguishes handler retries from failed rollback.
  A deferred foreign key rejection leaves the claim leased until expiry,
  then the same job can commit its label once.
- [ ] **SQLite worker API.** Apply [D52](../DECISIONS.md#d52-how-should-a-sqlite-queue-fit-into-a-worker).
  Repeat the inventory checks through a typed public worker. Exercise
  configurable retries, failure inspection, operator retry, expiry,
  malformed input and the [lease histories](formal.md#sqlite-lease-ownership).
  Compare an application-owned `ApplicationJob` with ordinary shared
  functions for retry policy, logging and dependencies on both engines.
- [x] **Solid Queue polling and recovery.**
  [PostgreSQL polling](../job/poll_bench_test.go) measured three client
  statements without an observer and five with one, including under a
  backlog of 20,000 future jobs. [The due-time check](../job/migrations/001_job_baseline.sql)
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
  cover a fresh app, a locked upgrade, rollback, reapplication and
  reinstall with local edits while work is queued.
- [x] **Managed savepoint recovery.** [Cancel cleanup before transmission](../COVERAGE.md#managed-postgresql-savepoint-failures).
  Catch the child error and check that the parent rolls back. Preserve
  earlier writes when rollback to an enclosing savepoint succeeds.
- [x] **Job savepoint failures.** [Cancel release and rollback](../COVERAGE.md#job-savepoint-failures)
  after writes in handlers, stop callbacks and batch callback pairs.
  Repeat with lost replies. Check durable effects, claim state and
  observer outcomes. Poll again after losing the final COMMIT reply.
- [x] **Job installation (D22).** [One baseline](../COVERAGE.md#shipped-job-baseline)
  replaces all 27 scripts in the package and both examples. The installer
  preserves scoped edits. All 22 excluded trial cases now exercise the
  shipped schema, including a reversible upgrade with queued work.
- [x] **Remove pre-release compatibility probes.** [Statement budgets](../COVERAGE.md#shipped-job-baseline)
  cover a producer callback, observed worker and both clear paths. The
  worker still checks the lease token after polling to handle late retries.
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

## Before 1.0 · Reduce persistence build costs

Run these after the view track and before expanding generated persistence
APIs. Keep [D25](record.md#pointer-tag-baseline) as the control. Test each
change independently, then combine the first three on the same workloads.
Savings overlap. Treat a tenfold reduction as a hypothesis.

- [x] **Shared execution.** [Shared planning](record.md#shared-execution-trial)
  saved under 4% on both archives. Generated readers grew both. Keep the shipped code
  and the [projection-order regression](../examples/store/finder_test.go).
  Include shared planning in the combined trial.
- [x] **Smaller column method sets.** [Flat columns](record.md#smaller-column-method-sets)
  saved 10–12% but added 233 framework lines. Keep the public API and
  combine the smaller Isolated variant with shared planning and query changes.
- [x] **Query execution.** [Small fluent relations](record.md#query-execution-trial)
  beat both pointer-tagged variants on archive size. Combined with column
  and planning changes they saved 22–26%, still using 11 GB to compile
  100 tables. Keep the API while testing package and representation changes.
- [x] **Partition control.** [Ten independent packages](record.md#splitting-the-100-table-workload)
  lowered peak memory per compiler but increased total archive bytes.
- [x] **Package boundaries.** [Parallel builds](record.md#package-boundary-trial)
  favored independent groups. Moving Campfire's connected models to a
  generated subpackage saved about a second per domain edit and grew
  archives 39%. Keep methods local. [SQLite regeneration](../cmd/grail/sqlite_test.go)
  checks package ownership and rejects a through path across packages.
- [x] **Alternative representation.** [Concrete columns and checked SQL](record.md#concrete-columns-and-checked-sql)
  left most of the archive cost intact. Keep the typed generator and the
  [directory paging regression](../examples/campfire/directory_test.go).

For each viable variant run both real applications, SQLite inventory and
the 100-table fixture. Compare SQL, arguments and results, negative compile
tests and diagnostics. Record cold and incremental builds, peak memory,
total archive bytes, symbols, linked size, allocations and application
changes. Reject missing behavior. Record public tradeoffs before adoption.

## Deferred until after the view track

- [x] **Deferred room destruction.** [Campfire cleanup](../examples/campfire/rooms_test.go)
  preserves the room and its messages when a concurrent rejoin commits
  and cascades deletion when it rolls back. A blocked grandchild deletion
  rolls back the cascade and leaves a retry without restoring access.
- [x] **Dependent lifecycle trial.** [Ordered traces](../record/dependent_test.go)
  compare Rails with explicit child operations on both engines. Transaction
  placement preserves the different failure policies of relations and
  associations. Keep the transaction and callback APIs unchanged.
- [x] **Grouped ownership checks.** [Stockroom transfers](../examples/store/lookup_test.go)
  reproduce and guard against stale edits and deletes after converting
  a column to an expression. [Mixed predicates](../arel/persistence_test.go)
  keep joined references inside the page.
- [x] **Room scope transformations.** [Rails and Campfire](record.md#rules-for-transforming-a-query)
  exercise alternative predicates and filter replacement while retaining
  the room restriction.
- [x] **Joined scopes and ordering.** [Membership queries](../record/scope_rails_test.go)
  cover merge, regroup and fallback order. [Campfire](../examples/campfire/rooms_test.go)
  renders direct conversations by activity and shared rooms by name.
- [x] **Required message preloads.** [Campfire](../examples/campfire/web/message_view_test.go)
  distinguishes an unloaded collection from zero boosts before rendering
  a timeline, search result or stream. Reading a Go field never issues SQL.
- [x] **Read-only operations.** [Stockroom](../examples/store/readonly_test.go)
  and [SQLite inventory](../examples/sqlite/sheet_test.go) render through
  native readers. Check instance and bulk writes, savepoint recovery and
  the difference from [Rails object guards](../record/readonly_rails_test.go).
- [x] **Filtered association pages.** [Compare Rails](../record/association_join_rails_test.go)
  and [SQLite inventory](../examples/sqlite/associations_test.go) with
  duplicate owner matches, limited pages and full or filtered children.
  Campfire selects rooms by membership and preloads the other participants.
- [x] **Mixed preload comparison.** [Rails sponsors](../record/polymorphic_test.go)
  exercise explicit type dispatch on both engines, duplicate and missing
  keys and stale pointers after reassignment. Campfire inline integration
  remains under D49.
- [x] **Three-hop reads.** [Rails author tags](../record/through_test.go)
  and [SQLite inventory](../examples/sqlite/README.md#load-related-records)
  distinguish duplicate paths from distinct destinations.
- [x] **Native SQL reads.** [Editable rows](../AREL.md#editing-rows-selected-by-native-sql)
  keep generated projections for native filters and PostgreSQL table
  functions. Verify stale writes and reject custom scans before saving.
- [x] **Submitted defaults (D5).** [Generated rule histories](../recordgen/testdata/rules_test.go)
  replace the private store with permitted JSON, explicit insert assignments
  and revision-checked edits on both engines.
- [x] **Constraint ownership.** [Campfire signup](../examples/campfire/registration_transaction_test.go)
  distinguishes the public account rule from an identically named constraint
  in an audit schema and a nested update on the same table. All failures
  roll back token consumption.
- [x] **Unattributed failures.** [Deferred subscription errors](../examples/store/inventory/subscriber_test.go)
  remain transaction failures. [SQLite product input](../examples/sqlite/constraint_test.go)
  keeps ambiguous trigger diagnostics separate from validation.
- [x] **Rollback diagnostics.** Cancel rollback after acquiring row locks
  in [Stockroom](../examples/store/web/rollback_test.go) and
  [Campfire](../examples/campfire/web/failure_test.go). Verify clean
  responses separately and [report both causes](../web/report_test.go)
  on cancellation. [Message edits](../examples/campfire/messages_test.go)
  keep rollback diagnostics out of the Turbo Frame. Exercise SQL input
  attribution both before and after a cleanup failure in the private trial.
- [x] **SQL attribution trial.** [Compare generated and direct checks](../PERSISTENCE.md#constraint-attribution-costs)
  in both PostgreSQL applications. Distinguish nested writes from
  BEFORE triggers that rewrite valid input without server context.
- [ ] **SQL messages (D5, D53).** Prove attribution and message precedence through
  production writes. [Campfire profile edits](../examples/campfire/profile_test.go)
  already exclude addresses that are absent or unchanged after normalization.
  Transfer the useful
  [constraint assertions](../examples/store/inventory/constraint_experiment_test.go)
  before removing the private prototype.

## Completion standard

Label a prototype result as a trial. A capability needs an application
using the shipped path and a regression through that path. Keep live
counts and inventories in the runner, evidence and limits in the
coverage ledger, and verification methods in CORRECTNESS.md.

Show the application before and after, the reference behavior, any
intentional difference and a regression that fails when the invariant
is broken. Use the [eight design measures](../DESIGN.md#evaluating-a-change)
and the [verification guide](../CORRECTNESS.md) to assess each change.
Move useful prototype assertions onto production paths and delete superseded
experiments and wrappers in the same slice. Update affected guides,
check local links and anchors, and compile changed examples.

The current checkout already includes [checked relation SQL and predicates](record.md#query-composition),
[leaner computed-column revisions](record.md#tracked-saves),
[membership histories](record.md#associations) and
[restock commit failures](record.md#transaction-outcomes). Recent fixes
cover [direct conversation names and invalid product text](record.md#application-inputs)
and [PostgreSQL geometry upserts](../recordgen/testdata/native_upsert_test.go).
Keep those regressions when simplifying their implementations.
