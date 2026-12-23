# PostgreSQL tests

Import `github.com/mbriggs/grail/testdb/pg` as `pgtest`. Use a dedicated
PostgreSQL test server with a direct connection URL. For tests that commit
or use multiple connections, give the test role `CREATEDB` and create a
private database.

```go
pool := pgtest.Fresh(t, os.Getenv("GRAIL_APP_TEST_URL"), database.Migrations)
db := pg.Wrap(pool)
```

The pool is a `*pgxpool.Pool`. Use `github.com/mbriggs/grail/record/pg` to
wrap it for generated models. Stop workers and release borrowed connections
before test cleanup closes the pool and drops the database.

For a request that runs on one connection, start a transaction against an
already migrated test database. Cleanup rolls back the transaction and
closes its connection. PostgreSQL sequences still advance.

```go
tx := pg.WrapTx(pgtest.Tx(t, os.Getenv("GRAIL_APP_TEST_URL")))
```

Create a `pgtest.Template` in a parent test to clone the schema for each
subtest. Use `pgtest.Fixture` when the clones also need committed rows.
The [fixture and query budget examples](../README.md#postgresql-fixtures-and-query-budgets)
show how to share seed data, count statements with `pgtest.Queries` and
inspect a plan without running the statement.
