# Grail — Rails conventions in Go

[Persistence design and experiments](PERSISTENCE.md) evaluates Rails application
portability, Ecto and Ecto SQL semantics, native database behavior and Go
composition. The [decision log](DECISIONS.md) separates proposals from
implemented guarantees.

## What counts as parity

Rails defines the range of application behavior Grail should support.
Study each feature in the Rails implementation, its tests and the relevant
Solid library. Use Ecto and Ecto SQL to challenge persistence choices.
Express the behavior in Go, preserving each database's native strengths.

Campfire is a test of the result. A well-written Rails application should
be as clear, concise and reliable in Grail, or better. Compare the actual
application code, including what callers have to know and what can go wrong.
Use Stockroom to check the simplest case and upstream examples to exercise
capabilities neither application uses.

For each slice, state the contract, check it independently, compare against
the reference implementation and record remaining gaps. Explain intentional
differences in behavior. A working application alone cannot establish parity.

## Governing principle

**Every new abstraction should earn its existence by eliminating more complexity than it introduces, measured across both the framework and its applications.**

Start with the simplest real application use. Add a demanding case that needs more control. Show which code, concepts and failure modes disappear in both. Name what we can delete, including obsolete wrappers, generated helpers and alternate ways to do the same thing. Moving work into a generator or asking each application to repeat a safety check still costs something.

Use the same workload before and after each slice. Record the evidence with the change or the relevant design note.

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

Mark missing measurements explicitly. Explain unchanged costs and tradeoffs. A shorter implementation that silently drops behavior fails the comparison. Prefer deleting a concept to adding a more convenient way to use it. Keep a new abstraction only when the combined result is simpler and the evidence explains why.

## Original research proposal, 12 December 2026

Grail should let a Rails developer build a new server-rendered application in Go using familiar decisions about where code lives, how records reach forms, and how to test a feature. A Go developer should be able to open that application, follow a request in an editor, and run it with standard Go tools. Running existing Ruby applications and loading gems are outside this proposal.

[Correctness in Grail](CORRECTNESS.md) describes how to specify invariants, test failure histories and run the verification suite.

## What Laravel actually shipped

Taylor Otwell announced the first [Laravel Rust beta](https://laravel.com/blog/introducing-laravel-for-rust) on December 1 and the first [Laravel Go beta](https://laravel.com/blog/introducing-laravel-for-go) on December 2, 2026. Both cover the life of a request and the work that follows it, including validation, persistence, queues, mail, and tests. Both ship guidance for coding agents. [Laravel PHP continues separately](https://laravel.com/blog/a-letter-to-the-laravel-community).

The most instructive differences are places where the teams accepted different guarantees for the same feature.

| Feature | Laravel Rust | Laravel Go |
| --- | --- | --- |
| Request handling | Axum and Tokio, asynchronous I/O | An http.Handler, standard middleware and goroutines |
| Loading a record from a URL | Typed handler argument | Explicit generic FromRoute call |
| Linking to a route | Macro references a handler | Named route and parameters |
| Query mistakes | Compiler checks typed columns and values | Builder checks names against struct fields when constructing the query |
| Associations | Explicit eager loading | Explicit eager loading |

The [Go starter's module file](https://github.com/laravel/go/blob/main/go.mod) depends on a [separate framework module](https://github.com/laravel/go-framework). Its [web route file](https://github.com/laravel/go/blob/main/routes/web.go) registers an ordinary function from the welcome package. This gives the application owner a small, editable example and lets the framework ship fixes through dependency upgrades.

Two process lessons have different sources. An [interview recap](https://msaied.com/articles/laravel-rust-why-taylor-otwell-built-it-7-key-questions-answered) describes Otwell exercising Laravel Rust with disposable applications built with agents. [Spatie's account](https://spatie.be/blog/weve-brought-our-packages-to-go) describes using existing source, tests, and documentation to port its own packages. These accounts suggest a method for Grail. They do not establish the exact workflow used internally for Laravel Go. Neither beta status nor launch benchmarks establish how a Rails workload would perform.

## The first application decides the API

The [hand-written Go store](examples/store/README.md) now exercises the Product request path described below. Its model owns validation and maps accepted input to generated assignments. The controller preserves raw form values for failed submissions. The [scaffold walkthrough](README.md#scaffold-a-web-app) reproduces this path in a new Go module. Stockroom also exercises nested subscriptions, row locking, transactional jobs and local mail delivery.

Use the store from [Getting Started with Rails](https://guides.rubyonrails.org/getting_started.html) as a reference. Build a small Rails store at a pinned Rails release and a hand-written Go store alongside it. Start with products. Add a required name rule by hand after scaffolding to see how easy the generated app is to change.

The [application generator tests](cmd/grail/new_test.go) exercise both database choices, including a custom stock rule and a second resource. For PostgreSQL, start with a dedicated development database URL. For SQLite, use `grail new --sqlite store` and omit the export.

```sh
grail new store
cd store
export DATABASE_URL=postgres:///store_development
bin/grail generate scaffold Product name:string inventory_count:integer
bin/grail db:prepare
go test ./...
bin/grail server
```

The test of the design is what happens after the generator exits. A developer adding a second resource should be able to predict the filenames, route helpers, input names, error display, and test setup. [Buffalo](https://github.com/gobuffalo/buffalo) already supplies Go scaffolding and MVC conventions. Use it as a baseline for the same exercise. Grail's distinctive promise should be the way Rails conventions work together, especially across model validation, forms and request tests.

### Trace one failed save

1. A single resource declaration in web/routes.go defines the [seven Rails actions and path helpers](https://guides.rubyonrails.org/routing.html#resource-routing-the-rails-default). GET /products/new must reach New even when Show accepts a path parameter.
2. The form in web/templates/products uses the product's persisted state to choose the URL and method. It submits product[name] and product[inventory_count]. An edit form uses a method override. Apply CSRF protection to browser writes.
3. The controller binds only declared input fields. Keep the raw input alongside parsed values so an invalid integer survives a failed submission. The model owns the required name rule so jobs and browser requests enforce it consistently.
4. On validation failure, render the same form with status 422, the submitted values, and field errors. Write no row. A database outage must follow a separate error path.
5. On success, persist once and redirect to the generated product path. The follow-up GET shows the saved product. A request test observes both the response and the row.

This one interaction exercises routing, naming, binding, validation, rendering, persistence and tests. It also exposes why a router and an ORM alone cannot deliver the experience.

## Resources and controllers

**Group routes by the capability they expose. Group handlers by the request preparation they share.** A controller is a family of endpoints with similar inputs, authentication, lookups or response handling. It can be a few functions in one file or methods on a Go type. A resource can draw handlers from several controllers, and a controller can serve several resources.

Grail owns the [HTTP conventions](web/README.md#resource-routes). The application chooses the actions, prepares typed inputs and decides how to respond. A singular resource can express an operation like regenerating the account join code with `POST /account/join_code`. It needs only a create handler. The seven-action [Store controller](examples/store/web/products.go) is one useful arrangement for a product form.

In [Campfire](examples/campfire/web/messages.go), listing and posting messages share a signed-in user and a room ID. Editing a message and downloading its [attachment](examples/campfire/web/files.go) also need a message ID. The application composes those two request shapes. Parsing an ID establishes which row the caller requested. The [domain write](examples/campfire/chat/message.go) checks membership and permissions inside the transaction.

Keep request preparation in the application until independent callers repeat the same work with the same failure behavior. Before extracting a helper into Grail, show how each caller handles a missing record, a forbidden operation and invalid input. If the responses differ, share only the part that behaves alike.

## Where the conventions live

| Rails feature | Proposed Go design | Check |
| --- | --- | --- |
| Railties and generators | A CLI creates an ordinary Go module. Keep shared behavior in a versioned library. Generate application-owned code and tests from the hand-written store. | A fresh module builds outside the framework checkout. Repeating a generator protects local edits. |
| Action Dispatch and Action Controller | Build on net/http. Register controller methods explicitly at startup. Derive paths and inbound routes from the same resource definition. | Standard middleware and httptest work. Renaming a path updates links and redirects. |
| Active Model and Active Record | Concrete structs, typed validation errors, PostgreSQL via pgx, and explicit transaction handles. Generate typed finders where repetition warrants it. | Missing rows, invalid records, and database failures are distinguishable. Loading a list with subscribers has a bounded query count. |
| Action View | Start with html/template, layouts, partials and a form helper that shares field naming with the binder. | Submitted values round-trip and user text is escaped. |
| Active Job and Action Mailer | Add typed jobs, a durable queue, a test adapter and captured deliveries when the store needs notifications. | Rolling back a restock produces no notification. Retrying a job exercises duplicate handling. |

Use ordinary Go imports. Stockroom’s main package wires inventory and HTTP together. The web package owns its handlers, templates and routes. The inventory package owns generated records, business rules and restock processing. When a group of HTTP interactions can own its rendering and routing independently, it can move into a subpackage. A route alone does not require a package. Keep generated wiring inspectable and avoid runtime method discovery. Decide whether to generate more code only after seeing repetition in a second application.

## How to run the port

1. **Record behavior.** For each feature, link the Rails guide, [implementation and tests](https://github.com/rails/rails), then record the chosen Rails version, inputs, expected effects and intentional differences. Run the same HTTP scenarios against both apps. Compare status, redirect destination, meaningful DOM fields and database changes. Ignore incidental markup, generated IDs and CSRF token values.
2. **Write the ideal Go application first.** Implement just enough framework code to make the product flow work. Read the application diff for adding validation. Count the places that require repeating a field name or URL.
3. **Extract the generator.** Follow the [Rails generator workflow](https://guides.rubyonrails.org/generators.html). Generate into a temporary directory, migrate an empty database, compile, and run the request tests in CI. Exercise a second resource with an irregular plural such as Person. Ensure the original resource still works.
4. **Extend the store.** Add subscribers and back-in-stock mail. Test a transition from zero to positive stock, a second positive update and a rollback. Use this to design associations, change tracking and the transaction boundary for jobs. A goroutine alone cannot preserve work across a restart.
5. **Challenge the conventions.** Have a fresh developer or coding agent build an issue tracker from the public guide alone. Look for awkward nested routes, authorization checks and repeated queries. Turn each failure into a regression test, a documented difference, or an API change. Keep a small reproducible app for each important failure.

The [SQLite inventory](examples/sqlite/README.md) targets embedded deployments. The [database design](ACTIVE_RECORD.md#database-specific-apis) shares generation and write policy while keeping native database semantics and driver handles. Defer broader adapter support, a general callback system, storage, rich text and real-time features until an application needs them. Before claiming a performance advantage, compare equivalent database-backed pages with the same data, query counts and rendering work. Record latency under load, memory, and the edit-to-test cycle.

The first milestone is complete when a clean generated store passes the product scenarios, a hand-added validation rule works through the form and model, and a second scaffold leaves the edited store intact.
