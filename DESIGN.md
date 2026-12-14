# Grail design principles

Grail aims to make any Rails application straightforward to port to Go.
A developer reading the port should be able to follow a request from its
route to its durable effects using ordinary Go tools.

## Governing principles

### Purpose

1. **Rails defines the breadth. Ecto informs the design. Go determines the expression.**
   Give every meaningful Rails and Solid behavior a natural home. Use Ecto
   and Ecto SQL to challenge persistence and data transformation choices.
   A familiar method name matters less than preserving what the application
   can do.
2. **Real applications are the acceptance test.** Start with the simplest
   case in [Stockroom](examples/store/README.md). Test demanding workflows
   in [Campfire](examples/campfire/README.md) and embedded deployments in
   [SQLite inventory](examples/sqlite/README.md). Use upstream scenarios to
   exercise capabilities these applications never touch.

### Architecture

3. **Make the simple case dead simple.** Start with the code a developer
   wants to write. Let them add control as requirements grow. A simple
   save should compose with a transaction, a lock and a job without
   switching persistence frameworks.
4. **Every new abstraction should earn its existence by eliminating more
   complexity than it introduces, measured across both the framework and
   its applications.** Count work moved into a generator and safety checks
   repeated by callers. Show which concepts and failure modes disappear.
5. **Aggressively pursue subtraction.** Name what a change lets us delete.
   Retire obsolete wrappers, competing APIs and settled prototypes. Preserve
   their useful behavioral tests. A shorter implementation that drops a
   required capability fails this test.
6. **Preserve native capabilities.** PostgreSQL and SQLite are first-class
   databases. Share contracts where their guarantees agree. Expose native
   types, locking, SQL and driver handles where they differ.
7. **Make consequential behavior explicit.** Keep dependencies, permissions,
   database work, transaction ownership and failure paths visible to the
   caller. Prefer compile-time checks for incompatible rows and values.
   Enforce invariants shared by concurrent writers in the database where possible.

### Correctness

8. **Correctness requires evidence.** State what must hold on success,
   failure, retry and interruption. Use independent models, real engines,
   deterministic schedules and fault injection. Show that a broken
   implementation fails the check. Record the limits of the evidence.
9. **Verify continuously against primary sources.** Read upstream code,
   tests and application usage. Compare observable outcomes against pinned
   references. When Rails, Ecto and the native engines disagree, specify
   Grail's contract, document why and verify it independently.

### Economics

10. **Measure the entire cost of an abstraction.** Compare the same
    application workload before and after. Include the edit-to-test cycle
    and the work performed on behalf of callers. Use the eight measures below.

## Architectural conventions

These are current applications of the principles. Revisit a convention
when a real application demonstrates a simpler way to preserve the behavior.

### Resources and controllers

**Group routes by the capability they expose. Group handlers by the request preparation they share.** A controller is a family of endpoints with similar inputs, authentication, lookups or response handling. It can be a few functions in one file or methods on a Go type. A resource can draw handlers from several controllers, and a controller can serve several resources.

Grail owns the [HTTP conventions](web/README.md#resource-routes). The application chooses the actions, prepares typed inputs and decides how to respond. A singular resource can express an operation like regenerating the account join code with `POST /account/join_code`. It needs only a create handler. The seven-action [Store controller](examples/store/web/products.go) is one useful arrangement for a product form.

In [Campfire](examples/campfire/web/messages.go), listing and posting messages share a signed-in user and a room ID. Editing a message and downloading its [attachment](examples/campfire/web/files.go) also need a message ID. The application composes those two request shapes. Parsing an ID establishes which row the caller requested. The [domain write](examples/campfire/chat/message.go) checks membership and permissions inside the transaction.

Keep request preparation in the application until independent callers repeat the same work with the same failure behavior. Before extracting a helper into Grail, show how each caller handles a missing record, a forbidden operation and invalid input. If the responses differ, share only the part that behaves alike.

### Inputs and validation

The operation owns the permitted fields and validation rules. The controller
selects the request shape. The view owns labels, markup and redisplay.
Registration, profile editing and password reset can each accept different
inputs for the same user. A trusted caller can invoke the operation directly.

In [Stockroom](examples/store/web/products.go), a malformed inventory count
stays visible on the form and returns HTTP 422 without a write. The
[product operation](examples/store/inventory/product.go) validates the name
for both browser and Go callers. A stale version returns a conflict. A
database outage follows a separate error path. [Paired edits](examples/store/product_input_test.go)
check the resulting records and notification jobs.

### Persistence and transactions

Keep one persistence framework. Write migrations in SQL and generate
typed records and table handles from the schema. Keep generated code
inspectable. Use typed predicates for reusable conditions and ordinary Go
functions for queries that also change ordering, pagination or preloading.

Pass context and the database or transaction handle separately. Compose
dependent operations in a Go transaction closure. Put ownership checks
in the write or hold the locks that make an earlier check valid. For
[restock notifications](examples/store/inventory/restock.go), using the
same PostgreSQL transaction makes the stock and pending jobs commit
together. Enqueueing after commit has a different failure window.

## Evaluating a change

Show the simple case and a demanding case side by side. Record the
comparison with the change or its design note.

| Measure | What to compare |
|---|---|
| Application lines | Handwritten code for the same behavior, including glue and configuration |
| Framework lines | Production code added and removed, with tests counted separately |
| Public concepts | What a developer must learn for the simple case and what remains optional |
| Generated code | Lines and bytes per application, including scaffolds |
| Compile time and artifact size | Comparable application rebuilds and archive or binary bytes under the same toolchain and flags |
| Runtime allocations | Allocations and bytes per operation on representative success and failure paths |
| Database statements | Statements per operation, including retries, transaction boundaries and implicit queries |
| Correctness | Properties established, how they were checked, and which guarantees remain unproven |

Mark unmeasured costs explicitly. Explain tradeoffs and intentional
behavior differences. Keep a new abstraction only when the combined
result is simpler and the evidence explains why.

## Where to record the work

| Document | Question it answers |
|---|---|
| [Design](DESIGN.md) | Which principles and conventions guide the framework? |
| [Roadmap](docs/roadmap.md) | What should we work on next, and how will we know it is done? |
| [Decision log](DECISIONS.md) | Which consequential choices are open or settled, and why? |
| [Correctness](CORRECTNESS.md) | How do we establish, reproduce and maintain evidence? |
| [Coverage](COVERAGE.md) | Which behaviors have we demonstrated and which gaps remain? |
| [Record specification](docs/record.md) | What can callers rely on when composing persistence operations? |

[Persistence research](PERSISTENCE.md) records experiments behind the
decisions. The original December research proposal is preserved in
`git show c605826:DESIGN.md`.
