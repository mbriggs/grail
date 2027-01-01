# Test an application through its routes

Import `github.com/mbriggs/grail/web/webtest` in your application's
`web_test` package. Use the database setup from a generated request test.
For a shop with [authentication](../../cmd/grail/README.md#generate-session-authentication)
and a user you created in that database, exercise the whole sign-in flow.

```go
handler, err := web.Routes(db)
if err != nil {
    t.Fatal(err)
}
customer := webtest.New(t, handler, "https://shop.example")
guest := customer.NewSession()
login := customer.Post("/session", url.Values{
    "email_address":      {"customer@example.org"},
    "password":           {"test password"},
    "authenticity_token": {customer.GetToken("/session/new")},
}, 303)
webtest.AssertRedirect(t, login, "/session")
customer.Get("/session", 200)
guest.Get("/session", 302)
```

`NewSession` uses the same test, handler and origin with an empty cookie
jar. Use `webtest.New` for a different host or protocol. Start paths with a slash.
The status argument checks the immediate response. Inspect the returned
`*httptest.ResponseRecorder` for the body, headers or cookie attributes.
If the status is unexpected, the test prints the request path with the redirect,
alerts, allowed methods or short plain text from the response. For a server error
or refused form it prints the reason that the response leaves out. Keep real
credentials and customer data out of tests.

Use `AssertRedirect` to check the exact destination, including the query
string. To send a form with a custom method or headers, build the request
with `Form` and pass it to `Do`. The session supplies the host and TLS state.

```go
req := webtest.Form(t, "PATCH", "/account", fields)
req.Header.Set("Accept", "application/json")
customer.Do(req, 204)
```

For other bodies, pass a request built with `httptest.NewRequestWithContext`.

When a test starts with a signed-in customer, call the generated
`signInForTest(t, db, customer)` in `web_test`. To use a particular customer,
create a session for them in the application and pass its token to
`customer.SetSession(controllers.SessionCookie, token)`. The helper uses the
application’s cookie settings for the test origin and clears the old form
secret. Fetch a fresh form before submitting it.

`customer.SetSession(controllers.SessionCookie, "")` clears the browser
cookie. The session still exists in the database. To test revocation, send
the sign-out request and use `SetCookie` to replay the saved cookie.

Read a cookie that a response sets with `webtest.Cookie(t, response, name)`,
including its attributes. It fails if the response sets that name twice or not
at all. `customer.Cookies(path)` returns what the session would send next. Pass
those to [cabletest](../../actioncable/cabletest/README.md) to open a WebSocket.

Use `Multipart` to send files along with the form’s hidden fields. Repeat
a file field to check how the application handles ambiguous uploads.
Set `ContentType` to test a browser’s declared type independently of the
filename and bytes. It defaults to `application/octet-stream`.

```go
fields := url.Values{
    "_method": {"PATCH"},
    "authenticity_token": {customer.GetToken("/account/edit")},
}
req := webtest.Multipart(t, "/account", fields,
    webtest.File{Field: "account[logo]", Name: "logo.png", ContentType: "image/png", Data: pngBytes})
customer.Do(req, 302)
```

`GetToken` sends a GET, expects 200 and extracts the form token. If you
already have the page, use `webtest.Token(t, page)` to avoid a second request.
Both read hidden inputs inside forms, ignoring disabled inputs and
inert template content. They fail the test on missing, empty or conflicting
tokens. A new login can invalidate an older form. Fetch the next form
before submitting it. Pass empty or repeated fields explicitly to test
rejections.

The handler runs in process, with no listener or redirect following.
The helper reads Grail's token markup and sends exactly your form values.
Use a [browser](../browsertest/README.md) to check native form submission,
JavaScript, SameSite behavior and cross-origin policies.

## Submit a page's form

`Submit` opens a page and sends one of its forms as a browser would. It fills in
the token, hidden fields and values already shown, so a test names only what a
visitor changes.

The request names the page as its `Referer`, so an action that uses `BackPath` goes back
there, as it does in a browser. `Post` and `Do` send only the headers you set.

```go
customer.Submit("/items/3/edit", "/items/3", url.Values{
    "item[name]":   {"Mug"},
    "item[active]": {"0"},
}, 303)
customer.Submit("/items/3", "DELETE /items/3", nil, 303)
```

Put the method first when several forms go to the same path. The test fails if the
form is missing, has no such control or doesn't offer the choice, which catches a
field that a page forgot. For a check box, `"1"` checks it and `"0"` clears it.
`Submit` keeps the hidden `"0"` in place. An empty list clears a text field or a
group of check boxes. To press a button other than the first, give its name and
value.

It ignores rules such as `required`, so a test can send a value the server should
reject. It runs no scripts. Use `Post` for a request that no page would make, and
`Multipart` to send a file.

When several forms go to one address, `Press` picks the button by its label instead:

```go
customer.Press("/customers/7", "Stop email", nil, 303)
```

Two buttons with the same label fail the test. If they belong to different rows, use
`Submit` with the row's address. If those forms share an address too, name the row in each
button's `aria-label`, such as `Add product to Mugs`. Someone using a screen reader needs that to
tell the buttons apart, and the test can then press the one it means. Leave the form's hidden fields
out of the changes, so that a wrong one fails the test.

`SubmitFrom` sends a form from a page the test already has. Use it when the page holds
a challenge to answer, to correct a rejected form, or to send one form twice.

```go
page := customer.Get("/signin/passkey", 200)
answer := url.Values{"credential": {device.Sign(t, challengeIn(t, page))}}
customer.SubmitFrom(page, "/signin/passkey", answer, 303)
customer.SubmitFrom(page, "/signin/passkey", answer, 422) // A challenge works once.
```

`FormValues` returns what it would send. Change that to forge a request, then use
`Post`.

## Check the response

To check a saved value without depending on the tag around it, use
`webtest.AssertText(t, customer.Get(path, 200), "Spring")`. The helper
matches one complete text node in the HTML body after trimming spaces.
It decodes HTML entities and ignores scripts, styles and template content.
Use a browser if the test needs to prove that a reader can see the text.

To check a form after a rejected edit, name the field that should keep
the submitted value.

```go
webtest.AssertValue(t, rejected, "product[inventory_count]", "twelve")
```

`AssertValue` requires one scalar input or textarea with that name in
a form. It decodes HTML entities and preserves spaces. It skips disabled
controls, hidden inputs, checkboxes, radio buttons, file inputs, buttons
and template content. The assertion checks what the server sent. A
browser may format a date or time differently.

Use `AssertControlValue` for a hidden lock version or the unsaved values on
a conflict page. It also reads disabled controls and those outside a form.
Use `AssertChecked` for a checkbox. It ignores the hidden unchecked value.

```go
webtest.AssertControlValue(t, rejected, "version", "0")
webtest.AssertChecked(t, rejected, "item[notify]", true)
```

`Attributes` reads what a page gives its scripts or links to. It returns every value of the
attribute in the page's order, without template content.

```go
ids := webtest.Attributes(t, page, "data-reorder-id")
```

Generated request tests save a record, open its edit page and compare every
submitted field with `AssertValues(t, page, "item", fields)`. It fails if the
save dropped a value or the page has no control for it. A field you leave out
of `fields` isn't checked, so submit each one with a value that differs from
its default.

## Test one controller

Use `webtest.Files(t)` to load a controller’s views and assets without
importing the application router. It opens the `web` directory beside the
nearest `go.mod`. The same call works in `web/controllers` and
`web/controllers/users`.

[Stockroom](../../examples/store/web/controllers/view_test.go) loads just
the product editor for its rendering test.

```go
const editorBody web.View[*ProductsController, *productEditor] = "products/_editor.html.grail"
views := web.MustLoadApplicationViews(webtest.Files(t), "", editorBody.WithoutLayout())
```

[Campfire](../../examples/campfire/web/internal/controllertest/controller.go)
also passes the files to `web.LoadAssets`. Each feature registers its own
routes. Use the full application handler to check how those routes interact.

## Check every route

`Routes` lists what the application answers. Keep who may use each route in a table, and a
route that somebody adds without a decision fails the test:

```go
roles := map[string]string{
    "GET /orders":        "staff",
    "DELETE /users/{id}": "admin",
    // ...
}
for _, route := range webtest.Routes(t, handler) {
    if roles[route] == "" {
        t.Errorf("say who may use %s", route)
    }
}
```

`AssertRoutes` checks a page the other way round. Each link and form on it has to go to a route that
the application answers. Add it to the tests that open your pages with records of every kind:

```go
staff.AssertRoutes(staff.Get("/orders/3", 200))
```

It opens nothing. So it finds a mistyped address or an action that you removed, but not a link to a
record that's gone or a file that was never there. Links to other sites aren't checked. `AssertFormRoutes` leaves out the
links.

To check who may use each route, request it as somebody without the role, here a guest. `Send` returns the response whatever its
status, with the session's cookies and origin.

```go
guest := customer.NewSession()
token := guest.GetToken("/session/new")
for route, role := range roles {
    method, pattern, found := strings.Cut(route, " ")
    if !found { // It answers every method.
        method, pattern = "POST", route
    }
    r := webtest.Form(t, method, strings.ReplaceAll(pattern, "{id}", "987654"), nil)
    r.Header.Set("X-CSRF-Token", token)
    w := guest.Send(r)
    asked := strings.HasPrefix(w.Header().Get("Location"), "/session/new")
    if role != "guest" && !asked {
        t.Errorf("%s let a guest in: %d", route, w.Code)
    }
}
```

The session keeps the cookies that a response sets. A route that ends the session, such as
`DELETE /session`, makes the token useless for the requests after it, so leave it out of the loop
and ask it last. Do the same with a signed-in user for the roles they lack. The list has the patterns as they were
registered, with those of `App.Public`, `App.API` and Grail's health checks. A handler that
stands for many paths, such as `/assets/`, is one line. Pass the handler from `App.Handler`, since
one of your own around it hides the routes. `App.Wrap` runs a handler around the browser routes,
and paths that it answers by itself aren't in the list.
