# PostgreSQL adapter

Pass an existing pgx pool to `pg.Wrap` once at startup. The caller closes
the pool. Generated queries accept the resulting [record.DB](../) and
the transactions it creates.

```go
db := pg.Wrap(pool)
err := db.Transaction(ctx, func(tx record.Tx) error {
    if _, err := inventory.Products.Create(ctx, tx, inventory.Products.Name.Set("Tea")); err != nil {
        return err
    }
    return tx.AfterCommit(refreshCatalog)
})
```

Use `pg.Wrap` for a borrowed pgx connection or transaction. A native transaction
that Grail did not start retains ownership of its final commit. Registering
a callback on it returns `record.ErrUnmanagedTransaction`.

Inside a managed transaction, `pg.Unwrap(tx)` returns a borrowed pgx transaction
for native operations such as `CopyFrom`. Leave commit and rollback to the
caller. A nested transaction creates a savepoint and defers commit callbacks
until the outermost transaction commits.

## Times

Pass a `time.Time` in any zone. Grail stores the same instant in `timestamp` and
`timestamptz` columns, and pgx reads both back. As in Rails, a `timestamp` column
holds UTC. A `date` keeps the day shown in the value's own zone, except in pgx's
`exec` and `simple_protocol` modes, which use the UTC day.

This covers slices, `tsrange` values, `sql.NullTime`, `pgx.NamedArgs` and arguments to
your own SQL, as long as the query goes through a `record.DB` or this package. pgx drops
the zone from a query sent straight to it, from its batches and `CopyFrom`, and from
times inside `pgtype.Array` or `pgtype.Range[time.Time]`. Call `.UTC()` there. PostgreSQL's own clock writes the session's local
time to a `timestamp` column, so keep the session's `TimeZone` at UTC if a table has
one. New Grail tables use `timestamptz`.
