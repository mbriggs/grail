# Test a job that sends mail

Use a private database when a test needs to commit. A worker on a second
connection cannot see the uncommitted rows of a request wrapped in a
rollback transaction. Each call below opens a private database with
the application's schema and registers cleanup with the test. Stop
workers and return borrowed connections before cleanup.

Start with a [generated shop](../README.md#scaffold-a-web-app) using
module path `example.com/shop` and the default `domain` package. If your
module differs, replace `example.com/shop` in the application imports
below with the output of `go list -m`. From the shop root,
generate authentication once. The generator installs any missing job
migrations and updates the app's Go module.

```sh
bin/grail g authentication
bin/grail db:prepare
```

In development, `db:prepare` refreshes generated records. If you run
these commands with `GRAIL_ENV=test`, run `bin/grail db:generate` after
`db:prepare` so the domain package includes `Users` and `Sessions`.

The generated shop includes `internal/testapp/database.go`. In a test,
call `testapp.Database(t)` to get a new database with the shop's embedded
migrations applied. You can call it from any test package in the app.
Changing the working directory has no effect on which migrations run.
For tests that use generated models or job workers, use `testapp.Records(t)`
to get a private `record.DB`. Pass the same handle to both so the worker
can see the records that the test creates.

## Choose an engine

Import `github.com/mbriggs/grail/testdb/pg` as `pgtest` for PostgreSQL
and `github.com/mbriggs/grail/testdb` for SQLite.

| Operation | PostgreSQL | SQLite |
| --- | --- | --- |
| Fresh database | `pgtest.Fresh(t, url, migrations)` | `testdb.SQLite(t, migrations)` |
| Clone a schema | `pgtest.Fresh`, or `pgtest.Template(t, url, migrations)` for a function | `testdb.SQLiteTemplate(migrations)` |
| Clone seeded data | `pgtest.Fixture(t, url, seed, migrations)` | `testdb.SQLiteFixture(seed, migrations)` |
| Roll back at cleanup | `pgtest.Tx(t, url)` | `testdb.SQLiteTx(t, db)` |
| Measure statements | `pgtest.Queries(t, db)` | `testdb.SQLiteQueries(t, db)` |
| Read SQL text | — | `testdb.SQLiteStatements(t, db)` |
| Explain a read | `pgtest.ReadPlan(t, db, read)` | `testdb.SQLiteReadPlan(t, db, read)` |
| Run SQL or read one value | `testdb.Run(t, db, sql)`, `testdb.Read[int64](t, db, sql)` | The same two |
| Insert rows without their times | `pgtest.Seed(t, db, sql)` | — |
| Race two changes | `pgtest.Race(t, db, hold, change)` | — |

Both query helpers return a pool and a counter. Call `count()` to drain
the count as an `int64` or `count(3)` to enforce a three-statement limit.
Create PostgreSQL fixtures in the parent test. Package-level SQLite
initializers can use `SQLiteTemplate` and `SQLiteFixture` to defer
setup until the first test.

`Run` and `Read` take a `record.DB`, such as the one from `testapp.Records(t)`.

## PostgreSQL

### Set up rows

`pgtest.Seed` runs plain SQL. An `INSERT` can leave out `created_at` and `updated_at`,
which become now. Your application's own SQL still fails if it forgets them.

```go
pgtest.Seed(t, db, `INSERT INTO products(id, name) VALUES (1, 'Tea'), (2, 'Mug')`)
```

### Test two changes at once

`pgtest.Race` shows that one change waits for another. It runs the first function in a
transaction, starts the second, and commits once the second waits for a lock.

```go
err := pgtest.Race(t, db, func(tx record.Tx) error {
    _, err := tx.Exec(t.Context(), "UPDATE products SET stock=0 WHERE id=1")
    return err
}, func() error { return inventory.Sell(t.Context(), db, 1) })
if !errors.Is(err, inventory.ErrSoldOut) {
    t.Fatal(err)
}
```

The test fails if the second change never waits, since it would then prove nothing.

### Share the server

Each test's pool holds at most four connections, so parallel tests don't use up the
server's. To change that, add `pool_max_conns` to the test URL.

Set `GRAIL_APP_TEST_URL` to a direct URL on a dedicated test server.
For this test, the role needs `CREATEDB` and permission to apply your
migrations. The generated helper calls `pgtest.Fresh` with that URL
and `database.Migrations`. It returns a `*pgxpool.Pool`. Cleanup closes
the pool and drops the private database. An interrupted test process
can leave a database behind.

Your migrations run once, into a template named `grail_template_` and a hash.
Each test gets a copy of it, which takes about a third of the time of 65 migrations.
Grail keeps the latest few, for other branches and packages, and removes older
ones that no process uses. Whatever a migration reads, such as the time or the
database's name, is the same in every copy. If migrations change settings or grants
of the database itself, they run for each test, since a copy would lack those.

If only some tests can create databases, give them a separate role.
In `internal/testapp/database.go`, replace both occurrences of
`GRAIL_APP_TEST_URL` with `SHOP_TEST_ADMIN_URL`. Set that variable only
when running those tests. Leave the request tests on their original
role. Neither helper falls back to `DATABASE_URL`.

### Roll back a request test

When every request uses the same connection, call
`tx := pg.WrapTx(pgtest.Tx(t, os.Getenv("GRAIL_APP_TEST_URL")))`. Pass
`tx` to the handler and to each domain call. Use a dedicated test
database with the migrations already applied. The test role can run
without CREATEDB.

Cleanup rolls back the transaction and closes its connection. Leave
the commit to tests that use a private database. Sequences advance
even on rollback, so use the IDs your inserts return. A worker on
another connection needs the private database from the mail example.

## SQLite

The generated helper registers the SQLite driver and creates a
`testdb.SQLiteTemplate(database.Migrations)`. The first call in each
test process runs the migrations. Each call, including the first, returns
a `*sql.DB` backed by its own temporary copy. Changes in one copy
never reach the others.

The template keeps the migrated file in memory. Use
`testdb.SQLite(t, database.Migrations)` instead for a large database or
a test that needs to run migrations again. If a migration inserts rows
with the current time, every copy starts with the same timestamps.

Both helpers enable foreign keys, WAL, a five-second busy timeout and
immediate transactions. The pool opens one connection at a time by
default. Finish the request before polling for its jobs.

To start a worker on the same test data, pass
`testdb.SQLitePath(t, db)` as the child's `GRAIL_SQLITE_PATH`. The
helper queries the open pool for the main database file. Call it before
starting a transaction that holds the only connection. Stop the child
before test cleanup removes the file.

## Delivery and sign-in

Save as `web/reset_delivery_test.go`. Use the generated mailer's delivery
function to capture messages in this test. Poll synchronously to check
exactly when work becomes available. The test key is a local fixture. Keep `t.Setenv` out of parallel tests.

```go
package web_test

import (
    "context"
    "net/url"
    "regexp"
    "strings"
    "testing"

    "example.com/shop/domain"
    "example.com/shop/internal/testapp"
    "example.com/shop/web"

    "github.com/mbriggs/grail/mailer"
    "github.com/mbriggs/grail/web/webtest"
)

func TestResetDelivery(t *testing.T) {
    db := testapp.Records(t)
    ctx := t.Context()
    const email = "ada@example.org"
    _, err := domain.CreateUser(ctx, db, email, "old password")
    if err != nil {
        t.Fatal(err)
    }

    key := strings.Repeat("ab", 32)
    t.Setenv("RESET_KEY", key)
    passwords, err := domain.NewPasswords(key)
    if err != nil {
        t.Fatal(err)
    }
    const origin = "https://shop.example"
    var inbox []mailer.Message
    delivery := domain.PasswordMailer{
        Passwords: passwords, Origin: origin, From: "support@example.org",
        Deliver: func(_ context.Context, m mailer.Message) error {
            inbox = append(inbox, m)
            return nil
        },
    }
    poll, err := delivery.Poll(db)
    if err != nil {
        t.Fatal(err)
    }
    handler, err := web.Routes(db)
    if err != nil {
        t.Fatal(err)
    }
    client := webtest.New(t, handler, origin)
    token := func(path string) string {
        return webtest.Token(t, client.Get(path, 200))
    }
    request := func(address string) {
        client.Post("/passwords", url.Values{
            "authenticity_token": {token("/passwords/new")},
            "email_address":      {address},
        }, 303)
    }
    request("unknown@example.org")
    // The page doesn't look for the account. The worker does, and sends nothing.
    if worked, err := poll(ctx); err != nil || !worked || len(inbox) != 0 {
        t.Fatal("wrong work for an unknown address", worked, len(inbox), err)
    }
    request(email)
    if len(inbox) != 0 {
        t.Fatal("sent during request")
    }
    for _, want := range []bool{true, false} {
        if worked, err := poll(ctx); err != nil || worked != want {
            t.Fatal("unexpected poll result", worked, err)
        }
    }
    if len(inbox) != 1 || len(inbox[0].To) != 1 || inbox[0].To[0].Address != email {
        t.Fatal("expected one delivery to the account")
    }
    link := regexp.MustCompile(`https://shop[.]example/passwords/[A-Za-z0-9_-]+/edit`).FindString(inbox[0].Body)
    if link == "" || !strings.Contains(string(inbox[0].HTML), link) {
        t.Fatal("missing or inconsistent reset link")
    }
    path := strings.TrimPrefix(link, origin)
    client.Post("/passwords", url.Values{
        "token":                 {strings.TrimSuffix(strings.TrimPrefix(path, "/passwords/"), "/edit")},
        "_method":               {"PATCH"},
        "authenticity_token":    {token(path)},
        "password":              {"new password"},
        "password_confirmation": {"new password"},
    }, 303)
    client.Get(path, 302)
    client.Post("/session", url.Values{
        "authenticity_token": {token("/session/new")},
        "email_address":      {email},
        "password":           {"new password"},
    }, 303)
    client.Get("/session", 200)
}
```

Run twice to exercise cleanup and reuse the same unique email.

```sh
go test -count=2 -run '^TestResetDelivery$' ./web
```

This checks two immediate polls after a successful enqueue. It cannot
rule out a second job scheduled for later or a transport retry after an
ambiguous delivery. No provider sees the message.

## Count SQLite calls

Use the original database for fixtures and a second pool for the operation
under test. Both pools see committed changes to the same file. Both close
automatically. In the SQLite shop above, save this as `web/queries_test.go`.

```go
package web_test

import (
    "testing"

    "example.com/shop/domain"
    "example.com/shop/internal/testapp"
    "github.com/mbriggs/grail/record/sqlite"
    "github.com/mbriggs/grail/testdb"
)

func TestUserCount(t *testing.T) {
    setup := testapp.Database(t)
    db, takeCount := testdb.SQLiteQueries(t, setup)
    if _, err := domain.Users.Count(t.Context(), sqlite.Wrap(db)); err != nil {
        t.Fatal(err)
    }
    if n := takeCount(); n != 1 {
        t.Fatalf("counting users used %d calls", n)
    }
}
```

Each call to `takeCount()` resets the count. It includes queries, writes,
prepared statement executions and transaction boundaries, even on failure.
One call that sends several SQL statements counts once. Preparing a statement
and work inside triggers add nothing. All goroutines using the measured pool
contribute, so run unrelated workers on the setup pool. The counter retains SQL text until you drain it.
It does not collect bound argument values.

Use `db, takeSQL := testdb.SQLiteStatements(t, setup)` when the sequence
matters. Each call to `takeSQL()` returns the statements since the last
call, including transaction boundaries. The log omits bound arguments.
Literal values written into SQL remain visible. [Campfire password
recovery](../examples/campfire/web/passwords_test.go) checks that queuing
a reset email uses a single transaction.

See [Campfire sign-in](../examples/campfire/web/session_queries_test.go) for a
request budget and [Inventory](../examples/sqlite/stock_test.go) for a stale
write that rolls back. The helper requires a file and the application's
registered `modernc.org/sqlite` driver.

## Check a SQLite query plan

Use `testdb.SQLitePlan` with a pool or transaction and the same SQL and
arguments you pass to SQLite. It returns the detail column of each plan
row on a separate line. Check the access pattern that matters to the
application. SQLite can change the wording and order of other steps.

For a generated shop with a products table, save this test in the app root.

```go
package main

import (
    "strings"
    "testing"

    "example.com/shop/internal/testapp"
    "github.com/mbriggs/grail/testdb"
)

func TestProductPagePlan(t *testing.T) {
    db := testapp.Database(t)
    plan := testdb.SQLitePlan(t, db,
        "SELECT name FROM products WHERE id > ? ORDER BY id LIMIT ?", 20, 10)
    if !strings.Contains(plan, "SEARCH products USING INTEGER PRIMARY KEY") ||
        strings.Contains(plan, "TEMP B-TREE") {
        t.Fatal(plan)
    }
}
```

## Reuse a SQLite starting state

When setup dominates the suite, declare a fixture once in a test file.
Each call opens a private database. The test can commit changes, open
another connection or run a worker without changing the next test's data.

```go
var catalog = testdb.SQLiteFixture(func(t testing.TB, db *sql.DB) string {
    if _, err := db.Exec("CREATE TABLE products(name TEXT PRIMARY KEY); INSERT INTO products VALUES ('Hat')"); err != nil {
        t.Fatal(err)
    }
    return "Hat"
})

func TestRemoveProduct(t *testing.T) {
    db, name := catalog(t)
    var removed string
    err := db.QueryRow("DELETE FROM products WHERE name=? RETURNING name", name).Scan(&removed)
    if err != nil || removed != name {
        t.Fatal(removed, err)
    }
}
```

Import `database/sql`, `testing`, `github.com/mbriggs/grail/testdb` and
the SQLite driver as above. For an existing schema, pass migration sources
after the function and seed through your domain code, as in
[Campfire](../examples/campfire/web/browser_test.go).

The first call migrates and seeds. Release connections and finish writes
before returning. Grail keeps a copy of the database in memory for as long
as the helper lives. Return immutable values such as IDs. Pointers, maps
and slices would share state across tests. Keep clock-sensitive setup and
changes to the schema under test outside the fixture.

## PostgreSQL fixtures and query budgets

Call `pgtest.Fixture(t, adminURL, seed, sources...)` in a parent
test. Its seed function takes a `testing.TB` and a `*pgxpool.Pool`, commits
the initial data and returns an immutable value such as a record ID. The
parent owns the template database. Each call to the returned helper in a
subtest clones that template into a new database. Release every connection
before the seed function returns.

Use the measured pool for application queries and the original pool for
setup and assertions.

```go
measured, check := pgtest.Queries(t, db)
var count int
if err := measured.QueryRow(t.Context(), "SELECT count(*) FROM items").Scan(&count); err != nil {
    t.Fatal(err)
}
check(1)
t.Log(pgtest.Plan(t, db, "SELECT * FROM items WHERE id = $1", 42))
```

Each check resets the count. A failed budget prints the SQL text. Bind
values as parameters to keep them out of the test output. The plan helper
uses plain EXPLAIN, so a write statement leaves the data unchanged.
