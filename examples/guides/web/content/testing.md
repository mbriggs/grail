# Test a change

The warehouse has room for 500 mugs. Teach the shop to reject 501 and show that the failed edit leaves 500 on the shelf.

## Exercise the handler {#handler}

Start with the [shop](/guides/shop) and its [stock validation](/guides/forms). Run the generated request test from the shop directory. On PostgreSQL, [set up the test database](/guides/migrations#postgresql) first.

```bash
go test -count=1 -v ./web -run '^TestProducts$'
```

Look for `--- PASS: TestProducts`. Open `web/products_test.go` and follow the requests in that test.

1. The client opens the new product form. It keeps the cookies, and the test reads the form’s authenticity token.
2. [ExampleValues](https://pkg.go.dev/github.com/mbriggs/grail/web/webtest#ExampleValues) fills the visible fields. The test can override any value before submitting the form.
3. The server responds with a 303 redirect. The client makes a separate GET request to the address in `Location`.
4. The test changes the product name to `42`, checks the saved page and deletes the product.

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
	webtest.AssertText(t, client.Get(path, 200), "500")
}
```

[Clone](https://pkg.go.dev/net/url#Values.Clone) gives the stock check its own form values. Otherwise the last rejected count would also go out with the next [shelf edit](/guides/migrations#clear).

Run the same test again. Expect `POST returned 303, want 422`. The test client reports the POST it sent. Grail reads `_method` and follows the PATCH route to `Update`. The redirect tells you the shop accepted 501 units.

## Make the rule pass {#capacity}

In `domain/product.go`, add this check just before `return errs` in `ProductInput.Validate`.

```go
if in.InventoryCount > 500 {
	errs.AddCode(Products.InventoryCount, "over_capacity", "Shelf capacity is 500 units.")
}
```

Rerun `TestProducts`. Both the error text and the saved count matter. SQLite accepts a 64-bit count, so `4294967296` should reach the capacity rule. An accidental conversion to a 32-bit field could also give you a 422, but the form would show a conversion error. The final GET checks what another reader sees after each rejection.

## Use an isolated database {#isolation}

SQLite request tests run migrations in a temporary directory. PostgreSQL scaffold tests need a separate migrated database and `GRAIL_APP_TEST_URL`. Check the verbose output for a skip if a request never reaches the database.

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

If you move a controller into a package such as `web/controllers/posts`,
load its views with [webtest.Files(t)](https://pkg.go.dev/github.com/mbriggs/grail/web/webtest#Files).
It finds the nearest Go module and opens its `web` directory. A test
can read `views/posts/show.html.grail` at any depth in that module.
