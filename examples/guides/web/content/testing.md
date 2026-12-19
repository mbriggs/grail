# Test a change

Check the whole product request, including the redirect and what a reader sees after saving.

## Exercise the handler {#handler}

Open `web/products_test.go`. The generated test gets the token from the new form, submits the fields and follows the returned location. Run the test in isolation while changing the page.

```bash
go test -count=1 -v ./web -run '^TestProducts$'
```

To test the low-stock warning, change the submitted count to 3, check the response body after the redirect, then edit it to 5 and check that the warning disappears. Keep the large-integer case as a separate assertion on SQLite.

## When a new rule breaks the test {#limits}

Suppose the warehouse can hold only 500 mugs. After adding the limit, the SQLite request test may report 422 where it expected a redirect. Look at the submitted value. The scaffold uses `4294967296` to catch accidental narrowing of a 64-bit integer. The new rule correctly rejects that count.

Use 500 for the successful save. Submit 501 and the original large value separately. Check for 422, the capacity message and an unchanged stored count in both cases. Checking the message matters here. An integer conversion failure could also produce 422 without ever reaching your rule.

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

Use this check when the value matters and the tag can change. If you want to know whether the post title is a heading, check for a heading in a browser. A text match alone can’t tell you that.
