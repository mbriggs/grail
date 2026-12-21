# Inspect a database

From the [shop](../README.md#scaffold-a-web-app), run `bin/grail db:inspect`
to print JSON. With the standalone CLI, use `grail db:inspect --sqlite FILE`
or set `DATABASE_URL` and run `grail db:inspect --namespace public`.

## PostgreSQL

The catalog reader runs a read-only, repeatable-read transaction. It reads tables, columns, constraints and indexes in batches across a namespace. Pass an idle pgx connection to `pg.Inspect`. The same metadata can feed the generator, an inspection tool or a future persistence layer.

```go
tables, err := pg.Inspect(ctx, conn, "public")
if err != nil {
    return err
}
source, err := recordgen.PostgreSQL.Generate("domain", tables, recordgen.Options{})
if err != nil {
    return err
}
```

Import `github.com/mbriggs/grail/schema/pg` and `github.com/mbriggs/grail/recordgen`.
Return the error before replacing any output. The CLI handles file
ownership and atomic replacement. [Record generation](../recordgen/README.md)
covers package layout and PostgreSQL type registration.

- Primary and foreign keys preserve declared column order. Foreign keys carry the referenced namespace, referenced columns, update and delete actions, validation status and deferral settings. A keyless table has an empty primary key.
- A column's SQLType preserves its SQL declaration including type modifiers. DeclaredType identifies the catalog type. Type identifies the scalar after resolving arrays and domains. Default and Expression are SQL text. PostgreSQL evaluates them. Identity and Sequence describe server-supplied values.
- Index metadata includes the method, validity, uniqueness, predicate and full definition. Keys preserves key order and excludes INCLUDE columns. Check constraints include their expressions.

Inspection includes ordinary tables, partitioned parent tables, views and materialized views. Partition children, extension-owned tables and public Grail bookkeeping are excluded. CLI generation targets public. Unsupported types and ambiguous Go identifiers fail generation before replacing the file.

## SQLite

Register the SQLite driver at startup with `import _ "modernc.org/sqlite"`.
Import `github.com/mbriggs/grail/schema/sqlite` as `sqlite` and use
the SQLite generator for the resulting tables.

```go
tables, err := sqlite.InspectFile(ctx, "db/development.sqlite3")
if err != nil {
    return err
}
source, err := recordgen.SQLite.Generate("domain", tables, recordgen.Options{})
if err != nil {
    return err
}
```

Use `sqlite.Inspect(ctx, db)` for an open database. Inspection reads the
main catalog in one statement. Keep the original SQL for table rebuilds.
The catalog result omits check expressions, generated column expressions
and foreign key names and deferral settings. A zero `Validated` flag here
does not diagnose bad data. Use `PRAGMA foreign_key_check` to find violations.
