# Rails application parity audit

Snapshot at `850c6af`, Go 1.27.3 on darwin/arm64. The unit of comparison
is a behavior an application can keep when ported. A green test for an
internal package proves a mechanism. A generated app must also be able
to use it, observe failures and recover. There is no meaningful percentage
that weights a working lease protocol against a missing mailer.

**The main gap is delivery to application developers.** A new shop can
save a typed record, detect a stale edit and enqueue a PostgreSQL job. It
cannot use the same controller, view, MIME and error handling paths as
Stockroom. A second gap is composition. Testing an upload, a signed
reference and a broadcast separately does not prove a former member
cannot see an attachment on replay.

## What was compared

The sibling checkouts were clean. Rails `72fd525d9c01`, Solid Queue
`b9c646a8486e` and Solid Cache `da70ef4f8f9c` match [reference CI](../.github/workflows/reference.yml).
Solid Cable `bba76c2f4377`, Ecto `fdf5a7cc3aa7` and Ecto SQL `e131b2c3de02`
inform the source comparison. They are not live oracles in that job.
Campfire `8a58768a38d3` supplies [application scenarios](../examples/campfire/TESTS.md).
A recorded trace only compares the fields it records. Running the Go
suite does not rerun the upstream Campfire suite. See the separate
[formal study](formal.md) for the bounds of the concurrency models.

To repeat the production import check, run from the root:

```sh
go list -f '{{range .Imports}}{{$.ImportPath}} {{.}}{{"\\n"}}{{end}}' ./examples/... | grep ' grail/internal/' | sort
```

| Direct application dependency | Why a separate module cannot copy the example yet |
| --- | --- |
| `dispatch`, `view` | Both web packages bind typed pages and stage responses. The [scaffold](../cmd/grail/scaffold/views.tmpl) still creates a screen switch and a shared page struct. |
| `errtree` | Campfire domain and web code and Stockroom web code guard expected failures against a second rollback error. Plain errors.Is accepts either branch. |
| `outbound` | Both main packages read captured text. Their domain packages also rely on recipient validation or MIME composition. |
| `mailbox` | Stockroom's [unsubscribe handler](../examples/store/inventory/inbound.go) uses an internal rejection sentinel. Its relay runs in tests. |

SQLite inventory has no direct production import of these packages.
Its [worker](../examples/sqlite/queue_test.go) runs in tests. Likewise
`richbody` powers public Parse but its signed document is a trial.
`jobrun` belongs behind the worker API. Moving all eight packages to
the root would expose implementation details and leave the application
design unfinished. Check direct imports in shipped examples separately
from dependencies of Grail itself.

## Request to response

| Upstream behavior | Grail evidence | Remaining port work |
| --- | --- | --- |
| Action Dispatch routes and controller preparation | [Resources](../web/routes.go) handle nested and singular paths. [Room guards](../examples/campfire/web/routes.go) and [preparation tests](../COVERAGE.md#routing-and-request-preparation) exercise redirects, halting and method selection. | A generated handler still owns HTTP execution. Compare overlapping room routes and Allow headers when consolidating the two resource entry points. Preserve direct streams and range responses. |
| Action Controller implicit render, redirect, conditional GET and flash | [Stockroom](../examples/store/web/products.go) and [Campfire](../examples/campfire/web/messages.go) exercise staged and direct calls. [Header tests](../internal/dispatch/response_test.go) cover cookies, validators and bodyless statuses. | Ship a single buffered path for ordinary responses. A failed layout must not publish a redirect, cookie or partial body. An error response must retain middleware defaults. |
| Action View resolver, capture, partials, helpers and cache digest | Rails' `template/resolver.rb` separates locale, format, variant and handler. [Typed entries](view-study.md#fresh-scaffold-helper-trial) use explicit paths. [Reload tests](view-study.md#named-content) exercise one snapshot per render. | D48 selects format and handler separately. The trial does not establish locale or variant lookup, IDE rename support or an external extension contract. Measure the complete form and layout path before replacing the scaffold. |
| Strong parameters, Active Model errors and form helpers | [Permit](../params/params.go) and [Bind](../web/form.go) share fields. [Multipart controls](../COVERAGE.md#multipart-controls) and [radio groups](../COVERAGE.md#radio-groups) exercise real browsers. | Binding text and integers does not supply a reusable collection editor, file lifecycle or every control. Never let hidden checkbox defaults weaken ordinary scalar rejection. Keep passwords out of redisplay. |
| Rails authentication generator, sessions and request protection | [Edited handlers](../COVERAGE.md#editable-session-handlers) were hand supplied. [Campfire reset](../examples/campfire/password_reset_test.go) tests throttling and session rotation. | No authentication branch in [generate](../cmd/grail/generate.go). Prove generated login, return path, email, reset and revocation together, on both engines. |

Stockroom's typed scaffold overlay used 149 application lines against
162 for an extended standard template and 185 for a hybrid. It kept
ordinary HTTP handlers. [Campfire's room conversion](view-study.md#room-and-editor-sections)
increased Go code. Neither result establishes the cost of a complete
public dispatch and view stack. Keep the public controller decision
independent of the renderer's measured value.

## Durable data and input

* **Queries and associations.** [The record inventory](record.md#what-belongs-where)
  maps Rails query entry points to typed primitives, compositions and
  native SQL. Rails' preloader groups compatible branches. Grail verifies
  [inverse identity and query counts](../ACTIVE_RECORD.md#behavior-and-evidence)
  and [filtered pages](../record/association_join_rails_test.go). Mixed
  targets and [three-hop reads](../record/through_test.go) have explicit
  solutions. Neither proves generated cross-package traversal. A filtered
  parent page and the children subsequently loaded are distinct contracts.
* **Writes.** [Nested histories](../record/nested_history_test.go),
  [dependent destruction](../record/dependent_test.go) and [counter histories](../record/counter_history_test.go)
  show how explicit transactions can replace selected autosave, destruction
  and counter callbacks. Callers still own ordering and coverage of all
  writers, including bulk and native statements. Compare aborts, stale
  deletes, inverse changes and after-commit effects before extracting more
  lifecycle machinery.
* **Attribution.** Rails' uniqueness validator can race a concurrent write.
  Ecto SQL's PostgreSQL adapter extracts constraint names and Ecto Repo
  matches declared constraints. D53 demands stronger evidence before
  automatic attribution. [PostgreSQL rewrites](../PERSISTENCE.md#constraint-attribution-costs)
  and [SQLite audit triggers](../examples/sqlite/constraint_test.go)
  defeat matching by diagnostics alone. Keep native failures on ambiguous
  writes. No new changeset or SQL catalog query per save is justified.
* **Schema and operations.** [SQL migrations](../MIGRATIONS.md#verification-map)
  and pinned projections support rolling schema changes. [Multiple databases](../record/multidb_test.go)
  have independent commits. [Encrypted cutover](../record/encrypted_cutover_test.go)
  checks an offline migration. These do not supply automatic replica
  routing, distributed commit or transparent online re-encryption.
* **Scaling.** The [100-table comparison](record.md#package-boundary-trial)
  reduced first build from 30.70 to 10.93 seconds, one domain edit from
  30.46 to 4.43 seconds and peak memory from 14.84 to 9.31 GB. Total
  archives grew. All associations stayed within groups. Splitting connected
  Campfire models slowed the first build and saved only 1.06 seconds on
  the domain edit. Test connected schemas before recommending a split.

## Work outside the request

| Reference | What a port can rely on | What remains |
| --- | --- | --- |
| Active Job and Solid Queue | [PostgreSQL jobs](../job/README.md) have durable claims, retries, concurrency limits, continuations, batches and scheduling. [Recovery](../COVERAGE.md#job-savepoint-failures) includes lost replies. | SQLite has a tested internal lease worker. Typed callers cannot configure retry policy yet. Claiming one job differs from Solid Queue's batched claim. Compare eligibility order and writer hold time under backlog. |
| Solid Cache | [FetchMulti and failure policy](../cache/README.md#when-the-database-is-unavailable) distinguish missing values, read failure and uncertain publication. Solid Cache rescues selected transient database exceptions. | Keep the application fallback explicit. Measure outage behavior under simultaneous misses. Sampled pruning can miss exact targets. A failed counter operation cannot silently become zero. |
| Solid Cable and Action Cable | [Retained replay](../cable/shared_test.go) covers two engines. [Campfire](../examples/campfire/web/cable.go) authenticates each socket, registers disconnects and rechecks sessions. | A retained cursor does not guarantee browser catch-up. Compare upstream batched writes, trim races and reconnect under membership change. D54 must simplify the application without sharing mutable room state. |
| Action Mailer | [Capture](../mailer/capture.go) stores one plain message per PostgreSQL job. [Stockroom](../examples/store/inventory/mailer.go) composes rich MIME privately. | D50 needs public composition, preview and delivery of the same message. A provider can accept a send before acknowledgement is lost. Stable IDs help deduplication but cannot guarantee exactly-once delivery. |
| Action Mailbox | Rails stores source via Active Storage and schedules after commit. [The relay trial](../internal/mailbox/inbound.go) commits source and job together. | D51 needs installation, first-match routing, MIME access, failure inspection and retry after exhaustion. A parked job with a pending receipt and a failed receipt with no job need different recovery paths. |
| Active Storage | [Campfire files](../COVERAGE.md#attachment-downloads) cover authorization, rollback, byte ranges and deletion. [Storage](../storage/file.go) exposes filenames, image decoding and thumbnails. | Rails permits several attachments to one blob. Prove last-reference purge, checksums, direct-upload cleanup, variants, signed access and service failure beyond Campfire's database rows. |
| Action Text | [Parse](../richtext/content.go) returns sanitized display and plain text. The [document trial](../examples/campfire/PORT.md#signed-document-trial) keeps verified references separate from visibility. | Exercise D49 in real compose, edit, indexing, replay and notification flows. Rails attachment attributes are not authorization. Test stale, missing and revoked targets across rooms. |

## Supporting application behavior

[signed](../signed/README.md), [calendar](../calendar/README.md) and
[report](../report/README.md) cover selected Active Support wire formats,
time arithmetic and error delivery. A port still needs answers for
translated validation messages, localized dates and numbers, filtering
secrets from instrumentation and request-scoped state across job boundaries.
The [Campfire source map](../examples/campfire/PORT.md#source-map)
also exposes asset invalidation, browser behavior and JavaScript dependencies.
Compare a real asset upgrade and an older open tab before adopting asset
helpers. Leave bundler and provider selection to applications.

[Railties equivalents](../cmd/grail/new.go) still use a checkout-local
module replacement. [Fresh shop tests](../cmd/grail/new_test.go) cover
edited files and both database engines. They do not demonstrate installing
a released module or authoring request tests without Grail's internal
database utilities. These are separate release checks.

## Review findings checked against the implementation

The audit ran `bin/verify full`, the [external setup](../COVERAGE.md#work-remaining)
with Chromium and `GRAIL_VERIFY_ALL_EXTERNAL=1`, and `golangci-lint run ./...`.
All passed. The external run rejected skips. A separate
`GRAIL_FUZZTIME=1s bin/verify fuzz` smoke run exercised each discovered
target. That short run establishes discovery and execution only. Build
and template measurements above are from the linked experiments.

| Claim | Result and consequence |
| --- | --- |
| Response staging contradicts middleware | Reproduced on both 200 and 304. [Dispatch](../internal/dispatch/dispatch.go) now clones initial headers, freezes on first write and publishes only on success. This also preserves Del and repeated cookies without maintaining a header allowlist. |
| Return path loses an encoded backslash in search data | Reproduced and [fixed](../internal/dispatch/redirect_test.go). Keep path checks separate from query and fragment. Literal backslashes and control characters remain invalid. |
| Relay rejects a trusted HTTPS proxy and mail permits invalid UTF-8 bodies | Both reproduced and [fixed](../COVERAGE.md#mail-boundaries). The public mail interfaces still need the same tests. |
| Fragment keys are portable after encoding the template digest | Incomplete. [Campfire](../examples/campfire/web/message_view.go) also passes a binary digest. The current memory store accepts both. A stable cross-process namespace must distinguish [same-named Go types](../internal/view/fragment_test.go), deployments and helper changes. No persistent fragment store ships. |
| Earliest due time can replace the oldest eligible ID | Different ordering. If job 1 was scheduled for noon and job 2 was immediately due, both are eligible at 13:00. With no intervening poll, ID order picks 1 and due order picks 2. Measure the [fallback query](../internal/sqlitejob/queue.go) before trading away that behavior. |
| Two unwrap helpers are interchangeable | [Single](../internal/errtree/single.go) checks the whole chain. [Attempt](../internal/jobrun/attempt.go) must stop at the first matching wrapper, even when it contains multiple causes. Sharing traversal requires preserving both stopping rules. |
| Empty Accept behavior needs documenting | The [public guide](../web/README.md#response-formats) already distinguishes absent and empty fields. Keep this explicit contract in negotiation and route tests. |
| A green internal test means a workflow ships | The [CLI field switch](../cmd/grail/scaffold.go) still accepts only string, text and integer. A checkbox in Campfire or a passing form helper trial does not let a new shop scaffold a boolean. |
