# SQLite catalog

`Inspect(ctx, db)` reads the main schema through an open database,
connection or transaction. Pass the existing handle for an in-memory
database. Register the driver at application startup with `import _ "modernc.org/sqlite"`. `InspectFile(ctx, path)` opens a literal filename read-only.

Both return [schema tables](../) for [record generation](../../recordgen/).
Index metadata includes column collations and the stored expressions
and predicates used to identify unique conflict targets. Regenerate
after applying migrations to the database used for inspection.
