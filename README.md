# Grail

Grail generates Go records, typed queries and primary-key writes from PostgreSQL and SQLite. The CLI runs independently of the application's build. The [migration coverage notes](MIGRATIONS.md) map this implementation to the local Rails checkout. [Grail’s design principles](DESIGN.md) explain the conventions and how we evaluate changes.

[Framework coverage](COVERAGE.md) tracks verified flows and remaining gaps. [Browser requests](web/README.md) explains CSRF tokens, cookie changes and trusted proxies. [PostgreSQL jobs](job/README.md) and [SQLite jobs](examples/sqlite/README.md#queue-a-label-after-a-stock-edit) cover install migrations, workers, retries and failure recovery. [Calendar durations](calendar/README.md) preserve unit order and local time across clock changes. [Cache stores](cache/README.md) covers typed PostgreSQL and SQLite values, compression, encryption, sharding, [events and statistics](cache/README.md#events-and-statistics), request-local reads, coordinated refreshes, fixed-window counters and bounded in-memory fragments. [Cable](cable/README.md) covers PostgreSQL refresh signals and retained PostgreSQL and SQLite messages with shared polling and optional encryption. [Action Cable](actioncable/README.md) serves Rails JSON WebSocket clients. [Signed and encrypted messages](signed/README.md) support typed JSON using Rails MessageVerifier SHA256 and MessageEncryptor AES-256-GCM.

The [attachment guide](storage/README.md) covers single-range downloads, generated PNGs and direct browser uploads.

The [SQLite inventory example](examples/sqlite/README.md) uses native SQLite queries and database/sql handles. It [preloads categories and warehouses](examples/sqlite/README.md#load-related-records) through direct and composite foreign keys. Run `grail db:prepare --sqlite FILE` to initialize a file or `grail db:migrate --sqlite FILE` to apply pending migrations. The [SQLite migration guide](MIGRATIONS.md#sqlite) covers native SQL, table rebuilds, version history and snapshots. See the [database design](ACTIVE_RECORD.md#database-specific-apis) for the boundaries.

The [roadmap](docs/roadmap.md) prioritizes open work and defines completion checks. Run `bin/verify` for the required simulations or `bin/verify full` for the complete local gate. [Correctness in Grail](CORRECTNESS.md) explains database setup, replaying failing histories and the limits of each check.

## Campfire port

[Campfire](examples/campfire/README.md) is a PostgreSQL port in progress of 37signals’ Rails application. It covers installation, avatars, sessions, invitations with optional email verification, room administration, direct conversations and live rich text messages with attachments, room search, unread markers, multi-tab presence and typing indicators. The example exercises PostgreSQL-backed rate limits, transactional jobs and a local mailbox. [The port ledger](examples/campfire/PORT.md) tracks framework gaps, intentional changes and test comparisons against the original app.

## Run the example store

[Stockroom](examples/store/README.md) is a working Product application in this module. It exercises migrations, generated models, form validation, server-rendered CRUD, [encrypted flash messages](web/README.md#flash-messages), subscriptions, background jobs and a local mailbox.

```sh
cd examples/store
export DATABASE_URL=postgres:///grail_store_development
go run ../../cmd/grail db:prepare
go run .
```

Visit [the inventory](http://127.0.0.1:3000/products). Use a dedicated development database and adjust the URL for your local PostgreSQL installation.

## Scaffold a web app

Use Go 1.27 or newer and a POSIX shell. **Windows is unsupported.**

Start at the root of the Grail checkout with the Go bin directory on PATH.
Choose a new directory for the app. These commands create a sibling named `shop`.

```sh
go install ./cmd/grail
grail new --source "$PWD" --module example.com/shop ../shop
cd ../shop
```

For SQLite, add `--sqlite` before `--source` above and skip the PostgreSQL
setup below. The generated app and its `bin/grail` launcher default to
`db/development.sqlite3`. Set `GRAIL_SQLITE_PATH` to select another file.
Tests create their own temporary databases. SQLite uses 64-bit integer
fields and immediate write transactions.

For PostgreSQL, put the matching client tools on PATH. Use separate
development and test databases. Adjust the URLs for your local server.
PostgreSQL uses 32-bit integer fields and locks the row during edits.

```sh
export DATABASE_URL=postgres:///shop_development
export GRAIL_APP_TEST_URL=postgres:///shop_test
```

On either engine, scaffold a product and run its request test. The
conditional command prepares the PostgreSQL test database. Repeat that
command after each migration.

```sh
bin/grail generate scaffold Product name:string inventory_count:integer
bin/grail db:prepare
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

Once your Go proxy serves Grail, you can create a shop without a checkout. Set `VERSION` to an available module version and leave `GRAIL_ROOT` unset. The generated shop pins both the library and `go tool grail` to that version. We have [tested this with a local proxy](COVERAGE.md#public-imports). A public release is still pending.

```sh
go run github.com/mbriggs/grail/cmd/grail@"$VERSION" new --module example.com/shop shop
cd shop
```

To upgrade a versioned shop, set `NEXT_VERSION` to the desired version. Review its release notes for any required migrations. With the app's database configured, run

```sh
go get github.com/mbriggs/grail@"$NEXT_VERSION"
bin/grail db:migrate
bin/grail db:generate --check
go test ./...
```

For an older checkout-based app using the short module path `grail`, change that prefix to `github.com/mbriggs/grail` in imports and the `require`, `replace` and `tool` directives. Run `go mod tidy`, regenerate records with `bin/grail db:generate` and run the app tests.

Run the server and password worker from the application root. Both call
`internal/boot/database.go` to check connectivity and pending migrations
before serving work. Edit that file to change pool settings. Run
`bin/grail db:prepare` to create a missing SQLite database.

The listener defaults to `127.0.0.1:3000`. Use `bin/grail server -b 127.0.0.1 -p 4000` to change it. Setting `GRAIL_ADDR=:3000` listens on all interfaces. Interrupt or SIGTERM allows up to ten seconds for active requests to finish. The [health endpoint](http://127.0.0.1:3000/up) and `/up.json` report process liveness without querying the database.

Visit [products](http://127.0.0.1:3000/products). Edit `domain/product.go` to add rules in `ProductInput.Validate`. Scaffold fields are required. Use `:text` for a multiline textarea, `:integer` for whole numbers, `:date` for a calendar day, `:boolean` for a checkbox and `:string` (the default) for a single line. It generates a SQL migration, an input model, seven controller actions, embedded templates, routes and a request test. Stockroom adds application-specific behavior such as nonnegative inventory, stale edit detection and restock mail by hand.

For optimistic locking, include `lock_version:integer` when scaffolding,
for example `bin/grail generate scaffold Order number:string lock_version:integer`.
The migration sets a required version with default zero. Edit and delete
forms submit the version the user saw. Invalid edits retain it. A stale
submission returns 409 even if the submitted values match the current row.
Missing, repeated or invalid versions return 400.

To upgrade an edited scaffold, add `lock_version INTEGER NOT NULL DEFAULT 0`
in a migration and run `bin/grail db:migrate`. This regenerates records and
leaves your controller, input and templates alone. The new `Destroy`
signature requires a version. Pass the hidden form value to both destroy
and update (`int32` on PostgreSQL, `int64` on SQLite). Inside the write
transaction compare it with the locked row before checking for changes.
Keep it out of permitted attributes. When redisplaying errors, keep the
submitted version so a retry cannot overwrite someone else's edit.

To associate reviews with products, run `bin/grail g scaffold Review product:references body:text` and `bin/grail db:migrate`. The scaffold adds a required, indexed `product_id` pointing to `products.id` and an integer input labeled Product ID. `:belongs_to` is an alias. Use a parent with a generated 64-bit ID. The controller checks existence and calls `in.SaveTx(ctx, tx, id)` in one transaction. PostgreSQL holds a key-share lock on the product. SQLite uses the generated app's immediate write transaction. Scope that lookup to the current user's permitted products when adding authorization. The generated request test rejects malformed IDs. To test a successful submission, create a product in the test and submit its returned ID as `review[product_id]`.

Edit `web/templates/products/show.html.grail` to change the product page. Shared helpers live in `web/application_controller.go` and the layout in `web/templates/layouts/application.html.grail`. In development, refresh the page under `bin/grail server` to see template changes. A failed edit leaves the previous page available and prints the diagnostic in the server terminal. Restart after changing Go code. See [development reloads](web/README.md#development-reloads) for existing applications and deployment.

Try `bin/grail g scaffold Person email:string` followed by `bin/grail db:migrate`. This adds `/people` at the `// grail:resources` marker in `web/routes.go`. Keep the marker on its own line inside `Routes`. [Nest resources and add endpoints](web/README.md#resource-routes) in that file. Grail checks the selected engine against the generated database parameter before writing files and refuses to replace existing resource files. Migration regenerates `domain/records.gen.go` from the database. Keep custom behavior in separate files.

If a scaffold write fails, Grail attempts to remove the files it created and reports cleanup errors. Fix the cause and retry. Empty directories can remain. Avoid concurrent edits to the same files during generation.

SQLite request tests migrate a temporary file and exercise full CRUD. PostgreSQL tests exercise form rendering and failed submissions offline. Set `GRAIL_APP_TEST_URL` to a dedicated, migrated application test database for full CRUD. The test rolls back its transaction. PostgreSQL sequences still advance.

Use [webtest](web/webtest/README.md) to keep cookies across requests,
submit the rendered form token and check redirects with the same handler
as the server. The generated resource and authentication tests use it.

When a worker needs committed rows, use [testdb](testdb/README.md) for
a database per test. The guide exercises the generated reset job,
captures the email and signs in with the new password on either engine.

## Generate session authentication

In a fresh `grail new` app on either engine, run

```sh
bin/grail generate authentication
bin/grail generate install job
bin/grail db:prepare
go mod tidy
go test ./...
```

The generator adds users, sessions, a sign-in page at `/session/new` and
an account page at `/session`. **Installing authentication requires sign-in
for existing and new actions that inherit ApplicationController.** To keep
the catalog public, add this method to the products controller.

```go
func (*Products) Filters() web.Filters[*Products] {
    return web.Filters[*Products]{{Skip: "session", Only: []string{"Index", "Show"}}}
}
```

Edits and future actions still require sign-in. The session filter sets
`c.UserID` on protected requests. Skipping it leaves that field unset, even
for a signed-in visitor. Authorize each operation separately. Direct HTTP
handlers such as webhooks keep their own access rules. Login can return
to a local GET path with its query. The app owns registration. Use HTTPS
in deployment and configure trusted proxies.

For older scaffolds, move the DB field to `ApplicationController`, add
`UserID int64` there and initialize the embedded controller with the DB in
`web/routes.go`. Bind actions with `web.BindActions` so they inherit filters.
If the base already declares `Filters`, move that method aside before
generation and merge its checks into the generated declaration before serving.

Use a new schema without existing users or sessions tables. Both belong
in one records package. The generator expects the `// grail:resources`
marker and the default `return web.Forms(...), nil` in `web/routes.go`. It
binds form tokens to the session cookie. Edit `web/sessions.go` and
`domain/authentication.go` directly. Record regeneration leaves them alone.
Run `go mod tidy` to include bcrypt in the app's module.

Earlier shops with a single-result `Routes` should change its return type
to `(http.Handler, error)` and append `, nil` to the final return before
generating authentication. In `ServerHandler`, call `routes, err := Routes(db)`,
return `nil, err` on failure, then pass `routes` to `web.TrustProxies`.
Check the error in request tests too. Existing authentication code should
return an error from `authenticationActions` on invalid configuration
and propagate it through `Routes`.

For a first account, create a user from an application setup command
with a privately supplied password. This example uses the default domain
package, `github.com/mbriggs/grail/mailer` and `golang.org/x/crypto/bcrypt`.

```go
address, err := domain.NormalizeEmail(input)
if err != nil || !mailer.ValidAddress(address) {
    return errors.New("invalid email address")
}
digest, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
if err != nil {
    return err
}
_, err = domain.Users.Create(ctx, db,
    domain.Users.EmailAddress.Set(address),
    domain.Users.PasswordDigest.Set(string(digest)),
)
return err
```

Use `domain.NormalizeEmail` for edits and lookups too. Sign-in and password
resets already use it. It rejects malformed UTF-8 and NUL, trims whitespace
and lowercases the address. Check address syntax separately. The unique
index compares stored values. Before importing older accounts, resolve any
[collisions after normalization](COVERAGE.md#email-normalization).

Sessions expire after 24 hours on the server. The cookie lasts for the
browser session. The example limits sign-in to ten attempts per IP per
three minutes in one process. Use a shared counter for multiple replicas.
See the [session checks](COVERAGE.md#editable-session-handlers) for coverage.

### Enable password resets

Install the job migrations once, as above. With no `RESET_KEY` the shop
omits the reset routes and link. The worker always requires a key.
A nonempty key must encode exactly 32 bytes in hex. Both processes
reject invalid keys at startup without printing them.
To try local mail capture, run these
commands from the app root. Replace the origin with your HTTPS endpoint.

```sh
export RESET_KEY="$(openssl rand -hex 32)"
export RESET_ORIGIN=https://shop.example.org
export RESET_FROM=support@example.org
export RESET_OUTBOX="$(mktemp -d)"
go run ./cmd/passwords check
go run ./cmd/passwords &
bin/grail server
```

Share the same dedicated key and database between the server and workers.
Keep the key stable across restarts. Replacing it invalidates outstanding
links. The worker uses the configured origin even when a request supplies
a different Host. Visit `/passwords/new` and enter the first account's
email. Read the resulting multipart `.eml` in the private outbox. Keep
that directory outside the web root and remove test messages after use.

To trace a reset, match the POST response's `X-Request-ID` to
`request_id` in the password worker log. Retries keep the same ID.
For apps generated before request tracing, wrap `web.ReportErrors(mux)`
in `web.RequestIDs` in `web/routes.go` before generating authentication.

For production replace the [local file callback](mailer/README.md#local-file-delivery) in `cmd/passwords/main.go`
with your mail provider. Use `message.ID` for retry deduplication. Keep
reset URLs out of access logs. Edit the two templates in
`domain/password_mailer/` for the default domain package. Links expire
15 minutes after the delivery attempt. A successful password change
invalidates the other links and revokes all sessions for that account.
The user then signs in again.

The reset link checks the current email address and password digest.
Restoring both values can restore an unexpired link. Use a separate
revocation counter if a change must permanently invalidate all prior
links. The generated `NewPasswords` sets the lifetime for the worker
and binds it to the encryption purpose. Deploy the same policy to both
processes. Adopting this template in an older shop invalidates links
issued with the old `password-reset` purpose. Existing apps own their
generated code and must apply the change themselves.

## Try the persistence layer

Use Go 1.27 or newer, a PostgreSQL server, and matching PostgreSQL client tools on PATH. Run the first command from this checkout. Choose a new development database.

```sh
GRAIL_ROOT="$PWD"
go install ./cmd/grail
mkdir store && cd store
go mod init example.com/store
go mod edit -replace="github.com/mbriggs/grail=$GRAIL_ROOT" -require=github.com/mbriggs/grail@v0.0.0
export DATABASE_URL=postgres:///store_development

grail generate model Person email:string:uniq
grail generate model Post person:references title:string body:text
grail db:prepare
grail generate migration AddPublishedToPosts published:boolean
grail db:migrate
grail db:migrate:status
go mod tidy
go test ./...
grail db:rollback
grail db:forward
```

The model generator writes a migration. After migrating, inspect `db/schema.sql` and `domain/records.gen.go`. The latter contains Person and Post. Write application behavior in separate Go files. Nullable columns in this example produce pointers. The generated file imports `github.com/mbriggs/grail/record` and `github.com/mbriggs/grail/arel`. The replace directive points Go at this checkout until Grail is published. Run `go mod tidy` after the first generation.

## Choose the domain packages

Without configuration the CLI generates `domain/records.gen.go`. Stockroom sets [grail.json](examples/store/grail.json) to place records alongside its inventory behavior. The scaffold reads the same configuration. Files in `web/` own HTTP handlers, templates and routes.

For a split application, put a file named `grail.json` at the application root before scaffolding.

```json
{
  "records": [
    {"package": "inventory", "output": "inventory/records.gen.go", "tables": ["products", "subscribers"]},
    {"package": "identity", "output": "identity/records.gen.go", "tables": ["people"]}
  ]
}
```

List each public table or view in exactly one package. One package may omit `tables` to receive everything unassigned. Explicit lists may include tables awaiting migration. Each output needs its own directory and a local path ending in `.gen.go`. The CLI renders and checks all destinations before replacing files. Each file is replaced atomically.

Within a package, foreign keys generate typed direct associations and inverse loading. Across packages, the database still enforces the foreign key and Grail generates the ID column. A caller importing both packages can use `identity.People.Find(ctx, tx, product.PersonID)` for a non-null key. Pass the same transaction to both operations. Keep tables together when bidirectional traversal matters. For an uncountable table such as `fish`, the type is `Fish` and the relation is `FishTable`.

For a list spanning domains, [batch the lookup](docs/record.md#connected-package-comparison)
or use a [typed join](docs/record.md#collated-keys-across-packages).
For a recurring dashboard, define a SQL view in a migration and list it
under the package that consumes the result in `grail.json`. Include tenant
keys in joins and restrict the rows each caller can see. See
[package ownership](DECISIONS.md#d100-where-do-generated-associations-stop).

Add behavior in ordinary files in the same package as the generated types. See [Product.InStock](examples/store/inventory/product.go). For objects without a table, define fields directly.

```go
type Metadata struct { Title string }

const title = model.Field[Metadata, string]("title")

func (m Metadata) Validate() model.Errors[Metadata] {
    var errs model.Errors[Metadata]
    errs.Require(title, m.Title, "Enter a title.")
    return errs
}
```

The same field works with `web.Text`. Validation only needs `github.com/mbriggs/grail/model`. [Pending and saved changes](ACTIVE_RECORD.md#pending-and-saved-changes) use explicit column assignments and generated row comparisons.

Use `if err := m.Validate().Err(); err != nil { return err }` at a save boundary. The zero value of `model.Errors[T]` is ready for use. Its `Err()` returns nil on success. Returning the collection directly as an `error` would always produce a non-nil interface. Use `errors.As` with a `model.Errors[T]` target to recover validation failures.

`AddCode(field, code, message)` records a field error and `AddBase(code, message)` records one for the whole object. `Require` uses the code `blank` and `Add` uses `invalid`. Supply displayable messages without sensitive input. `Form.Valid` keeps parsing errors ahead of validation on the same field. The shared fields template renders other field errors inline and puts base and unbound errors in `Form.Summary`.

### Permitted input

Declare the editable fields in the controller using `github.com/mbriggs/grail/params`.
After parsing the request, pass the body values and a starting record.

```go
var productParams = params.Permit(inventory.Products.Name, inventory.Products.InventoryCount)

// Inside a create handler
product, err := productParams.Apply(inventory.Products.New(), r.PostForm)
```

For an edit, pass the loaded product instead of the draft. Check `err`
before saving. Unknown keys are ignored. Missing fields retain their values.
Repeated scalars, malformed values and submissions without a permitted
field return the original record and `model.Errors`. Keep authorization,
version checks and domain validation in the operation.

The default keys are `product[name]` and `product[inventory_count]`.
Use `WithRoot("restock")` to change the prefix. `ApplyJSON` takes an
already decoded object with unprefixed keys. The [scalar decoder](params/params.go)
supports strings, booleans, int16, int32, int64, calendar dates (`time.Time`) and nullable pointers to them.

### Upgrading earlier applications

`params.Selection.Columns` has been removed. Keep the ordered fields in
the caller if you need to enumerate them. Use `selection.Key(column)` to
resolve a permitted form name.

`model.Errors[T]` now retains multiple messages in insertion order. Replace map indexing with `Message(field)` or `First(name)`, `len(errs)` with `errs.Len()`, and map iteration with `for issue := range errs.All()`.

Generated names have changed. For example, `ProductRecord` becomes `Product`. Set the output path in `grail.json` if you want to retain an existing package. Run `grail db:generate`, update type references and move hand-written methods alongside their types. The CLI leaves old output paths untouched when you switch directories. Review obsolete generated files before removing them. Existing HTTP code can keep its layout. New scaffolds expect `web/routes.go` with the resource marker.

## Migration files

Each file in `db/migrate` has a numeric version and a unique snake_case name. Fourteen-digit versions must be real calendar timestamps. Generation uses UTC timestamps, moving forward one second when necessary. Scoped filenames look like `20261212120000_create_posts.blog.sql`. SQL can also be written by hand.

```sql
ALTER TABLE posts ADD COLUMN published boolean NOT NULL DEFAULT false;

---- create above / drop below ----

ALTER TABLE posts DROP COLUMN published;
```

The separator is optional. Omitting the down SQL makes rollback fail. PostgreSQL executes each direction as a script, so functions containing semicolons work. Reserve the separator line for Grail. Put the disable-tx directive before SQL in each direction. Only blank lines and `--` comments can precede it. Keep transaction control, advisory locks and Grail history tables out of the SQL. Files are trusted code. Review generated SQL before applying it, especially changes to populated tables. Recreating a dropped column cannot recover its values.

For a command such as a concurrent index build, use a single statement per direction and opt out separately.

```sql
---- tern: disable-tx ----
CREATE INDEX CONCURRENTLY index_posts_on_title ON posts (title);

---- create above / drop below ----

---- tern: disable-tx ----
DROP INDEX CONCURRENTLY index_posts_on_title;
```

By default, DDL and the version change commit together per file. A failure stops later migrations and leaves earlier commits in place. Outside a transaction, inspect both the schema and the history after any failure. PostgreSQL may already have committed the SQL.

## Commands

| Command after `grail` | Effect |
| --- | --- |
| `g migration CreateProducts name:string price:decimal` | Create a table with an identity key and required timestamps |
| `g migration AddSkuToProducts sku:string:uniq` | Add a column and unique index |
| `g migration RemoveSkuFromProducts sku:string:uniq` | Drop a column and generate the supplied definition for rollback |
| `g migration CreateJoinTableProductsTags Product Tag` | Generate two indexed references with a composite primary key |
| `g migration BackfillPrices` | Create an empty SQL template |
| `g revert VERSION [VERSION ...]` | Create a new migration from existing down scripts in descending order |
| `g copy billing path/to/migrations` | Import a named set of package migrations |
| `db:create`, `db:drop` | Administer the named database through the postgres maintenance database |
| `db:prepare`, `db:setup` | Create if needed, load an available snapshot on a fresh database, migrate, then run optional db/seeds.sql on first setup |
| `db:migrate` | Apply every pending migration, including older versions added by another branch |
| `db:migrate --version N` | If the highest applied version exceeds N, revert only applied versions above N. Otherwise apply pending files through N. Zero reverts the entire applied set |
| `db:migrate:up --version N`, `db:migrate:down --version N` | Apply or revert one version |
| `db:rollback --step N`, `db:forward --step N` | Revert the newest applied or apply the oldest pending N files. N defaults to one |
| `db:migrate:redo` | Roll back then migrate. Accepts --step or --version |
| `db:migrate:status`, `db:version`, `db:check` | List files and missing versions, print highest applied version, or fail for pending migrations |
| `db:schema:dump`, `db:schema:load` | Run pg_dump or restore a trusted snapshot with psql into a fresh database |
| `db:inspect [--namespace public]` | Print PostgreSQL metadata as JSON without modifying application files |
| `db:generate` | Regenerate record structs from the live public schema |
| `db:generate --check` | Exit unsuccessfully if output is missing or stale, without writing it |
| `db:seed` | Run db/seeds.sql inside a transaction |
| `db:reset`, `db:migrate:reset` | Drop and recreate, then prepare from a snapshot or replay migration files respectively |

Set `GRAIL_ENV` explicitly outside development. The default is development. Drop and reset require `GRAIL_CONFIRM_DROP` equal to the database name and refuse production or environment mismatch. A migration can itself contain destructive SQL in any environment. Use a direct PostgreSQL connection or session pooling for the advisory lock.

Use `--scope billing` to select a package, `--path` for a system path list of migration roots, `--schema` to select a snapshot and `--quiet` to suppress timing. Development migration commands refresh the snapshot and records automatically. Pass `--dump=false` to skip both. Schema dumping and code generation happen after commit. If either fails, fix the issue and rerun the corresponding command. Keep applied files immutable. Grail tracks versions, without checksums.

## Go API

```go
r := migrate.Runner{
    URL:         os.Getenv("DATABASE_URL"),
    Sources:     []fs.FS{os.DirFS("db/migrate")},
    Environment: "development",
    Log:         os.Stdout,
}
if err := r.Migrate(ctx); err != nil {
    return err
}
```

The local import path is `github.com/mbriggs/grail/migrate`. Sources can include embed.FS or fs.Sub. Use `r.Check(ctx)` during application startup and `migrate.MigrateAll(ctx, primary, archive)` for separate databases. Order is by version across databases, with ties in argument order. Each migration commits independently.

## Schema inspection and generated records

The catalog reader runs a read-only, repeatable-read transaction. It reads tables, columns, constraints and indexes in batches across a namespace. Pass an idle pgx connection to `schema.Inspect`. The same metadata can feed the generator, an inspection tool or a future persistence layer.

```go
tables, err := schema.Inspect(ctx, conn, "public")
if err != nil {
    return err
}
source, err := recordgen.Source("domain", tables)
if err != nil {
    return err
}
```

The local packages are `github.com/mbriggs/grail/schema` and `github.com/mbriggs/grail/recordgen`. The CLI handles file ownership and atomic replacement. The generator only returns formatted source. For CI, run `grail db:check` and `grail db:generate --check` against a migrated database. The latter compares Go output, so changes to indexes or defaults that leave the Go fields unchanged pass.

- Primary and foreign keys preserve declared column order. Foreign keys carry the referenced namespace, referenced columns, update and delete actions, validation status and deferral settings. A keyless table has an empty primary key.
- A column's SQLType preserves its SQL declaration including type modifiers. DeclaredType identifies the catalog type. Type identifies the scalar after resolving arrays and domains. Default and Expression are SQL text. PostgreSQL evaluates them. Identity and Sequence describe server-supplied values.
- Index metadata includes the method, validity, uniqueness, predicate and full definition. Keys preserves key order and excludes INCLUDE columns. Check constraints include their expressions.
- Go fields use pgx-compatible db tags. An enum such as `state AS ENUM ('in progress', 'live')` produces a named string type State and constants StateInProgress and StateLive. Domains use their base Go types. Numeric and range types use pgtype. Arrays use Go slices, which assume one dimension, standard bounds and non-null elements. A nullable column adds a pointer except for [scalar multiranges](DECISIONS.md#d14-nullable-postgresql-multiranges-use-nil-slices), where a nil slice represents SQL NULL.
- When the schema uses custom PostgreSQL types, `macaddr8[]`, or arrays of multiranges such as `nummultirange[]`, the generated file includes `domain.RegisterTypes`. Call it on each new connection before reading records. For a pgx pool, assign `config.AfterConnect = domain.RegisterTypes` before opening the pool. This resolves database-specific IDs by name, including enum arrays. The generated package requires pgx v5 with LoadTypes support.
- Regenerate models that use PostgreSQL `citext`, `hstore` or `ltree`, including domains and arrays. Inspection records the owning extension in `Column.TypeExtension` for both columns and function arguments. Refresh saved catalog metadata before generating from it. A same-named application type does not inherit an extension codec. `RegisterTypes` resolves all three base types in their inspected schemas with one catalog query per connection. It runs a second query only when derived types need registration. Include the extension schema in the application’s `search_path` for its operators. Case-insensitive `citext` strings retain their original spelling.
- PostgreSQL `interval` uses `pgtype.Interval`. Keep calendar months, days and elapsed microseconds separate. For example, `pgtype.Interval{Months: 1, Valid: true}` can advance a date differently from 30 days. Inspection uses transaction-local PostgreSQL interval formatting. Refresh older catalog exports made under a different `IntervalStyle` before regenerating defaults.
- PostgreSQL `time without time zone` uses `pgtype.Time`. Microseconds count from midnight through `24:00:00` inclusive. Generated drafts apply the precision of literal casts and then the column precision. PostgreSQL rounds values on write, so read the returned row for the stored time. Rails truncates Ruby time assignments before writing.
- PostgreSQL `bit` and `bit varying` use `pgtype.Bits`. The most significant bit comes first. For example, `pgtype.Bits{Bytes: []byte{0x30}, Len: 4, Valid: true}` represents `0011`. Check text input for characters outside `0` and `1` before calling `Bits.Scan`. Generated drafts include literal defaults that already fit the declared width. PostgreSQL evaluates expressions and casts that pad or truncate a value.
- PostgreSQL `inet` and `cidr` use `netip.Prefix`. Use `netip.ParsePrefix` for input with a mask. For a host address use `netip.PrefixFrom(addr, addr.BitLen())`. An `inet` prefix preserves host bits. A `cidr` network requires those bits to be zero. PostgreSQL `macaddr` and `macaddr8` use `net.HardwareAddr`. Use `net.ParseMAC` and check for six or eight bytes respectively. See the [generated workstation example](recordgen/testdata/native_upsert_test.go).
- PostgreSQL `ltree` paths use Go strings and support native ordering. To compose a hierarchy query, declare a [function returning table rows](AREL.md) with a predicate such as `path <@ root`. The [generated topics example](recordgen/testdata/native_upsert_test.go) calls `Subtree("Top.Red").Order(Topics.ID.Asc()).All(ctx, db)`. This includes `Top.Red.Berry` and excludes `Top.Reddish`.
- A PostgreSQL `hstore` maps to `pgtype.Hstore` (`map[string]*string`). Use `value, present := profile.Settings["language"]` to distinguish a missing key from a present key with a NULL value. On a nullable column, a nil field pointer means SQL NULL. An empty map stores an empty document. [Generated models](recordgen/testdata/native_upsert_test.go) track edits to both map entries and the strings they point to.

```go
rows, err := conn.Query(ctx, "SELECT * FROM products")
if err != nil {
    return err
}
products, err := pgx.CollectRows(rows, pgx.RowToStructByName[domain.Product])
```

Inspection includes ordinary tables, partitioned parent tables, views and materialized views. Partition children, extension-owned tables and public Grail bookkeeping are excluded. CLI generation targets public. Unsupported types and ambiguous Go identifiers fail generation before replacing the file.

## Typed queries

The store example generates a relation called Posts and a row type called Post. These examples live in the domain package. From another package, qualify the generated names with `domain.`. Pass a pgx connection, pool or transaction when executing a query.

```go
published := Posts.Where(Posts.Published.Eq(true))
recent := published.Order(Posts.CreatedAt.Desc(), Posts.ID.Desc()).Limit(10)
posts, err := recent.All(ctx, db) // []Post
```

Where combines predicates with AND. The compiler checks the row type and value type of each comparison. Use Eq, Ne, IsNull or IsNotNull on a column. Ordered columns also support Lt, Lte, Gt and Gte. A column whose name collides with a relation method gets a Column suffix, e.g. `Posts.OrderColumn`.

Queries can branch and run repeatedly. First now defaults to ascending primary key order on generated relations with key metadata. Use Take for the previous behavior without an implicit order. See [finding records](AREL.md#finding-records) for Last, Nth, FirstN, LastN and Sole. Count honors Limit and Offset. Use `sql, args, err := recent.Query().Build()` to inspect a query without executing it. Treat the generated relation variables and any mutable argument values as read-only.

### Reading in batches

Regenerate records with `grail db:generate` to include cursor metadata. Use FindEach for one record at a time or FindInBatches when a downstream operation can process a page. The [Stockroom restock handler](examples/store/inventory/restock.go) sends one COPY per page in a single transaction.

```go
opts := record.BatchOptions[Post]{Size: 250}
err := Posts.Where(Posts.Published.Eq(true)).FindEach(ctx, db, opts, func(post *Post) error {
    return indexPost(ctx, post)
})
```

Use InBatches for a filtered relation per page on PostgreSQL or SQLite. It selects exact keys by default and supports explicit range scans for bulk updates and deletes. The default order is ascending primary key. For composite cursors, inclusive bounds and database-specific rules see [cursor batching](AREL.md#cursor-batching).

## Associations and eager loading

Run `grail db:generate` after adding a foreign key. For the store above, `posts.person_id REFERENCES people(id)` generates `Posts.Person` and `People.Posts`. Load a page of people and their published posts in two queries.

```go
published := People.Posts.
    Where(Posts.Published.Eq(true)).
    Order(Posts.CreatedAt.Desc(), Posts.ID.Desc())

people, err := People.Order(People.ID.Asc()).Limit(25).
    Preload(published).All(ctx, db)
if err != nil {
    return err
}
for _, person := range people {
    fmt.Println(person.ID, len(person.Posts))
}
```

The limit applies to people. The filter and order apply to each person's posts. People without matching posts get an empty slice. Reading a field never runs a query.

```go
// Query one association as a normal relation.
latest, err := People.Posts.For(person).Order(Posts.ID.Desc()).First(ctx, db)

// Attach authors to records already in memory.
err = record.Preload(ctx, db, posts, Posts.Person)

// Load both directions explicitly, one query per level for this page.
people, err := People.Limit(25).Preload(People.Posts.Preload(Posts.Person)).All(ctx, db)
```

For a direct collection, Grail also fills each child's singular back-reference. With the page above, `people[i].Posts[j].Person == &people[i]` for a unique owner. To keep the root address when fetching one person, use FirstPtr.

```go
person, err := People.Where(People.ID.Eq(id)).Preload(People.Posts).FirstPtr(ctx, db)
if err != nil {
    return err
}
for i := range person.Posts {
    fmt.Println(person.Posts[i].Person == person) // true
}
```

Use `People.Posts.ForPtr(person)` for a direct query that retains the supplied pointer. First and For retain their value semantics. An explicit unfiltered preload of the same singular inverse reuses the parent. A filtered inverse runs its own query. Loading a post's author leaves the author's Posts slice unloaded until requested.

Use Preload with All, First or FirstPtr. Count, Query, SQL, Pick and Pluck only use the base query. Pass a transaction to use the same transaction for every load. Use repeatable read when the whole graph needs a single snapshot. See [association behavior](AREL.md#association-behavior) for naming, batch sizes and Rails references.

### Write through a parent

When the child has a primary key and a writable foreign key, use the
direct association to supply the owner. Stockroom can create a subscriber this way.

```go
subscribers := inventory.Products.Subscribers.For(product)
draft := inventory.Subscribers.New()
draft.Email = email
subscriber, err := subscribers.Save(ctx, db, draft)
```

The owner overrides any draft foreign key. For explicit assignments,
use `subscribers.Create(ctx, db, field)` or
`subscribers.Update(ctx, db, subscriber, field)`. Supplying the owner
column in either assignment list fails. A persisted Save checks the
original key, owner and any managed version together, even on a refresh.
Authorize the operation separately. See [Campfire messages](examples/campfire/chat/message.go).

Only the immediate For or ForPtr result exposes these single-record writes.
Where, Order and other query methods return ordinary relations. Pass
`subscribers.Relation` when a helper expects a concrete relation.

### Collections through another table

With `memberships.person_id` and `memberships.team_id` referencing people and teams, add `"through": [{"owner":"people","via":"Memberships","source":"Team"}]` to the corresponding record package in grail.json. Run `grail db:generate` to add the read-only collection `TeamsThroughMemberships` to People and Person. Each direction needs its own entry. Assuming a boolean active column on memberships, load each person's active teams once in descending ID order.

```go
active := People.TeamsThroughMemberships.
    WhereThrough(Memberships.Active.Eq(true)).
    Distinct().Order(Teams.ID.Desc())

people, err := People.Order(People.ID.Asc()).Limit(25).
    Preload(active).All(ctx, db)
```

Read `person.TeamsThroughMemberships` on each result. Use `active.For(person)` for a single person's query or `People.Join(active.Join("active_teams")).Distinct()` to select only people with an active team. See [through associations](AREL.md#through-associations) for link writes, scope rules and the Rails comparison.

## Composing queries

After upgrading, run `grail db:generate` to get specialized numeric, text, array, JSONB, range and text search columns. Generated tsvector fields use pgtype.TSVector from pgx v5.13.0. The following examples use the store tables above. Import `github.com/mbriggs/grail/arel` for joins and `github.com/mbriggs/grail/record` for reusable model scopes.

```go
authors := People.Where(People.Email.ILike("%@example.org"))
visible := Posts.Published.Eq(true).Or(Posts.PersonID.Eq(viewerID))

recent := Posts.
    Where(visible, Posts.PersonID.InQuery(People.ID.SelectFrom(authors))).
    Order(Posts.CreatedAt.Desc()).
    Limit(10)

posts, err := recent.All(ctx, db)
```

The projection carries the type of People.ID through the subquery. Go checks that it matches Posts.PersonID. Changing the selected column to People.Email produces a compile error.

- Group predicates with `And`, `Or` and `Not`. A separate `Where` adds another AND condition. SQL NULL semantics apply, including under negation.
- Use `Posts.ID.In(1, 2)` or `Posts.ID.NotIn(ids...)`. Empty IN is false and empty NOT IN is true. Ordered columns support inclusive `Between`.
- Use `Posts.UpdatedAt.GtColumn(Posts.CreatedAt)` for a comparison between fields of the same record. Use `Gt` to compare a field to a Go value.
- Text columns support `Like` and `ILike` with PostgreSQL pattern syntax. An array column's `Contains(value)` tests one element using `value = ANY(column)`.

### Joins and scopes

Return a typed predicate for a reusable filter. Pass arguments directly,
as in `Posts.Where(Published(), ByAuthor(id))`. A helper that also orders
or limits results can take a relation and return the modified relation.

```go
func Published() record.Predicate[Post] {
    return Posts.Published.Eq(true)
}

func ByAuthor(id int64) record.Predicate[Post] {
    return Posts.PersonID.Eq(id)
}
```

```go
authors := People.Where(People.Email.IsNotNull()).As("authors")
posts, err := Posts.Where(Published()).
    Join(arel.On(Posts.PersonID, authors, People.ID)).
    All(ctx, db)
```

On builds an inner equality join by default. Append `.Left()`, `.Right()` or `.Full()` to the join to preserve unmatched rows. Filters and pagination on the right stay inside that query. All scans the left record and may return duplicates. Give repeated sources distinct aliases with As. Use Project and record.Scan for mixed results and nullable outer joins.

### Reports and writes

```go
type AuthorTotal struct {
    PersonID int64 `db:"person_id"`
    Total    int64
}
total := Posts.ID.Count()
report := Posts.Where(Posts.Published.Eq(true)).Query().
    Project(Posts.PersonID, total.As("total")).
    GroupBy(Posts.PersonID).
    Having(total.Gt(1)).
    Order(total.Desc(), Posts.PersonID.Asc())
totals, err := record.Scan[AuthorTotal](ctx, db, report)
```

Use `record.Pluck(ctx, db, Posts.ID.SelectFrom(recent))` for a slice of IDs. [Pick and Pluck](AREL.md#picking-and-plucking-values) also accept typed multi-column projections on both databases. Use `record.PluckNull` for nullable results, including empty aggregates. The [Arel guide](AREL.md) covers expressions, joins, CTEs, window functions, bulk writes, row locks and the Rails and Squirrel test map.

### Using arel directly

The `github.com/mbriggs/grail/arel` package only imports the Go standard library. Its row type can be an empty marker. The builder has no model registration or connection state.

```go
type post struct{}
title := arel.TextColumn[post]("title")
sql, args, err := arel.From[post]("public", "posts").
    As("p").
    Where(title.ILike("%rails%")).
    Limit(5).
    Build()
if err != nil {
    return err
}
// SELECT * FROM "public"."posts" AS "p" WHERE "p"."title" ILIKE $1 LIMIT $2
// args contains "%rails%" and 5
```

A single compiler visits each SELECT, including its function sources, joins and nested projections. It qualifies columns against their local source, quotes identifiers and assigns placeholders as values appear in SQL. `record.Relation` adds pgx execution and row decoding. Call `recent.Query()` to retrieve the underlying `arel.Select[*Post]`.

## PostgreSQL functions as scopes

Run `grail g migration PublishScope`, edit its SQL, then run `grail db:migrate`.

```sql
CREATE FUNCTION public.published_posts(author_id bigint)
RETURNS SETOF public.posts
LANGUAGE sql STABLE AS $$
    SELECT * FROM public.posts WHERE person_id = $1 AND published
$$;

CREATE VIEW public.post_titles AS SELECT id, title FROM public.posts;

---- create above / drop below ----

DROP VIEW public.post_titles;
DROP FUNCTION public.published_posts(bigint);
```

The generated function returns the same relation type as a query on posts. A view has its own row type and columns.

```go
posts, err := PublishedPosts(author.ID).
    Where(Posts.Title.IsNotNull()).
    Order(Posts.CreatedAt.Desc()).
    Limit(10).
    All(ctx, db)

titles, err := PostTitles.Order(PostTitles.ID.Asc()).All(ctx, db)
```

The catalog reader attaches functions in the inspected namespace returning SETOF a discovered table or view to that row type. Arguments are positional and always supplied, including those with defaults. Overloads get a By suffix with their PostgreSQL input types. Grail casts bound arguments to the declared types. Qualify objects inside function bodies or set the function search path explicitly. Each execution can invoke the function again, so use side-effect-free functions for scopes.

Grail skips table-specific write generation for views and materialized views. Generated relations still expose bulk methods. Enforce read-only access in the database. PostgreSQL may report view fields as nullable even when base columns are required. Scalar functions, anonymous RETURNS TABLE outputs, variadic and OUT parameters, extension functions and CALL procedures have no generated bindings yet.

## New records

```go
user := chat.Users.New() // Role "member", Status "active"
user.Name = "Bea"
```

`New()` builds an independent draft without a database call. Regenerate after
changing defaults. The generator recognizes simple text, signed integer,
boolean, date and timestamp literals, plus PostgreSQL enums and finite
`numeric` literals. Decimal defaults retain precision through `pgtype.Numeric`.
Sequences, clocks, computed defaults and unsupported types
keep their Go zero values until the database supplies a value. Nullable
literal defaults get a fresh pointer on every call. A plain struct literal
uses Go zero values for omitted fields.

For a keyed table, start with `New` or load a full record. Keep the row
returned by `Save` for the next edit.

```go
draft := inventory.Products.New()
draft.Name = "Tea"
product, err := inventory.Products.Save(ctx, db, draft)
if err != nil {
    return err
}
product.InventoryCount = 10
product, err = inventory.Products.Save(ctx, db, product)
```

A draft inserts. A loaded row updates only changed writable attributes,
using the original key and any managed lock version. A struct literal
has no revision and Save returns an error. Use typed `Create` assignments
for precise insert intent, including an explicit zero over a computed
default. See [revisions and partial writes](ACTIVE_RECORD.md#pending-and-saved-changes).

## Writes

Generated operations live on the table handle. See the
[migration guide](ACTIVE_RECORD.md#what-changes-for-applications) when
updating an application that calls the older package functions.

```go
post, err := Posts.Create(ctx, tx,
    Posts.PersonID.Set(author.ID),
    Posts.Title.Set("An example"),
    Posts.Published.Set(false),
)
if err != nil {
    return err
}
post, err = Posts.Update(ctx, tx, post.ID, Posts.Published.Set(true))
if err != nil {
    return err
}
```

Create, Update and Destroy return the row from PostgreSQL's RETURNING clause. Find, Update and Destroy accept the declared primary key in key order and return pgx.ErrNoRows when missing. Keyless tables support Create, queries and bulk writes. Supply an explicit unique target to upsert into a keyless table. Omitted fields take database defaults on insert or stay unchanged on update. Set sends the exact value, including false or zero. Null requests SQL NULL. PostgreSQL enforces nullability and constraints. Grail rejects duplicate assignments, generated columns, always-generated identities and updates to primary keys.

Use `Posts.Title.SetPtr(title)` with a `*string` to write its value or SQL NULL. Omit the assignment to preserve the database default or the current value.

See the [Active Record comparison](ACTIVE_RECORD.md) for the persistence contract and remaining gaps. An empty update reads the row without modifying it. Use [Products.Touch and Products.TouchWhere](AREL.md#touching-timestamps) to refresh one row or a filtered set. On a keyed table with a regular non-null integer or bigint `lock_version` outside the primary key, pass the expected version after the key to Update, Destroy and Touch. Check `errors.Is(err, record.ErrStale)` before handling other failures. [Stockroom](examples/store/inventory/product.go) exercises this convention.

Grail fills creation and update timestamps named created_at, created_on, updated_at and updated_on on insert when no default or explicit assignment exists. Ordinary updates refresh updated_at and updated_on unless supplied explicitly. [Atomic counters](AREL.md#atomic-counters) advance the lock version and only touch requested timestamps. These functions run on the caller's connection or transaction. They do not run model callbacks, infer changes from a mutated struct or automatically open a transaction around multiple calls.

Use [transaction callbacks](ACTIVE_RECORD.md#transaction-callbacks) for in-process work that depends on the final commit or rollback. A nested savepoint passes its callbacks to its parent on success. The caller retains control of the database handle.

Use [FindOrCreate and CreateOrFind](AREL.md#find-or-create) for a record identified by a unique database key. Stockroom uses the product and email together to return an existing subscription without replacing its token.

### Bulk inserts and upserts

Writable tables expose `InsertAll` and `UpsertAll`. Each call issues one statement and returns the full rows the database inserted or updated. For [custom RETURNING projections or a count alone](AREL.md#choosing-bulk-results), use the generated BuildInsert and BuildUpsert methods. The [SQLite aisle import](examples/sqlite/aisles.go) uses Placements.BuildUpsert to write batches in one transaction without fetching rows.

```go
s := inventory.Subscribers
rows := []record.Row[inventory.Subscriber]{
    {s.ProductID.Set(product.ID), s.Email.Set("a@example.org")},
    {s.Email.Set("b@example.org"), s.ProductID.Set(product.ID)},
}
added, err := inventory.Subscribers.InsertAll(ctx, tx, rows, record.InsertOptions[inventory.Subscriber]{
    UniqueBy: record.Targets[inventory.Subscriber]{s.ProductID, s.Email},
})
```

Here existing subscriptions keep their tokens and only new subscriptions appear in added. To supply the product ID once for the batch, use [CreateFrom with the product’s subscriber association](AREL.md#creation-attributes-from-a-scope). To select the same key by its catalog name, replace the UniqueBy field with `UniqueIndex: "subscribers_product_id_email_key"`. Named indexes also carry expressions, collations and partial predicates from the generated schema. By default InsertAll skips conflicts on any unique key. Set Strict to true with no conflict target to surface every constraint violation. Use [UpdateSet and UpdateWhere](AREL.md#conditional-conflict-updates) for computed assignments and conditional updates. See the [bulk write rules](AREL.md#generated-bulk-writes) for upsert column selection, timestamps, versioning and native database behavior.

## Verification

```sh
go vet ./...
GRAIL_TEST_URL=postgres:///postgres go test -race -count=1 ./...
go test ./migrate -run '^$' -fuzz FuzzVersion -fuzztime 5s
```

Use a disposable local PostgreSQL installation with permission to create databases. The test URL must name a maintenance database in its path. Integration tests create and drop uniquely named databases and schemas. The schema and generator tests also need CREATE on the maintenance database. They skip when GRAIL_TEST_URL is unset.
