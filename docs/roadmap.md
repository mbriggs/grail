# Grail roadmap

**Deliver complete workflows that applications can use outside this
repository.** Use the [generated shop](../COVERAGE.md#editable-session-handlers) and
[Campfire](view-study.md#campfire-message-dispatch) to test the public APIs.
The [parity audit](parity.md) explains the order. [Design](../DESIGN.md)
governs scope and [decisions](../DECISIONS.md) record the contracts.
A checked item moves to the [coverage ledger](../COVERAGE.md) with its
regression and limits. Earlier trials remain in the [view study](view-study.md),
[record study](record.md) and [formal investigation](formal.md).

## Now · Attach an upload from a browser

- [ ] **Direct product photos.** Exercise Rails' Active Storage
  `DirectUpload` client with SHA-256 against the [SQLite shop](../examples/sqlite/README.md#shared-product-photos).
  Follow the metadata POST, signed PUT and separate product edit through
  Chromium. Compare Rails' direct upload and disk controller tests. Check
  length, type and checksum before publication. A download link cannot
  authorize a write. Bind attachment to the authorized edit and test
  expiry, replay, concurrent retries, stale edits and cleanup of abandoned
  uploads. Keep provider credentials and backend choice with the app (D20).

## Next · Edit a collection in one submission

- [ ] **Related records.** Bring the [nested write histories](../COVERAGE.md#nested-writes)
  to a real parent and child form. Compare Action View indexed fields and
  Active Record nested attributes. Exercise adding, changing, omitting and
  explicitly removing children. Reject duplicate and foreign IDs, preserve
  rejected input at the right row, and prove rollback includes jobs.
  Test the browser payload against the public binder before adding helpers.

## Before release · Operate a port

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
