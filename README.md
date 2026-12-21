# Grail

Build a server-rendered Go application on PostgreSQL or SQLite. Grail
generates typed records from SQL, checks templates at startup and lets
you enqueue work in the same transaction as a record change.

Grail is pre-release. Use Go 1.27.5 or newer on macOS or Linux.
The local Linux verifier tests that baseline. Grail uses `encoding/json/v2` with strict input
decoding and [compatibility options](DECISIONS.md#json) for stored values.

The checkout uses `go.work` for four independent example modules. Run
`go test github.com/mbriggs/grail/...` to include them or
`go test ./...` for the framework alone.

For SQLite-only deployments use `go build -tags=grail_sqlite -o bin/ . ./cmd/...`
in the generated app. The tag excludes PostgreSQL adapters from the
server and workers. Keep the default build for the CLI, tests and apps
that use both engines. Go still resolves module requirements for all
build tags. SQLite records alone are independent of pgx in either build.

**Windows is unsupported.**

## Scaffold a web app

From the Grail checkout, start the [Guides application](examples/guides).

```sh
go run ./examples/guides
```

Open [Getting started](http://127.0.0.1:4000/guides/getting-started)
and follow along in a second terminal. Publish a blog post on your own
machine and require sign-in for edits. The blog uses port 3000.

The tutorial uses [SQLite](examples/guides/web/content/getting-started.md).
Tests create temporary databases.
The generated server opens an existing file with [sqlite.Open](record/sqlite/README.md).

[PostgreSQL](examples/guides/web/content/migrations.md) uses separate
development and test databases. Install matching client tools and use
a local role with permission to create databases.

### Production settings

Generated servers require an HTTPS reverse proxy in production. Set
`GRAIL_ENV=production`, `GRAIL_ALLOWED_HOSTS=shop.example.com` and
`GRAIL_TRUSTED_PROXIES` to the proxy CIDRs, separated by commas. The proxy
must overwrite `X-Forwarded-Proto` and append the peer to `X-Forwarded-For`.
Run `grail check --deploy --json` with the server environment before rollout.
This checks web settings and the format of an optional `RESET_KEY` offline.
The generated script policy blocks scripts and workers until configured
in `web/routes.go`.

## Build a shop

Stop the blog server before you [start the shop](http://127.0.0.1:4000/guides/shop).
Both projects use the same port. Record a delivery and flag low stock.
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

Verify locally with `bin/verify` while editing and `bin/verify full` before committing.
Run `bin/verify deep` for stress and compatibility checks and `bin/verify release` from a clean checkout. For optional overnight exploration run `bin/verify discovery`. See [correctness](CORRECTNESS.md),
[design](DESIGN.md), [coverage](VERIFICATION_MATRIX.md) and the [roadmap](docs/roadmap.md).
