# Grail roadmap

Make a Rails application straightforward to port, operate and upgrade in Go.
**v0.1 is an external shop milestone.** A developer using public guides
can create, test and upgrade a shop on PostgreSQL and SQLite. Sections
1–4 prepare that workflow. [Section 5](#5-v01-release-checklist) defines
the release checks. [Further parity](#6-after-v01) continues independently
of permission to publish.

Use the [documentation layout](../DESIGN.md#where-to-record-the-work)
from the first change. Link evidence once, keep the [audit](parity.md) explicit about who
owns each behavior and remove completed work from this list. See the
[first onboarding run](../COVERAGE.md#independent-shop) for the baseline.

## 1. Check the review against current code

Use the [review results](parity.md#review-of-dc6d5c1) when checking the
release criteria. Reproduce any new release blocker before changing code.

## 2. Make the application paths agree

Recheck [request tracing and shutdown](parity.md#request-tracing-and-shutdown)
when changing startup or the worker boundary.

## 3. Deliver reusable workflows

Preserve [transactional mail capture](../DECISIONS.md#d95-who-owns-local-sqlite-mail-capture),
[named job arguments](../DECISIONS.md#d102-where-do-named-times-belong)
and [worker recovery](../DECISIONS.md#d78-what-does-a-sqlite-worker-registration-own)
when measuring driver boundaries.

## 4. Scale across domain packages

Use the [connected shop](../COVERAGE.md#order-views-across-domains) and
[D100](../DECISIONS.md#d100-where-do-generated-associations-stop) as the baseline.

Keep the [measured API boundaries](../DECISIONS.md#d103-should-build-costs-change-the-query-or-driver-apis)
and account for parallel memory on a cold build.

## 5. v0.1 release checklist

Use the [capability map](parity.md#v01-capability-map),
[second independent shop](../COVERAGE.md#release-walkthrough) and
[offline upgrade](../COVERAGE.md#public-imports) for sign-off.

The [release audit](../COVERAGE.md#v01-release-audit) records the passing
local checks and known limits. v0.1 is ready for review.
[Windows is outside the release scope](../DECISIONS.md#d101-is-windows-a-supported-platform).
Publishing requires explicit authorization. After publication, verify
normal module checksum resolution and installation under D57.

## 6. After v0.1

- [ ] **Complete the upstream audit.** Reconcile [remaining scope](../COVERAGE.md#work-remaining)
  and the [Active Record ledger](../ACTIVE_RECORD.md) with implementations
  and tests in `../rails`, `../solid_queue`, `../solid_cache` and `../solid_cable`.
  Include workflows absent from examples. Use Ecto and Ecto SQL to
  challenge persistence choices. Explain intentional differences.
- [ ] **Association lifecycles and data protection.** Current deletion,
  cutover and replica trials depend on every writer following app rules.
  Before sharing them, replay bulk and native writes, reassignment, owner
  recreation and lost commits. Demonstrate recovery during key rotation
  and standby lag without losing edits. Cover composite and through keys.
- [ ] **Web and support.** The shop uses scalar forms, one asset root,
  explicit messages and request-time template checks. Use a second port
  to test nested edits, validator options, translations, formatting,
  fiscal calendars, host controls, asset trees and broader reload or CLI
  tooling. Require a public guide and a browser or process regression for
  each promoted workflow, including malformed input and failed reloads.
- [ ] **Files, rich text and mail.** The local shop needs no cloud account
  or mail provider. Require real-service replay of interrupted multipart
  uploads, mirroring, orphan cleanup and lost provider acknowledgements
  before promising those integrations. Test Trix gallery and offline push
  retries after revocation. Bound MIME and charset decoding and compare
  recipients and outbound headers with upstream before promoting helpers.
- [ ] **Database operations.** Immediate lock failure and one SQLite driver
  bound the current contract. Test contention, timeouts and cancellation
  on both engines before offering configurable waits. Require deferred
  constraint and lost-commit tests for each additional driver. Compare
  SQLite startup sizes and pending migration checks under [D103](../DECISIONS.md#d103-should-build-costs-change-the-query-or-driver-apis).
- [ ] **Operations under load.** Correct small-shop behavior leaves costs
  at scale open. Compare administration, retries, idle polling and
  supervision across engines. Measure mixed expiry, capacity scans and
  multi-key cache writes against growing backlogs. Bound topic growth
  without reusing replay positions or weakening revocation. Require
  query counts, deadline and recovery checks under contention. Compare
  hosted reference costs with the [local run](../COVERAGE.md#release-checks).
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

## Campfire replacement

Use [the fresh SQLite app](../examples/once/README.md) and the locked
Once Campfire checkout at `8a58768a38d3`. Derive each workflow from the
Rails routes, implementation and tests. Retain the PostgreSQL port and
its required regressions until the replacement passes equivalent checks.

- [ ] Split `examples/once/domain` by responsibility under
  [D100](../DECISIONS.md#d100-where-do-generated-associations-stop).
  Start with accounts and chat. Trace registration and room grants,
  session checks and device removal, posting and push or webhook
  delivery, and history imports before deciding which operations
  deserve separate notification and integration packages. Compare
  Once's models and jobs with the Go call sites. Keep controllers
  calling domain operations and keep the write and its jobs in one
  transaction. Give each table one owner in `grail.json`. Use IDs,
  batched reads or consumer-owned views across packages, retaining
  database foreign keys and package-local generated associations.
  Verify rollback, revocation, query counts and generated records.
  Compare imports, public APIs and build costs before and after.
- [ ] Try optional controller generation on Searches, Bots and nested
  Messages, then in a generated shop. Compare the handwritten bindings
  with typed Go derived from selected actions, method signatures and
  matching templates. Try `app.Posts()` returning ordinary `web.Actions`
  and nested comments. Check that links use the mounted parent and that
  one controller can serve two mounts. Keep routes, access rules, filter order, layout
  exceptions and shared actions visible. Adding a helper or template
  must never publish an endpoint. Check stale output and the edit loop.
- [ ] Try explicit `path` tags on request structs. Derive
  route values only from matching path segments. Test collection and
  member routes, malformed IDs after sign-in checks, opaque tokens and
  conflicts with query or body fields. Compare with the existing filters.
- [ ] Revisit tagged forms in the shop. Remove repeated field names
  and the need to bind scalars twice for multipart redisplay and assignment.
  Exercise registration with a server-verified email before replacing any
  operation-specific allowlists. Never infer permission from a database column.
- [ ] When the lint and editor tools land, retain the no-input partial
  cases in the syntax checks and tree-sitter corpus.
- [ ] Compare keyboard visibility on a phone for both boost links and
  the composer. Local `xcrun simctl list devices available` could not
  find `simctl`. Record the live push provider and OS
  delivery boundary in the final audit.
- [ ] Verify native share sheets on a phone.
- [ ] Check real microphone capture on Firefox and Safari, and voice
  and MP4 playback in Safari. `safaridriver` refused a WebDriver session
  because Allow Remote Automation is disabled. [Synthetic capture and
  playback](../examples/once/README.md#check-media-playback) cover
  Firefox and Playwright WebKit.
- [ ] Finish messages, search, files, editing and moderation. Compare
  the DOM and screenshots at desktop and mobile sizes.
- [ ] Replay realtime delivery, reconnects, revocation, presence, unread
  state, jobs, mail, push, bots and operational recovery.
- [ ] Audit the 994 mapped [Once cases](../examples/once/testdata/inventory.rb)
  and all existing required regressions. Resolve the differences in the
  [375 controller cases](../examples/once/testdata/controller-cases.txt),
  [303 model cases](../examples/once/testdata/model-cases.txt),
  [119 library cases](../examples/once/testdata/lib-cases.txt),
  [47 helper cases](../examples/once/testdata/helper-cases.txt),
  [7 boot cases](../examples/once/testdata/boot-cases.txt),
  [92 system cases](../examples/once/testdata/system-cases.txt),
  [31 channel cases](../examples/once/testdata/channel-cases.txt),
  [3 mailer cases](../examples/once/testdata/mailer-cases.txt),
  [11 script policy cases](../examples/once/testdata/integration-cases.txt),
  [5 upload guard cases](../examples/once/testdata/middleware-cases.txt) and
  [operator recovery](../examples/once/testdata/script-cases.txt).
  Run on PostgreSQL as well as SQLite. Compare application
  code, generated code, query counts and build costs. Replace the old
  tree and update its links only after the cutover checks pass.
