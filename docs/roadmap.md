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

- [ ] **Expose Grail’s Go lint rules before v0.1.** Export
  [Go analyzers](https://pkg.go.dev/golang.org/x/tools/go/analysis) from
  `lint` and an optional [golangci-lint module plugin](https://golangci-lint.run/docs/plugins/module-plugins/)
  from `tools/golangci`. Share each rule in `internal/lint`. Use the host’s
  syntax and type information. Have rules report a stable ID, token
  position and message separately, including for SQL checks. Only the
  CLI should format paths and line numbers for terminal output.
  Share controller discovery and `grail.json`
  domain detection across runners, respecting nested modules.
- [ ] **Verify the same diagnostics in a fresh app.** Compare rule IDs,
  positions and messages across `grail lint`, `analysistest`, a vet tool
  and a custom golangci-lint build. Cover SQL in controllers, database
  calls in views, queries in loops, discarded relations, transaction
  escapes, controller and channel layout, and domain boundaries. Document
  the optional build. Generated apps keep zero-configuration `grail lint`
  for Go, templates, unsaved buffers and syntax checks outside build tags.

The [release audit](../COVERAGE.md#v01-release-audit) records the earlier
local checks and known limits. Repeat it after the checks above pass.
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

For framework work, prove reusable behavior with a regression and a real
caller. For the [Campfire replacement](#campfire-replacement), also verify
the complete user workflow and product integrations against Rails Campfire.
Finish the port with three passes in order. [Compare both applications](#compare-both-campfire-applications),
[design Grail on its own merits](#design-grail-on-its-own-merits), then
[run a fresh independent review](#fresh-independent-review).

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

Use [Campfire on SQLite](../examples/campfire/README.md) and the locked
Once Campfire checkout at `8a58768a38d3`. Rails Campfire defines the
application’s behavior. Read its routes, implementation and tests, then
check the underlying Rails and Solid behavior. Justify departures against
Grail’s design and evidence from the application.

Derive each application invariant from Rails Campfire. Keep independent
Grail guarantees in framework tests. The [cutover record](../COVERAGE.md#campfire-case-inventory)
links the historical PostgreSQL cases to live checks.

Apply [all three review questions](#compare-both-campfire-applications)
as each workflow changes. Revisit the [feature comparisons](research/campfire.md)
when the answer changes. Include the cost of a follow-up edit, even if
each individual file is short. For each recurring problem, identify who
encounters it, what code an application author can delete and what choice
still belongs to them. If two apps must repeat the same steps in the same
order, test whether Grail can enforce that order once.

Check the generated app and public guides
for hand-written versions of work Grail already handles. When one turns
up, replace it and run the guide as written. Repeat the comparison across
the finished application after cutover.

- [x] Verify SQLite startup in Campfire and a generated shop with missing
  files, pending changes and binaries outside the checkout (D134).
- [ ] When the editor tools land, verify the committed tree-sitter corpus
  covers both bare and block partials without input, as [grail lint](../cmd/grail/lint_test.go) does.
- [ ] Compare keyboard visibility on a phone for both boost links and
  the composer. Local `xcrun simctl list devices available` could not
  find `simctl`. `xcrun xctrace list devices` also failed because `xctrace`
  is unavailable. Record the live push provider and OS delivery boundary
  in the final audit.
- [ ] Verify native share sheets on a phone. The [touch test](../examples/campfire/README.md#check-touch-input)
  checks browser activation and retry with a simulated sheet.
- [ ] Check real microphone capture on Firefox and Safari, and voice
  and MP4 playback in Safari. `safaridriver` refused a WebDriver session
  because Allow Remote Automation is disabled. [Synthetic capture and
  playback](../examples/campfire/README.md#check-media-playback) cover
  Firefox and Playwright WebKit.
- [x] Compare the desktop and mobile DOM and screenshots for [messages,
  search, editing and moderation](../COVERAGE.md#message-administration)
  and [files](../COVERAGE.md#campfire-attachment-layout).
- [x] Replay queued mail, push and bot delivery, including failed writes,
  worker shutdown and [SQLite restore](../examples/campfire/backup_mail_test.go).
- [x] Audit [local worker recovery](../COVERAGE.md#campfire-worker-recovery)
  for imports, media, room cleanup, moderation and retention. Keep offsite
  backup durability and live provider reconciliation separate in the audit.
- [x] Check [boot and operator recovery](../COVERAGE.md#campfire-boot-and-operator-recovery)
  against all [7 boot cases](../examples/campfire/testdata/boot-cases.txt)
  and the [console reset](../examples/campfire/testdata/script-cases.txt).
- [x] Reconcile the [3 mailer cases](../examples/campfire/testdata/mailer-cases.txt),
  [11 script policy cases](../examples/campfire/testdata/integration-cases.txt) and
  [5 upload guard cases](../examples/campfire/testdata/middleware-cases.txt).
- [x] Compare all three [development mail previews](research/campfire.md#development-mail-previews)
  in Rails Campfire with both formats in Campfire and Stockroom.
- [x] Reconcile the [31 channel cases](../examples/campfire/testdata/channel-cases.txt),
  including presence cleanup after membership revocation.
- [x] Reconcile the [47 helper cases](../examples/campfire/testdata/helper-cases.txt)
  for rendered messages, editing and media. File references use local IDs.
- [x] Compare the [119 library cases](../examples/campfire/testdata/lib-cases.txt)
  and exercise TIFF, AVIF and HEIC previews in a separate Go application.
  The [NIfTI case](../COVERAGE.md#once-library-comparisons) ran separately on Linux.
- [x] Run the Rails model, controller and system suites and verify the
  [original combined run across all eleven maps](../COVERAGE.md#campfire-case-inventory)
  under race with Chromium.
- [x] Move password recovery under another parent with one declaration
  in [Campfire and a generated shop](research/campfire.md). Check forms,
  redirects and mailed links without constructing a router in the worker.
- [x] Change the parent and wildcard for invitations and shop resets.
  Compare [worker links and route declarations](research/campfire.md#worker-links-and-route-declarations)
  and check that deleting a route takes effect with existing bindings.
- [x] Compare assertions across the 994 mapped [Once cases](../examples/campfire/testdata/inventory.rb).
  The [375 controller cases](../examples/campfire/testdata/controller-cases.txt),
  [303 model cases](../examples/campfire/testdata/model-cases.txt) and
  [92 system cases](../examples/campfire/testdata/system-cases.txt) record
  differences in caching, request policy, delivery and media. Keep the
  physical device checks above separate from browser automation.
- [x] Retire the PostgreSQL prototype after checking all 205 historical
  cases against [251 live counterparts](../COVERAGE.md#campfire-case-inventory).
  Keep the independent PostgreSQL [stream replay](../actioncable/stream_test.go)
  and [revocation](../actioncable/revocation_test.go) tests. They exercise
  [different delivery guarantees](../COVERAGE.md#room-delivery-and-reconnects)
  from SQLite.

### Compare both Campfire applications

**Have we matched the behavior and understood the differences?**

- [x] [Compare the tracked files](research/campfire.md#tracked-files) and read the finished
  Grail application alongside `../once-campfire`. Pair each workflow from
  boot and routing through controllers, views, domain packages, database
  work, jobs and browser code. Include tests, configuration, operational
  scripts and generated wiring. Check both Git file lists against the
  reviewed workflows so code without a direct counterpart gets a review too.

  Ask all three questions, even when each file looks simple.

  1. For every significant difference, **why does a Grail developer have
     to write this much code?**
  2. For every feature, **why does building this entire feature require
     this many decisions, declarations, files and concepts?**
  3. **Which problems will every Grail application encounter, and which
     should disappear into Grail itself?** Also check what every app using
     the same capability must get right. If only the policy varies, let
     the app state it once and have Grail handle the mechanics.

  Walk through adding the feature and then changing it. Identify which
  decisions belong to the application, where an author must repeat a
  choice and which files must change together. Include conventions hidden
  by generation. Trace what Rails and Solid supply behind each call.
  Cite the paired code and record what we removed, moved into Grail or
  kept in Campfire and why.

- [x] Delete redundant code, move reusable work into Grail and verify the
  simpler workflow in Campfire and a second application. For code that stays,
  show the concrete policy, safety guarantee or other benefit it buys.
  Re-read changed workflows side by side and rerun their behavioral checks.

### Make the web application navigable

**Can a developer change password recovery without learning room routing,
message rendering, uploads or WebSockets?**

- [x] Isolate the [bot API](../examples/campfire/web/controllers/bots/)
  and [profiles and avatars](../examples/campfire/web/controllers/users/).
  Run their tests independently. Keep route composition in `web/routes.go`
  and share browser filters, layouts and links without importing sibling controllers.
- [x] Mirror the profile namespace under `web/views`. Verify embedded and
  reloaded views, inherited filters and underscore-prefixed partials.
- [x] Move [channels](../examples/campfire/web/channels/) out of the router
  package. Check handler placement and test reconnects independently.
- [x] Isolate [authentication](../examples/campfire/web/controllers/authentication/).
  Test password recovery with mail enabled and disabled without mounting chat.
- [x] Group [account administration](../examples/campfire/web/controllers/account/)
  and its views. Test invitation rotation independently and keep the public
  logo and stylesheet reads outside browser form protection.
- [x] Mount [personal pages](../examples/campfire/web/controllers/users/routes.go)
  in both the application and the isolated tests. Share the browser view
  source and verify the sidebar fragment and device page independently.
- [x] Separate [rooms](../examples/campfire/web/controllers/rooms/),
  [messages](../examples/campfire/web/controllers/messages/) and search.
  Retire the root `PageController`. Keep route precedence in the application
  and share message rendering with workers.
- [x] Check controller placement, SQL in nested packages and unsaved editor
  buffers. Apply the same convention to [Stockroom](../examples/store/web/controllers/).
- [x] Generate the same layout and [extend a fresh shop](research/campfire.md#generated-shops). Exercise authentication,
  inherited filters, SQL and view boundaries, channel placement and partials.
  Compare the files and concepts needed to add an action,
  find its view, move a route and run just its tests.

### Design Grail on its own merits

**Is this the best way to build this application in Go?**

- [x] [Read the finished Go application again](research/campfire.md), starting with its
  code alone. Include workflows that matched Rails exactly. For each
  feature, sketch the application code you would want to write before
  deciding what Grail would need to change.

  1. What could disappear entirely? Count decisions, declarations, files,
     concepts and steps that must happen in a particular order.
  2. What does Grail already know? Identify repeated facts it can derive
     safely and choices the application must still make explicitly.
  3. What would an ideal Go API look like for the simple case and the
     demanding one? Trace both from the call site to the durable effect.
  4. Which mistakes could types, generation, static checks or startup
     validation make impossible?
  5. What is difficult to change? Make a realistic follow-up edit and
     count the places that must change together.
  6. Which problems recur in Stockroom, SQLite inventory and fresh
     generated apps? What could those authors delete too?
  7. Where could Grail do substantially better than Rails? Challenge
     conventions inherited from Ruby even when Rails offers no alternative.

- [x] Revisit [controller generation](../DECISIONS.md#d126-keep-typed-controller-bindings-and-explicit-path-filters)
  after the namespace split. [Compare typed selection](research/builds.md#typed-action-selection-after-the-controller-split)
  in Campfire and a nested shop, including stale output and invalid bindings.
- [x] [Test whether a reader can trace a URL](research/campfire.md#reading-the-route-map) to its action, parent parameters,
  middleware and precedence from [the route map](../examples/campfire/web/routes.go).
  Try a room attachment, a public avatar and a bot write. Count lookups
  outside the map and compare the handwritten and generated alternatives.
- [x] [Trial optional generation of typed path helpers](research/campfire.md#generating-links-without-registering-handlers) separately from
  controller wiring. Derive links for handlers, templates and workers
  from one route declaration. Compare [today’s helpers](research/campfire.md#worker-links-and-route-declarations)
  with nested room messages, emailed tokens and a generated shop. Move a
  parent, rename a wildcard and test escaping and stale output. Count the
  declarations, overrides and regeneration steps. Workers must build links
  without starting the router. [Removing a route](../DECISIONS.md#d125-keep-route-exposure-in-executable-application-code)
  must take effect immediately even with stale generated files.
- [x] Require concrete before-and-after application code, verification in
  a second app and [all eight design measures](../DESIGN.md#evaluating-a-change)
  for each proposed framework improvement. Drop proposals without a
  demonstrated improvement for callers. Recheck affected workflows against
  Rails Campfire and the [completion standard](#completion-standard).

### Fresh independent review

**Can someone else understand, extend and maintain the application comfortably?**

- [x] Have a fresh reviewer [make a realistic feature change](research/campfire.md#independent-feature-change) in the finished
  application and repeat the comparison independently. Ask them
  to flag any step they would have to repeat in another Grail app. For each
  step kept in Campfire, show which choice a second app would make
  differently. Resolve their findings before the final audit of parity,
  usability and verification.

## After Campfire

- [ ] Evaluate a repository-wide CRAP ceiling of 20 with no exemptions.
  Start with the [measured cases](research/complexity.md) in the CLI
  and record generator. Review whether each change makes the behavior
  easier to follow. [Repeat the comparison](../CORRECTNESS.md#evaluating-a-lower-crap-ceiling)
  at 15 on the same profile. Keep 30 enforced until the review supports
  a tighter gate.

## Final phase · Grail Guides

Build [examples/guides](../examples/guides) for `go-grail.dev` with public Grail APIs.
Do not deploy, change DNS or release without explicit authorization.

- [ ] Compare the live Rails Guides and `../rails/guides` from Markdown,
  navigation and layouts through generation, styling and publication.
  Trace each workflow into Rails and the relevant Solid implementations.
- [ ] Serve the home page, guide index, getting started, topics, API and
  examples on one origin. Keep stable links unversioned. Add blog,
  releases, `/v0.1/guides/<topic>` and `/edge/guides/<topic>` only for real
  content. Check search, heading links, metadata, sitemap, code copying,
  syntax highlighting, keyboard access, dark mode and responsive layouts.
  Compare static output with rendering and caching in Grail. Test development
  reload, embedded assets, layouts, partials and deployment.
- [ ] Build a shop incrementally. Map the [public packages](research/guides.md) and [capability
  map](parity.md) to task guides through production operation. The site
  teaches workflows, pkg.go.dev owns API details and the root README points
  newcomers to the site. Consolidate overlapping guides. Keep decisions,
  experiments and measurements in the repository. Identify app policy,
  supported patterns, experiments and shipped APIs explicitly.
- [ ] For each example, ask how Rails teaches and implements it. Count
  prerequisites, code, decisions, declarations, files and concepts. What
  can Grail derive or prevent? Try the next change. Which problems recur?
  Sketch the ideal Go caller. Improve it until the explanation can shrink.
  Show before and after, a second app and all eight design measures.
- [ ] Fail CI for broken links, anchors, navigation, search, snippets,
  templates and tutorial commands. Run guides in fresh external apps on
  both engines and through browsers. Prove the checks catch faults.
  Compare the reading experience with Rails Guides. Follow the milestone
  gates in the [completion standard](#completion-standard).
- [ ] Reconsider the design on Grail’s own merits. Have fresh independent
  reviewers build, test, extend and operate apps from the site and API
  reference alone. Resolve every missing prerequisite, source lookup,
  compile error and avoidable workaround, then repeat. Audit coverage,
  usability, framework improvements and deployment evidence before sign-off.
