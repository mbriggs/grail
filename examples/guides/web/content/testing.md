# Test a change

Check the whole product request, including the redirect and what a reader sees after saving.

## Exercise the handler {#handler}

Open `web/products_test.go`. The generated test gets the token from the new form, submits the fields and follows the returned location. Run the test in isolation while changing the page.

```bash
go test -count=1 -v ./web -run '^TestProducts$'
```

To test the low-stock warning, change the submitted count to 3, check the response body after the redirect, then edit it to 5 and check that the warning disappears. Keep the large-integer case as a separate assertion on SQLite.

## Use an isolated database {#isolation}

SQLite request tests run migrations in a temporary directory. PostgreSQL scaffold tests need a separate migrated database and `GRAIL_APP_TEST_URL`. Check the verbose output for a skip if a request never reaches the database.

## Check the whole shop {#checks}

```bash
bin/grail db:generate --check
bin/grail lint
go test -count=1 ./...
```

A stale record file means the generated Go and the current schema disagree. Verify the database URL or path before regenerating. Review the diff alongside the migration.
