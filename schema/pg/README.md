# PostgreSQL catalog

`Inspect` reads one namespace through a caller-owned `*pgx.Conn` in a
read-only, repeatable-read transaction. Import this package as `schemapg`.

```go
tables, err := schemapg.Inspect(ctx, conn, "public")
```

The returned [schema tables](../) include views and materialized views.
Inspection skips extension tables, partition children and Grail's
bookkeeping tables in the public schema. Run [record generation](../../recordgen/)
after applying migrations to the database used for inspection.
