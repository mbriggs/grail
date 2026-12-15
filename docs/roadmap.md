# Grail roadmap

**Deliver complete workflows that applications can use outside this
repository.** Start with a shop where a developer can read the URL tree
in one file and understand access rules from the controllers.
The [parity audit](parity.md) explains the order. [Design](../DESIGN.md)
governs scope and [decisions](../DECISIONS.md) record the contracts.
A checked item moves to the [coverage ledger](../COVERAGE.md) with its
regression and limits. Earlier trials remain in the [view study](view-study.md),
[record study](record.md) and [formal investigation](formal.md).

## Now · Application routes, controller filters and authentication

- [ ] **Authentication by default.** Apply [D55](../DECISIONS.md#d55-what-should-installing-authentication-do-to-existing-routes)
  to [existing shops](../COVERAGE.md#editable-session-handlers) on both
  engines. Demonstrate the access change on installation, then opt out
  catalog reads in the controller. Verify private orders, a newly added
  action, independent webhooks, login, safe return, logout and password
  recovery in Chromium. Keep CSRF and rate limits on public actions.
- [ ] **Application cutover.** Compare Stockroom products and Campfire
  messages with the existing handlers. Trace room access, ownership,
  conditional reads, Turbo responses and cache publication through
  rendering. Keep membership checks at the write boundary. Remove
  superseded registration and guards where the public path covers them.

## Verification work alongside each workflow

- [ ] **Evidence of execution.** Tie optional skips to explicit test
  dependencies. Check that live reference and browser suites actually ran.
  Cover finite histories, formal replays, the harness itself and generated
  shops in the required set. Report stale coverage entries separately
  from intermittent coverage. Check examples for new private imports.
- [ ] **Database isolation.** Reproduce cross-test leaks from sequence
  resets, catalog changes and planner statistics on reused PostgreSQL
  databases. Check capacity under concurrent suites. Replace fragile
  wall-clock assumptions with barriers and bounded waits.
- [ ] **Release checks.** Compile test binaries on Windows and check
  32-bit builds. Exercise host-specific code and the current Go patch
  alongside the minimum. Measure the cost and signal of earlier live
  comparisons, targeted static checks and benchmark smoke runs.
- [ ] **Input boundaries.** Fuzz local redirects and form controls with
  real submission invariants. Follow MIME through encoded mail and
  ingestion, signed references through visibility checks, and SQL escaping
  through native execution. Keep a reproducible negative control for each
  new verification technique.

## Before release · Operate a port

- [ ] **Production failures.** Compare PostgreSQL worker recovery and admin
  actions with Solid Queue under process loss and sustained contention.
  Test Solid Cable batching, shutdown and lagging readers against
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
