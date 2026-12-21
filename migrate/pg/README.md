# PostgreSQL migration sessions

Set `Connect` on the [migration runner](../) to hold its advisory lock on
one dedicated PostgreSQL connection. Import this package as `migratepg`.

```go
runner := migrate.Runner{
    URL:     databaseURL,
    Connect: migratepg.Connect,
    Sources: []fs.FS{migrations},
}
err := runner.Migrate(ctx)
```

The URL can include pgx pool settings. The runner opens its own session
and closes it after the operation. For an application startup check,
pass the existing [record database](../../record/pg/) to `migrate.Check`.
