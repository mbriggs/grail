# Grail

Build a server-rendered Go application on PostgreSQL or SQLite. Grail
generates typed records from SQL, checks templates at startup and lets
you enqueue work in the same transaction as a record change.

Grail is pre-release. Use Go 1.27 or newer on macOS or Linux.
**Windows is unsupported.**

## Scaffold a web app

From the Grail checkout, start the [Guides application](examples/guides).

```sh
go run ./examples/guides
```

Open [Getting started](http://127.0.0.1:4000/guides/getting-started)
and follow along in a second terminal. Build a stock tracker, record a
delivery and show a low-stock warning. The tutorial shop uses port 3000.

The tutorial uses [SQLite](examples/guides/web/content/getting-started.md).
Tests create temporary databases.

[PostgreSQL](examples/guides/web/content/migrations.md) uses separate
development and test databases. Install matching client tools and use
a local role with permission to create databases.

## Finish the shop

Continue with [sign-in](http://127.0.0.1:4000/guides/authentication),
[password reset](http://127.0.0.1:4000/guides/password-reset) and a
[private upload](http://127.0.0.1:4000/guides/portrait). Then
[run the server and worker](http://127.0.0.1:4000/guides/deployment)
outside the checkout.

## Guides

Browse the [local guides](http://127.0.0.1:4000/guides) by task or
[find a package](http://127.0.0.1:4000/api) and its worked example.
For offline reading, start with the [Markdown sources](examples/guides/web/content).

## Examples and development

Try [Stockroom](examples/store/README.md) for subscriptions and restock mail,
[Campfire](examples/campfire/README.md) for SQLite chat or
[SQLite inventory](examples/sqlite/README.md) for embedded workflows.

Run `bin/verify` for the required simulations or `bin/verify full` for
the local verification suite. See [correctness](CORRECTNESS.md),
[design](DESIGN.md), [coverage](COVERAGE.md) and the [roadmap](docs/roadmap.md).
