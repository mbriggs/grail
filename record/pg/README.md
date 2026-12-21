# PostgreSQL adapter

Pass an existing pgx pool to `pg.Open` once at startup. The caller closes
the pool. Generated queries accept the resulting [record.DB](../) and
the transactions it creates.

```go
db := pg.Open(pool)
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
