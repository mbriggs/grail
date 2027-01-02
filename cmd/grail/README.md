# Build a shop

Start with the [scaffold](../../README.md#scaffold-a-web-app). Run the following
commands from the shop root. PostgreSQL users should repeat
`DATABASE_URL="$GRAIL_APP_TEST_URL" bin/grail db:prepare` after migrations
and before running the generated request tests.

Run `go install ./cmd/grail` in a Grail checkout to have `grail` in every
directory. Inside an application, it runs the application's own `bin/grail`,
so the version in `go.mod` and the choice of database still apply. `grail new`
uses the checkout that the command was installed from. If your `GOFLAGS`
include `-trimpath`, install with `go install -trimpath=false ./cmd/grail`.
An application created before this works too. Its commands start a little
faster if you copy the script from a new application.

`lint` and `fmt` work from where you are. In `web`, `grail lint` checks
that directory, and file names are relative to it. This needs an application
whose Grail version has the installed command too.

From a subdirectory, `grail generate`, `grail server`, `db:*` and `jobs:*`
look upward for `grail.json` or `db/migrate` within the current Go module
and repository. Relative database paths resolve from that app root.
`new` and generators accept `--sqlite` before or after positional arguments.
Database commands take a filename after `--sqlite`.

## Keep generated records out of everyday edits

Use `grail new shop` or `grail new --sqlite shop`.
The command writes a `grail.json` that configures
[record collections](../../recordgen/README.md).
New applications set `"associations": true` on their records package, which
generates a field for each related record. Remove it if you don't want them.

`bin/grail g scaffold Product name:string` writes
`product.Input` in `domain/product/input.go` and `ProductsController` in
`web/controllers/products/products_controller.go`. Each resource gets its
own packages. Edit a product validation and Go can reuse the compiled
records, queries and other resources. Keep `queries.sql` alongside
`domain/records.gen.go`.

## Tell an agent about the application

A new application has an `AGENTS.md` for coding agents, and for people who are new to it. It says
where things are, which commands to run and how to add a field. Change it as you like. Grail
writes it once and never updates it.

## Format templates

Run `bin/grail fmt` on a file to preview the result. Pass a directory to
visit its `.grail` files recursively. The directory walk skips hidden
directories, `vendor`, `node_modules` and symlinks.

```sh
bin/grail fmt web/views/products/index.html.grail
bin/grail fmt -w web/views
bin/grail fmt --check .
```

`--check` without a path checks the current directory. Otherwise, with no paths
or with `-`, the formatter reads HTML from standard input. In a terminal,
`grail fmt` alone prints its usage. Editors can
pass `--stdin-filename notice.text.grail` to format a plain text buffer. Use
`-w` with paths to replace changed files in place. Use `--check` in CI
to list files that need formatting and exit with a nonzero status.

The formatter spaces Grail tags and expressions and indents existing HTML
and block lines by one tab per level. It keeps inline markup on the same
line and preserves indentation inside `pre`, `textarea`, `script` and `style`.
For `.text.grail` files it only formats Grail tags. It checks expression
syntax and block structure without loading the app or checking Go types.

## Lint Go and templates

Run `bin/grail lint` to check all `.go` and `.grail` files under the current directory.
It uses the same directory exclusions as `fmt`. Pass files or directories
to narrow the check, or use `-` to read an editor buffer from standard input.

```sh
bin/grail lint
bin/grail lint web/views
bin/grail lint --stdin-filename web/controllers/products/products_controller.go - < web/controllers/products/products_controller.go
bin/grail lint --stdin-filename notice.text.grail - < notice.text.grail
```

Lint leaves files unchanged and exits with a nonzero status on errors.
Diagnostics include a file, line and column. In templates, lint checks block
structure, local variable scope, expression syntax and supported operators.
The app compiler still checks Go types, method signatures and partial resolution.

Keep SQL in the domain. Lint flags SQL literals and direct database calls
in template expressions and presentation code. It recognizes `web`, controllers,
views, templates, helpers, filters, channels, handlers and middleware by
directory, package or filename suffix. Controllers can use typed model
operations and pass transactions.

| Diagnostic | What to change |
| --- | --- |
| `discarded-relation` | Keep the result of an immutable operation. Write `q = q.Where(...)` or chain the next call. |
| `transaction-escape` | Use the callback's transaction for reads and writes instead of the outer database handle. This covers `record.Transaction` and `db.Transaction`. |
| `filter-method` | A controller method named `Filter` or `BeforeFilters` never runs. Rename it to `Filters` so its access rules take effect. |
| `unused-action` | No route uses an exported method that looks like an action, so its page is a 404. Name it where the controller binds its actions. If it isn't an action, make it unexported. Lint looks only at controllers that bind their actions in the same package. |
| `view-database` | Load records before rendering. Pass the results to views and helpers, including methods on types ending in `Helper` or `Helpers`. |
| `query-in-loop` | Preload associations or fetch records in a batch before iterating. To test or count several conditions on the same rows, use `record.Matches` or `record.Counts`. |
| `unloaded-view` | Startup checks only the views passed to `LoadViews`. Rendering any other view returns 500. Load the page, view or resource form page named in the message. Lint follows local copies such as `page.WithLayout(...)`. It skips exported and imported views, which another package may load, so request those pages in a test. |
| `view-comparison` | A view can't compare a `*string` with `""`, or two values of different types, and an application with such a view doesn't start. Compare the values in Go, and give the view a `bool` or a method. The message names the line in the view. Lint follows `data` through fields, methods, loops and partials, but not into layouts, mail or what a form builder yields. Load every view in a test to catch the rest. |
| `unknown-field` | A name in `model.Field[Input, V]("name")` has to be the tag of a field of `Input`, whose type is of the same kind as `V`. Otherwise its message belongs to no field, and the form shows none. Lint checks structs with `form` or `db` tags, but no type parameter, as in a helper for several inputs. For a file that has no field, use `*multipart.FileHeader` as `V`. |
| `unique-message` | A form field is saved to a column with a unique index, and nothing in the package checks for the conflict, so a visitor who repeats a value gets a 500. After the save, check `IsUniqueConflict` and return an error for the field, as a scaffold with `sku:string:uniq` does. Save inside `record.Transaction`, which keeps a larger PostgreSQL transaction usable. Matching the index by name, as with `pg.Constraint`, counts too. Lint skips an index over several columns, some rows or an expression. |
| `unused-class` | No template, script or Go file mentions a class that a stylesheet has rules for, as after a rename in a template. Correct the name or remove the rule. Lint looks at attributes and quoted text, at names such as `active` in `{active: data.Current}`, and at the whole application even for a single stylesheet. A number at the end is ignored, as in `"step-" + n`. It can't find a class that's renamed in one place and still used in another. |
| `unset-variable` | A stylesheet reads `var(--name)` without a fallback, and nothing in the application sets that name, so the browser drops the declaration. Correct the name, set it or add a fallback. |
| `controller-layout` | Creating `web/controllers/` enables this check across the application, including packages outside `web/`. Nested Go modules opt in separately. Put every Grail controller there or in a subpackage, one per file. Keep `AvatarsController` and its methods together in `avatars_controller.go`. Small input and view types can stay alongside it. |
| `channel-layout` | Under `web/`, put handlers named `…Channel` returning `(actioncable.Channel, error)` under `web/channels/`. For example, put `roomMessagesChannel` in `room_messages_channel.go`. Nested directories are allowed. |
| `domain-dependency` | Keep presentation imports and HTTP request or response parameters out of domain packages. Lint recognizes `domain`, packages named `models` and record output directories in `grail.json`. Commands that only generate named SQL can import the web layer. |
| `partial-name` | Under `web/views`, prefix partial filenames with an underscore. For `{% render "avatar" %}`, use `_avatar.html.grail`. An ordinary page may coexist with the partial. |

For an intentional per-item query, put a comment directly above the call
with a reason, such as `//grail:ignore query-in-loop Check each reservation immediately before deletion.`
Use `//grail:ignore unloaded-view`, `//grail:ignore unknown-field` or `//grail:ignore unused-action` above a declaration in the same way, and `//grail:ignore unique-message` above the assignment.

In a stylesheet, `/* grail:ignore unused-class Highlight.js writes this. */` covers the next
rule, with everything inside it. `/* grail:ignore-file unused-class … */` covers the rest of the
file, as for a set of utility classes. Both work for `unset-variable` too. Lint skips stylesheets
in a `vendor` folder, `*.min.css` and the three that Lexxy installs.

Lint loads Go packages in the current build configuration, including unsaved
changes supplied with `--stdin-filename`. The first ten diagnostics need
resolved Go types. They can miss calls through wrappers or aliases. Outside
a module or when types are unavailable, lint still checks syntax, SQL and
domain dependencies. Go test files get syntax checks only.

## Scaffold fields and routes

The server and password worker call `internal/boot/database.go` to check
connectivity and pending migrations before serving work. Edit that file
to change pool settings. Both engines embed the migrations in
`db/migrations.go`. Keep only migrations and the initial `.keep` file
in `db/migrate`. If that directory exists at startup, Grail checks it
too, so a migration added since the build still blocks startup.
PostgreSQL binaries need `DATABASE_URL` and can run outside the checkout. Without one
they use `PGDATABASE`, together with `PGHOST`, `PGUSER`, `PGPASSWORD` and PostgreSQL's
other variables. `bin/grail` does the same and prints which database it chose. `PGHOST`
alone isn't enough, since it doesn't name a database.

A new application also has `cmd/migrate`, a small program that applies the migrations built
into it. Use it [where there is no Go or checkout](../../examples/guides/web/content/blog-deploy.md#build),
as in a container image. For an earlier application, generate a new one and copy
`cmd/migrate/main.go`. On SQLite it needs `GRAIL_SQLITE_PATH`. On PostgreSQL also copy `DatabaseURL` from its `internal/boot/database.go`.

For SQLite, run `bin/grail db:prepare` before starting either process.
The SQLite launcher and standalone binaries use `db/<environment>.sqlite3`.
Set `GRAIL_ENV` consistently when preparing and running the app. It defaults
to `development`. For example, `GRAIL_ENV=test bin/grail db:prepare` uses
`db/test.sqlite3`. An explicit `GRAIL_SQLITE_PATH` takes precedence.

The web server refuses to start without `GRAIL_ENV`. `bin/grail server` sets it to
`development`, so only `go run .` and a built server need it. The names are
`development`, `test`, `staging` and `production`. Staging needs the same settings as
production, but still limits who gets mail.

The server and worker also refuse a database that was prepared for another environment.
After you copy production's database for staging, or if a database got the wrong label,
change it once you're sure it's the right one:

```sql
UPDATE grail_metadata SET value='staging' WHERE key='environment';
```

An earlier application keeps its own `main.go` and `internal/boot/database.go`. To add the
checks, call `web.CheckEnvironment(os.Getenv)` in `run` and, on PostgreSQL, `migrate.CheckEnvironment`
before `migrate.Check`. On SQLite `migrate.CheckedSQLitePath` already compares the label.

To run SQLite outside the checkout, set `GRAIL_SQLITE_PATH` to the
absolute database path.

To [back up a running SQLite app](../../record/sqlite/README.md#back-up-a-live-database),
run `bin/grail db:backup NEW_FILE` with a fresh path in a private directory.
The copy includes application data and queued jobs.

For a private local session, `bin/grail server --debug-errors` includes
[error messages and database codes](../../report/README.md) from the
server and any `--worker` in the terminal. Messages may contain sensitive
data. Keep the default when sharing logs. The option requires development.

The listener defaults to `127.0.0.1:3000`. Use `bin/grail server -b 127.0.0.1 -p 4000` to change it. Setting `GRAIL_ADDR=:3000` listens on all interfaces. Interrupt or SIGTERM allows up to ten seconds for active requests to finish. The [health endpoint](http://127.0.0.1:3000/up) and `/up.json` report process liveness without querying the database. `/ready` asks the database too, for a [load balancer](../../web/README.md).

Visit [products](http://127.0.0.1:3000/products). The scaffold generates a SQL migration, an input model, seven controller actions, embedded templates, routes and a request test. Add rules to `Input.Validate` in `domain/product/input.go`. Scaffold fields are required. Use `:string` (the default) for a single line, `:text` for a textarea, `:integer` or `:bigint` for whole numbers, `:float` for approximate measurements, `:date` for a calendar day and `:boolean` for a checkbox.

Add `:index` for a lookup or `:uniq` for a unique index. For example, run
`bin/grail g scaffold Offer sku:string:uniq quantity:bigint:index rate:float lock_version:integer`
and `bin/grail db:migrate`. The database enforces uniqueness even on concurrent
writes. A duplicate SKU redisplays the field with a 422 response. The generated
model checks the PostgreSQL index name or SQLite table and column on the write
error. Other failures, including a failed rollback, still reach the error handler.

For an exact amount and an external identifier, run
`bin/grail g scaffold Charge total:decimal reference:uuid:uniq`.
PostgreSQL uses native `numeric` and `uuid` columns. SQLite scaffolds use
`TEXT` for both. The forms normalize equivalent inputs such as `1.20` and
`1.2` before checking uniqueness. On SQLite decimal text sorts lexically.
For arithmetic and numeric sorting on fixed-scale amounts, consider
`cents:bigint`. SQLite migrations also use `TEXT` for `:decimal`.
Use `:numeric` to request SQLite’s `NUMERIC` affinity explicitly. It can
round through floating point.

For a date and time, use `starts_at:datetime` or `starts_at:timestamp`.
PostgreSQL stores the former with a time zone and the latter without one.
SQLite uses DATETIME and TIMESTAMP. The generated forms display and interpret
both in UTC. An explicit offset is converted to UTC before saving. PostgreSQL
forms reject precision beyond microseconds. Use `:date` for a calendar day.

For optimistic locking, include `lock_version:integer` when scaffolding,
for example `bin/grail generate scaffold Order number:string lock_version:integer`.
The migration sets a required version with default zero. Edit and delete
forms submit the version the user saw. Invalid edits retain it. A stale
submission returns 409 even if the submitted values match the current row.
Missing, repeated or invalid versions return 400.

To enable optimistic locking on an existing table, add `lock_version BIGINT NOT NULL DEFAULT 0`
on PostgreSQL or `lock_version INTEGER NOT NULL DEFAULT 0` on SQLite in a migration and run `bin/grail db:migrate`. This regenerates records and
leaves your controller, input and templates alone. The `Destroy`
signature requires a version. Pass the hidden form value to both destroy
and update. It is an `int64` on both engines. Inside the write
transaction compare it with the locked row before checking for changes.
Keep it out of permitted attributes. When redisplaying errors, keep the
submitted version so a retry cannot overwrite someone else's edit.
Follow [the step-by-step edit](../../examples/guides/web/content/transactions.md#add-version).

A `lock_version` that may be NULL stays an ordinary column. The generated record says so in
a comment, and the command line warns when that comment first appears.

### Pages for an existing table

`bin/grail g controller Venues --from venues title notes` writes the controller, form,
pages and test that a scaffold would, from the table's generated records. It writes
no migration. The form changes the columns you name. Leave them out and the command
writes nothing, but suggests some and says which it kept back.

A duplicate in a unique column becomes a message beside it. `--under city` nests the
pages. The primary key must be an integer `id`. A column named after another table,
such as `city_id`, must hold its ID. If the column can be null, the list of cities starts
with a blank choice. For a table too long to list, remove its `Select` from `editor` and
the form asks for an ID.

If a new row needs a column that you left out, there are no New and Create actions,
and the generated test asks you to create a row. The index pages through every row, so if each
belongs to someone, start the controller's queries from theirs.

`bin/grail g controller Catalogue --from venues --only index,show title notes` writes
those two pages, which show the columns you name, and no form. Choose from `index`,
`show`, `new`, `create`, `edit`, `update` and `destroy`. Without `show`, the index is a
table of those columns. A table can have several controllers. A second one with a form
gets its own input package, such as `domain/catalogueform`.

`--member` and `--collection` add routes for one row or for the list:

```sh
bin/grail g controller Orders --from orders name --member approve:post --collection totals:get
```

Each gets an action. One for a row loads that row first, through its parent if the pages are
nested. A POST, PUT, PATCH or DELETE then answers 501 until you finish it, and a GET gets an
empty page. The generated test leaves them out.

Name a package too, as in `shop/orders --from orders`, to
[share a base controller](../../web/README.md#keep-several-controllers-in-one-package) with
the other pages there.

### Pages without a table

`bin/grail g controller Reports Overview DailyTotals` writes a page, an action and a
route for each name, such as `/reports/daily-totals`. `Index` or `Show` answers at
`/reports`. Each action returns what its page shows as `data`. For a write, add a
method to the controller and bind it in `Actions`. One such as Cancel, for a single
record, is an entry in `Member`.

`bin/grail g controller Devices --json Create TestDelivery` writes actions that only a
script calls. They read and answer JSON, and have no page. `Create`, `Update` and
`Destroy` answer at `/devices`, and other names take a POST at their own path. Fill in
each action's input struct.

If your application doesn't use `web/resources.go`, every form prints the routes to
add and leaves out the test.

### References

To associate reviews with products, run
`bin/grail g scaffold Review product:references body:text` and
`bin/grail db:migrate`. The scaffold adds a required, indexed `product_id`
pointing to `products.id` and a list of product names. The list comes from
`editor` in the controller, at one query per form. Narrow it there if some
visitors may not see every product. Show prints the name too when both tables
are in one package with associations on. A parent with no required `name` or
`title` column gets a number box for its ID, as does one that stores a password
or token.
`:belongs_to` is an alias. Use a parent with a generated 64-bit ID. The
generator stops before writing anything if no migration creates the parent's
table.

If a review only makes sense within its product, put it in the product's URL:
`bin/grail g scaffold Review author:string body:text --under product`. This
writes the same pages at `/products/{product_id}/reviews`. The controller loads
the product before every action and finds, changes and deletes only that
product's reviews. The product ID is not a form field, so a form cannot move a
review. With `lock_version`, deleting through the wrong product answers 409, the
same as a stale delete. The scaffold leaves the product's own page alone. Link to
the reviews from `web/views/products/show.html.grail`:

```grail
<a href="{{ view.Paths.Show(data.ID) }}/reviews">Reviews</a>
```

Nested pages follow the application's sign-in rules, so they are public until you
generate authentication. If some products are private, check in `setProduct` that
the visitor may see this one. To put the form and list
on the product page instead, see how the blog shows its
[comments](../../examples/guides/web/content/blog-comments.md).

The controller calls `in.Save(ctx, c.DB, id)`. The input accepts a
`record.DB`, checks the product and writes the review in one transaction.
Call `in.Save(ctx, tx, id)` to save as part of an existing `record.Tx`. A nested save adds a
savepoint, so the outer transaction can continue after a rejected one. Either way you get a
validation error on `product_id` if the parent is missing. PostgreSQL holds a key-share lock
on the product. SQLite uses the generated app's immediate write
transaction. When adding authorization, scope the lookup in the input
to products the current user may reference.

To put the table in another package than `domain`, name its folder, as in
`bin/grail g scaffold --in billing Invoice number:string product:references`. Grail adds
the package or the table to `grail.json`. `g model` takes `--in` too.
[The modules guide](../../examples/guides/web/content/modules.md) says when to split.

Find the input in `domain/review/input.go` under the package that owns the reviews. This
lets the input import both packages without a cycle. The generated
request test rejects malformed IDs. To exercise a successful write,
create a product in the test and submit its ID as `review[product_id]`.

Start with `web/controllers/products/products_controller.go`. The `products.Actions`
function registers four pages with `c.LoadViews` and connects all seven
actions with `web.BindActions`. `ProductsController` looks for a product layout before the application
layout. See `web/resources.go` for the URL. Run `go test ./web -run '^TestProducts$'`
to exercise the resource through the router.

The router builds one `ApplicationController` in `web/routes.go` and passes it to
each resource. Add shared dependencies there. Put public stylesheets beside
`web/assets/app.css` and refresh. The development server rebuilds the embedded assets.
The layout uses `StylesheetLinkTag("app.css")` to link the fingerprinted file.

Edit `web/views/products/show.html.grail` to change the product page. Shared helpers live in `web/controllers/application_controller.go` and the layout in `web/views/layouts/application.html.grail`. In development, refresh the page under `bin/grail server` to see template changes.
If a template fails on the first load, controllers using the affected views
return 503 before running actions. Read the error in the terminal, fix the
file and refresh. Later failed edits show the error in the browser until
you repair them.

The development server watches application Go files, `queries.sql`, `*.queries.sql`,
`web/assets` and any `.grail` template outside `web/views`, such as a mailer's. It regenerates changed SQL with the Grail version in your `go.mod`, even if that changed while the server ran, and builds the app and optional
worker before interrupting the running processes. Requests wait for the
build that includes your latest edit. If it takes over a second, the browser
shows a progress page and opens the real one when it's ready.

In development, `bin/grail server` gives the app and worker a
`SECRET_KEY_BASE` when you haven't set one: 32 random bytes written as 64
hexadecimal characters. Sign with it so that open pages and cookies keep
working after a rebuild or restart. Each app directory has its own key under
`grail/development-keys` in your user cache directory. Delete the files
there, or clear the cache, to get new keys. If the key can't be saved outside
the app, the terminal says why and that server uses a temporary key until it
stops.

Any value you set is passed on unchanged, even an empty one. Processes you
start another way don't get a key. An app should refuse to start in
production without one.

If a SQL or Go error stops the build, the terminal and browser show it. The
page reloads after the next build finishes. The previous processes keep
running but receive no requests until then. If the app or its worker builds
and then fails, for example because it panics while starting, the page shows
why. Save a Go file to start again. A form submitted during a failed build is
never sent to the app. Go back and submit it again. Other devices and requests
through a tunnel see that the build failed or the app stopped, but not why.

Template errors, unexpected errors and panics get a page too, with the
message, route and request ID. Build errors, template errors and panics show
the source around the failing line. A panic also lists the functions in your
app that led to it. Select one to see its source, or **All** to include
Grail and Go.

Go errors do not record the line they started on, so the page shows the
nearest place that Grail knows. If a handler calls `web.Failure`, that is
the call, with its trace. If a controller action returns the error, the page
shows where that method starts, because a returned error leaves no trace. An
error from a filter shows no source.

If an error wraps others, **Error chain** draws each one below the error
around it, with its type and any text it adds. Joined errors split into a
line each, and a star marks the innermost error on a line. The page's
headline shows the first of those in gold. Point at another step, or tab to
it, to see the words that it added. Where it can, Grail gives the code to
check for one, such as `errors.Is(err, sql.ErrNoRows)` or
`errors.AsType[*sqlite.Error](err)`. It doesn't know the names of your own
error variables. If a check can match several errors in the chain, Go
returns the first.

File names link to your editor. Grail reads `GRAIL_EDITOR`, then `VISUAL`
and `EDITOR`, and knows `code`, `cursor`, `windsurf`, `zed`, `subl`,
`mate`, `mvim`, `idea` and `goland`. For another editor that opens URLs,
set a pattern such as `GRAIL_EDITOR='editor://open{path}:{line}'`.
Terminal editors get plain file names.

When no route takes a request, the page suggests similar addresses and lists
the routes the app registered when it started, including those added directly
to a `ServeMux`. Each one shows the controller method or function that
answers it and the line that sets it up. Open
[/_grail/routes](http://127.0.0.1:3000/_grail/routes) to see the list at any
time. Filter it by address, method, handler or file. A real address such as
`/rooms/5` finds `/rooms/{room}`.

`bin/grail routes` prints the same list in the terminal. Add an
address to list only the routes that accept it, a method in capitals, or part
of a path, handler or file name. `--json` prints the route format that **Copy
JSON** uses:

```sh
bin/grail routes
bin/grail routes PATCH /products/5
bin/grail routes --json products
```

The command builds the app, starts it on a private address and stops it again.
The app therefore needs its database and runs its startup code, including any
writes, even while `bin/grail server` is running. The command works only in
development. If the app can't start, or no route matches, it fails and says
why.

Grail names a controller, such as `ProductsController (Edit)`, when a helper
supplies the action or hides its method. A handler mounted on a whole path can
have others that it doesn't show. For a method that the address doesn't
accept, it shows the ones that it does. This replaces your own not found page,
so open a missing record such as `/products/0` to see that one.

When Grail refuses a form with a 403, the page says why. The token may be
missing, out of date or after a file, the browser may not have sent its form
cookie, or the form may have come from another origin. Grail checks these
before it looks for a route, so the page also says if the form's address or
method is wrong. For a form from another origin, it leaves the address out.
For one that Grail refused before reading its fields, it can't check the
method. Scripts, other devices and production get the same short message as
before. Your own 403 responses stay as they are.

Below the error, the page lists the request's path, query and form
parameters, its headers and cookies, and the app's response headers. It
hides every cookie value, and any other value whose name looks private,
such as `password`, `token` or `email`. In links such as `Referer`, it
also hides path segments that look like random codes. Private data under
another name still shows.

**Copy for AI** and **Copy JSON** copy the same report as Markdown and as
JSON: the error, more of the code around each of your functions, the whole
trace, the request and the versions in `go.mod`. Both include your source.
After the app or worker stops, they can also hold its last lines of log
output, which Grail doesn't filter. Check them before you share them.

In the JSON, `kind` is `panic`, `application_error`, `template_error`,
`build_failed`, `app_stopped`, `worker_panic`, `worker_stopped`, `no_route`,
`wrong_method`, `form_refused` or `routes`. A hidden value has `"redacted": true` and a
shortened one `"truncated": true`. `errors_truncated`, `source_truncated`,
`trace_truncated`, `causes_truncated` and `routes_truncated` appear when a
list is incomplete. `causes` holds the error chain. `returned_by` names the
method that returned the error.

**Copy** beside the trace copies Go's own stack trace, which editors can read.

**Copy curl command** repeats the request from a POSIX shell. Hidden values
stay as `[FILTERED]`, so fill in the cookies and form token of a request that
needs them. Uploads name the original file, which must be in the current
directory. It leaves out only headers about the browser's connection. There
is no command when the page has only part of the request, or when curl can't
express it. **Copy request** copies the whole section with the same values
hidden.

The app may have saved changes before the error, so check before you submit
a form again. Only full page requests from this machine to a local host name
see the details. JSON, Turbo Frames and other clients get the app's own
response. Logs still omit error messages unless you pass `--debug-errors`.

The server listens on the public address and forwards to the app on a
private one. `web.Serve` reports that address through `GRAIL_READY_FILE`.
An app that listens another way must run with `--no-reload`. Use
`bin/grail server --no-reload` to disable automatic reloads. See [development reloads](../../web/README.md#development-reloads) for existing applications and deployment.

Try `bin/grail g scaffold Person email:string` followed by `bin/grail db:migrate`. This adds `/people` at the `// grail:resources` marker in `web/resources.go`. Keep the marker on its own line inside `registerResources`. The generator leaves `web/routes.go` alone so you can configure `web.App` and add your own routes there. [Nest resources and add endpoints](../../web/README.md#resource-routes) in that file. Grail checks the selected engine against the adapter in `internal/boot/database.go` before writing files and refuses to replace existing resource files. Migration regenerates `domain/records.gen.go` from the database. Keep custom behavior in separate files.

If a scaffold write fails, Grail attempts to remove the files it created and reports cleanup errors. Fix the cause and retry. Empty directories can remain. Avoid concurrent edits to the same files during generation.

At startup, `main.go` calls `boot.Wrap(pool)` once. Both `web.Routes`
and `ApplicationController.DB` use that same `record.DB`. The first
scaffold puts `requestDB(t)` in `web/application_test.go` so tests can
pass a single `record.DB` to both the router and the models.
SQLite tests use a temporary database with the shop’s migrations applied.
PostgreSQL tests can render an anonymous form and reject invalid input
offline. Set `GRAIL_APP_TEST_URL` to a dedicated, migrated test database
to exercise writes. If it is missing a migration, `requestDB(t)` stops the test
and names the command to run. [pgtest.Tx](../../testdb/README.md#roll-back-a-request-test)
rolls back each test’s writes. PostgreSQL sequences still advance.

Use [webtest](../../web/webtest/README.md) to keep cookies across requests,
submit the rendered form token and check redirects with the same handler
as the server. The generated resource and authentication tests use it.

Use `testapp.Records(t)` to give a generated model a private `record.DB`.
When a worker needs committed rows, pass the same `record.DB` to the worker
and the models. Each call to `testapp.Records(t)` gives you a private database. SQLite runs the embedded migrations once per test process
and copies the result for each call. On PostgreSQL, the role in
`GRAIL_APP_TEST_URL` needs `CREATEDB` for this helper. The
[mail delivery test](../../testdb/README.md) shows how to use a
separate role and check delivery on either engine.

## Test the application in a browser

```sh
bin/grail generate browser
```

This adds Playwright tests in `browser` and `bin/browser` to run them. Each test gets
its own web, worker and database. All the files are yours to edit.
[Browser tests](../../web/browsertest/README.md) explains them.

## Add Turbo, Stimulus and the Action Cable client

A generated app sends no JavaScript and its policy blocks scripts. To use Turbo
frames, streams or channels, run

```sh
bin/grail generate javascript
```

| File | What changes |
| --- | --- |
| `web/assets/turbo.min.js` | Turbo 8.0.23 and the Action Cable client in one module, with exports `Turbo` and `cable` |
| `web/assets/stimulus.min.js`, `stimulus-loading.js` | Stimulus 3.2.2 and the Rails controller loader |
| `web/assets/*.LICENSE.txt` | Their licenses |
| `web/assets/controllers/` | Your Stimulus controllers and the two files that start them |
| `web/assets/application.js` | Your script. It turns Turbo Drive off and loads the controllers. |
| `web/assets/live.js` | Refetches a frame when a [live page](../../turbo/README.md) connects |
| `web/importmap.go` | The names your scripts can import |
| `web/views/layouts/application.html.grail` | Calls `ImportmapTags()`, which loads `application.js` |
| `web/routes.go` | Builds the import map and allows scripts from `/assets/` |

There is no Node or build step. Add a controller with

```sh
bin/grail generate stimulus line_item
```

It writes `web/assets/controllers/line_item_controller.js`, which connects to
`data-controller="line-item"`. For `admin/menu`, use `admin--menu`. To use
another library, save its module in `web/assets` and add a line to `pins` in
`web/importmap.go`. See [import maps](../../web/README.md#import-maps).

With Drive off, links and forms outside a `<turbo-frame>` still load whole pages.
Inside a frame, Turbo sends them with `fetch` and expects a frame with the same
ID in the response. Put `data-turbo="false"` on the frame, or on one link or
form, to load a whole page instead. `target="_top"` also leaves the frame, but
Turbo then replaces the page itself, even with Drive off.

Other scripts in `web/assets` can `import {cable} from "application"`.
Importing `@hotwired/turbo-rails` alone would turn Drive on. Never serve
uploads from `/assets/`, since the browser now runs scripts from there. The
channels themselves need [server code](../../actioncable/README.md).

If you have edited the stylesheet link or the script policy, the generator leaves
the layout and routes alone and prints what to add to both. A controller with its
own layout needs `ImportmapTags()` there too.

An app that installed Turbo with an earlier version can run the command again to
add Stimulus and the import map. An unedited `application.js` is updated. An
edited one is kept and still works, since the map also covers
`./turbo.min.js`. Add `import "controllers"` to it when you want Stimulus.

Upgrading Grail doesn't change the bundle in your app. To take a newer one,
delete it and its license file and run the command again. It keeps
your `application.js`.

### Add a rich text editor

[Lexxy](https://github.com/basecamp/lexxy) 1.0.4 writes formatted text. Generate the JavaScript above first, then run

```sh
bin/grail generate lexxy
```

It copies the script, three stylesheets and their licenses to `web/assets`, and writes
`web/assets/controllers/rich_text_controller.js`. Put that controller on a textarea that holds HTML:

```grail
{{ f.Row("body", data: {controller: "rich-text"}) }}
```

The textarea stays in the form, hidden, and the editor writes into it. So the form doesn't
change, and it works without JavaScript. Stored HTML stays as it is until somebody edits it.
The script is 675 KB and loads only on a page with such a field. Add the two stylesheet links
that the command prints to that page.

The controller belongs to your application. `settings` at its top turns tables, code and images on and off,
and `data: {rich_text_options_value: "{\"tables\": true}"}` does so for one field. It dispatches
`rich-text:ready` with the editor in `event.detail.editor` and what Lexxy's script exports,
such as `Lexical`, in `event.detail.lexxy`. The field reports each edit with an
`input` event.

An application without `web/importmap.go` gets the script and the styles, and loads them itself.

What the browser sends is still a visitor's input, so clean it with
a [`richtext.Policy`](../../richtext/README.md#say-what-may-be-saved) when you save it. The
settings don't enforce anything, and Lexxy has buttons that no setting hides.

Lexxy drops classes, `span`, `div` and the `target` of a link, and it saves an
image as an attachment. Don't open HTML that needs those in it.

### Live updates

`bin/grail generate live` runs the command above, then adds the message table,
`web/streams/streams.go`, a `Streams` field on `ApplicationController`,
`GET /cable` and `CSRFMetaTags()` in the layout. With session authentication
installed, private streams check the visitor's session. If you installed
authentication later, follow the step it prints. As with JavaScript,
a customized app keeps its files and gets the missing steps. See
[live updates](../../turbo/README.md).

### Let other apps in

`bin/grail generate oauth` lets other apps act for your users with access tokens. It
needs session authentication. It adds

- a page at `/oauth/authorize` where a signed-in user confirms their password and
  allows an app, in `web/controllers/oauth_controller.go`
- a page at `/connected-apps`, linked from the account page, where they see the apps they
  allowed and disconnect them, in `web/controllers/connected_apps_controller.go`
- an API under `/api/` that takes nothing but those tokens, in `web/oauth.go` and
  `web/controllers/api`, with `GET /api/account` as an example
- `domain/oauth.go`, which decides whether apps may act for a user, and a call in
  `domain/passwords.go` that disconnects them when a password is reset
- a job in `cmd/worker/queues.go` that deletes expired tokens
- `cmd/create-oauth-client`, which adds an app, and `cmd/replace-oauth-secret`, which gives
  one a secret

Each file you have customized stays as it is, and the command prints the lines to add.

```sh
bin/grail db:prepare
export OAUTH_ISSUER=http://127.0.0.1:3000
go run ./cmd/create-oauth-client "Calendar" https://calendar.example/callback
```

The last command prints the app's `client_id`. Put flags before the name: `--confidential`
for an app that keeps a secret, `--machine` for a program without a user, `--scope` to
limit what it can ask for, and `--introspects` for a service that checks tokens. Then

```sh
go run ./cmd/replace-oauth-secret --keep 24h "$CLIENT_ID"
```

prints a new secret and nothing else. `--keep` is how long the old one still works, so
pass `0` for the first secret, or for one that leaked.

If you generated OAuth with an earlier version, run the command again. It adds the page,
its link and route, the second command and any new migrations. Where your code no longer
has the place for a line, it prints the line instead. It replaces `create-oauth-client`
only if you never edited it, and doesn't bring back a file you moved or removed. If
your pages need changes before you let in apps that describe themselves, it names them, and
[the guide](../../oauth/README.md#upgrade-the-pages) has the code.

Without `OAUTH_ISSUER` the pages and the API answer 404, and the account page has no link. With it, `/api/` takes precedence over any page of yours at the same
address. Run `cmd/worker` even if you have no other jobs, or expired rows pile up. See
the [oauth package](../../oauth/README.md) for scopes, disconnecting and tests.

### Let agents in

`bin/grail generate mcp` lets AI agents read and change the application for users who
allow it. Run `generate oauth` first. It adds

- a server at `/mcp`, in `web/mcp.go`, with limits for each address and connection
- `web/agents/agents.go`, which holds the scopes and the list of what agents can use
- `web/agents/account.go`, an example record, and a test in `web/mcp_test.go`
- `/mcp` as an OAuth resource, and a job that deletes old requests

A file you have customized stays as it is, and the command prints the lines to add. Run
`bin/grail db:prepare` afterwards. The server needs `SECRET_KEY_BASE` in production. The
[mcp package](../../mcp/README.md) shows how to add records and changes.

## Run jobs before authentication

Run `bin/grail generate worker` in a generated app, then `bin/grail db:prepare`.
The generator installs missing job migrations and creates `cmd/worker`.
Use `generate install job` if you only need the migrations.

Then add a job, or start with this command, which makes the worker too:

```sh
bin/grail generate job domain SendWelcome user_id:bigint
bin/grail generate job catalog/nightly Prune --every "0 4 * * * America/Toronto"
```

Run `bin/grail db:prepare` after the first job. Each writes the job in the package you
name and adds it to `cmd/worker/queues.go` at the comment `// grail:jobs`. Write what it
does in `Run`, which is empty at first. Give the struct a field for anything else it
needs, and set it in `queues.go`. One test runs the job by itself. The other, in
`cmd/worker`, fails if the worker doesn't know the job or its schedule. On PostgreSQL
both are skipped until you set `GRAIL_APP_TEST_URL`.

`queues` returns one `job.Runtime`. It runs the handlers, the jobs that wait for a time
or a retry, and the schedule. Keep every recurring task in its `Scheduler`, because a
second one would replace the first one's tasks.

A worker from an earlier version returns a `job.Worker`, which runs no schedules.
`generate job` updates it if you never edited its two files or added others beside them.
Otherwise it changes neither and prints the lines to add.

The runtime does more than that worker did, even if it only sends password mail. It looks
for due jobs every second, and writes to the database every minute to record that its
processes are alive. If a part of it stops with an error or a panic, the runtime logs that and
starts the part again after a second. The earlier worker exited, and left the restart to
whatever supervises it.

Run `go run ./cmd/worker check` to validate startup without processing jobs. An empty
worker reports where to add a job. Start it alongside the server with
`bin/grail server --worker ./cmd/worker`.

You can generate authentication first or later. It adds password mail to
the same worker and preserves existing registrations. If you started with
`generate worker`, leave its generated `main.go` unchanged until then.
The generator refuses to replace an edited entry point.

## Generate session authentication

In a fresh `grail new` app on either engine, run

```sh
bin/grail generate authentication
bin/grail db:prepare
if [ "${GRAIL_ENV:-development}" = test ]; then bin/grail db:generate; fi
if [ -n "${GRAIL_APP_TEST_URL:-}" ]; then
    DATABASE_URL="$GRAIL_APP_TEST_URL" bin/grail db:prepare
fi
go test ./...
```

The generator installs any missing job and email capture migrations. It
runs `go mod tidy` in the application module before publishing the session
filter and routes. If that command fails, fix the reported module error
and rerun `bin/grail generate authentication`. Earlier job migrations stay
in place.

The generator adds users, sessions, a sign-in page at `/session/new` and
an account page at `/session`. **Installing authentication requires sign-in
for existing and new actions that inherit ApplicationController.** To keep
the catalog public, skip `sign_in` on ProductsController. The generated
`web.WithID` bindings still check member IDs after the filters run.

```go
func (*ProductsController) Filters() web.Filters[*ProductsController] {
    return web.Filters[*ProductsController]{
        {Skip: "sign_in", Only: []string{"Index", "Show"}},
    }
}
```

Edits and future actions still require sign-in. The separate `session` filter
runs on every action. It sets `c.UserID` for a signed-in visitor and leaves
it zero for a guest, so a public page can still greet its owner. Authorize each operation separately. Direct HTTP
handlers such as webhooks keep their own access rules. Login can return
to a local GET path with its query. The app owns registration. Use HTTPS
in deployment and configure trusted proxies.

Use a new schema without existing users or sessions tables. Both belong
in one records package. The generator expects the `// grail:resources`
marker in `web/resources.go` and a `web.FormProtection` literal in the final
return statement of `registerResources`. It binds form tokens to the
session cookie, preserves other form settings, and refuses to overwrite
an existing `SessionCookie`. It adds the session and sign-in filters to
`web/controllers/application_controller.go`. Each controller that embeds
`ApplicationController` inherits both. The public exceptions are in
`web/controllers/sessions_controller.go` and
`web/controllers/password_resets_controller.go`. Edit these controllers and
`domain/authentication.go` directly. Record regeneration leaves them alone.

From the application directory, create the first account with a password
entered at the hidden prompt. Automation can supply one line on standard input.

```bash
go run ./cmd/create-user seller@example.org
```

The editable command calls `domain.CreateUser(ctx, db, email, password)`.
It checks the normalized address, hashes the password and inserts a user.
An existing address fails the unique constraint.

Use `domain.NormalizeEmail` for edits and lookups too. Sign-in and password
resets already use it. It rejects malformed UTF-8 and NUL, trims whitespace
and lowercases the address. Check address syntax separately. The unique
index compares stored values. Before importing older accounts, resolve any
[collisions after normalization](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#email-normalization).

Sessions expire after 24 hours, in the browser and on the server. `cmd/worker` deletes
expired ones.

Sign-in allows ten attempts from one address on the network every three minutes, and ten for
one email address every 15 minutes, wherever they come from. An encrypted cookie remembers
for 30 days who signed in or reset their password in a browser. The second limit counts
that browser on its own, so someone who guesses elsewhere can't lock them out. Anyone else
waits, or resets the password. Attempts are counted in one process. For several, set
`Limits` on ApplicationController to a [shared cache](../../cache/README.md).

The cookie needs `SECRET_KEY_BASE`: at least 32 random bytes, the same on every server. In
staging and production the server doesn't start without it. If you change it, browsers have
to sign in once more to be remembered, unless the old one is in `SECRET_KEY_BASE_PREVIOUS`.
Separate several with spaces. Don't keep one that leaked.

Passwords are stored with bcrypt at a cost of 12, which takes about a quarter of a second.
Change `passwordCost` in `domain/authentication.go` together with `nobodysDigest`, which makes
an unknown address take as long. In an application that you import users into, passwords keep
the cost they were stored with until they change, so those answers can be faster.
See the [session checks](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#editable-session-handlers) for coverage.

### Let people change their account

`bin/grail generate accounts` adds `/account`, where people change their password and email
address. It needs the generated authentication and adds no migration. The code is yours: the
rules are in `domain/accounts.go` and the pages in `web/controllers/accounts_controller.go`.

Sign-up is there but off. Set `AllowSignUp` in that controller to open `/account/new`. The
emails use the settings of password resets below. Without `RESET_KEY` only the password can
change.

The generator adds its links, mail job and previews to files you may have edited. It leaves a
customized file alone and prints what to add. [The guide](../../examples/guides/web/content/accounts.md)
has the rules and the usual changes.

### Enable password resets

Install the job migrations once, as above. With no `RESET_KEY` the shop
omits the reset routes and link, and the worker logs a warning and runs your
other queues. With a key, the worker also needs `RESET_ORIGIN`, `RESET_FROM` and
a mail destination, and stops if one is missing.
A nonempty key must encode exactly 32 bytes in hex. Both processes
reject invalid keys at startup without printing them.
To move recovery to another URL, change `PasswordResetPath` in
`domain/password_mailer.go`. Routes, forms, redirects and email links
share this path. Links already sent still point to the old URL.

Run `go run ./cmd/mailers` to [preview the reset email](../../examples/guides/web/content/email.md#preview)
on loopback with a synthetic link. This command needs no database or key.
Switch between HTML, Plain text and Headers. Edit a template in
`domain/password_mailer` and refresh to see the change.

To try local mail capture, run these
commands from the app root. Replace the origin with your HTTPS endpoint.

```sh
export RESET_KEY="$(openssl rand -hex 32)"
export RESET_ORIGIN=https://shop.example.org
export RESET_FROM="Shop <support@example.org>"
export MAIL_OUTBOX="$(mktemp -d)"
go run ./cmd/worker check
bin/grail server --worker ./cmd/worker
```

`RESET_FROM` accepts a single mailbox with an optional display name.
The worker uses its ASCII domain for reset email IDs.

New applications use `cmd/worker`. Existing `cmd/passwords` commands keep
working at their original path. Register additional polls in `queues` so
both startup and `check` validate them. `queues` also receives the mail delivery,
so a job can pass `mail.Send` to its own mailer. Without `MAIL_OUTBOX` or
`SMTP_ADDRESS` a send returns an error and the job retries. See [the jobs guide](../../examples/guides/web/content/jobs.md#worker).

Use `--worker` with one local Go command. Grail builds both commands before
starting either. Ctrl-C or SIGTERM to the CLI interrupts both. When either
exits, the CLI interrupts the other and waits up to 15 seconds before killing
a stuck child. A failed child makes the command fail. While reloading, it
doesn't: the CLI shows the error in the browser, waits for an edit and starts
both again. Use `--no-reload` in a script that needs the failure. Run
`bin/grail server` alone for HTTP only. In production, supervise the compiled
commands directly if you need independent restarts.

Share the same dedicated key and database between the server and workers.
Keep the key stable across restarts. Replacing it invalidates outstanding
links. The worker uses the configured origin even when a request supplies
a different Host. Visit `/passwords/new` and enter the first account's
email. Read the resulting multipart `.eml` in the private outbox. Keep
that directory outside the web root and remove test messages after use.

For a local test account on the default loopback server, leave
`RESET_ORIGIN` set to an HTTPS origin. Open the file in a mail reader
so it decodes the link across line breaks. Copy just the
`/passwords/…/edit` path from the decoded message and append it to
`http://127.0.0.1:3000` in the same local test environment. Submit a
new password. The old session should require sign-in again. Use the
original HTTPS link for deployed accounts.

To trace a reset, match the POST response's `X-Request-ID` to
`request_id` in the password worker log. Retries keep the same ID.
`web.App` assigns the ID before handling a request so error reports include it.

For SMTP, unset `MAIL_OUTBOX`, set `SMTP_ADDRESS` to the relay host and either
`GRAIL_ENV=production` or [`MAIL_ONLY_TO`](../../mailer/README.md#mail-outside-production). Then
[check the compiled worker](../../examples/guides/web/content/blog-deploy.md).
The generated worker already supports STARTTLS and implicit TLS. Use `message.ID` for retry deduplication. Keep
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
processes.

## What to keep when upgrading

[Rehearse the upgrade](../../examples/guides/web/content/upgrades.md) against
a restored database. Keep the CLI and library on the same revision and
review changes to generated records separately from editable scaffolds.

## Keep the command out of vendor

The command works with both databases. The `tool` line in `go.mod` therefore makes
`go mod vendor` copy SQLite too, which adds about 150 MB to a PostgreSQL shop. If you
vendor, give the command a module of its own:

```sh
version=$(go list -m -f '{{.Version}}' github.com/mbriggs/grail)
go mod edit -droptool=github.com/mbriggs/grail/cmd/grail
mkdir -p tools/grail
(cd tools/grail && go mod init tools/grail)
```

If `go.mod` has a `replace` line for Grail, add it to `tools/grail/go.mod` now. A relative
path there starts at `tools/grail`. Then add the command:

```sh
(cd tools/grail && go get -tool github.com/mbriggs/grail/cmd/grail@"$version")
go mod tidy && go mod vendor
```

At the end of `bin/grail`, build the command before the last line, and replace
`go tool grail` in that line with `tmp/grail`. Leave the rest of it, such as `--sqlite`:

```sh
GOFLAGS=-mod=readonly go build -C tools/grail -o "$PWD/tmp/grail.$$" github.com/mbriggs/grail/cmd/grail
mv -f "tmp/grail.$$" tmp/grail
exec tmp/grail "$@"
```

Ignore `tmp` in Git. From now on, update Grail in both modules together, since generated
code has to match the library.

## Use a module proxy

Once your Go proxy serves Grail, you can create a shop without a checkout. Set `VERSION` to an available module version and leave `GRAIL_ROOT` unset. The generated shop pins both the library and `go tool grail` to that version. We have [tested this with a local proxy](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#public-imports). A public release is still pending.

```sh
go run github.com/mbriggs/grail/cmd/grail@"$VERSION" new --module example.com/shop shop
cd shop
```
