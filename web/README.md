# Browser requests

Wrap the browser routes before method dispatch. Mount public files separately so fetching a stylesheet leaves cookies and cache policy alone.

```go
root := http.NewServeMux()
root.Handle("GET /assets/{name}", assets)
forms := web.FormProtection{SessionCookie: "session_token", MaxBytes: 6 << 20, MaxUploads: 2}
root.Handle("/", forms.Handler(web.ReportErrors(browser)))
handler, err := web.TrustProxies(root, os.Getenv("GRAIL_TRUSTED_PROXIES"))
```

Check the configuration error before serving requests. For an app without sessions, `web.Forms(browser)` uses a 64 KiB body limit. `web.FormsWithLimit` changes that limit. Both leave session binding disabled.

Set `MaxUploads` to bound expensive work such as image decoding. Each
constructed handler admits that many requests with file parts at once
after parsing and CSRF checks. Busy uploads get 503 and `Retry-After: 1`.
Text-only forms can still run. Zero leaves concurrency unlimited. Use
`MaxBytes` separately to bound each body. Set `MaxMultipartBytes` to
allow a different request size for multipart forms, including framing.
Zero inherits `MaxBytes`. For example, a 2 MiB photo can use a 3 MiB
multipart budget while ordinary posts keep the default 64 KiB limit.
Still check the file size with `SingleFile` or a permitted file header.
Go may spool multipart files to disk before CSRF validation. Set a
matching request limit at the proxy and budget temporary storage.

For a browser that uploads a file as the entire request body, give the
stream its own limit without raising the cap on ordinary forms.

```go
forms := web.FormProtection{
    SessionCookie: "session_token",
    StreamLimits: map[string]int64{"PUT /catalog/{item}": 8 << 20},
}
handler := forms.Handler(mux)
```

Each entry requires a positive byte count and a ServeMux pattern starting
with POST, PUT, PATCH or DELETE. The client sends exactly
`Content-Type: application/octet-stream` and supplies `X-CSRF-Token`.
Other content types keep their usual limits. The action should authorize
the upload before reading the stream and handle read errors, including
`*http.MaxBytesError` for a body of unknown length. Pass that error to
`web.Failure` for a 413 response. Use `UploadLimit.Try` to reserve a slot
when the action starts processing the stream.

For one budget shared by browser forms and API uploads, leave
`MaxUploads` at zero and create `uploads := web.NewUploadLimit(2)` at
startup. Mount `forms.Handler(uploads.Handler(browser))`. In an API
controller, authenticate and authorize before reading the body. For
multipart uploads, reserve the slot and parse the request together.

```go
release, halt := uploads.Multipart(c.Request, 3<<20, nil)
if halt != nil {
    return halt, nil
}
defer release()
photo, ok := web.SingleFile(c.Request, "photo", 2<<20)
if !ok || photo == nil {
    return web.Head(422), nil
}
```

Pass an unparsed request. The limit includes framing and trailing bytes.
The last argument can replace the default 413 response, as in
[Campfire’s bot endpoint](../examples/campfire/web/controllers/bots/messages_controller.go).
Read the file before returning. Releasing the slot also removes temporary
files. For a raw stream, use `release, halt := uploads.Try()` and bound
the body separately. In a plain HTTP handler, call `halt(w)` and return
when admission fails.

## Listen for requests

Leave `http.Server.Addr` empty to use `GRAIL_ADDR` with `web.Serve` or
`web.ServeWithShutdown`. Both default to `127.0.0.1:3000`. An explicit
`Addr` takes precedence, including over the address set by `grail server`.
Use `127.0.0.1:0` for a free local port in a process test.

Generated apps wrap the proxy handler with `web.WithHealth(handler)`.
GET and HEAD requests to `/up` and `/up.json` can then reach the process
without forwarded headers, cookies or a database connection. These
probes report liveness. For a custom path, mount `web.Health` directly.

## Restrict page scripts

Wrap the page handler with `web.ScriptPolicy{}.Handler(pages)` to block
scripts and workers. For an app with external modules and a service worker,

```go
policy := web.ScriptPolicy{Scripts: []string{"/assets/"}, Worker: "/service-worker.js"}
root.Handle("/", policy.Handler(pages))
```

Serve only trusted scripts under those directories. For a CDN, specify
the full HTTPS directory including the trailing slash. Local paths use
the request host and port. Use a DNS name or IPv4 address. Other host
forms, including IPv6 literals, block scripts and workers. Validate
allowed hosts separately. The handler sets Content-Security-Policy before
calling the page handler, which can replace it for downloads. Inline
scripts are blocked. Styles, images and connections remain unrestricted.

## Public assets

Read a dedicated public directory once at boot. For example, with
`//go:embed assets/*` on an `embed.FS` named `files`:

```go
assets, err := web.LoadAssets(files, "assets")
if err != nil {
    return err
}
root.Handle("GET /assets/{name}", assets)
```

Give your controller an `Assets *web.Assets` field and set it to the same
snapshot you mounted on the router. In a `.html.grail` view,
`<img src="{{ view.Assets.Path("logo.svg") }}" alt="Shop">` links to
`/assets/logo-<sha256>.svg`. A missing logical name returns an error.
These URLs are public and immutable for a year. Publish new fingerprints
before serving pages that reference them and retain older files at the
origin or CDN for as long as older pages need them. A single snapshot
serves only its own fingerprints.

Use `/assets/logo.svg` directly when deployments can serve compatible
revisions at the same URL. Browsers and shared caches revalidate it with an ETag. Mount assets outside
session middleware. A pending Set-Cookie makes either URL private. Both
paths serve the bytes captured at startup. Load only trusted public
files. The loader skips subdirectories, dotfiles and symlinks and
reserves names ending in a dash and 64 lowercase hex digits before the
optional extension. Bundle dependencies and rewrite references before
loading when changes to them should invalidate the parent file.

Turbo can keep an imported JavaScript module alive across visits without
requesting it again. To reload on the next full-page Turbo visit after a
deployment, put this in the shared layout's `<head>`.

```html
<meta name="assets" content="{{ view.Assets.Version() }}" data-turbo-track="reload">
```

The version covers every public filename and its contents, including
images. Unchanged snapshots keep the same version. This check doesn't
retain old files or coordinate deployments across servers.

At startup the snapshot also keeps a gzip copy of text, JavaScript and
SVG files of at least 1 KiB when it saves bytes. Both URLs negotiate
`Accept-Encoding` and send `Vary` for these files. Each encoding has its
own strong ETag. The URL fingerprint always identifies the original.
Gzip requests receive complete files. Request `identity` for byte ranges.
This applies only to public assets. It leaves controller responses alone.

## Scalar form fields

For a partial edit with a dedicated request struct, use
[TaggedForm](../params/README.md#request-structs). It binds uploads and
scalars together and keeps invalid text for redisplay. Use `Bind` for
complete forms with individually chosen controls.

Declare the permitted fields once in the controller. Bind a complete HTML
submission into the operation input and check both conversion and domain
errors before saving. For example, [Stockroom](../examples/store/web/controllers/products_controller.go)
uses the following shape.

```go
var productFields = params.Permit(inventory.Products.Name, inventory.Products.InventoryCount).Must()

func productForm(paths web.Paths, p inventory.Product, r *http.Request) (web.Form[inventory.Product], inventory.ProductInput) {
    f := web.Bind(productFields, paths, p.ID, r)
    input := inventory.ProductInput{
        Name: web.Text(&f, inventory.Products.Name, "Product name", p.Name),
        InventoryCount: web.Integer(&f, inventory.Products.InventoryCount, "Inventory count", p.InventoryCount),
    }
    return f, input
}
```

Pass nil for display or the request parsed by `web.Forms` for submission.
On submission,
a missing text field is empty and a missing integer is invalid. Check
`form.Valid(input.Validate())` before using the input. A control outside
the selection returns zero, renders nothing and invalidates the form.
`web.Integer` infers int32 or int64 from the column. Use `web.NewForm`
for standalone fields with prepared text values, such as an indexed row.

Pass the form to `view.FormFor` in a controller template. ID zero posts
to the collection. An existing ID submits a PATCH to the member URL.
The shared partial renders the request token and method override.

```html
{% render "shared/form", view.FormFor(data) do %}
	{% render "shared/fields", data %}
	<button>Save</button>
{% end %}
```

For custom controls, embed `web.FormTarget` in the page data and set
`FormTarget: c.Paths.Form(id)`. [Campfire's bot editor](../examples/campfire/web/controllers/account/bots_controller.go)
uses `view.FormFor(data).WithFiles()` for both create and update.
Use `view.Submission(path, method)` for other actions such as deletion.

Use `form.EditorPath()` to link back to a resource editor. It returns
`/products/new` for a new product and `/products/7/edit` for product 7.
It preserves the query and fragment on the form action. [Stockroom](../examples/store/web/views/products/_editor.html.grail)
sets the locale on the action once, so a reload after a conflict keeps
the same language. For a different collection, use `other.Form(id).EditorPath()`.

In a `.html.grail` view, let `field.Control()` render the input or
textarea. The [scaffold partial](../cmd/grail/scaffold/fields.html.tmpl)
keeps labels, layout and error text in the application.

```html
{% for field in data.Fields %}
	<label for="{{ field.ID }}">{{ field.Label }}</label>
	{{ field.Control() }}
	{% if field.Error != "" %}<p id="{{ field.ID }}-error" role="alert">{{ field.Error }}</p>{% end %}
{% end %}
```

Use the same error ID so the control can refer to the message with
`aria-describedby`. Render `data.Summary` for errors without a visible
field. For a custom control, use the field values directly.

After `Valid`, `form.Issues` preserves each field, code and default message.
A malformed quantity produces `not_an_integer` and suppresses model errors
about the zero returned by the parser. Other control errors use `multiple`,
`invalid_date`, `invalid_checkbox`, `invalid` or `unexpected_file`. A denied
field adds `unpermitted` to the summary. Use the exact name for a flat
control. For example, submitting `product[name][]` or `product[name(1i)]`
invalidates a bound `product[name]` even when the plain value is present.

For translated redisplay, call `form.Localize(func(issue model.Issue) string { ... })`
after validation. Use the field and code to choose a message. Return an empty
string for the default. Each call rebuilds inline errors and the summary
without changing issues or submitted values. See [Stockroom](../examples/store/web/controllers/products_controller.go).

Use [`Must()`](../params/README.md) for fixed selections at startup.
Check `selection.Err()` when reporting configuration errors to the caller.
Anonymous and generic record types require a root, for example
`params.Permit(title, active).WithRoot("product").Must()`. Invalid selections
expose no form keys and reject assignment.

Use `web.TextArea(&f, Notes.Body, "Body", note.Body)` for multiline text.
The binder preserves the submitted string. Browsers display line breaks
as LF and normally submit CRLF. `field.Control()` adds one newline
immediately after the opening tag because the HTML parser consumes it.
In handwritten views, start the value at column one on the next line.
`grail lint` flags an interpolation immediately after the opening tag.
`grail fmt` preserves whitespace inside the control.

```html
<textarea name="note[body]">
{{ data.Body }}</textarea>
```

Use `web.Date(&f, Orders.DeliveryOn, "Delivery on", order.DeliveryOn)`
for a required calendar day. A new form with a zero date starts blank.
An edit displays the stored year, month and day in the value's own
location. An invalid nonempty submission becomes an editable text
field because browsers clear malformed values in native date inputs.

When you permit a `time.Time` field, form and JSON inputs must use
`YYYY-MM-DD` with years 0001 through 9999. Parsing returns midnight UTC.
Use the date components directly. Converting that instant to a western
time zone can change the day. Parse timestamps separately. The selection
cannot distinguish SQL timestamps from dates by Go type.

Use `web.Checkbox(&f, Products.Active, "Active", p.Active)` for a boolean.
The hidden fallback submits `0`. Checking the box adds a following `1`.
These are the only two accepted sequences. A missing fallback, reversed
pair or extra value invalidates a full submission. `field.Control()`
renders both inputs. For partial edits, `web.TaggedForm` and
`selection.WithCheckboxes()` enforce that order and preserve omitted settings.

For a partial edit, `web.Edit(r, productFields)(original)` retains
omitted values and returns the original on any error. A boolean accepts
one scalar (`0`, `1`, `false`, `true`) or the checked pair `0`, `1`.
After validation, `Supplied` counts the pair as one field. For ordinary
scalar controls both paths use
`params.Scalar`. They reject repeated scalars, malformed UTF-8 and NUL.
HTML preserves the first submitted value for correction. Keep passwords
out of echoing controls. [Campfire settings](../examples/campfire/web/controllers/account/accounts_controller.go)
accept only a hidden zero or that zero followed by a checked one.

For repeated checkboxes use `ids, err := web.FormIDs(r, "user_ids[]")`.
It reads positive decimal int64 IDs from the parsed body, preserving order
and duplicates. Omission returns a nil slice and no error. A blank value,
surrounding whitespace, or a file under that name rejects the entire list.
Leave out the hidden blank control. Decide in the domain which IDs the
caller may use and whether an empty selection is valid.

### Files and secrets

Use `WithFiles()` with the generated form partial when the form includes
a file input. It sets multipart encoding for the whole form, including
submissions from JavaScript. Omit the password and file controls’
`value` attributes on every render, including a 422.

```html
{% render "shared/form", view.Submission("/reviews", "POST").WithFiles() do %}
  <label>Import key <input type="password" name="import_key"></label>
  <label>Review file <input type="file" name="draft"></label>
  <button>Save review</button>
{% end %}
```

For custom markup, put `enctype="multipart/form-data"` on the form.
A button’s `formenctype` applies only when that button submits the form.

`web.Bind` checks text and files together. A file under a bound scalar
name invalidates the form even when the request also contains valid text
for that field. Other uploads remain available through `web.SingleFile`.

Inside `web.Forms`, use `input, err := web.Permitted(r, fields)` for a new
input. Declare optional fields as pointers to distinguish omitted values
from explicit zeroes. For a partial update, call
`edit := web.Edit(r, productFields)` and apply `next, err := edit(original)`
after loading and authorizing the row. Both use the parsed body, ignore
query parameters, and reject files under permitted scalar names. See
[Campfire settings](../examples/campfire/web/controllers/account/accounts_controller.go) and
[Stockroom updates](../examples/store/web/controllers/product_updates_controller.go).

### Accept JSON and forms on the same write

Inside `web.Forms`, opt into JSON once and pass the result to the same
helpers you use for browser forms. [Campfire](../examples/campfire/web/controllers/users/push_subscriptions_controller.go)
accepts either `push_subscription[endpoint]` in a form or `endpoint` inside
a JSON object named `push_subscription`.

```go
input, err := web.JSONOrForm(r, pushFields.Root())
if err != nil {
    return nil, err
}
sub, err := web.Permitted(input, pushFields)
if err != nil {
    return web.Head(400), nil
}
```

The root argument selects a required JSON object. Pass `""` for the
top level. Form names stay unchanged. The dispatcher returns 400 for
malformed JSON or a missing object, 413 for an oversized request and
415 for an unsupported media type. Duplicate JSON names, invalid UTF-8
and trailing values fail parsing.

- `web.ParamText(input, "url")` requires one string, allows empty text
  and rejects NULs or any uploaded file.
- `web.ParamInt64(input, "version")` requires a JSON integer or a
  single decimal form value. [Stockroom](../examples/store/web/controllers/product_updates_controller.go)
  checks the version separately from `web.Edit(input, productFields)`.

For form-only handlers, pass `r` directly to these helpers.

### Read an upload

Inside `web.Forms`, `header, ok := web.SingleFile(r, "draft", 4096)`
accepts at most one file up to 4096 bytes. Check `ok` first. A nil
header with `ok == true` means omitted or unselected. A named empty
file has a header. After authorization, use
`data, err := web.ReadUpload(header)` to read a small upload and close
it in one call. For streaming, call `header.Open()` and close the file
before the request ends. The full request limit includes multipart
framing and the other fields.

Keep credentials and imported data separate from the values used to
rebuild the form. The [shop import](../cmd/grail/testdata/review_import.go)
rejects a file under the credential name, uses `params.Scalar` for a
single text key and reads the file into the operation input only.
The application's authorization and content checks still apply.

## Resource routes

In a scaffolded app, open `web/routes.go` to see the application routes.
The controller supplies handler values. Keep the return value of
`Resources` to nest another resource or add a member endpoint.

```go
const pathProducts = "products"
actions := controllers.Products(application(db), pathProducts)
products := web.NewRoutes(mux).Resources(pathProducts, "id", actions)
products.Resources("reviews", "review", web.Actions{Show: showReview})
products.Member("GET", "stock", stock)
```

In `showReview`, read `r.PathValue("id")` and `r.PathValue("review")`.
The route identifies both records. The handler must still scope the
review to the product. The scaffold uses the same path constant for
registration and form links. To expose fewer actions, select the
handlers you want in a `web.Actions` value. For example, replace the
registration above with this one for a read-only catalog. Adding a
write action to the controller leaves the catalog read-only.

```go
products := web.NewRoutes(mux).Resources(pathProducts, "id", web.Actions{
    Index: actions.Index, Show: actions.Show,
})
```

A resource groups HTTP operations at a path. A controller groups handlers that share request preparation. The handlers in one resource can come from different controllers. Keep typed request preparation in the application. See [Resources and controllers](../DESIGN.md#resources-and-controllers) for the extraction rule and a Campfire example.

```go
routes := web.NewRoutes(mux)
users := routes.Resources("users", "user_id", web.Actions{Show: usersController.Show})
ban := users.Resource("ban", web.Actions{
    Create:  admin(bans.Create),
    Destroy: admin(bans.Destroy),
})
searches := routes.Resources("searches", "id", web.Actions{
    Index: searchesController.Index, Create: searchesController.Create,
})
searches.Collection("DELETE", "clear", searchesController.Clear)
```

POST and DELETE both address `/users/{user_id}/ban`. The singular ban needs no ID of its own. `ban.Path("42")` returns `/users/42/ban` and a nil error. The custom DELETE targets `/searches/clear`. Each action takes an ordinary `http.HandlerFunc`. Omit actions to leave their patterns unregistered. An empty action set can serve as a parent.

| Action | Method | Plural path | Singular path |
| --- | --- | --- | --- |
| Index | GET | /rooms | — |
| New | GET | /rooms/new | /session/new |
| Create | POST | /rooms | /session |
| Show | GET | /rooms/{room} | /session |
| Edit | GET | /rooms/{room}/edit | /session/edit |
| Update | PATCH, PUT | /rooms/{room} | /session |
| Destroy | DELETE | /rooms/{room} | /session |

Nest under the returned scope. Each parent keeps its wildcard name. Pick distinct names at each level and read them with `r.PathValue`. The application decides whether a segment is an integer, slug or token.

```go
rooms := routes.Resources("rooms", "room", web.Actions{Show: showRoom})
messages := rooms.Resources("messages", "message", web.Actions{
    Index: timeline, Create: postMessage, Update: reviseMessage,
})
messages.Member("GET", "preview", preview)
rooms.Scope("bot").Resources("messages", "message", web.Actions{Create: botPost})
```

Use `messages.CollectionPath("42")`, `messages.NewPath("42")`, `messages.Path("42", "7")` and `messages.EditPath("42", "7")` to build paths from raw segments. Each returns `(string, error)`. Empty values, dot segments and wrong argument counts fail. Helpers build paths independently of which actions are registered. Reserve literal names such as `new` when choosing slugs.

Declare relative paths using literal segments and named single-segment wildcards. Invalid declarations panic during setup. ServeMux supplies HEAD fallback, specificity and conflict checks. For crossing patterns like `GET /rooms/{room}/messages` and
`GET /rooms/opens/{id}`, give each group its own mux. A prefixed member
can sit between groups when declaration order matters.

```go
root := web.NewRoutes(http.NewServeMux())
rooms := root.Resources("rooms", "room", roomActions)
rooms.Resources("messages", "id", messageActions)
anchor := rooms.PrefixedMember("GET", "@{message}", roomActions.Show)
settings := web.NewRoutes(http.NewServeMux())
settings.Resources("rooms/opens", "id", openRoomActions)
handler := web.OrderedRoutes(root, anchor, settings)
```

The first matching group wins. For `/rooms/1/@43`, the room action
reads `"43"` from `r.PathValue("message")`. The suffix must be nonempty.
Each segment is decoded separately, as in ServeMux.
A handler returning 404 ends the request. If only the method misses,
the 405 response lists allowed methods across all groups. Put any
catch-all last. See [Campfire’s route declarations](../examples/campfire/web/routes.go).
Use [explicit action selection](../DECISIONS.md#d58-keep-resource-registration-in-the-route-tree)
to migrate a seven-handler controller.

If an independently authenticated API shares paths with browser forms,
give it a dedicated mux. Use `BrowserRoutes` to choose the middleware
before reading a request body.

```go
api := web.NewRoutes(http.NewServeMux())
api.Scope("rooms/{room}/{bot_key}").Resources("messages", "message", botActions)
handler := web.BrowserRoutes(web.Forms, api, root, anchor, settings)
```

The browser groups take priority in the order shown. For example,
`GET /rooms/1/messages/messages` can show a browser message while POST
on that path creates a bot message. Only a direct match on the API mux
outside the browser routes skips `web.Forms`. Authenticate every handler
on that mux independently of session cookies. A browser form's `_method`
can select another browser action only. Wrap the resulting handler with
any middleware that both groups need.

Use `Routes` for raw segments. It checks wildcard counts and escapes each
value. Once you have a collection URL, `Paths` lets forms, redirects and
views use an int64 ID directly, without a mux or another escaping pass.

```go
collection, err := messages.CollectionPath("a/b")
if err != nil {
    return err
}
links := web.Paths(collection)
edit := links.Edit(42) // /rooms/a%2Fb/messages/42/edit
replies := links.Nested(42, "replies") // /rooms/a%2Fb/messages/42/replies
```

## Finding a controller and its views

Start with `web/routes.go`. In a small app, keep controllers in
`web/controllers/`. When a feature needs its own package, give it a
subdirectory and mirror that name under `web/views/`. For example,
Campfire mounts [user routes](../examples/campfire/web/controllers/users/routes.go)
and keeps the profile page together by name.

| To change | Open |
| --- | --- |
| Profile actions and permitted fields | [controllers/users/profiles_controller.go](../examples/campfire/web/controllers/users/profiles_controller.go) |
| Profile routes and inherited filters in isolation | [controllers/users/profiles_controller_test.go](../examples/campfire/web/controllers/users/profiles_controller_test.go) |
| Profile links, redirects and browser flows in the full app | [web/profiles_controller_test.go](../examples/campfire/web/profiles_controller_test.go) |
| Profile page | [views/users/profiles/show.html.grail](../examples/campfire/web/views/users/profiles/show.html.grail) |
| Appearance controls | [views/users/profiles/_appearance.html.grail](../examples/campfire/web/views/users/profiles/_appearance.html.grail) |
| Avatar display and deletion | [controllers/users/avatars_controller.go](../examples/campfire/web/controllers/users/avatars_controller.go) |

Go scopes imports to a file. A controller package named `accounts` can
import the domain package `accounts` directly. If a file imports both,
keep the domain name and alias the controller import. [Campfire’s route
map](../examples/campfire/web/routes.go) uses `accountweb.Register` beside
`accounts.MailLinks` so readers can also distinguish similar names.

Keep the controller, its methods and small private form or page types
in one file. The router imports `users`. Its `ProfilesController` embeds
`controllers.ApplicationController`. Pass the [view files](#development-reloads)
down from the router so neither controller package imports it.
From the Campfire directory, run `go test ./web/controllers/users` to
test the feature in isolation. Run `go test ./web -run '^TestProfile'`
to check it through the application router. For example, `TestProfilePushTools`
uses `twoReaders` to create two users and `signedIn` to visit the page
as one of them.

If only one page links to a child resource, keep the link on its page
type. For example, a printable profile could share a segment with the
registration `profile.Resource(summary, ...)` in the same package.

```go
const summary = "summary"

func (profilePage) SummaryPath() string { return paths.ProfilePath + "/" + summary }
```

Use `<a href="{{ data.SummaryPath() }}">Printable profile</a>` in the
template. Move the path into a shared package when a second package
needs it, such as a worker sending a link by email.

Creating `web/controllers/` enables [controller layout checks](../cmd/grail/README.md)
in `grail lint`. The view path in `web.Page` is explicit, so two controllers
can share a template. Prefix partials with `_` and keep shared layouts
in `web/views/layouts/`.

## Controller actions

Embed `web.Controller` and any intermediate application controller by
value. For a single action without filters, pass the controller and method
directly to `web.Action`. Here is a shorter version of Campfire’s
[public app manifest](../examples/campfire/web/controllers/manifest_controller.go).

```go
type ManifestController struct {
    web.Controller
    DB *sql.DB
}

func (c *ManifestController) Show(ctx context.Context) (web.Response, error) {
    page, err := accounts.SignInPage(ctx, c.DB)
    if err != nil {
        return nil, err
    }
    return web.RenderJSON(map[string]string{"name": page.Name}, http.StatusOK), nil
}

// Inside Routes
mux.HandleFunc("GET /webmanifest.json", web.Action(ManifestController{DB: db}, (*ManifestController).Show))
```

Each request gets a shallow copy. Keep mutable request state off the
prototype. Pointers, slices and maps still share their backing data.

Use `web.BindActions` when the controller declares or inherits filters.
[Stockroom](../examples/store/web/controllers/products_controller.go) uses a filter to select the
form language and wraps member actions with `web.WithID` to pass a parsed ID.
[Campfire](../examples/campfire/web/controllers/application_controller.go) loads the
viewer in an inherited authentication filter.

Read query parameters from `c.Query`. For example, Stockroom uses
`c.Query.Get("q")` for the search box. Use `c.Query["id"]` to see all
values in order, or `params.Scalar[int64](c.Query["id"])` to require
one integer. Route parameters and form fields stay separate.

Dispatch parses the query once before controller filters. Invalid escapes,
unescaped semicolons, invalid UTF-8 and NUL bytes return HTTP 400. Treat
`c.Query` as read-only. It is nil for an empty query. To build a next-page
link, [copy the values](../examples/campfire/web/controllers/autocomplete/users_controller.go) before calling
`Set`. Plain HTTP handlers still choose how to parse the query.

Return `c.Redirect("/products"), nil` for a local redirect. The default
is 302 for GET and HEAD and 303 otherwise. When a client expects a
specific status after a write, return `web.RedirectTo("/products", 302), nil`.
Prefer the default 303 after DELETE. A browser can repeat DELETE at the
destination when following a 302.
Direct handlers can call
`web.Redirect(w, r, path, status)`. Only root-relative paths are accepted.

Use `c.AbsoluteURL(path)` for links in API responses. It preserves path
escapes and uses the request host and scheme, including trusted proxy
settings. Validate the host before dispatch. Use a configured origin for
email links. Invalid local paths return an empty string.

Use `view.BackPath("/products")` for a Back link that preserves the
previous page’s query. A missing or ambiguous referrer, a different
origin or the current path falls back to the product list. Use a fixed
link when the destination must always be the list.

When a guest needs to sign in, a filter can return
`c.RedirectToLogin("/session/new", "/"), nil`. The first argument is
the local sign-in path without a query or fragment. The second is the
default destination after sign-in. Other local GET requests carry their
path and query in `return_to`. Each form keeps its own destination even
when another tab visits a different page.
For routes containing secrets, use `c.Redirect("/session/new")` to keep
the original URL out of the sign-in link.

Use `LoginSubmission` in the generated sign-in form. It prepares a POST
with the CSRF token and carries the destination across failed attempts.
The shared form partial renders both through `data.Hidden`.

```html
{% render "shared/form", view.LoginSubmission("/session", "/") do %}
  <label>Email <input type="email" name="email_address" autocomplete="username" required></label>
  <label>Password <input type="password" name="password" autocomplete="current-password" required></label>
  <button>Sign in</button>
{% end %}
```

After authentication, use `c.Redirect(c.ReturnTo("/"))`. Use the same
fallback in `RedirectToLogin`, `LoginSubmission` and `ReturnTo`. The form
omits the destination on a direct visit and replaces an invalid one
with the fallback. GET and HEAD read the query. Submissions
read only the parsed form body. A missing, repeated or unsafe destination
uses the fallback. The destination still needs its own authorization check.

An action error skips its response. The response stages cookies, status,
headers and body together. A render error discards them and `web.Action`
calls `web.Failure`. A panic propagates. Neither can reverse a database
commit. Use `web.Send` to stage a response without a controller. Use
a direct handler for upgrades.

For large downloads, authorize the request and select the file in
the action, then return a stream.

```go
return web.Stream(func(w http.ResponseWriter) {
    storage.ServeDownload(w, c.Request, name, reader)
}), nil
```

The callback receives the original writer after all filters succeed.
It runs synchronously and owns the final status and body. Set headers
on that writer during delivery. Around filters have already unwound,
so avoid capturing a transaction or file they close. Open any resources
that require cleanup inside the callback and close them there. Once
writing starts, failures cannot be replaced with an error page.

If the final body write fails, `web.Send` and `web.Dispatch` return an
error wrapping the writer failure. Pass it to `web.Failure` to report it
without appending another status or error page. Subscribers retain request
fields after cancellation. Set a timeout for network calls in a subscriber.

### Controller filters

Bind a controller's actions together when they share preparation or
access rules. For example, an application controller can require a
session while ProductsController permits public reads.

```go
func (*ApplicationController) Filters() web.Filters[*ApplicationController] {
    return web.Filters[*ApplicationController]{
        {Name: "session", Before: requireAuthentication},
    }
}

func (*ProductsController) Filters() web.Filters[*ProductsController] {
    return web.Filters[*ProductsController]{
        {Skip: "session", Only: []string{"Show"}},
    }
}

func Products(app ApplicationController, collection string) web.Actions {
    c := ProductsController{ApplicationController: app}
    c.Paths = web.Paths("/" + collection)
    return web.BindActions(c, web.Methods[*ProductsController]{
        Show: web.WithID((*ProductsController).Show),
        Update: web.WithID((*ProductsController).Update),
    })
}
```

Use `web.WithID` when an action needs a positive integer from the
`{id}` path segment. The method takes the ID after its context.

```go
func (c *ProductsController) Show(ctx context.Context, id int64) (web.Response, error) {
    product, err := inventory.Products.Find(ctx, c.DB, id)
    if err != nil {
        return nil, err
    }
    return web.RenderJSON(struct{ Name string }{product.Name}, http.StatusOK), nil
}
```

Before filters run first, so a guest can reach sign-in even for a
malformed ID. A missing or invalid ID then returns 404 without calling
the method. For a different response, read `web.ID(c.Request)` directly.
Load the record in the action or its domain operation so writes can
check access and read current data in the same transaction. For a named
parent parameter such as `{room}`, use `web.PathID(c.Request, "room")`.

For `/posts/{post}/comments/{id}`, bind the parent on both collection
and member requests. Bind the child only on member requests.

```go
type CommentsController struct {
    ApplicationController
    postID int64
}

func (*CommentsController) Filters() web.Filters[*CommentsController] {
    return web.Filters[*CommentsController]{
        {Before: (*CommentsController).setPost},
    }
}

func (c *CommentsController) setPost(context.Context) (web.Response, error) {
    id, err := web.PathID(c.Request, "post")
    c.postID = id
    return nil, err
}
```

Bind `Show` with `web.WithID((*CommentsController).Show)`. Pass both `c.postID`
and the action’s `id` argument to the domain
operation. Scope the lookup to the accessible post so a comment from
another post returns 404. Test this with two real posts. Query and form
fields cannot override either path value. For an opaque segment such as
a transfer token, read `c.Request.PathValue("token")` in the action.

Embed the exported parent by value. Grail reads each declaration once
on a zero value at registration, parent first. Use method expressions
to work on the request copy. A before method takes a context and returns
`(nil, nil)` to continue, a response to halt or an error to fail.
After methods run in reverse order on successful action and rendering,
before publication. Around methods wrap later declarations, call
`next()` once synchronously and can defer cleanup even on a halt or
panic. Returning an error discards the buffered result.

Actions and filters can edit the staged response through `c.Header()`.
Use [c.Negotiate](#response-formats) to select a format and stage
`Vary: Accept`. Pass the controller to cookie helpers as
in [Stockroom](../examples/store/web/controllers/products_controller.go).

```go
if err := c.notices.Commit(c, c.Request, &flash); err != nil {
    return nil, err
}
return c.Redirect(path), nil
```

The response writer freezes its headers on the first status or body
write as usual. An after filter can call `c.Header()` to edit that result
before publication. Get the map again after rendering. A map saved
beforehand still belongs to the writer. A successful early response
keeps earlier edits. An error discards them and preserves middleware
defaults. Use the headers only during this request.

`Only` and `Except` select action names, including pages bound with
`show.Run`. Unknown names, duplicate filter names and skipping an
undeclared check fail at registration. A route alias reuses the same
bound handler. Inherited selectors also have to match the actions bound
on each child. Put selectors for optional actions on the child controller.
For a custom action, name the method in `Methods.Custom`. Filters can
select that name. For example, [Campfire](../examples/campfire/web/controllers/searches_controller.go)
registers `Custom: web.Custom[*SearchesController]{"Clear": (*SearchesController).Clear}`
and routes `actions.Custom("Clear")` on the collection.
Standalone HTTP handlers keep their own access policy.

### Browser compatibility

Use `BrowserVersions` in a Before filter when an interface depends on
specific browser features. For example, apply this filter only to Edit
and keep Show available to older browsers.

```go
func (c *ProductsController) checkBrowser(context.Context) (web.Response, error) {
    versions := web.BrowserVersions{Chrome: "120", Firefox: "121", Safari: "17.2", Opera: "106", BlockIE: true}
    if versions.Allows(c.Request.UserAgent()) {
        return nil, nil
    }
    return web.RenderText("Please upgrade your browser", http.StatusNotAcceptable), nil
}
```

Minimums compare decimal components, so 17.10 follows 17.2. Omit a
family to leave it unrestricted. Missing versions, unknown clients and
common crawlers pass. A crawler name in a parenthesized comment can
identify a bot. A trailing product name such as `Twitterbot/1.0` alone
doesn't override a browser version. Chromium derivatives can advertise Chrome’s
version. Treat this as a usability hint. Clients control the header.
[Campfire](../examples/campfire/web/controllers/application_controller.go) renders a translated upgrade
page and keeps its assets accessible.

For installation help or a saved device list, use
`info := web.ParseBrowser(agent)`. It returns known names in
`info.Browser` and `info.System` and a dotted numeric `info.Version`.
Unknown fields are empty. Choose fallback text in the application.
Pass the saved user agent to label a subscription, even when the
visitor is using a different browser. A device can display Edge
while `BrowserVersions.Allows` checks its advertised Chrome version.

## HTML pages

For an HTML Show action, return a concrete value such as
`(domain.Product, error)`. Register its method expression once.
The scaffold's `LoadViews` validates the registered templates at startup.
An invalid template stops startup.

```go
var newProductPage = web.Page("products/new", (*ProductsController).New)

func Products(app ApplicationController, collection string) web.Actions {
    c := ProductsController{ApplicationController: app}
    c.Paths = web.Paths("/" + collection)
    show := web.Page("products/show", web.WithID((*ProductsController).Show))
    c.LoadViews(show, newProductPage)
    return web.BindActions(c, web.Methods[*ProductsController]{
        Show: show.Run,
        New: newProductPage.Run,
        Create: (*ProductsController).Create,
    })
}
```

For an empty response, return `web.Head(http.StatusNoContent), nil`.
Set any headers first. For example, set `c.Header().Set("Location", path)`
before returning `web.Head(http.StatusCreated), nil`. Grail leaves
`Content-Type` unset unless you supply it. Returning `web.Head` from a
before filter stops the action.

For plain text, return `web.RenderText("Saved", http.StatusOK), nil`.
Grail sends the string as UTF-8 text with `nosniff`. It preserves markup
as literal text and adds no newline.

For a JSON response, return `web.RenderJSON(products, http.StatusOK), nil`.
Grail stages the headers and body together, so an encoding error discards
the partial response. It uses `encoding/json/v2` with HTML escaping. A nil
slice encodes as `[]` and a string always encodes as a JSON string.

To give one action a specific layout, register
`web.Page("session/new", (*SessionsController).New).WithLayout("layouts/guest")`.
Loading and reloading require that layout even when a controller layout exists.

For an HTML response such as autocomplete suggestions, register
`web.Page("suggestions/index", (*SuggestionsController).Index).WithoutLayout()`.
The action still returns typed data. Grail skips controller and application
layouts for this page, including on template reload.

When the same page serves a full document and a Turbo Frame, keep the
`<turbo-frame>` element in the action template. Set its ID from the page
data and register the page once.

```go
edit := web.Page("products/edit", web.WithID((*ProductsController).Edit)).InFrame(
    func(form ProductForm) string { return form.FrameID })
```

Bind `edit.Run` for the GET. To show a rejected form, return
`edit.Render(c, form, 422), nil` from the update action. Both responses
vary on `Turbo-Frame`. A single header matching the nonempty ID skips
the layout. Other requests keep the full page. Keep required hidden
inputs in the form itself, since the layout head is absent in a frame.

When a frame needs only part of the page data, check `c.WantsFrame`
before loading the rest. [Campfire’s account editor](../examples/campfire/web/controllers/account/accounts_controller.go)
reads the current permissions and settings first. It can then return the
same partial the full page uses and skip the directory query.

```go
if c.WantsFrame("settings") && details.Admin {
    return web.RenderView(c, accountSettings, data, 200), nil
}
```

Register the partial alongside the page in `LoadViews`. Call
`WantsFrame` on both paths so responses vary on `Turbo-Frame`.
The caller controls that header. Check permissions independently.
Use `InFrame` alone when only the layout changes.

In `products/show.html.grail`, `{{ data.Name }}` reads the product.
Use `view` for the controller and its embedded helpers. Compare a string
with a literal using `{% if field.Kind == "email" %}` or `!=`. Grail checks
the field type when it loads the view.

Compare an integer or `len(...)` with a nonnegative decimal integer using
`==`, `!=`, `<`, `<=`, `>` or `>=`. For example, Stockroom uses
`{% else if data < 5 %}` to label low stock. Use plain digits without
leading zeros. The literal must fit both the field type and Go’s `int`.

A rejected Create
can render New's form without running New or replacing submitted values.

```go
return newProductPage.Render(c, form, http.StatusUnprocessableEntity), nil
```

Go checks the controller and form against the signature of `ProductsController.New`.
The GET and the rejected POST share the page's layout and frame rules.

When an action can redirect or render its own page, declare the view once
and register it with `c.LoadViews(web.WithLayout(progress, "layouts/panel"))`.
Go checks both arguments against the view when you call `RenderView`.

```go
const progress web.View[*Imports, domain.ImportRun] = "imports/show.html.grail"

func (c *Imports) showProgress(run domain.ImportRun) web.Response {
    if run.Status == "completed" {
        return c.Redirect("/rooms")
    }
    return web.RenderView(c, progress, run, http.StatusOK)
}
```

For a standalone card, include the following constant
in `LoadViews` and call `card.Render(c, c.ApplicationHelper, product)`
from a helper, or pass `views.Snapshot()` and an independent helper outside
a request.

```go
const card web.View[ApplicationHelper, domain.Product] = "products/_card.html.grail"
```

For a worker, bind the view once with
`render := web.Renderer(views.Snapshot(), card)`. In a controller, pass
`web.Renderer(c, card)` to the operation that broadcasts
the card. Calling `render(product)` returns owned HTML bytes or an error
with no partial output. The helper must be an empty struct. Pass all
per-message values in the data. The callback keeps its snapshot across
reloads, so bind it per request or job to pick up edits.

Use `{% render "shared/logo" %}` when a partial needs no input. It can
use `view`, but referencing `data` fails at load time. A wrapping partial
such as `{% render "page" do %}{{ data.Name }}{% end %}` sees the
controller, while the yielded block keeps the caller’s scope.

Inside Show, `{% render "card", data %}` uses the same file with the
controller as receiver. Include underscore files in embed patterns.
Dispatch pins the current snapshot before the action starts.
`views.Reload(files)` publishes a complete replacement only on success.

### Template handlers

To use a trusted source format such as `products/_card.html.card`, add
a handler at the start of `LoadViews` in `web/controllers/application_controller.go`.
This covers embedded and development views.

```go
entries = append(entries, web.ViewHandler{
    Suffix: ".html.card",
    Translate: func(path, source string) (string, error) {
        return strings.ReplaceAll(source, "[[stock]]", "{{ view.Stock(data) }}"), nil
    },
})
```

The partial can now contain `<strong>[[stock]]</strong>`. Render it with
`{% render "card", data %}`. A standalone `web.View` keeps the key
`products/_card.html.grail`. Grail tries that file first, then registered
handlers for the same format in order. Only a missing file permits
fallback. Pages, partials and layouts share this lookup in one set.

Generate Grail source from trusted files only. Pass user values through
`data` or helpers so contextual escaping applies. Keep the translation
deterministic and preserve line breaks for diagnostics. Reload watches
template files and cannot detect dependencies read inside a translator.
Changes to Go code require a rebuild.

### Development reloads

From the root of a generated app, run `bin/grail server` with `GRAIL_ENV`
unset or set to `development`. Edit a page, partial or layout under
`web/views` and request the page again. The server checks the files
read by that view set when it takes a snapshot, including candidates for
a more specific layout. It recompiles only on change. A broken edit
logs a diagnostic and leaves the last valid set in service. Fix the file
and refresh. Each controller's view set reloads independently.

The generated `web/views.go` embeds `all:views` and passes the files to
`ApplicationController`. A controller package can load shared layouts
without importing the parent router. To test just that package, supply
an `fs.FS` containing a `views` directory. In `web/controllers/`, use
`os.DirFS("..")` to read the same templates as the app.

```go
func (c *ApplicationController) LoadViews(entries ...web.ViewBinding) {
    c.Views = web.MustLoadApplicationViews(c.Files, entries...)
}
```

The helper panics on invalid startup templates. The CLI sets
`GRAIL_RELOAD_VIEWS=1` for development and clears it for other environments.
Leave it unset in deployed binaries to use embedded views. The `all:views`
pattern includes nested directories and underscore-prefixed partials.
Keep only view sources in this tree, since Go also embeds hidden files.
Rebuild before deploying or after changing Go helpers, routes or mail templates.

Use `LoadViews` or `LoadDevelopmentViews` directly for a different filesystem,
custom diagnostics or startup errors returned to the caller.

### Localized pages

When only labels differ, use one template and pass translated values.
[Stockroom](../examples/store/web/controllers/products_controller.go) chooses the language
for each edit and keeps it on the form action and conflict reload link.

When markup differs, supply an `fs.FS` that tries configured locales in
order. The [working example](../examples/store/web/controllers/locale_test.go) uses
`localizedHTML`, an application function. It tries `form.fr-CA.html.grail`,
`form.fr.html.grail`, `form.en.html.grail` and finally `form.html.grail`.
Each partial and layout uses the same search order independently.

```go
source := localizedHTML(files, []string{"fr-CA", "fr", "en"})
views, err := web.LoadViews(source, web.WithLayout(editor, "layouts/application"))
```

For variants, pass configured names in priority order. For example,
`localizedHTML(files, []string{"fr", "en"}, "phone", "tablet")` tries
`form.fr.html+phone.grail`, `form.fr.html+tablet.grail` and
`form.fr.html.grail` before any English file. The last fallback is
the unlocalized set. A broken template stops lookup.

Build a set per supported combination at startup. Select a configured set before
dispatch pins the snapshot. Keep request strings out of file paths and
pass the same lookup policy to Reload. Only a missing file allows fallback.
Each set reloads independently. Include the locale and variant in shared cache keys
when translated data affects output.

### Standalone layouts and shared fragments

Embed `web.ViewContent` on a fresh page receiver. A body can call
`{{ view.Title(data.Name) }}` and append to named sections with
`{% view.Append("scripts") do %}…{% end %}`. The layout reads
`{{ view.PageTitle() }}`, `{{ data }}` for the rendered body and
`{{ view.Section("scripts") }}`. Register a required layout by logical
path and render through the original typed entry.

```go
type ProductPage struct{ web.ViewContent }

const product web.View[*ProductPage, domain.Product] = "products/show.html.grail"
c.LoadViews(web.WithLayout(product, "layouts/shop"))
body, err := product.Render(c.Views.Snapshot(), &ProductPage{}, item)
```

Partials can add styles to the same section as the page. For example,
[Campfire’s image viewer](../examples/campfire/web/views/messages/_viewer.html.grail)
appends its stylesheet to `"head"`. The [room layout](../examples/campfire/web/views/layouts/rooms.html.grail)
renders `{{ view.Section("head") }}` before the account stylesheet so
administrators can override rules of equal specificity. A frame response
skips the layout, so load the styles it needs on the page that hosts it.

For shared HTML, register a `web.Fragment` in place of a plain card
entry. Use a zero-size helper and named, non-generic application types.
The helper runs only on a miss. Keep title, scripts, tokens and private
controls outside the card. The application must authorize the read
before consulting the cache and key every value affecting the output.

```go
card := web.Fragment[ApplicationHelper, domain.Product]{
    Entry: "products/_card.html.grail", Revision: "shop/card/v1",
}
c.LoadViews(card)
body, err := card.Cached(c.Views.Snapshot(), store, key, item)
```

Reserve the `web.FragmentStore` for trusted HTML. The renderer includes
the template and literal partials in its digest. Bump Revision when Go
helper behavior changes. See the [generated shop preview](../cmd/grail/testdata/preview.go)
and [Campfire message card](../examples/campfire/web/helpers/message_helpers.go).

### Shared message cards

Use `Collection` to render a slice in order, including repeated items.
Return an empty key for an item to render it without reading or writing
the store. A render error discards the combined output. Each successful
card can be reused independently.

```go
func (c *ApplicationController) MessageCards(posts []domain.Post) (template.HTML, error) {
    return messageCard.Collection(c, messageCards, posts, domain.Post.PresentationKey)
}
```

Register the fragment alongside every page that calls
`{{ view.MessageCards(data.Posts) }}`. [Campfire](../examples/campfire/web/controllers/messages/messages_controller.go)
uses the same card for the initial room and older messages. Its
[key](../examples/campfire/chat/messages.go) includes the author and
ordered boosts because either can change without touching the message.
Keep viewer-specific state outside the fragment.

### Database-backed fragments

For PostgreSQL or SQLite, use the fragment digest with `cache.Typed`.
This lets the request context reach the database and returns errors to
the controller. Reserve a namespace writable only by trusted renderers.
Use a separate namespace for user input. Use the same snapshot for the
digest and the render.

```go
// At startup. SQLite uses cache.SQLite with the same namespace.
store := cache.Postgres{DB: pool, Namespace: "shop/html"}
cards := cache.Typed[template.HTML](store, nil)

// In the request, after authorization. Include tenant, audience, locale
// and product revision in key whenever they affect this card.
snapshot := views.Snapshot()
digest, err := card.Digest(snapshot)
if err != nil {
    return "", err
}
return cards.Fetch(ctx, digest+"/"+key, cache.FetchOptions{TTL: time.Hour},
    func(context.Context) (template.HTML, error) {
        return card.Render(snapshot, ApplicationHelper{}, item)
    })
```

`template.HTML` comes from `html/template`. A cache hit bypasses escaping,
so protect the database and every writer to that namespace. Use
[authenticated cache values](../cache/README.md#encrypted-values) if
the database itself is outside that trust boundary.

## Private conditional responses

Authorize the request before testing a validator. If the response bytes
are already available, `web.ServePrivate(w, r, mediaType, body)` hashes
them and lets net/http check the request.

For a typed HTML view, register the entry with your controller's view
set and return it after checking access. For example, a price visible
only to members can depend on the viewer's discount and the template.

```go
var price = web.View[*ProductsController, string]("products/price.html.grail")

// In the action, after loading the authorized price:
return web.RenderPrivate(c, price, formattedPrice), nil
```

Every request renders the view. The browser can reuse the previous
response if the HTML still matches. Keep sensitive pages that must
never be stored on the default form protection policy.

For an expensive render, return a `web.Private` response from the action.
The version must change whenever the bytes could change. For example,
a page made entirely from one authorized, immutable text revision can use

```go
return web.Private(c.Request, "text/plain; charset=utf-8", revision, func(out io.Writer) error {
    return document.WriteText(out)
}), nil
```

The callback runs at most once. Matching GET and HEAD requests receive a
bodyless 304 without calling it. A handler can pass the response to
`web.Send` for the same buffering and error handling. Both APIs set
`Cache-Control: private, no-cache`. Keep the default no-store policy on
pages that clients must never retain.

For HTML, include the pinned template trees, helper revisions, locale,
permissions, and all other display inputs. `fragment.Digest(snapshot)`
covers the declared revision and literal partials. Include separately
rendered fragments explicitly. For a timeline, combine the page and card
digests with the visible cards and paging controls. A timestamp on the parent record misses edits to its
associations.

## Modification dates and public responses

A published catalog can use a date, an exact version, or both. Include
all template and data changes in the publication revision and date.

```go
policy := web.Conditional{
    Version:      catalog.Revision,
    LastModified: catalog.PublishedAt,
    Public:       true,
}
return policy.Render(c.Request, web.HTML, func(out io.Writer) error {
    return catalog.WriteHTML(out)
}), nil
```

`Public` allows shared caches to store the representation and requires
revalidation before reuse. Leave it false for a private response. Use
`web.Send` or controller dispatch. Mount public endpoints outside
`FormProtection`. Grail rejects public responses carrying staged cookies,
including those set in an After filter. Outer middleware must also keep
cookies off these responses. The application owns authorization, `Vary`
and ensuring all viewers of a public representation see identical bytes.

For a public file already in memory, choose how long shared caches may
reuse it. `PublicCache.Bytes` sets a strong ETag, handles conditional and
range requests, and applies the same cookie checks. Supply a trusted media
type and keep the bytes unchanged until dispatch finishes.

```go
prices := web.PublicCache{MaxAge: 15*time.Minute, StaleWhileRevalidate: time.Hour}
return prices.Bytes(c.Request, "text/csv; charset=utf-8", data), nil
```

Use whole seconds and a positive `MaxAge`. Omit `StaleWhileRevalidate`
to leave out the stale window. Use `Conditional` for immediate revalidation.
For a specialized handler such as `storage.Preview(data)`, use
`prices.Serve(c.Request, data, handler)`. The handler must serve the same
bytes and honor request preconditions.

`If-None-Match` takes precedence over `If-Modified-Since`. Clients can
send only the date even when you publish both. Omit `LastModified` if
different revisions can share an HTTP second or if a change of viewer
can change the output without advancing the date. The [shop example](../cmd/grail/testdata/preview.go)
uses a version alone for personalized cards.

## Response formats

For HTML controllers, use `web.BindActions(c, methods, web.HTMLOnly)`.
The wrapper adds `Vary: Accept` and returns 406 before dispatch when the
request excludes HTML. A Turbo form submission can redirect to a GET
that still prefers streams. If the action renders only HTML, offer only
HTML so the browser receives its acceptable fallback.

For password resets, invitations and sign-in links, pass `web.SensitiveHTML`
to `BindActions`. It sets `Referrer-Policy: no-referrer` and
`Cache-Control: no-store` before `HTMLOnly` runs, including on a 406.
Keep these headers when rendering the response.

Offer bare media types in default order. The selector reads Accept only.
A route that fixes a format can skip negotiation and its Vary entry.

In an action or filter, `format := c.Negotiate(web.HTML, web.TurboStream)`
stages `Vary: Accept` even when no offer matches. It preserves existing
fields, including `Vary: *`. Choose the fallback or return 406 before
writing to the database. [Campfire](../examples/campfire/web/controllers/messages/messages_controller.go)
offers HTML alone for edits inside a Turbo frame.

In a plain HTTP handler, set the header yourself.

```go
w.Header().Add("Vary", "Accept")
switch web.Negotiate(r, web.HTML, web.JSON, "text/csv") {
case web.HTML:
    showPage(w, r)
case web.JSON:
    showJSON(w, r)
case "text/csv":
    download(w, r)
default:
    w.WriteHeader(http.StatusNotAcceptable)
}
```

Register fixed formats explicitly. A handler for `/people.json` can
serve JSON regardless of Accept and omit `Vary: Accept`. On a negotiated
route like `/files/{id}`, a dot in the ID has no special meaning.

An absent header selects the first offer. An empty header, no offers
or no acceptable match returns the empty string. Health keeps its HTML
fallback for liveness checks. Campfire offers `web.TurboStream` alongside
HTML for message changes. For a Turbo request, return a registered
standalone view with an empty helper struct, for example
`return web.RenderTurboView(c, invalidPrice, message, 422), nil`.
The view uses the request’s template snapshot. If a transaction already
rendered the stream for broadcast, return the same trusted HTML with
`return web.RenderTurboStream(payload, 200), nil`. Both responses stage
the status, Turbo media type and body until the filters succeed.

For each offer, exact types take priority over type wildcards and then
`*/*`. With `text/html;q=0, */*;q=1`, only JSON and CSV remain eligible
above. Among equally specific ranges for one offer, the highest quality
wins. Compare eligible offers by quality, specificity, request order
and finally offer order. Quality accepts up to three decimal places.
Invalid weights discard that range. Other parameters do not distinguish
formats. Offer aliases explicitly when the application supports them.
See [HTTP Accept](https://www.rfc-editor.org/rfc/rfc9110.html#section-12.5.1)
for the media range precedence rules.

## Request IDs

Wrap browser routes with `web.RequestIDs(web.ReportErrors(mux))` to
return an opaque `X-Request-ID` and include `request_id` in error reports.
Use `web.RequestID(r.Context())` in a handler. It returns an empty string
outside this middleware. Incoming IDs are ignored so callers cannot
choose a log key. Mount public cacheable files separately so a shared
response cannot replay a previous request's ID.

To trace rejected forms too, put `RequestIDs` outside form protection.
[Campfire](../examples/campfire/web/routes.go) wraps its dynamic mux once
for bots and browser requests. Only browser requests pass through form
protection. Cacheable files stay on the outer mux.

Jobs enqueued with the request context inherit the identifier in their
[environment](../job/README.md#request-correlation).
[Stockroom](../examples/store/observe.go) attaches its own logger
and times queries through pgx.

## Request failures

Wrap the mux with `web.ReportErrors` so [subscribers](../report/README.md)
on the request context see the matched route pattern. Bound controller
actions preserve the inner match across middleware that copies the request.
For plain HTTP handlers, wrap the matching mux directly. Reports use source
`application.action_dispatch` and omit concrete URLs and query strings.
Without a subscriber, the fallback logger includes the route pattern and error type.
A controller filter can add fields to the current request. Derive the
context from the one passed to the filter so the request ID, cancellation,
redactors and subscribers travel together.

```go
func (c *Orders) annotate(ctx context.Context) (web.Response, error) {
    ctx = report.WithFields(ctx, report.Fields{"area": "orders"})
    c.Request = c.Request.WithContext(ctx)
    return nil, nil
}
```

Later filters and the action receive that context. Bound actions use it
for failures and `ReportErrors` uses it for escaping panics. The original
HTTP request still determines the route pattern and client cancellation.
Choose fields that are safe for your subscribers to receive.

Direct `report.Send` calls inside the mux also reach that logger. Use a fixed
source name. The logger omits application fields, error messages and stacks.
`web.Failure` returns a generic 500 and reports the error. Missing rows from
pgx and database/sql return 404 without reporting. For `/rooms/{room}/messages/{id}`,
use `web.PathID(r, "room")` and `web.ID(r)`. Both require positive
int64 values and return `sql.ErrNoRows` for missing or invalid IDs.
Body limit errors return
413 without reporting. When both the request and the failed operation are
canceled, the handler skips the response and report. Cancellation of a
sub-operation on a live request still reports a failure. After committing a
response, a broken pipe or connection reset during delivery needs no report.
The same errors from upstream dependencies still reach subscribers. These exceptions
apply to a single cause, including ordinary wrappers and `errors.Join(err, nil)`.
If rollback fails too, `Failure` reports the combined error and returns
a generic 500. Before calling `Failure`, use
[`report.IsOnly(err, inventory.ErrStale)`](../report/README.md#handling-a-rejection)
to recognize a stale edit. Guard an `errors.As` match for validation errors
with `report.Single(err)`.

The middleware reports panics except `http.ErrAbortHandler` and rethrows
the original value. The server retains control of connection handling and
may log panic details independently.

### Browser error pages

Supply static HTML when a visitor needs a way back after a failed request.
The pages work even when the application database or view renderer fails.

```go
pages := web.ErrorPages{
    NotFound:            `<title>Missing product</title><a href="/products">Catalog</a>`,
    InternalServerError: `<title>Store unavailable</title><p>Try again later.</p>`,
}
handler := web.ReportErrors(pages.Handler(mux))
```

Wrap a `*http.ServeMux` directly to include unmatched URLs. With
`BrowserRoutes`, install the pages inside the browser protection function
to leave API requests alone. [Campfire](../examples/campfire/web/routes.go)
embeds its two documents at build time.

`Failure` and Grail route misses use these pages when HTML wins negotiation
against plain text, JSON and Turbo Streams. An absent Accept header or
`*/*` keeps the plain text response. HEAD omits the HTML body. Leave either
field empty for the default. Use only trusted markup. No request or error
details are interpolated. Explicit responses such as an invalid form with
status 422 pass through. Panic handling and reporting stay the same.

## Browser tokens

For one button, use `{{ view.ButtonTo("Sign out", "/session", "DELETE") }}`.
For custom markup, pass the destination and verb once to the generated
`shared/form` partial. It renders the action, browser method and hidden fields.

```jinja
{% render "shared/form", view.Submission(view.RetryPath(data.ID), "POST") do %}
  <button class="btn btn--reversed">Try again</button>
{% end %}
```

Both helpers require a local action. GET omits the token. Writes fail
without one. For [file inputs](#files-and-secrets), call `WithFiles()`
on the submission.

On GET or HEAD the middleware sets an HttpOnly, SameSite=Lax browser secret as needed and makes a newly masked token available through `web.Token(r)`. Render it in the hidden `authenticity_token` field or send it in `X-CSRF-Token` on an unsafe request. In a controller view, use `{{ view.CSRFToken() }}` for the hidden field value. A top-level link from another site reuses the browser secret so forms open in other tabs remain valid. Cross-site POSTs still fail.

For same-origin JavaScript requests, pass the masked request token and
any CSP nonce to the layout. Keep these tags out of shared caches.

```html
{% if data.Token != "" %}<meta name="csrf-param" content="authenticity_token">
<meta name="csrf-token" content="{{ data.Token }}">{% end %}
{% if data.Nonce != "" %}<meta name="csp-nonce" content="{{ data.Nonce }}">{% end %}
```

Native forms still need their hidden inputs. The application generates
the nonce and includes the same value in its Content-Security-Policy header.

URL-encoded and multipart forms are parsed before dispatch. A POST can override its method with one body field named `_method` containing `PUT`, `PATCH` or `DELETE`. Repeated fields and file parts under that name return 400 after token verification. Query parameters cannot override the method. JSON requests use the header and leave decoding to the handler. Check body read errors, including `*http.MaxBytesError` for streamed bodies. OPTIONS passes through. Independent webhooks can be mounted separately with their own authentication.

Use the same name for the session cookie and form protection.

```go
const session web.SessionCookie = "session_token"

handler := web.FormProtection{SessionCookie: session}.Handler(mux)
```

Authenticate `session.Token(r)` against your session store. It returns an
empty string when the cookie is missing. After creating or rotating the
session, stage its opaque token and redirect to a GET.

```go
return c.Redirect("/account"), session.Set(c, c.Request, token)
```

After revoking a session, pass an empty token to delete the cookie.
Both operations clear the browser’s CSRF secret. Failed renders discard
both changes. A form from the previous session receives 403. If you manage
cookies yourself, call `web.ResetCSRF(w, r)` on each session change.

The cookie lasts for the browser session. Enforce expiry in the session
store and use HTTPS in deployment. See [OWASP's CSRF guidance](https://cheatsheetseries.owasp.org/cheatsheets/Cross-Site_Request_Forgery_Prevention_Cheat_Sheet.html).

## Reverse proxies

By default `web.RemoteIP` and `web.IsHTTPS` use the connection peer and TLS state. Set `GRAIL_TRUSTED_PROXIES` in the example apps or generated server to a comma-separated list of proxy CIDRs, for example `192.0.2.17/32,2001:db8::17/128`. Include only addresses controlled by the proxy operators. Preserve the public Host header.

Each trusted proxy must append the connecting IP to `X-Forwarded-For`. The final proxy must overwrite `X-Forwarded-Proto` with one verified lowercase browser scheme, `http` or `https`. Mixed-case values return 400. Grail walks addresses from the right until it reaches an untrusted address. Missing or malformed required headers from a trusted peer return 400. Other peers cannot supply forwarding metadata. See [MDN's trusted proxy guidance](https://developer.mozilla.org/en-US/docs/Web/HTTP/Reference/Headers/X-Forwarded-For).

Use `web.HostCookieName(r, name)` for reads and writes. On HTTPS it adds the `__Host-` prefix. Set Secure using `web.IsHTTPS(r)`, use Path=/ and omit Domain. Restrict plain HTTP to local development and enforce HTTPS at the public edge.

## Encrypted cookies

Construct `web.NewEncryptedCookie[T]("notice", keys...)` once using [32-byte encryption keys](../signed/README.md#encrypted-messages), oldest first. Call `Set(w, r, value, expiresAt)` before sending headers. A zero expiration creates a browser session cookie without a server-enforced deadline. With a deadline, the browser receives both Expires and a relative Max-Age to tolerate clock skew. The server checks the authenticated deadline independently. Writes exceeding 4,096 bytes including attributes return ErrCookieOverflow.

`Get(r)` returns http.ErrNoCookie for missing, expired or invalid values. `Delete(w, r)` expires the cookie. `Take(w, r)` reads and expires a presented cookie in the response. Concurrent requests can read the same cookie. Use server-side state for single-use actions. [Stockroom](../examples/store/web/controllers/products_controller.go) checks the destination path before consuming a confirmation.

Grail uses HttpOnly, SameSite=Lax and Path=/ with no Domain. HTTPS adds Secure and the __Host- prefix. The authenticated purpose includes the exact wire name. For Rails interoperability use the same derived encryption key, cookie name, JSON serialization, cookie metadata and AES-256-GCM. Grail never falls back to unscoped cookies or Marshal. Reading with an old key leaves the cookie unchanged. `value, rotated, err := cookie.GetWithRotation(r)` reports a successful fallback read. Call `Set` before writing headers if the cookie should be reissued with the current key. Supply the intended deadline from application state. A session cookie has no authenticated deadline.

## Flash messages

Use a flash to carry short presentation messages across a redirect. Create one store at startup with a positive lifetime and independent encryption keys.

```go
notices, err := web.NewFlashStore[string]("messages", time.Minute, key)
if err != nil {
    return err
}
```

Return a redirect with the notice after saving a record. Status zero
uses the usual redirect defaults, including 303 after a POST. Pass 302
for a client that expects it. The response replaces the previous message
and keeps the query and fragment out of the cookie. Limit dynamic text
so a long name cannot cause `ErrCookieOverflow` after the save.

```go
return notices.Redirect(c.Request, path, 0, "Saved product."), nil
```

Read the notice before rendering. Only a GET matching the escaped
destination path clears the cookie. An unrelated tab or HEAD request
leaves it alone.

```go
page.Notice, _ = notices.Take(c, c.Request)
```

When a redirect leads through another page, pass the original escaped
path to `TakeFor` at the final page. [Campfire](../examples/campfire/web/controllers/rooms/rooms_controller.go)
uses `/` when the welcome page redirects to the last room.

For multiple keys or messages that need to survive another request,
use `flash := notices.Load(r)` once per handler and call
`notices.Commit(w, r, flash)` before writing headers. Keep this lifecycle
in a separate store from destination messages, since `Take` deletes
the whole cookie on a match.

| Operation | Visible now | Included at the next commit |
| --- | --- | --- |
| Load an incoming message | Yes | No |
| Set or Update | Yes | Yes |
| Now or Discard | Yes | No |
| Keep | Yes | Yes |
| Delete or Clear | No | No |

Keep and Discard take optional keys and apply to all messages when called with no keys. Replace clears existing messages and assigns a new set. All returns a shallow copy. New messages supersede earlier values under the same key. Commit renews the lifetime of any retained messages. Reading an empty flash or showing only a current-request alert with no incoming cookie sends no cookie.

The [store](flash_store.go) encrypts the Rails JSON flash value in a dedicated cookie. It has no automatic link to a login session. Clear it at session boundaries if needed. Concurrent requests can see the same messages and the last cookie write wins. Keep permissions, credentials and single-use actions in server-side state.

[Stockroom](../examples/store/web/controllers/products_controller.go) uses the product path as its destination. To compare the lifecycle with Action Dispatch directly, set GRAIL_RAILS_ROOT to the absolute Rails checkout path and run `go test -count=1 ./web -run Flash`.
