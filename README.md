# Grail

Build a server-rendered Go application on PostgreSQL or SQLite. Grail
generates typed records from SQL, checks templates at startup and lets
you enqueue work in the same transaction as a record change.

Grail is pre-release. Use a local checkout for the quickstart below or
[run Grail Guides](examples/guides) to build a shop step by step, from
the first migration through account recovery and private uploads.

## Scaffold a web app

Use Go 1.27 or newer and a POSIX shell. **Windows is unsupported.**

Start at the root of the Grail checkout with the Go bin directory on PATH.
If you switch Go versions, check that `go version` and `go tool compile -V`
agree. An inherited `GOROOT` can point to the previous compiler. Unset
it and recheck both commands before installing Grail.

Choose a new directory for the app. These commands create a sibling named `shop`.

```sh
go install ./cmd/grail
grail new --source "$PWD" --module example.com/shop ../shop
cd ../shop
```

For SQLite, add `--sqlite` before `--source` above and skip the PostgreSQL
setup below. The generated app and its `bin/grail` launcher default to
`db/development.sqlite3`. Set `GRAIL_SQLITE_PATH` to select another file.
Unset `GRAIL_APP_TEST_URL` for SQLite. Tests create their own temporary
databases. SQLite uses 64-bit integer fields and immediate write transactions.

For PostgreSQL, put the matching client tools on PATH. Use separate
development and test databases. Adjust the URLs for your local server.
PostgreSQL uses 32-bit integer fields and locks the row during edits.

```sh
export DATABASE_URL=postgres:///shop_development
export GRAIL_APP_TEST_URL=postgres:///shop_test
```

On either engine, scaffold a product and run its request test. The
conditional command prepares the PostgreSQL test database. Repeat that
command after each migration. Use the default development environment so
`db:prepare` also generates the records. With `GRAIL_ENV=test`, run
`bin/grail db:generate` explicitly after preparing the database.

```sh
bin/grail generate scaffold Product name:string inventory_count:integer
bin/grail db:prepare
if [ "${GRAIL_ENV:-development}" = test ]; then bin/grail db:generate; fi
if [ -n "${GRAIL_APP_TEST_URL:-}" ]; then
    DATABASE_URL="$GRAIL_APP_TEST_URL" bin/grail db:prepare
fi
go test -count=1 -v ./...
bin/grail server
```

Use `bin/grail` inside the app for its local Go tool and database defaults.
The module path defaults to the directory name if you omit `--module`.
The examples below use `example.com/shop`.

The `--source` option locates the checkout even with `GOFLAGS=-trimpath`.
It writes an absolute `replace` in the shop's `go.mod`. Update it if you
move the checkout. Setting `GRAIL_ROOT` has the same effect.

Open [products](http://127.0.0.1:3000/products), create a product and
edit its count. Check [health](http://127.0.0.1:3000/up) if the page
doesn't load. If port 3000 is busy, run `bin/grail server -p 3001`
and use port 3001 in the links. Stop the server before changing Go code.

## Finish the shop

1. [Add sign-in](cmd/grail/README.md#generate-session-authentication).
   Install authentication and job migrations once. Run the tests again
   with a migrated test database. The session filter protects product
   actions by default.
2. [Run a job and capture mail](testdb/README.md). Use the database
   setup for your engine and the shared delivery test. This exercises
   password reset through sign-in with the new password. To run the
   worker separately, [enable resets](cmd/grail/README.md#enable-password-resets).
3. [Upload and download a private portrait](examples/guides/web/content/portrait.md).
   Register the action in `web/routes.go` under the same session and
   form protection as the product pages. Check the signed-in user's
   access before storing or serving a file. [Test the form](web/webtest/README.md)
   with its cookies and token.

## Guides

| Task | Start here |
| --- | --- |
| Generate and run an app | [Scaffolding, authentication and upgrades](cmd/grail/README.md) |
| Change the database | [Migrations](migrate/README.md), [inspection](schema/README.md), [domain packages](recordgen/README.md) |
| Work with data | [Records and associations](record/README.md), [SQL expressions](arel/README.md) |
| Handle requests | [Controllers and views](web/README.md), [permitted fields](params/README.md), [validation](model/README.md) |
| Handle user content | [Rich text](richtext/README.md), [public links](publichttp/README.md), [files](storage/README.md), [signed messages](signed/README.md) |
| Run background work | [Jobs](job/README.md), [calendar arithmetic](calendar/README.md), [error reporting](report/README.md) |
| Send and receive email | [Mailer](mailer/README.md), [mailbox](mailbox/README.md) |
| Cache and broadcast | [Cache](cache/README.md), [Cable](cable/README.md), [Action Cable](actioncable/README.md) |

## Examples and development

Try [Stockroom](examples/store/README.md) for subscriptions and restock mail,
[Campfire](examples/campfire/README.md) for SQLite chat or
[SQLite inventory](examples/sqlite/README.md) for embedded workflows.

Run `bin/verify` for the required simulations or `bin/verify full` for
the local verification suite. See [correctness](CORRECTNESS.md),
[design](DESIGN.md), [coverage](COVERAGE.md) and the [roadmap](docs/roadmap.md).
