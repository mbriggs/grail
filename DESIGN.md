# Grail design principles

Grail aims to make any Rails application straightforward to port to Go.
A developer reading the port should be able to follow a request from its
route to its durable effects using ordinary Go tools.

## Governing principles

### Purpose

1. **Rails defines the breadth. Ecto informs the design. Go determines the expression.**
   Preserve Rails and Solid application behavior. Use Ecto and Ecto SQL to challenge
   persistence and transformation choices. Express the result in idiomatic Go.
2. **Real applications are the acceptance test.** Use [Stockroom](examples/store/README.md)
   for the simple case, [Campfire](examples/campfire/README.md) for demanding workflows,
   [SQLite inventory](examples/sqlite/README.md) for embedded deployments and upstream
   scenarios for capabilities these applications never touch.

### Architecture

3. **Make the simple case dead simple.** A simple save should compose with a
   transaction, a lock and a job without switching persistence frameworks.
4. **Every new abstraction should earn its existence by eliminating more
   complexity than it introduces, measured across both the framework and
   its applications.** Count generator work and safety checks repeated by callers.
5. **Aggressively pursue subtraction.** Name what we can delete. Retire obsolete
   wrappers, competing APIs and settled prototypes. Keep their useful tests.
   A shorter implementation that drops required behavior fails this test.
6. **Preserve native capabilities.** Treat PostgreSQL and SQLite as first-class
   engines for shared operations. Expose native types, locking, SQL and handles.
7. **Make consequential behavior explicit.** Show dependencies, permissions,
   database work, transaction ownership and failure paths. Check row and value
   types at compile time. Enforce concurrent invariants in the database where possible.

### Correctness

8. **Correctness requires evidence.** Cover success, failure, retry and interruption
   with independent models, real engines, deterministic schedules and fault injection.
   Show that a broken implementation fails the check. State the limits of the evidence.
9. **Verify continuously against primary sources.** Read upstream code, tests
   and application usage. Compare outcomes against pinned references. Where Rails,
   Ecto and the engines disagree, explain and independently verify Grail's contract.

### Economics

10. **Measure the entire cost of an abstraction.** Compare the same workload before
    and after, including edit-to-test time and work performed on behalf of callers.
11. **Design for [evolution from the scaffold](docs/evolution.md).** Generate
    Go an experienced developer would keep. Make common changes local. Let
    applications customize one convention while retaining the others and their
    guarantees. Spend generated lines when they simplify subsequent edits.

## Architectural conventions

### Scope and non-goals

Preserve observable application behavior first. Choose the simplest working
home for it, starting with ordinary application code or a library. Extract a
Grail convention when it removes repeated decisions or prevents a demonstrated
failure. If no option preserves the behavior yet, [record the gap](docs/roadmap.md).
Matching Ruby method counts, providing parallel persistence modes and
implementing every provider or product integration are outside the goal.

Choose how to deliver each [framework capability](docs/archive/DECISIONS.md#d20-grail-owns-conventions-and-lifecycle).

- Put stable, reusable mechanics such as cookie protection in framework packages.
- Generate editable application code for opinionated workflows such as
  sign-in and password resets. The application owns it after generation.
- Integrate external infrastructure through existing libraries where practical.
  Keep provider choices and credentials in the application.

### System map

In [Stockroom](examples/store), `main.go` wires dependencies, `web/` calls
domain operations in `inventory/`, and `inventory/records.gen.go` reflects
the schema built from `db/migrate/`. [Campfire](examples/campfire) uses
separate packages for accounts, chat, imports and link previews.
Domain packages never import HTTP handlers.

| Packages | Responsibility and boundary | Database support today |
|---|---|---|
| `cmd/grail`, `migrate`, `migrate/pg`, `schema`, `schema/pg`, `schema/sqlite`, `recordgen` | CLI runs SQL migrations, inspects catalogs and generates application Go code | PostgreSQL and SQLite |
| `arel`, `record`, `record/pg`, `record/sqlite` | Compose SQL, share write policies and execute through the selected adapter | PostgreSQL and SQLite |
| `helper` | Links, attributes, numbers, text and dates for templates. Its methods hold no request state, so mail and jobs can use them | No database required |
| `model`, `params`, `web` | Field errors, permitted input and HTTP conventions. Domain operations can run without HTTP | No database required |
| `signed`, `report`, `richtext`, `storage`, `calendar` | Protect messages, report errors, sanitize markup, process images and calculate calendar durations | No database required |
| `job`, `job/admin`, `mailer`, `mailbox` | [Mailbox](mailbox/README.md) commits receipts with routing jobs. `job` parses recurring schedules and uses `calendar` to format queue latency. [Mailer](mailer/README.md) composes MIME and captures local deliveries | PostgreSQL and SQLite for queues, receipts and capture. Encoding needs no database |
| `cache`, `cache/memory`, `cache/rails` | Store entries independently of record persistence | Memory, PostgreSQL and SQLite |
| `web/browser` | Check UI compatibility and display client information | Self-reported user agents |
| `cable`, `cable/pg`, `actioncable` | Retain broadcasts and serve WebSocket clients over cable streams | PostgreSQL and SQLite for retained messages |
| `mcp` | Let AI agents read and change an application through the Model Context Protocol, for the users who allowed it | PostgreSQL and SQLite |
| `oauth` | Let other programs act for users with access tokens, and protect the API they call | PostgreSQL and SQLite |
| `turbo` | Render HTML changes in the write transaction and check access before each delivery | PostgreSQL and SQLite for retained messages |
| `mailer/deliveries`, `mailer/preview` | Capture mail inside a job transaction or display synthetic previews | PostgreSQL and SQLite for capture |
| `publichttp`, `webpush` | Check public destinations and send push notifications | No database required |
| `storage/media` | Inspect and transcode uploads with external media tools | No database required |
| `testdb`, `testdb/pg`, `web/webtest`, `web/browsertest`, `job/jobtest`, `actioncable/cabletest`, `oauth/oauthtest`, `mcp/mcptest` | Isolate application databases and exercise HTTP handlers, pages in a browser, queued jobs, channels, access tokens and agents | PostgreSQL and SQLite for database and job tests |

Shared operations must pass on both engines. Native types, locking and SQL
extensions vary. SQLite models use `record` and `record/sqlite`.
Keep pgx out of their dependency graph. Higher-level packages that
support both engines can still bring in both drivers.
Each example owns its module and provider dependencies. The root module
ships the CLI with the framework so generated apps can pin both to one
release. The workspace lets one run check every module together.

### Resources and controllers

Keep application routes in `web/routes.go`. The generator adds
[resource routes](web/README.md#resource-routes) to `web/resources.go`. Group routes by capability and handlers by
shared request preparation. [Controller filters](docs/archive/DECISIONS.md#d56-how-should-routes-and-controller-filters-compose)
own inherited preparation and action exceptions. Installing
[authentication](docs/archive/DECISIONS.md#d55-what-should-installing-authentication-do-to-existing-routes)
makes sign-in the controller default. Direct HTTP handlers keep their own
access rules.

Keep SQL out of controllers, filters, channels and HTTP handlers. Use
typed model operations or call a domain function. Put SQL text, driver
calls and membership-scoped queries in the domain. Controllers can pass
a transaction through several operations. Check access again inside
the write when it can change concurrently.

A controller can serve several resources. Regenerating a join code needs
only a create handler for `POST /account/join_code`. In [Campfire](examples/campfire/web/controllers/messages/messages_controller.go),
listing and posting share a signed-in user and room ID. Editing and
[downloading files](examples/campfire/web/controllers/messages/attachments_controller.go) add a message ID.
The [domain write](examples/campfire/chat/messages.go) checks membership
inside the transaction. Share preparation only where missing, forbidden
and invalid inputs have the same handling.

Keep `http.Handler` at the server and middleware boundary. Conventional
[controllers](docs/archive/DECISIONS.md#d30-return-typed-view-data-from-request-scoped-controllers)
embed shared request behavior and return typed data for implicit views.
A single record can stand alone. Group several view variables in a
purpose-specific struct. A view reads its input as
[`data`](docs/archive/DECISIONS.md#d36-reserve-data-for-the-current-view-input).
Loops preserve that value. A partial receives its own input. The
[request controller](docs/archive/DECISIONS.md#d38-expose-the-request-controller-as-view)
remains available as `view` throughout an HTTP render. Standalone renders
can supply an ordinary Go value such as the scaffolded
[ApplicationHelper](docs/archive/DECISIONS.md#d40-scaffold-applicationhelper-and-accept-ordinary-go-receivers).
[Conditions follow Go's boolean rules](docs/archive/DECISIONS.md#d37-require-boolean-conditions-in-views).
Put complex predicates in Go functions or methods.
Keep explicit responses and plain handlers available.

### Inputs and validation

The controller declares which fields the request may set. The operation
validates the resulting values and enforces authorization for every caller.
The view owns labels, markup and redisplay. In [Stockroom](examples/store/web/controllers/products_controller.go),
a malformed count stays visible with HTTP 422 and causes no write. The
[product operation](examples/store/inventory/product.go) validates names
even for trusted Go callers. [Paired edits](examples/store/product_input_test.go)
check the resulting records and notification jobs.

### Persistence and transactions

Write migrations in SQL. Generate inspectable typed records and table handles.
Use predicates for shared conditions and Go functions for ordering, paging or preloading.

Generate associations within a domain package. Keep cross-domain foreign
keys in SQL. Compose explicit package calls, batch lookups or typed joins.
A consuming package can own a SQL view for a shared read shape.
See [D100](docs/archive/DECISIONS.md#d100-where-do-generated-associations-stop).

Pass context and the execution handle separately. Compose operations in a transaction
closure. Check ownership in the write or lock the rows that establish it.
[Restocking](examples/store/inventory/restock.go) commits stock and pending jobs in
one PostgreSQL transaction. Enqueueing after commit leaves a failure window.

## Evaluating a change

Show the simple case and a demanding case side by side. Record the
comparison with the change or its design note. For a new convention, have
a fresh developer or agent build an app using only the README and public
package docs. Measure edit-to-test time and glue code. Turn each snag
into a regression or a guide fix. See the [cold start](docs/archive/COVERAGE-HISTORY.md#scaffold-onboarding).

| Measure | What to compare |
|---|---|
| Application lines | Handwritten code for the same behavior, including glue and configuration |
| Framework lines | Production code added and removed, with tests counted separately |
| Public concepts | What a developer must learn for the simple case and what remains optional |
| Application evolution | Files touched, wiring replaced, new concepts and guarantees callers must take over for the same edit |
| Generated code | Lines and bytes per application, including scaffolds |
| Compile time and artifact size | Comparable application rebuilds and archive or binary bytes under the same toolchain and flags |
| Runtime allocations | Allocations and bytes per operation on representative success and failure paths |
| Database statements | Statements per operation, including retries, transaction boundaries and implicit queries |
| Correctness | Properties established, how they were checked, and which guarantees remain unproven |

Reject a lost guarantee, an unexplained extra query per row or a new
abstraction with no demonstrated simplification. Mark unmeasured costs.
Keep each function within the [CRAP ceiling](CORRECTNESS.md#crap-ceiling).
Before expanding generated APIs,
[compare structural alternatives](docs/archive/record.md#package-boundary-trial)
against the [pointer tag baseline](docs/archive/record.md#pointer-tag-baseline).
Use [roughly 5% growth](docs/archive/DECISIONS.md#d23-use-build-costs-to-guide-review)
in archive size or repeatable edit-to-test time as a prompt to investigate.
Weigh the cost against simpler application code and stronger guarantees.

## Where to record the work

Choose one home for new material. Update that page when the behavior
changes and link to it from the other relevant documents.

- **Public instructions** start in the root quickstart. Teach application
  workflows in [Grail Guides](examples/guides). Keep package contracts and
  API details in Go documentation and the relevant package README.
  Show public imports, a runnable example, expected results and recovery.
  A reader should be able to finish without opening a study or test file.
- **Verification** belongs beside the implementation in executable tests.
  Declare required suites in `tools/testlog/contracts.txt`. Use `CORRECTNESS.md` for reusable verification techniques.
- **Research** goes in `docs/research/<topic>.md` when measurements,
  fault experiments or rejected designs need a longer explanation. Link
  the result from the existing study or decision. Preserve existing anchors
  when extracting guidance from historical documents.
- **Decisions and planning** stay short. Record consequential choices and
  tradeoffs in `DECISIONS.md`, delivery status and upstream references in
  `docs/parity.md`, and open acceptance work in `docs/roadmap.md`. Update
  the affected entries only. Avoid copying the same narrative between them.

| Document | Question it answers |
|---|---|
| [README](README.md) | How do I start an application? |
| [Design](DESIGN.md) | Which principles and conventions guide the framework? |
| [Parity audit](docs/parity.md) | Which application workflows ship and where do ports still rely on trials? |
| [Roadmap](docs/roadmap.md) | What should we work on next, and how will we know it is done? |
| [Decision log](DECISIONS.md) | Which consequential choices are open or settled, and why? |
| [Correctness](CORRECTNESS.md) | How do we establish, reproduce and maintain evidence? |
| [Coverage](VERIFICATION_MATRIX.md) | Which behaviors have we demonstrated and which gaps remain? |
| [Migrations](MIGRATIONS.md) | How do I change and inspect schemas? |
| [Arel](arel/README.md) | How do I compose queries? |
| [Records](record/README.md) | How do I work with generated models? |
| [Record specification](docs/record.md) | What can callers rely on when composing persistence operations? |
| [Archive](docs/archive/) | Which experiments informed the decisions? |
