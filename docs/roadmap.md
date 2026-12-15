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

- [ ] **One application route tree.** Follow [D56](../DECISIONS.md#d56-how-should-routes-and-controller-filters-compose)
  in a new shop and an edited scaffold. Move registration out of controller
  methods into `web/routes.go`. Show nested resources, selected actions,
  a custom endpoint and a plain handler together. Preserve path parameters,
  URL helpers, HEAD, 404 and 405 with Allow. Check that a helper never
  becomes an endpoint and generation preserves developer edits.
- [ ] **Inherited filters.** Exercise a typed page, an explicit response
  and an aliased action through the same request-scoped chain. Compare
  Rails traces for only, except, skips, halts at each position, after
  ordering and nested around cleanup. Fail startup on invalid selectors.
  Prove a child declaration cannot shadow a parent check. Inject lookup,
  action and render failures and panics. Check isolation under concurrent
  requests and zero publication of failed responses.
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

## Before 1.0 · Reduce persistence build costs

- [ ] **Large applications.** Run the fixed Campfire and 100-table workloads
  before expanding generated APIs. Keep [typed queries](record.md#pointer-tag-baseline)
  unless an alternative preserves their negative compile tests and meaningfully
  improves the full workload. Measure read-only projections and tracked writes
  separately. Revisit the row representation only with new evidence.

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
