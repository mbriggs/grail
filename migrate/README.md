# Database migrations

In a [generated shop](../README.md#scaffold-a-web-app), use `bin/grail` in place of `grail`. See [SQLite migrations](../MIGRATIONS.md#sqlite) for table rebuilds.

## Migration files

Each file in `db/migrate` has a numeric version and a unique snake_case name. Fourteen-digit versions must be real calendar timestamps. Generation uses UTC timestamps, moving forward one second when necessary. Scoped filenames look like `20261212120000_create_posts.blog.sql`. SQL can also be written by hand.

```sql
ALTER TABLE posts ADD COLUMN published boolean NOT NULL DEFAULT false;

---- create above / drop below ----

ALTER TABLE posts DROP COLUMN published;
```

The separator is optional. Omitting the down SQL makes rollback fail. PostgreSQL executes each direction as a script, so functions containing semicolons work. Reserve the separator line for Grail. Put the disable-tx directive before SQL in each direction. Blank lines, block comments and `--` comments can precede it. Keep transaction control, advisory locks and Grail history tables out of the SQL. Files are trusted code. Review generated SQL before applying it, especially changes to populated tables. Recreating a dropped column cannot recover its values.

For a command such as a concurrent index build, use a single statement per direction and opt out separately.

```sql
---- tern: disable-tx ----
CREATE INDEX CONCURRENTLY index_posts_on_title ON posts (title);

---- create above / drop below ----

---- tern: disable-tx ----
DROP INDEX CONCURRENTLY index_posts_on_title;
```

By default, DDL and the version change commit together per file. A failure stops later migrations and leaves earlier commits in place. Outside a transaction, inspect both the schema and the history after any failure. PostgreSQL may already have committed the SQL.

When PostgreSQL refuses a statement, the message names the line in the migration's file, if PostgreSQL reports a position. For a broken constraint it often doesn't. The command line also prints PostgreSQL's detail, such as the objects that depend on a dropped index. The detail can hold values of rows, so `migrate.ScriptError` has it in a field and leaves it out of `Error()`.

## Commands

| Command after `grail` | Effect |
| --- | --- |
| `g migration CreateProducts name:string price:decimal` | Create a table with an identity key and required timestamps |
| `g migration AddSkuToProducts sku:string:uniq` | Add a column and unique index. If the table has a scaffolded form, print the lines that would let people edit the column |
| `g migration RemoveSkuFromProducts sku:string:uniq` | Drop a column and generate the supplied definition for rollback |
| `g migration CreateJoinTableProductsTags Product Tag` | Generate two indexed references with a composite primary key |
| `g migration BackfillPrices` | Create an empty SQL template |
| `g revert VERSION [VERSION ...]` | Create a new migration from existing down scripts in descending order |
| `g copy billing path/to/migrations` | Import a named set of package migrations |
| `db:create`, `db:drop` | PostgreSQL only. Administer the named database through the postgres maintenance database |
| `db:prepare`, `db:setup` | Create if needed, load an available snapshot on a fresh database, migrate, then run optional db/seeds.sql on first setup |
| `db:migrate` | Apply every pending migration, including older versions added by another branch |
| `db:migrate --version N` | If the highest applied version exceeds N, revert only applied versions above N. Otherwise apply pending files through N. Zero reverts the entire applied set |
| `db:migrate:up --version N`, `db:migrate:down --version N` | Apply or revert one version |
| `db:rollback --step N`, `db:forward --step N` | Revert the newest applied or apply the oldest pending N files. N defaults to one |
| `db:migrate:redo` | Roll back then migrate. Accepts --step or --version |
| `db:migrate:status`, `db:version`, `db:check` | List files and missing versions, print highest applied version, or fail for pending migrations |
| `db:schema:dump`, `db:schema:load` | Dump or restore a trusted SQL snapshot. PostgreSQL uses pg_dump and psql |
| `db:inspect [--namespace public | --sqlite FILE]` | Print catalog metadata as JSON without modifying application files |
| `db:generate` | Regenerate record structs from the live PostgreSQL public schema or SQLite main schema |
| `db:generate --check` | Exit unsuccessfully if output is missing or stale, without writing it |
| `db:seed` | Run db/seeds.sql inside a transaction |
| `db:reset`, `db:migrate:reset` | PostgreSQL only. Drop and recreate, then prepare from a snapshot or replay migration files respectively |

Commands read `DATABASE_URL`. Without it they use `PGDATABASE` with PostgreSQL's other variables, and print which database that is.

Set `GRAIL_ENV` explicitly outside development. The default is development. The other names are `test`, `staging` and `production`. Drop and reset require `GRAIL_CONFIRM_DROP` equal to the database name and refuse production or environment mismatch. A migration can itself contain destructive SQL in any environment. Use a direct PostgreSQL connection or session pooling for the advisory lock.

Use `--scope billing` to select a package, `--path` for a system path list of migration roots, `--schema` to select a snapshot and `--quiet` to suppress timing. Development migration commands refresh the snapshot and records automatically. Pass `--dump=false` to skip both. If you never keep the snapshot, set `"schema_dump": false` in `grail.json`. Records are still generated, and `db:schema:dump` still writes the file when you ask. Schema dumping and code generation happen after commit. If either fails, fix the issue and rerun the corresponding command. Keep applied files immutable. Grail tracks versions, without checksums.

## Go API

Pass an existing application handle to `migrate.Check(ctx, db, database.Migrations)`
to check the embedded migrations without applying any. Use `pg.Wrap(pool)` from
`record/pg` or `sqlite.Wrap(pool)` from `record/sqlite`. For SQLite startup before
opening a writer, `migrate.CheckedSQLitePath(ctx, path, environment, database.Migrations)`
resolves an empty path to the environment's database and checks it read-only. It refuses a
database that was prepared for another environment. On PostgreSQL call
`migrate.CheckEnvironment(ctx, db, os.Getenv("GRAIL_ENV"))` for that.

PostgreSQL changes require a dedicated session for advisory locks.
Import `github.com/mbriggs/grail/migrate/pg` as `migratepg` and supply its connector.

```go
r := migrate.Runner{
    Connect:     migratepg.Connect,
    URL:         os.Getenv("DATABASE_URL"),
    Sources:     []fs.FS{os.DirFS("db/migrate")},
    Environment: "development",
    Logger:      slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelDebug})),
}
if err := r.Migrate(ctx); err != nil {
    return err
}
```

The default logger is `slog.Default()`. At debug level each commit records
the migration path, direction and elapsed time. Set `Progress: os.Stdout` to print the
same plain progress lines as `grail db:migrate`. If a write fails, the
returned error names the migration that committed before output failed.
The next run resumes with the pending migrations. `Progress: io.Discard`
suppresses progress, as `--quiet` does on the command line.

The local import path is `github.com/mbriggs/grail/migrate`. Sources can include embed.FS or fs.Sub. Use `r.Check(ctx)` during application startup and `migrate.MigrateAll(ctx, primary, archive)` for separate databases. Order is by version across databases, with ties in argument order. Each migration commits independently.
