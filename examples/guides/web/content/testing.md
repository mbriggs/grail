# Test a change

The warehouse has room for 500 mugs. Teach the shop to reject 501 and show that the failed edit leaves 500 on the shelf.

## Follow the form and its CSRF token {#handler}

Start with the [shop](/guides/shop) and its [stock validation](/guides/product-forms). Run the generated request test from the shop directory. On PostgreSQL, [set up the test database](/guides/migrations#postgresql) first.

```bash
go test -count=1 -v ./web -run '^TestProducts$'
```

Look for `--- PASS: TestProducts`. Open `web/products_test.go` and follow the requests in that test.

1. The client opens the new product form. It keeps the cookies, and the test reads the form’s authenticity token.
2. [ExampleValues](https://pkg.go.dev/github.com/mbriggs/grail/web/webtest#ExampleValues) fills the visible fields. The test can override any value before submitting the form.
3. The server responds with a 303 redirect. The client makes a separate GET request to the address in `Location`.
4. The test changes the product name to `42`, checks the saved page and deletes the product.

When you have the form response, [webtest.Token(t, page)](https://pkg.go.dev/github.com/mbriggs/grail/web/webtest#Token)
reads the token without another request. If you only need the token,
[client.GetToken("/products/new")](https://pkg.go.dev/github.com/mbriggs/grail/web/webtest#Session.GetToken)
opens the form and reads it in one call. Grail checks the token against
the client’s cookie to prevent cross-site request forgery (CSRF).
Submit the form with the same client. If you send one client’s token
with another client’s cookie, the request fails with 403.

Once you add [authentication](/guides/authentication), the generated test signs in before it opens the form. In your own `web_test` tests, call `signInForTest(t, db, client)` to start with a signed-in user. The helper creates a session in the test database and calls [SetSession](https://pkg.go.dev/github.com/mbriggs/grail/web/webtest#Session.SetSession) to set the client’s cookie. Open the form **after** signing in so its token belongs to the new session.

## See the test fail {#limits}

In the SQLite shop, insert the following after the `webtest.AssertText` call that checks for `"42"`. The form already has `_method` set to `PATCH`. On PostgreSQL use just `"501"` in the slice. The generated PostgreSQL integer column has a smaller range.

```go
const count = "product[inventory_count]"
stock := values.Clone()
stock.Set(count, "500")
post(path, stock, 303)
webtest.AssertText(t, client.Get(path, 200), "500")

for _, tooMany := range []string{"501", "4294967296"} {
	stock.Set(count, tooMany)
	form := post(path, stock, 422)
	webtest.AssertText(t, form, "Shelf capacity is 500 units.")
	webtest.AssertValue(t, form, count, tooMany)
	webtest.AssertText(t, client.Get(path, 200), "500")
}
```

[Clone](https://pkg.go.dev/net/url#Values.Clone) gives the stock check its own form values. Otherwise the last rejected count would also go out with the next [shelf edit](/guides/migrations#clear).

Run the same test again. Expect `POST /products/1 returned 303, want 422 (redirects to "/products/1")`. Your product ID may differ. The test client reports the POST it sent. Grail reads `_method` and follows the PATCH route to `Update`. The redirect tells you the shop accepted 501 units.

## Make the rule pass {#capacity}

In `domain/product/input.go`, add this check just before `return errs` in `Input.Validate`.

```go
if in.InventoryCount > 500 {
	errs.AddCode(domain.Products.InventoryCount, "over_capacity", "Shelf capacity is 500 units.")
}
```

Rerun `TestProducts`. Look at the three assertions after the 422.

1. The form explains which rule failed. SQLite accepts a 64-bit count,
   so `4294967296` should reach the capacity rule. A 32-bit input would
   give you a conversion error instead.
2. [AssertValue](https://pkg.go.dev/github.com/mbriggs/grail/web/webtest#AssertValue)
   checks the rejected count in the named field. The seller can correct
   it without typing the whole number again.
3. A fresh GET still shows 500 on the shelf.

## Use an isolated database {#isolation}

Look at `db := requestDB(t)` near the top of `TestProducts`. The first
scaffold creates this helper in `web/application_test.go`. Call it once
per test in `package web_test`. Pass the same `record.DB` to the handler and
to any domain calls that set up or check the data.

- **SQLite** creates a temporary file and applies the shop’s migrations.
  You can commit changes and read them from a second connection.
- **PostgreSQL** uses [pgtest.Tx](https://pkg.go.dev/github.com/mbriggs/grail/testdb/pg#Tx)
  to start a transaction in the [test database](/guides/migrations#postgresql).
  The test rolls it back at cleanup. Sequences still advance, so read
  the ID from the saved product. Without `GRAIL_APP_TEST_URL`, `requestDB(t)` returns
  `nil`. The generated test can still open an anonymous form. It skips
  requests that need the database. Run `go test -v ./web` to see why.
  If the test database is missing a migration, the test stops and names the command to run.

A worker with its own PostgreSQL connection can’t see uncommitted
rows. For a [test that runs a worker](/guides/recovery), import
`example.com/shop/internal/testapp` and use `db := testapp.Records(t)`.
Pass that same `record.DB` to the worker, request handler and
[generated records](/guides/save-records#names). For tests that need a native pool,
use `testapp.Database(t)`. Each call to either test helper creates a private
database and removes it at cleanup.

On SQLite, `requestDB(t)` calls `testapp.Records(t)`. The first test to use it
runs the embedded migrations. Every test gets a fresh copy. If you need
to [test the migrations themselves](https://pkg.go.dev/github.com/mbriggs/grail/testdb#SQLite),
call `testdb.SQLite(t, database.Migrations)` directly.

On PostgreSQL, `testapp.Database(t)`
calls [pgtest.Fresh](https://pkg.go.dev/github.com/mbriggs/grail/testdb/pg#Fresh)
and requires a direct `GRAIL_APP_TEST_URL` with permission to create
databases. Your migrations run once and each test gets a copy.
Use a dedicated test server. If the URL is missing, the
private database test fails immediately.

## Try the same quote in two browsers {#two-clients}

Two clerks open a carrier’s rate form. One enters a UUID in uppercase.
The other pastes the same UUID in lowercase. Both have valid forms.
Only one quote should reach the database.

This exercise needs a shop without sign-in, where a new client can open the
form. If yours has sign-in, [start another shop](/guides/shop). Then
[add rates to it](/guides/migrations#rate). In `web/rates_test.go`, find the
two lines after `webtest.ExampleValues` that create a rate and submit it
again. Replace those two lines with the following code. Keep the rest
of `TestRates` in place.

```go
second := client.NewSession()
other := values.Clone()
other.Set("authenticity_token", second.GetToken(base+"/new"))
other.Set("rate[reference]", "10ac3268-a6ab-4d35-bd42-8bbc09d2e68f")
other.Set("rate[price]", "0.02")

values.Set("rate[reference]", "10AC3268-A6AB-4D35-BD42-8BBC09D2E68F")
values.Set("rate[price]", "0.01")
path := post(base, values, 303).Header().Get("Location")
rejected := second.Post(base, other, 422)
webtest.AssertText(t, rejected, "Reference is already in use.")
webtest.AssertValue(t, rejected, "rate[price]", "0.02")
webtest.AssertText(t, second.Get(path, 200), "0.01")
values.Set("rate[reference]", "10ac3268-a6ab-4d35-bd42-8bbc09d2e68f")
```

```bash
go test -count=1 -v ./web -run '^TestRates$'
```

The clients share a handler and database. [NewSession](https://pkg.go.dev/github.com/mbriggs/grail/web/webtest#Session.NewSession) gives the second clerk an empty cookie jar at the same address.
The generated `post` function supplies the first client’s token, so
the second clerk uses `second.Post` with the token from their own form.
The last line expects the edit page to show the stored UUID in lowercase.
The second clerk sees their draft price of `0.02` and can still open
the first clerk’s saved quote for `0.01`.

Look for `--- PASS: TestRates`. In the second clerk’s form, `other`,
change the last digit of the reference from `f` to `e` and rerun the test. Expect
`returned 303, want 422` in the failure. The second reference now identifies a
different quote. Change `e` back to `f` and rerun `TestRates`. It should
pass again. Before adding sign-in, restore the original two lines.

## Check the whole shop {#checks}

```bash
bin/grail db:generate --check
bin/grail lint
go test -count=1 ./...
```

A stale record file means the generated Go and the current schema disagree. Verify the database URL or path before regenerating. Review the diff alongside the migration.

## Change the markup {#markup}

In the [blog](/guides/getting-started#article), the post title moved from a list to a heading. Open `web/posts_test.go` and find the call to [webtest.AssertText](https://pkg.go.dev/github.com/mbriggs/grail/web/webtest#AssertText). The test changes the title to `42`, requests the post again and looks for that exact text. Both a heading and a list entry pass. A title of `142` fails.

Pass the full text between tags. For example, the generated account
page displays `Signed in as customer@example.org` in one text node.
An assertion for just `customer@example.org` fails. If you want to know
whether the post title is a heading, check for a heading in a browser.

To ask that question, give a script the same page. Save this in the blog as `web/post_browser_test.go`.

```go
package web_test

import (
	"fmt"
	"net/http/httptest"
	"testing"

	"example.com/blog/domain"
	"example.com/blog/internal/testapp"
	"example.com/blog/web"
	"github.com/mbriggs/grail/web/browsertest"
)

func TestPostHeading(t *testing.T) {
	db := testapp.Records(t)
	post, err := domain.Posts.Create(t.Context(), db,
		domain.Posts.Title.Set("The herons are back"), domain.Posts.Body.Set("Two pairs by the weir."))
	if err != nil {
		t.Fatal(err)
	}
	handler, err := web.Routes(db)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(handler)
	defer server.Close()
	browsertest.Run(t, "testdata/heading.mjs", fmt.Sprintf("%s/posts/%d", server.URL, post.ID), post.Title)
}
```

Save the script as `web/testdata/heading.mjs`. It gets the browser from Grail and the page address from the test.

```javascript
const {launchBrowser} = await import(process.env.GRAIL_BROWSER_MODULE)
const [address, title] = process.argv.slice(2)
const browser = await launchBrowser()
try {
  const page = await browser.newPage()
  page.setDefaultTimeout(5000)
  await page.goto(address)
  await page.getByRole("heading", {name: title}).waitFor()
} finally {
  await browser.close()
}
```

[Install Playwright](https://github.com/mbriggs/grail/blob/main/web/browsertest/README.md) and set `GRAIL_PLAYWRIGHT` to its directory. Without it the test is skipped.

```bash
go test -count=1 -v ./web -run '^TestPostHeading$'
```

Change the `h2` in `web/views/posts/show.html.grail` to a `p` and run it again. The page still reads the same and `TestPosts` passes, but the script times out waiting for a heading. Put the `h2` back.

To test the whole application, with its worker and mail, run `bin/grail generate browser` and [write Playwright tests](https://github.com/mbriggs/grail/blob/main/web/browsertest/README.md#test-the-whole-application).

To test a controller from its own package, such as `web/controllers/posts`,
load its views with [webtest.Files(t)](https://pkg.go.dev/github.com/mbriggs/grail/web/webtest#Files).
It finds the nearest Go module and opens its `web` directory. A test
can read `views/posts/show.html.grail` at any depth in that module.

## Write request tests for a guest {#guest}

Start with the blog as it is once you [let readers in](/guides/blog-authors#readers).
If yours has drafts already, publish the post in the test before the reader opens it.
The blog sends a guest to the login form when they try to edit a
post. What happens if the guest submits a change directly?

Open `web/posts_test.go`. In `TestPosts`, the generated client signs
in, changes the title to `42` and checks it with `webtest.AssertText`.
Insert this code immediately after that check, before the delete request.

```go
reader := client.NewSession()
webtest.AssertText(t, reader.Get(path, 200), "42")
edit := path + "/edit"
webtest.AssertRedirect(t, reader.Get(edit, 302), "/session/new?return_to="+url.QueryEscape(edit))

change := values.Clone()
change.Set("post[title]", "Edited by a reader")
change.Set("authenticity_token", reader.GetToken("/session/new"))
webtest.AssertRedirect(t, reader.Post(path, change, 303), "/session/new")
webtest.AssertText(t, reader.Get(path, 200), "42")
```

Run the test from the blog directory.

```bash
go test -count=1 -v ./web -run '^TestPosts$'
```

Each [webtest.Session](https://pkg.go.dev/github.com/mbriggs/grail/web/webtest#Session)
stops at the redirect. [webtest.AssertRedirect](https://pkg.go.dev/github.com/mbriggs/grail/web/webtest#AssertRedirect)
checks the exact destination. The GET returns 302 and includes the edit
address so a reader can sign in and continue there. The POST returns
303 and sends the reader to sign in without replaying the change.

The cloned fields include the author’s `_method=PATCH` and form token.
Remove the line that calls `reader.GetToken` and rerun the test.
Expect `returned 403, want 303: web: This form's token doesn't match the browser's session`.
The author’s token fails the reader’s CSRF check before the session filter can run. Restore the
line and check for `--- PASS: TestPosts`. The last assertion proves
that the public title stayed the same.
