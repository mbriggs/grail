# Browser requests

Start with the [routing guide](../examples/guides/web/content/routes.md),
[forms](../examples/guides/web/content/forms.md) and
[pages](../examples/guides/web/content/pages.md). Use
[webtest](webtest/) to exercise the same handlers from Go.

## Listen for requests

Call `web.Serve(ctx, server)` to listen until cancellation. Pass shutdown
hooks after the server for application-owned connections, as in
`web.Serve(ctx, server, sockets.Shutdown)`. The hooks run concurrently
with HTTP shutdown and share its ten-second deadline.

Build the handler once at startup. The generated `web/routes.go` passes
`os.Getenv` to read deployment settings and enables local health probes.
Use a separate mux for public endpoints that bypass form protection.

```go
public := http.NewServeMux()
public.Handle("GET /assets/{name...}", assets)
return web.App{
    Env: os.Getenv,
    Health: true,
    Public: public,
    Scripts: &web.ScriptPolicy{},
}.Handler(mux)
```

To run a handler around every browser route, such as a limit on requests, set
`Wrap: slowDown` and pass the mux itself to `Handler`, so that `grail routes` can still
list it. `Wrap` doesn't cover `Public` or `API`.

The app assigns request IDs, reports errors and sets security headers
for all routes. GET and HEAD on `/up` and `/up.json` run before deployment
checks so local probes can omit forwarding headers. Set `GRAIL_ALLOWED_HOSTS`
to a comma-separated list of exact host names. An entry with a port accepts
only that port. Set `GRAIL_TRUSTED_PROXIES` to the proxy CIDRs. With
`GRAIL_ENV=production` or `staging`, both settings and HTTPS are required. The
other names are `development` and `test`, and any other name stops the app. Leave Env
nil in isolated tests to accept any host and trust no proxies.

Call `web.CheckEnvironment(os.Getenv)` first in `main`, as generated applications do. It
also refuses an unset `GRAIL_ENV`, which App can't do. Without that call, a server
behind a proxy that isn't listed only logs a warning at the first such request.

`/up` says that the process runs, and never asks the database. Otherwise an outage of the
database would get every process restarted. Point a load balancer at `/ready`, so that it
stops sending requests to a process that can't serve them:

```go
web.App{
    Health:  true,
    Ready:   func(ctx context.Context) error { return record.Ping(ctx, db) },
    Release: release,
}
```

GET and HEAD on `/ready` answer `ready`, or 503 and `unavailable`, before the host check as
well. The error goes to the reports at most once a minute, and never to the caller. A check
has two seconds. Its result counts for a second, however many ask. In a test that
changes the database, build a new handler to ask again. `Release` is optional. It
turns the answer into `ready <release>`, so that a deploy can tell which version runs, and
anyone else can too. `record.Ping` doesn't notice a missing table or a full disk.

Check the returned error before serving. Set `http.Server.Addr` from
`os.Getenv("GRAIL_ADDR")` in main. An empty address defaults to
`127.0.0.1:3000`. In production `Serve` then logs a warning, because nothing outside the
machine or container can reach that address. `grail check --deploy` prints it as well.

## Restrict page scripts

Wrap pages in `ScriptPolicy{}.Handler`. Keep scripts external or use the
request nonce for trusted inline code. A nonce belongs to one response.
Keep nonce-bearing output out of shared caches.

## Public assets

Load a dedicated public directory at startup. Use the same asset snapshot
for generated URLs and served bytes. Fingerprints identify original
content. Request the identity encoding for byte ranges. See the
[assets guide](../examples/guides/web/content/assets.md).

## Import maps

`grail generate javascript` [sets this up](../cmd/grail/README.md#add-turbo-stimulus-and-the-action-cable-client).
`Pins` name the modules that scripts can import. The value is a file in your
assets, a folder ending in a slash, or an `https` URL.

```go
app.Importmap, err = web.NewImportmap(assets, web.Pins{
    "application": "application.js",
    "controllers": "controllers/",
    "chart":       "vendor/chart.min.js",
})
```

Call `ImportmapTags()` in the head of the layout, before any other module. It
writes the map, preloads the pinned files and loads the script pinned as
`application`. Every module gets a fingerprinted URL, including one reached
through a relative import such as `./menu.js`.

Pass the same map to `ScriptPolicy{Importmap: app.Importmap}`. The policy then
allows that exact map by its hash. Other inline scripts stay blocked. To load a
pinned `https` URL, also add its directory to `Scripts`.

## Scaffolded forms

Declare the editable fields on a separate input struct. The generated
record supplies initial values for edits.

```go
type ProductInput struct {
    Name string `form:"name" label:"Name"`
    Description string `form:"description" label:"Description" control:"textarea"`
}

var productFields = web.RecordForm[Product, ProductInput]("product")
```

Each tagged input must match the record's Go field name, type and
`db` tag. Grail checks that contract at setup. Leave server-owned fields
off the input. Call `productFields(target, row, request)` to get both
the form and the typed input. Use a nil request to display the initial
values. Call `f.AddErrors(in.Validate())` to include domain errors,
then `f.OK()` to check parsing and domain errors together. Errors you
already added stay on the form.

`RecordForm` accepts strings, booleans, calendar dates, signed integers
(`int`, `int16`, `int32`, `int64`), finite `float64` values and pointers
to those types. For example, `Notes *string` with `control:"textarea"`
clears to nil when the submitted value is empty. Omitting a nullable
control or repeating its name is a form error. A nullable boolean uses
a text control for true, false or blank. Partial updates through
`params` keep their existing omission and JSON null rules.

For a time of day as well as a date, declare
`StartsAt time.Time` with `form:"starts_at" label:"Starts at (UTC)" control:"timestamp"`.
The native date and time input uses UTC, or the zone of `FormTarget.WithZone`, which a
controller sets in its `Form` method. A value with an explicit offset,
more than three fractional digits or a parse error uses a text input so
the browser keeps it intact. Plain `time.Time` means a calendar day.

`web.FormPages("products", (*ProductsController).find, productFields)`
uses the same lookup for editing and for checking access before redisplay.
The scaffold registers pages with `c.LoadViews(index, show, pages.New, pages.Edit)`
and passes each page’s `Run` method alongside the writes to `web.BindActions`.
To customize one action, replace its entry in `web.Methods`.
To migrate an existing `BindPages` call, keep its writes, custom actions
and middleware. Move the four reads into the same literal as the writes.

```go
c.LoadViews(index, show, productForms.New, productForms.Edit)
return web.BindActions(c, web.Methods[*ProductsController]{
    Index: index.Run,
    Show: show.Run,
    New: productForms.New.Run,
    Edit: productForms.Edit.Run,
    Create: (*ProductsController).Create,
    Update: web.WithID((*ProductsController).save),
    Destroy: web.WithID((*ProductsController).Destroy),
}, web.HTMLOnly)
```

Keep `WithVersion` on versioned handlers. Existing `FormPages` calls still
work. If you spell out `ResourceForms[P, T]`, add the page type as its third
argument, usually `Form[T]`. For a custom layout, `f.Row("name")` writes one
field by its form tag, including its submitted value and error. See [the forms guide](../examples/guides/web/content/forms.md).

When a form needs choices or localized copy, use
`web.FormPagesWith("products", (*ProductsController).find, productFields, (*ProductsController).editor)`.
The editor method takes `(ctx context.Context, current domain.Product, f web.Form[domain.Product])`
and returns page data and an error. For New and rejected creates, `current`
is the zero value. For Edit and rejected updates it is the row returned by
`find`. Use it for read-only information such as the saved product name.
Existing editor methods can add `_ domain.Product` before the form.
Use the supplied form to preserve raw values, errors and versions.
See [Stockroom](../examples/store/web/controllers/products_controller.go).

For a single select, list the choices in the editor with
`web.Options(categories, func(c domain.Category) (any, string) { return c.ID, c.Name })`
and check the error from `f.Select(domain.Items.CategoryID, choices)`.
The standard control preserves the submitted value even if it disappears
from the choices. To show a label such as “Unavailable” for a missing
category, read the raw value with `f.Field("category_id")` and include
one option with that value and label before calling `Select`. Validate
the choice when writing the record.
See the [inventory editor](../cmd/grail/testdata/inventory_controller.go).

* Call `f.AddErrors(in.Validate())`. If `f.OK()` is false, return `pages.Invalid(c, ctx, f)`.
* After creating or updating a record, return
  `pages.AfterSave(c, ctx, f, redirect, err)`. A write can reveal a
  validation error, such as a duplicate barcode. Return it as
  `model.Errors[T]` from the model. The form keeps the submitted values
  and shows the issue with status 422.
* After a deletion, use `pages.AfterWrite(redirect, err)`. There is no
  form to redisplay.
* For a form inside another page, such as a review form on a product page, call
  `saved, err := f.Save(in.Validate(), write)`. It runs `write` only when the
  form is valid and puts its validation errors on the form. If `saved` is false
  and `err` is nil, show that page again with
  [its `Again`](../examples/guides/web/content/forms.md#embedded) and status 422.

Both methods return the redirect on success. Set
`pages = pages.WithConflict(stale)` to return 409 when a write fails
with your stale record error. For a submitted edit, `AfterSave` checks
access again and renders the edit page with `data.Stale` set. The form
keeps the submitted values and version. Show the reader what they tried
to save and link to `data.EditorPath()` to review the latest version.
The [transactions guide](../examples/guides/web/content/transactions.md#stale)
shows this. A stale deletion gets a short text response.
Database and cleanup failures still reach the error handler.

## Nested collections

Use `ChildRecordForm` for a collection of records with integer IDs. As in
`RecordForm`, tags on a separate input type choose the editable columns.
The input can have a `Validate() model.Errors[Item]` method. With a pointer
receiver it can normalize the bound values before the binder compares them
with the loaded row. Omit the Remove label to disallow deletion.

```go
var items = web.ChildRecordForm[Item, ItemInput](web.ChildOptions{
    Name: "items", Limit: 32, Remove: "Remove item",
})

// Inside the write transaction, after loading this order and its items.
var issues model.Errors[Order]
rows, err := items.Parse("order[items]", order.Items, r, &issues)
if err != nil {
    return err
}
```

Pass nil for the initial request. For a submission, check `issues.Err()`
before writing anything. Each row has its original record, parsed Input,
Changed and Remove flags, and a Form for redisplay. The [pack editor](../examples/sqlite/packs.go)
includes [barcodes](../examples/sqlite/barcodes.go) in its Nested option,
then calls Bind on each pack's barcodes. Validation errors keep their
submitted positions, such as `packs[1].barcodes[0].code`.

An index groups fields and determines the order of submitted errors.
Only an ID matched against the parent's authorized rows identifies a record.

Pass the complete authorized collection to `Parse` or `Bind` inside the write
transaction. The binder keeps existing rows in display order, rejects
unknown or repeated IDs and preserves omitted fields. Blank additions and
deletions count toward submission limits. Bind descendants with `Nested`
even when removing their parent so that ownership checks still run.
The application validates domain values and saves changes in the same
transaction. Return parsing errors to `web.Failure`. Malformed fields,
duplicates and excess rows return 400 (`params.ErrIndexed`). An ID missing
from the authorized collection returns 409 (`params.ErrRowConflict`),
whether the record was removed or belongs to another parent. With that error
you also get the remaining rows as typed, so you can show the page again.

If you pass nil for the issues, a mistake in a row comes back as an error with status 422.

In the template, `FieldsFor(row)` adds the row's hidden ID beside its first control. `FieldsFor(row.Form)`
doesn't, for a page that writes its own.

For a table whose rows aren't records, use one struct of your own for both types. It
needs an integer `ID` and no `db` tags. `EditOnly` refuses rows without an ID. See
Stockroom's [stock count](../examples/store/web/controllers/stock_count_controller.go).

## Scalar form fields

`RecordForm` uses the input struct to determine which controls to display
and bind. Pass nil for display and a parsed request for submission.
A complete control requires a value. A checkbox needs a hidden 0 before
the optional 1. Add domain errors, then check `Form.OK` before saving.
Invalid submissions retain the entered text for correction.

For a partial edit, apply [a permitted selection](../params/README.md#request-structs)
with `web.Edit`. Omitted fields retain their previous values.

### Files and secrets

Declare an upload beside the form's columns, with its size limit.

```go
f, in := productColumns(target, row, r)
in.Photo = f.File("photo", "Photo", 5<<20)
```

`Photo` is a `*multipart.FileHeader` without a form tag, and nil when nothing was
chosen. `f.Rows()`, `f.Row("photo")` and `f.Field("photo")` then work as for any
column, and `FormWith` makes the form multipart. A file that is too large, or one of
several, returns 422 with a message beside the field. For a mistake that you find, call
`f.AddError("photo", message)`. The browser can't fill the file
in again, so the visitor chooses it once more. Store it after `f.OK()`.

Keep secrets out of redisplay. The whole request has its own limits, which must
leave room for the file. Set them with `MaxBytes` and `MaxMultipartBytes`. The server
stops reading a request after 30 seconds. If your files take longer to send, set
`UploadTime`, such as `10 * time.Minute`. It covers only forms with files and a valid
token, and a sender that is silent for 30 seconds is still cut off. Anyone can get a token
from a page with a form, so strangers have that long too. `MaxUploads` bounds
concurrent multipart parsing and handling, with a default of eight requests. One address
gets at most half of them. Set `MaxUploadsPerIP` to change that, for example to
`MaxUploads` if most people share an office's address.
Put the authenticity token before files in the first 64 KiB of the form,
or send it in the `X-CSRF-Token` header. Grail checks it before spooling
uploads to temporary storage.

### Accept JSON and forms on the same write

Use `JSONOrForm` inside form protection. Pass the resulting input to
`Edit` or `Permitted`. Body values and query values are separate.
See [`params`](../params/README.md#partial-edits).

### Read nested JSON

`web.ReadJSON` decodes a script's request into a struct, with its own size limit. It
works outside form protection too, for an API that uses tokens.

```go
type subscription struct {
    Endpoint string `json:"endpoint"`
    Keys     struct {
        Auth string `json:"auth"`
    } `json:"keys"`
}

func (*DevicesController) Filters() web.Filters[*DevicesController] {
    return web.Filters[*DevicesController]{{Rescue: web.JSONErrors[*DevicesController]}}
}

func (c *DevicesController) Create(ctx context.Context) (web.Response, error) {
    in, err := web.ReadJSON[subscription](c.Request, 16<<10)
    if err != nil {
        return nil, err
    }
    return web.Head(http.StatusNoContent), c.Push.Register(ctx, c.DB, in.Endpoint)
}
```

Malformed JSON becomes a 400, a body over the limit a 413 and another media type a
415. `JSONErrors` answers those, and any other 4xx from `web.ErrorStatus`, with
`{"error": "..."}`, and a [`ThrottleError`](#say-when-to-try-again) too. Any other error is
reported as usual, and answered with a 500 in JSON that doesn't say what broke. Panics and
failed rollbacks are answered as on any page, so a script should look at the status first. A missing name leaves a zero value, so check what you need.
Inside form protection, the script sends the page's token in `X-CSRF-Token`.
`grail generate controller Devices --json Create` writes this shape.

### Keep several controllers in one package

Put the pages of one area in one package when they share a base controller.

```sh
grail generate controller billing/invoices index show --member approve:post
grail generate controller billing/refunds new create --collection preview:post
```

`--root` makes a page at the package's own address, such as `/billing`. It is about no
one record, so it has no index and its routes have no ID:

```sh
grail generate controller billing/overview --root show --member refresh:post
```

The first command above makes the `billing` package, with a `BillingController` and a
`Register` that the application's routes call. Both controllers start from that base, so
give it the services and filters that they share. The pages answer below
`/billing/invoices` and `/billing/refunds`.

A package can have more bases, each in a file of its own. Name another base with `--base Outreach`, or start from the application's own controller
with `--base Application`. If the base
needs a service, build it in `Register` and pass it to the function that the generator
wrote:

```go
func Register(root web.Routes, app controllers.ApplicationController, desk outreach.Desk) {
    b := AudienceController{ApplicationController: app}
    registerPeople(root, b)
    o := OutreachController{AudienceController: b, desk: desk}
    registerLetters(root, o)
    // grail:controllers
}
```

The generator adds its line at `// grail:controllers`. Without that comment, or if the
function has no such base, it prints the line instead.

The actions are empty. A page shows a heading and the buttons for its writes, and a write
answers 501 until you replace it. The generated test opens every page and presses every
button. If the application has sign-in, it opens the pages signed out as well, unless
their base skips `"sign_in"` or the application's own filter has an `Only` or `Except`. It
isn't written if the routes still have to be connected by hand.

`--from` writes the pages of an existing table, as it does
[outside a package](../cmd/grail/README.md), with the same flags:

```sh
grail generate controller billing/payments --from payments --only index,show amount
grail generate controller billing/lines --from lines --under invoice title
```

The pages of the second answer at `/billing/invoices/{invoice_id}/lines`. In a package
named `invoices` that would be `/invoices/{invoice_id}/lines`, because the package
already names the parent. The command makes only the pages of the lines. An
invoice's own pages are a controller of their own.

### Read an upload

Check `SingleFile` or the permitted file header and finish reading before
the request returns. For raw uploads configure a positive per-route
`StreamLimits` entry, send `application/octet-stream` and `X-CSRF-Token`,
authorize before reading and handle read errors. See
[the files guide](../examples/guides/web/content/files.md).

`web.OpenFile(c.Request, "image", 25<<20)` opens the one file in a field. Return its
error for a 400 or 413, or look for `web.ErrNoFile`. A large file is read from disk, not
held in memory. `SingleFile` gives the sender's file name and type as well.

Form protection reads browser forms. In a public or API action, call `ReceiveUpload`:

```go
func (c *PicturesController) Create(ctx context.Context) (web.Response, error) {
    done, err := web.ReceiveUpload(c, c.Uploads, web.ReceiveOptions{MaxBytes: 26 << 20, Time: 10 * time.Minute, PerIP: 4})
    if err != nil {
        return nil, err
    }
    defer done()
    file, err := web.OpenFile(c.Request, "image", 25<<20)
    if err != nil {
        return nil, err
    }
    defer file.Close()
    return web.Head(http.StatusCreated), c.Pictures.Save(ctx, file)
}
```

`Uploads` is a field of your own that holds one `web.NewUploadLimit(n)` for all requests. A full one answers 503 at
once. `Time` lets a slow phone take longer than the server allows other requests, but a
sender that is silent for 30 seconds is cut off. Once the file has arrived, the answer has
the server's `WriteTimeout`. Slower work still finishes, but its answer is lost. `PerIP` counts an IPv6 `/64` network as one address.

### Let other sites call an API

A browser keeps the answers of Public and API routes from scripts on other sites. List
the sites that may read them in `web.App`:

```go
CORS: []web.CORS{{
    Paths:   []string{"/custom/"},
    Origins: []string{"https://shop.example"},
    Headers: []string{"Idempotency-Key"},
    Expose:  []string{"X-Request-Id"},
}},
```

A path covers everything below it if it ends with a slash, and only itself if not. An
origin has no wildcard, path or final slash. Other paths keep their behavior, so another
site can still send them a plain form. Browser routes are never opened. `Content-Type` can
always be sent, and `Retry-After` always read. A write from a site that isn't listed gets
a 403. A read still answers, since images and links need it, but that site's scripts
can't see it. Cookies are never allowed. Programs that aren't browsers get through, so
authenticate as before. `AllowOrigin` takes a function, such as one for development ports.

## Resource routes

Register resources in the application's `web/resources.go`. Use explicit
actions and let the route determine the parent IDs. Check the association
in the query as well as the route. See
[the routing guide](../examples/guides/web/content/routes.md).

Give a resource more actions in its controller. `Resources` registers them, so the route
file stays as it is.

```go
return web.BindActions(c, web.Methods[*ProductsController]{
    Index: index.Run, Show: show.Run,
    Member: web.Custom[*ProductsController]{
        "POST archive":   web.WithID((*ProductsController).Archive), // POST /products/{id}/archive
        "DELETE archive": web.WithID((*ProductsController).Restore),
    },
    Collection: web.Custom[*ProductsController]{
        "GET export": (*ProductsController).Export, // GET /products/export
    },
})
```

Filters select these actions by the same key, as in `Only: []string{"POST archive"}`.
A filter in an embedded controller can name a route that only the parent has. Startup
checks that name when the parent itself is bound.
A singular `Resource` takes only `Member`. If you copy single handlers into
`web.Actions`, these actions aren't registered. For a route outside the
resource, name the action in `Custom` and pass `actions.Custom("Name")` to the router.

## Finding a controller and its views

Follow the route to its action, then the action's page binding to the
template. Keep request preparation in controllers, persistence in the
domain package and rendering in views.

## Controller actions

Embed `Controller` by value. Keep request state on the request's controller.
Return typed data or an error. Use ordinary HTTP handlers for streams and
other responses that must own their commit point.

### Client errors

Return an error to let `web.Failure` handle it. A missing row becomes a
404, and a missing, repeated or malformed value from `ParamText`, `ParamInt64` or
`FormIDs` a 400. Unknown failures reach the error reporter. For a custom response
body, switch on `web.ErrorStatus(err)` and return the original error in
the default case. See [Stockroom's JSON edit](../examples/store/web/controllers/product_updates_controller.go).

Map application errors once when several actions use the same responses.

```go
var rejected = web.ClientErrors{
    inventory.ErrStale: http.StatusConflict,
    accounts.ErrForbidden: http.StatusForbidden,
}

// Inside an action after the write
if err != nil {
    return rejected.Respond(err)
}
```

`Respond` sends an empty response for a mapped error. Use
`rejected.Status(err)` to select a redirect or a page yourself. For a
malformed field, `web.InvalidInput(err)` returns a bare 400. For an alert,
`web.ValidationMessage(err, allowed...)` selects only the text of a
known error, even if the wrapper includes private details. These helpers
leave failed rollbacks and errors with multiple causes unhandled.

When every action answers an error the same way, declare it once with
[a Rescue filter](#answer-an-error-in-one-place).

### Controller filters

Use `BindActions` to apply shared preparation. A redirect or rejection
halts dispatch. Direct handlers own their access checks. Pass HTTP
wrappers after the methods in the order they should run. For example,
`web.BindActions(c, methods, requireSession, web.HTMLOnly)` checks the
session first. Controller filters run inside the wrappers.

Return `c.Redirect(path)` for a local redirect. GET and HEAD default to 302
and other methods default to 303. To override the status, use
`c.Redirect(path, http.StatusTemporaryRedirect)`.

Use `web.WithID((*ProductsController).Show)` for a route with `{id}`. The action's ID can
be an `int64` or, for an older table, an `int32`. One that the type can't hold is a 404.
For a named parameter such as `{room}`, use `web.WithPathID("room", (*RoomsController).timeline)`.
Both adapters also work in a filter’s `Before` slot. Campfire
[binds the room](../examples/campfire/web/controllers/room_scoped_controller.go)
after authentication, then [binds the message](../examples/campfire/web/controllers/messages/messages_controller.go)
only for actions that need one. An invalid ID stops the filter chain.
The domain still checks membership.

A filter can only name actions bound with its own controller. One inherited from a
parent can also name a standard action or a method of that parent, and does nothing in
a child that doesn't bind it. Any other name stops the application at startup.

### Limit requests

`web.Limit` counts requests from one address, or from one /64 network with IPv6, since a
visitor usually has all of that. `web.RemoteNetwork` gives the same key for a limit of
your own. Declare the limit as a filter, and set `Limits` on `web.Controller`.

```go
{Before: web.Limit(web.RateLimit{Scope: "sign-in", Max: 10, Within: 3 * time.Minute}, (*SessionsController).tooMany),
    Only: []string{"Create"}},
```

`tooMany` writes the response and can draw the form again with what was typed. Pass
nil to return a [`ThrottleError`](#say-when-to-try-again), a plain 429 unless a Rescue
answers it. Go then needs the controller's type: `web.Limit[*SessionsController](limit, nil)`.
`web.LimitBy` takes a function that returns
the key, such as a user's ID, and an empty key isn't counted. List several entries to
put several limits on an action. Limits with the same `Scope` share a count.

A limit runs in its place in the list, so a parent's sign-in filter runs first. If
the counter fails, the action doesn't run. Call `RateLimit.Allow` in the action when
the key comes from a form that needs checking first. `memory.NewCounters` counts in
one process. Set `Counter` on a limit to count it somewhere else than the others. A filter
list can't see a counter that the controller holds, so call `RateLimit.Attempt` in a
`Before` of your own. It counts and returns the `ThrottleError`. With
`cache.Store{DB: tx}` a limit counts in the transaction that saves the work, and rolls back
with it. Failed attempts then don't count, so that can't stop guessing.

Somebody with many addresses can still guess at one account. A second limit for each
email stops that, but it also lets them use up the owner's attempts and keep them out. If
you add one, keep the limit by address for every attempt, and let the owner past the second.
For that, save the email in an `EncryptedCookie` when somebody signs in, and skip the
second limit only if the cookie has the same email as the form. The generated password
reset has such a limit. It sends one address at most three links in 15 minutes, and doesn't
end links that were sent. A request that fails counts too.

To count only work that was accepted, check before it and record after it. A request
that failed or was refused then uses nothing up.

```go
var builds = web.RateLimit{Scope: "builds", Max: 240, Within: time.Hour}

if err := builds.Check(ctx, c.Limits, web.Everyone); err != nil {
    return nil, err
}
// Commit the work.
if err := builds.Record(ctx, c.Limits, web.Everyone); err != nil {
    slog.WarnContext(ctx, "accepted work wasn't counted", "error", err)
}
```

`web.Everyone` is one count for all callers. Pass a user's ID for one each, or the digest
of a secret, since keys are stored as they are. Requests
that arrive together can all pass `Check` and go a little over, so use it to bound cost
and `Allow` to stop guessing.

### Say when to try again

A limit without a response of its own, `Check` and a busy `ReceiveUpload` return a
`*web.ThrottleError`. It holds the limit's `Scope`, a 429 or 503, and how long to wait.
The Scope of a busy upload is `"uploads"`.
`web.Failure` answers in plain text, `web.JSONErrors` in JSON, and neither reports it.
One Rescue can word them all:

```go
if busy, ok := errors.AsType[*web.ThrottleError](err); ok {
    return web.RenderText(messages[busy.Scope], busy.Status), nil
}
```

Look for it before a case that takes every 4xx. Grail adds `Retry-After` if the answer
is a 429 or 503 without one. That is the limit's whole window, so it can be too long
near its end. Refusals by form protection don't reach a Rescue.

### Answer an error in one place

A `Rescue` filter turns an error into a response for every action on a controller
and on the controllers that embed it. Actions return the error as usual.

```go
func (*UsersController) Filters() web.Filters[*UsersController] {
    return web.Filters[*UsersController]{{Rescue: (*UsersController).refuse}}
}

func (c *UsersController) refuse(_ context.Context, err error) (web.Response, error) {
    if errors.Is(err, accounts.ErrNotAdmin) {
        return c.RedirectWithAlert("/", "You're no longer an administrator."), nil
    }
    return nil, err
}
```

Return the same error to pass it on. The next `Rescue` sees it, then `web.Failure`.
The last one declared runs first, so a child controller answers before its parent.
`Only`, `Except` and `Skip` work as they do for other filters.

It runs after every `Around` has finished, wherever you list it, so a transaction
there has rolled back. Headers and cookies that the action or its filters set are
gone. Set a header that every response needs, such as one for CORS, in middleware.

A `Rescue` never sees a panic, a canceled request, a failed rollback or a failure
with several causes, such as one built with two `%w`. Grail logs a warning for the last
two, so you can see why the visitor got a plain 500. Nor does it see anything that fails once the action has
succeeded or a `Before` has answered, such as the page or a commit, because
something may already be saved. A request that form protection refuses never reaches the controller.

### Browser compatibility

Use [`browser.Versions`](browser) in a before filter when the page requires specific
browser features. Check authorization independently.

## HTML pages

A page binds a concrete data type and view receiver. Use a logical name like
`products/show` for `products/show.html.grail`. Call `page.WithLayout("print")`
to select `layouts/print.html.grail`. Compile the set before serving.
The compiler, formatter and linter share tag syntax.
Pass data explicitly to partials. A wrapper renders its block at yield.

When an action might redirect or return different templates, declare each
entry with its controller and data type, and load it with `c.LoadViews(edit)`.
Render with the same entry after validation. A controller's `web.View` finds its
layout as `web.Page` does: the one named after the controller, then its parents,
then `layouts/application`, or none if no file exists. Choose another with
`edit.WithLayout("print")`.

Load a frame or other fragment with `edit.WithoutLayout()`, or it arrives inside
the whole layout. Turbo hides that mistake by taking only the matching frame, so
check the response in a test. Views that take a helper, such as a card or a Turbo
Stream, have no layout unless you name one.

```go
const edit web.View[*ProductsController, ProductForm] = "products/edit"

func (c *ProductsController) invalid(form ProductForm) web.Response {
    return web.Render(c, edit, form, http.StatusUnprocessableEntity)
}
```

### Change part of a page

A form or button can change parts of the page and leave the rest, such as unsaved
edits, alone. Declare a view of Turbo Streams, load it with the others, and answer with
it when Turbo asks. Everyone else gets the redirect.

```go
const statusChange web.TurboStreamView[*CollectionsController, Collection] = "collections/status_change"

func (c *CollectionsController) answer(row Collection) web.Response {
    if c.WantsTurboStream() {
        return statusChange.Render(c, row, http.StatusOK)
    }
    return c.Redirect(c.Paths.Show(row.ID))
}
```

```grail
{% TurboStream("replace", "collection-status") do %}{% render "collections/status", data %}{% end %}
{{ TurboStream("remove", DomID("suggestion", data.ID)) }}
```

The template has no layout and can use every helper of the page. The other actions are
`append`, `prepend`, `before`, `after`, `update` and `refresh`. `targets:` takes a CSS
selector instead of an ID, as in `TurboStream("remove", "", targets: ".old")`, and
`method: "morph"` keeps focus. Never build a selector from what a visitor sent. Send a
refused change with status 422. Turbo still applies the streams, and a script can tell that nothing was saved.
A notice that is waiting stays for the next whole page.

To change pages that other people have open, use [package turbo](../turbo/README.md).

### Template handlers

Register trusted source translations on the view set. Keep user content
in escaped data, outside template source.

### Development reloads

Pass `""` as the second argument to `web.MustLoadApplicationViews` to use
embedded templates. Have application startup pass `"web/views"` when
`GRAIL_RELOAD_VIEWS=1` to enable reloads. Run `bin/grail server`
and refresh after editing a file under `web/views`. Asset edits
[rebuild the app](../cmd/grail/README.md) before the next response. Grail checks pages,
partials and layouts together. A rejected edit prints the error in the
server terminal. Under `bin/grail server`, controllers using that view set
also return 503 with the error until you repair the file, so an old page
never looks current. Work outside a controller keeps the last working
snapshot. An app started another way serves that snapshot everywhere.

If the first compilation fails, controllers using that view set return 503
before running filters or actions. Fix the file and refresh. Invalid Go
bindings still fail at startup. Use `bin/grail server --no-reload` to run
with embedded templates. Leave `GRAIL_RELOAD_VIEWS` unset in production.

### Localized pages

Pass translated values to one template when only labels differ. Include
locale and variant in any shared cache key.

### Standalone layouts and shared fragments

Embed `ViewContent` on a fresh receiver. Keep the layout, body, partials
and asset references in the same snapshot.

### Shared message cards

`Collection` renders in input order, including repeated items. Share only
output independent of viewer identity, permissions and request state.

### Database-backed fragments

Combine the fragment digest with the data revision. Use `cache.Typed`
for database-backed entries. See [the caching guide](../examples/guides/web/content/caching.md#fragments).

## Private conditional responses

Authorize before evaluating validators. Return `web.RenderPrivate(c, sidebar, data)`
for an HTML view with a content-derived ETag. Use `ServePrivate` for bytes
that are already available. To skip rendering on a cache hit, pass every input
that can change the response in the version for `Controller.Revalidate`.

## Modification dates and public responses

A modification date has second precision. Use a version for faster changes.

`PublicCache` lets browsers and shared caches keep an answer for a while without asking. It's
only for what every reader may receive. Serve it from a route outside `FormProtection`, which
gives each visitor a cookie.

```go
var brief = web.PublicCache{MaxAge: time.Minute, StaleWhileRevalidate: 5 * time.Minute}

public.HandleFunc("GET /devices.json", func(w http.ResponseWriter, r *http.Request) {
    if err := web.Send(r.Context(), w, brief.Bytes(r, web.JSON, body)); err != nil {
        web.Failure(w, r, err)
    }
})
```

It sets the ETag and answers a matching one with a 304. Text, JSON and XML of a kilobyte
or more are compressed with gzip for clients that take it.

### Compress private pages

Other answers aren't compressed unless you ask, since the size of one can give away a
secret in it. Large pages gain a lot: 727 KB of HTML became 55 KB in one application.
`grail new` turns it on for every page, in `web/files.go`. In an older application, first look
for the pages below that should stay uncompressed, then turn it on for a group of pages in
their base controller.

```go
base := StaffController{Controller: web.Controller{Views: views, Compress: true}}
```

Turn it off for a whole controller where you create it, or for one page in its action or in a
filter.

```go
func (c *KeysController) Show(ctx context.Context) (web.Response, error) {
	c.Compress = false // It shows an API key.
```

Compression makes a repeated string smaller. Suppose an attacker's text is on a page, in a
message, a name or a search from the address, and the attacker can see the size of the encrypted
answer. Then each right guess at a secret on that page makes the answer a little smaller. So
turn it off for every page and form that shows something worth guessing, such as

- API keys, access tokens and webhook secrets
- links that let anyone in: to sign in, reset a password, accept an invitation, read a private
  feed or download a file
- recovery codes and one-time codes
- a bank, tax or identity number next to text that somebody else wrote

`SensitiveHTML` turns it off by itself. The tokens in Grail's own forms are masked afresh for each page.

Only requests that a browser marks as coming from the same origin, or from its user, get a
compressed answer. A link or frame on another site doesn't. This makes an attack harder, but
doesn't replace turning it off. A visitor who follows a link to `/search?q=guess` gets that
page uncompressed, and a frame or script on it that loads `/results?q=guess` gets a
compressed answer. Browsers mark requests only over HTTPS or on localhost.

It applies to HTML, Turbo Stream answers, JSON, XML, SVG and other text of a kilobyte or more.
Answers from `web.Stream`, parts of a file and answers you encoded yourself stay as they are. The
ETag of an answer that could be compressed becomes weak, so it doesn't work with `If-Match`.

A proxy that compresses pages does so for all of them, whatever you set here. Turn that off for
private pages.

## Response formats

Use `HTMLOnly` for browser-only actions. Select a representation before
writing headers. Vary shared caches by the negotiated format.

## Request IDs

`App` installs `RequestIDs` around reporting. Propagate the request context to
domain operations and jobs. See [error reports](../report/README.md).

## Request failures

`App` installs `ReportErrors`, which logs each error and notifies [subscribers](../report/README.md).
Adding an error tracker keeps the log. To replace the log, register a subscriber named
`log` on the server's base context, or pass nil under that name to turn it off. Use `Failure` to map errors to
HTTP responses. Handle application validation failures before rendering.

### Browser error pages

Set `App.NotFound` and `App.InternalServerError` to trusted static HTML
that works without the database or view set. An empty field keeps the plain
text fallback. Matched handlers retain control of their own 404 responses.
Browsers get these pages, and so does a form that Turbo sends. Clients that ask for
JSON, or accept anything, keep the plain text. A Turbo frame can't show them. Handle its
`turbo:frame-missing` event instead of adding `turbo-visit-control` to the page, since with
that tag a frame that refreshes in the background would replace the whole page.

A panic in a controller's action, filter or page gets the `InternalServerError` page too. It's
reported once and goes no further, so middleware of yours that recovers doesn't see it. Use a
[subscriber](../report/README.md) instead. A panic still closes the connection if a `Stream` has
begun, in a plain handler, or if it's `http.ErrAbortHandler`. In development and in `webtest` it
always comes through, with its stack.

Set `app.API` to an independently authenticated mux. Pass a browser
`*http.ServeMux` or `root.Handler(fallback)` to `app.Handler`. Public routes
match first, followed by browser groups in order and then API routes. A form
method override can reach only browser routes. Host restrictions, trusted proxies,
request IDs and error reporting apply to both stacks.

## Browser tokens

Protect browser writes with a form token and configure `SessionCookie`
for session binding. Keep independently authenticated endpoints separate.
See [sign-in](../examples/guides/web/content/sign-in.md).

## Reverse proxies

By default `RemoteIP` and `IsHTTPS` use the peer and TLS state. Configure
`TrustProxies` with only the proxies that set the forwarded headers. Without it, everyone
behind a proxy has the proxy's address, so they share one place in each limit by address,
including those for uploads and live updates.

## Encrypted cookies

Construct `NewEncryptedCookie` once using the [key ring](../signed/README.md).
Use distinct names and explicit lifetime and transport policies. Cookies use
the Active Support JSON serializer for both the value and its metadata.
Existing cookies with nested Base64 metadata are invalidated on upgrade.

## Flash messages

`c.RedirectWithNotice(c.Paths.Show(id), "Product saved.")` redirects and gives
the next page a message. That page's controller finds it in `Notice` and a
layout prints it with `{{ view.Notice }}`. New applications include that line in
their layout, and generated controllers send a notice after a save or delete.

Use `c.RedirectWithAlert(path, "That link has expired.")` when something went
wrong. The next page finds it in `Alert`, and a layout prints it with
`role="alert"` so a screen reader interrupts. An older layout needs this line, or
the message is never seen.

```grail
{% if view.Alert != "" %}<p role="alert" data-turbo-temporary>{{ view.Alert }}</p>{% end %}
```

The message lives for a minute in a cookie that names its destination, so another
tab opening a different page leaves it alone. The first page to load there uses it up. A visitor can edit
the cookie, so use it for words and never for a decision. A page
that receives a notice is never cached, even if it uses `PublicCache`.
A redirect or an error keeps the notice for the next page at
that path. A `Stream` does too, and sets its own headers, so don't print
`c.Notice` or `c.Alert` in one.

Use a `FlashStore` for a typed or private value. Exclude either kind from shared
output.
