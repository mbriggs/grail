# Migration behavior against Rails

Reference checkout at `../rails`, commit `72fd525d9c`, Active Record 8.2.0.alpha. Paths below are relative to `activerecord/lib/active_record` unless otherwise noted. This is a source review and a map of behavior. The Go tests exercise Grail against PostgreSQL and SQLite. They do not execute the Rails suite.

## Design decisions

A caller supplies a PostgreSQL URL or SQLite file and one or more filesystems. Runner owns discovery, ordering, locking, transaction boundaries and version writes. The CLI owns application paths, environment defaults, database administration, SQL generation and the decision to refresh development artifacts.

The alternative was to adapt Tern's migrator by sorting timestamps and numbering the results. Inserting an older file would change the meaning of every subsequent ordinal. Tern's [file discovery and execution](https://github.com/jackc/tern/blob/master/migrate/migrate.go) require consecutive versions and record a single current sequence. Grail stores each applied version independently. This preserves the meaning of a version across branch merges. TestHistory exercises files 1 and 3 followed by 2. TestSnapshot repeats the case after a dump and restore.

A second alternative was to retain an operation recorder. Stored SQL makes the generated operation and its inverse reviewable and independent of future generator defaults. A Go DSL would need versioned semantics for changes like Rails' historical integer to bigint primary key switch. Grail generates both directions for common cases. Authors provide down SQL for custom changes.

### Targets and gaps

Like Rails `MigrationContext#migrate`, `Runner.To` chooses one direction per call. With files 1, 4 and 9 and only 9 applied, `To(ctx, 4)` reverts 9 and stops. A second call applies 1 and 4. Targeting the current version also fills earlier gaps. `To(ctx, 0)` reverts every applied version. If a required rollback file is missing, planning fails before any change runs.

Both adapters require positive, numerically distinct recorded versions. PostgreSQL stores versions as text, so a history containing both `1` and `001` is ambiguous even when the text primary key is unique. Resolve the history against the deployed schema before retrying.

Migration names and versions are unique across all scopes, as in Rails' `Migrator#validate`. A scope selects migrations to run. Copying an already installed name from another scope reports the conflict so the caller can resolve it before running SQL.

Like Rails `Migration.copy`, Grail scans the destination once and skips
names already installed in the same scope. The application owns those
copies. An unscoped migration can stand in for one from a package only
if the SQL matches exactly.

`grail generate install job cable` checks names and timestamps for both
packages before writing any files. If a cable migration conflicts, resolve
the conflict and rerun the same command. Packages install in command order.
Run one generator at a time. A filesystem error during copying can still
leave earlier files in place.

Like Rails with timestamp validation enabled, Grail requires each timestamp
to fall strictly before the UTC second one day ahead. Grail advances by
calendar seconds, so a copy after 10:10:59 gets 10:11:00. Rails increments
the version as an integer and accepts 10:10:60 in its copy test. If new
files would reach the cutoff, wait for the clock to advance or review the
latest migration timestamps. A repeat install needs no free timestamps.

### Execution directives

Put `---- tern: disable-tx ----` in the leading comments of each direction that requires nontransactional execution, such as PostgreSQL concurrent index creation or SQLite VACUUM. Blank lines, line comments and ordinary block comments may precede it. Put the directive before any nested block comments since PostgreSQL and SQLite disagree about where they end. Grail preserves the comments when copying or reversing SQL. A marker inside a block comment or after the first SQL token cannot disable the transaction.

## Coverage by source

| Rails source | Grail behavior and differences |
| --- | --- |
| migration.rb 1–179, 636–815 | Duplicate names and versions, malformed names, timestamp upper bound, pending filenames, unknown targets, lock contention and environment mismatch are errors. Runner.Check and db:check expose pending state. No Rack file watcher, actionable web errors or automatic Rails test boot hooks. |
| migration.rb 180–635, migration/compatibility.rb, compatibility_behavior.rb | Use PostgreSQL SQL for schema and data operations. SQL freezes choices made by the generator. No Ruby migration classes, historical adapter shims, or translation of existing .rb files. |
| migration.rb 816–1106, migration/default_strategy.rb, execution_strategy.rb | SQL goes directly to pgx. A direction may contain multiple statements and functions. Log receives direction, file and duration. No dynamic adapter method dispatch, prefix rewriting or per-DSL-operation logging. |
| migration/command_recorder.rb 1–397 | Create, add, remove and join generators emit inverse SQL. The revert generator combines explicit inverses in reverse order. Authors express renames, altered defaults, nullability, comments, extensions, schemas, enums, constraints and custom inverses in SQL. Empty down means irreversible. Nested command recording and automatic inversion of arbitrary SQL are absent. |
| migration.rb 1107–1248 | Create uses UTC timestamp filenames. Copy adds provenance and a scope, skips previously imported names in that scope and reports other conflicts. Numeric input filenames are supported. Generation uses timestamps only. |
| migration.rb 1249–1450 | Multiple recursive roots, scope selection, status with missing files, maximum version, pending checks, version targets, individual directions, forward and rollback. Step counts use actual pending or applied rows across gaps. Missing files block affected rollbacks. |
| migration.rb 1451–1668, schema_migration.rb | Nonblocking database-local advisory lock before reading history. The runner resets role and session settings after each file while keeping its lock. Temporary objects can still survive within a run. The dedicated session closes on returns and errors. Each default transaction owns DDL and version insert/delete. Outside-transaction changes require explicit opt-out. Grail and Rails use different lock keys. Do not run them concurrently against the same database. |
| internal_metadata.rb, migration/pending_migration_connection.rb | Environment stored separately from application data. CLI rejects mismatched writes and protects drop/reset. Per-operation connections replace temporary Rails pools. No schema hash cache, metadata opt-out CLI, or environment reassignment task. |
| migration/default_schema_versions_formatter.rb, tasks/postgresql_database_tasks.rb | Schema-only pg_dump plus sorted version inserts. Owner, grants and application rows are excluded. Restore runs the snapshot, validates the numeric version set and records the target environment in one psql transaction with ON_ERROR_STOP. No Ruby schema format. |
| tasks/database_tasks.rb, railties/databases.rake | Prepare, migrate, status, version, redo, setup, seed, create, drop, reset and snapshot operations. MigrateAll locks and plans all databases before writing history. An empty migration plan leaves fresh databases and their pending snapshots untouched. Prepare explicitly initializes fresh databases even with zero files. CLI takes one URL per invocation. Rails config discovery, test schema lifecycle, fixtures, truncation, schema caches and per-database Rake namespaces are outside this implementation. |
| ../rails/generators/active_record/migration | Common name inference, references, indexes, unique indexes, timestamps, identity keys and two-table joins. Explicit migration names supply the literal table name. Uncommon options, polymorphic keys, custom key types and data backfills require editing SQL. |

## PostgreSQL boundaries

- With `Runner.Environment` set, each PostgreSQL session checks the recorded environment under its migration lock before initialization, migration or snapshot operations. `MigrateAll` checks every participating database before writing any bookkeeping tables. Individual migrations still commit independently.
- Use a dedicated database and the public schema for Grail records and history. Keep Grail and other migrators' version tables separate. The schema snapshot covers the database, including objects outside public.
- PostgreSQL restore checks all application schemas for existing tables, views and sequences, excluding extension members. Standalone functions and types can still conflict with a snapshot. Keep other DDL writers out during restore since the migration lock only coordinates cooperating runners.
- Snapshot tools use libpq URI encoding. Use `%20` for a space and `+` for a literal plus sign. Grail passes an explicit database password through the child process environment. Other options remain on the command line, so keep secrets such as `sslpassword` out of the URL.
- An up or down body is sent as one PostgreSQL query. A transaction opt-out needs one top-level command per direction for operations such as CREATE INDEX CONCURRENTLY. Tern templates, renumbering and Go callbacks are outside the SQL file format.
- Schema inspection supplies keys, indexes, checks, defaults and generation metadata. Record generation produces fields, enum types and connection setup for custom types. Discovery covers ordinary and partitioned parent tables, views, materialized views and functions returning sets of those row types. Unsupported types and name collisions stop generation. The application can still run migrations with --dump=false. Typed relations and explicit writes are available. The [association guide](https://github.com/mbriggs/grail/blob/1e16ea5d/docs/archive/AREL.md#association-behavior) covers direct, inverse and through loading. The [model package](model/model.go) validates ordinary fields and generated columns. [Generated comparisons](record/pg/diff.go) report differences between two rows.
- Review generated down scripts. A removed column's original defaults, constraints and data cannot be inferred from its name. Record production data recovery separately.
- Load only trusted dumps. Leave transaction and connection control to Grail. PostgreSQL restore uses PL/pgSQL to validate history before committing. Tool errors include SQLSTATE or a recognized failure category when available. For a failing dump statement, check the line number reported by psql. Raw diagnostics can contain credentials or row data and are suppressed. After a lost commit reply inspect the target before retrying.
- Schema snapshots, record generation and seeding are separate from the migration transaction. Avoid simultaneous changes while refreshing development files. Retry a failed initial seed with `db:seed`.
- `db:seed` runs trusted `db/seeds.sql` through `Runner.Seed` on both engines. If you migrated with `--path`, pass the same directories to `db:seed --path`. The seed file stays at `db/seeds.sql`. Under the PostgreSQL migration lock or SQLite write transaction, it checks the stored environment when present and rejects pending migrations in the configured sources. Leave transaction control to the runner. Empty and comment-only seeds are valid. Empty up migrations still fail.

## Verification map

| Test | Failure it detects |
| --- | --- |
| TestHistory | Replaying applied migrations, losing older pending files, wrong direction, scope leaks and rollback through missing history |
| TestTargetGap, TestMissingMigrationHistories | Applying pending versions during a downward run or redirecting a request after a file disappears |
| TestEnvironmentPreflight, TestInvalidRecordedVersions | Writing bookkeeping tables before all environment checks pass or silently merging ambiguous version rows |
| TestAtomicity | Partial DDL, continued execution after a failure, irreversible rollback and concurrent index creation inside a transaction |
| TestInterleavedPlan, TestMigrationIsolation | Skipped branch migrations, leaked search paths and premature initialization |
| TestLock | Executing despite contention on the migration lock |
| TestSnapshot | Lost functions, copied application data, lost version gaps or leaking the source environment |
| TestRestorePreflight, TestRestoreLiteralDash | Restoring over existing relations, committing partial DDL or interpreting a snapshot filename as stdin |
| TestRestoreBookkeeping, TestSQLiteRestoreBookkeeping | A failed version check, environment mismatch or interrupted metadata write leaving a partial schema that prevents retry |
| TestSnapshotConnectionOptions, TestToolURL, TestToolDiagnostics | Rewriting native tool options as form data or forwarding database passwords in command arguments |
| TestDiscovery, TestRoleAndRevert, TestRepeatedRevert, FuzzVersion, FuzzReadScript | Invalid discovery or copying, duplicate files and version parsing failures |
| TestCopiedMigrationHeaders, TestDirectiveBoundaries | Losing execution directives during copy, rollback or revert, or disabling transactions from inside comments |
| TestMultipleDatabases | A later migration committing before a failure in another database |
| TestEmptySQLCannotChangeHistory | Recording a comment as an executed migration or rollback |
| TestStore | Generated SQL and Go compilation, stale fields, unsafe resets, failed restores and snapshot churn |

## PostgreSQL startup

Generated applications call `migrate.Check(ctx, pg.Wrap(pool), database.Migrations)`
before serving requests or polling jobs. It uses the application connection
pool to check the embedded migrations and any `db/migrate` directory in
the working directory. Either source can report pending migrations.
Run `bin/grail db:migrate` separately. For custom sources without the
checkout check, use `Runner.Check`.

## SQLite

Use a dedicated SQLite file and a directory of SQLite SQL migrations. The embedded driver handles both migrations and catalog inspection. Each command targets one database. An explicit `--sqlite FILE` selects SQLite even when DATABASE_URL is set. The flag takes a filesystem path, not a URI. Keep the migration directory, snapshot and generated files separate from any PostgreSQL application.

From a new application directory, try the following commands.

```sh
grail g model --sqlite Product name:string:uniq stock:integer
grail db:prepare --sqlite inventory.db
grail g migration --sqlite AddPhotoToProducts photo:binary
grail db:migrate --sqlite inventory.db
grail db:migrate:status --sqlite inventory.db
grail db:rollback --sqlite inventory.db --step 1
grail db:forward --sqlite inventory.db
grail db:generate --sqlite inventory.db --check
```

The migration and model generators use `--sqlite` before the name to select SQL syntax. SQL remains editable. The scaffold generator also accepts `--sqlite` before the name. Migration filenames, scopes, separators, version targets, redo, pending checks and missing-file handling share Grail's planner. Use `--dump=false` to skip the automatic development snapshot and record generation. SQLite supports prepare, setup, seed, migrate, up, down, forward, rollback, redo, check, version, status and schema dump/load. An empty plan leaves a missing database file and any pending schema snapshot untouched. Use `db:prepare` to create a fresh database even without migrations. Administrative create, drop and reset commands and coordinated MigrateAll remain PostgreSQL-only.

At startup, `migrate.CheckedSQLitePath(ctx, path, environment, database.Migrations)`
returns the absolute path to pass to `sqlite.Open` or
`sqlite.OpenPool`. Pass the embedded migration
filesystem as the third argument. The check reads the applied versions
once and requires every version in the binary and in the working
directory’s `db/migrate` if present. It checks versions only. It never
creates a database or applies SQL. Use `Runner.Check` to specify all
migration sources yourself.

For embedded migrations, register `_ "modernc.org/sqlite"` in the executable and use `migrate.Runner{SQLitePath: path, Sources: []fs.FS{files}, Environment: "development"}`. The [example](examples/sqlite/products.go) uses an embedded filesystem. The example and CLI use the same driver version pinned in [go.mod](go.mod).

### Required references

`grail g migration --sqlite AddAuthorToBooks author:references` adds
a required foreign key and index. The bundled SQLite accepts this on an
empty table. For existing books, edit the migration before applying it.
Add a nullable reference first, assign a valid author to each book using
application data, then enforce `NOT NULL` in a table rebuild. Preserve
the index and any other constraints in the rebuilt schema.

### Transactions and rebuilds

Planning reads the environment and history in one read-only snapshot and releases it before opening migration scripts. An up-to-date application can run `db:migrate` alongside an ordinary SQLite writer. Unlike Rails' `Migrator` constructor, Grail defers history table creation until a migration runs or the application explicitly prepares the database.

SQLite schema reads wait up to five seconds for transient locks, including WAL recovery when a server and worker start together. Migration writers still request the write lock without waiting.

Each direction of each migration runs on a fresh connection with foreign keys enabled. BEGIN IMMEDIATE takes the writer lock before the runner compares the complete version set to its plan. A competing writer or a changed history returns an error matching migrate.ErrLocked. Retry the operation after the other writer finishes. DDL, data and the recorded version commit together. Earlier successful versions survive failure. The runner owns the outer transaction. Use trusted SQL and omit top-level BEGIN, COMMIT, END and ROLLBACK.

Within that transaction, migrations and seeds can use SQLite's named savepoints. As in Active Record's `test_using_named_savepoints`, rolling back to a savepoint preserves earlier changes and leaves the savepoint open. Releasing it keeps the remaining changes subject to the outer commit.

```sql
SAVEPOINT draft;
INSERT INTO items(id) VALUES (2);
ROLLBACK TO SAVEPOINT draft;
RELEASE draft;
```

Grail checks transaction control before execution. SQLite resolves savepoint names and rejects missing ones. `TestSQLiteMigrationSavepoints` verifies persistence and failure after release on disk. `TestSQLiteRejectOuterRollback` and `FuzzSQLiteRollback` check that transaction names and comments cannot masquerade as a rollback target.

For a change requiring a table rebuild, put the following marker before the first SQL statement in each direction that rebuilds a table. Blank lines and comments may precede it, including the provenance comment added by `migrate.Copy`. Revert a rebuild on its own so unrelated SQL keeps foreign keys enabled. Write the inverse below the usual migration separator. Preserve the data, indexes, triggers, constraints and table options your application needs.

```sql
---- grail: sqlite-rebuild ----
CREATE TABLE replacement (id INTEGER PRIMARY KEY, name TEXT NOT NULL) STRICT;
INSERT INTO replacement (id, name) SELECT id, name FROM products;
DROP TABLE products;
ALTER TABLE replacement RENAME TO products;
```

SQLite ignores `PRAGMA foreign_keys=OFF` inside a transaction, so the runner refuses it in a migration without the marker. It also refuses to drop a table there if any table refers to it with `ON DELETE CASCADE`, `SET NULL` or `SET DEFAULT`, because that would change those rows. Drop the other table first, or directly afterwards, before any other statement. If the script creates a table or column with `REFERENCES` before the drop, or rolls back to a savepoint, use the marker. Keep the order above. If you rename the old table first, SQLite makes other tables refer to its new name, and the runner refuses the migration when that table is gone.

The runner disables foreign-key enforcement on that connection before starting the transaction so dropping the original table cannot cascade into its children. A database-wide foreign_key_check must pass before commit. This follows the transaction and referential-integrity boundaries in Rails' `connection_adapters/sqlite3_adapter.rb` and `sqlite3/database_statements.rb`. The SQL author controls the replacement table and data copy.

For VACUUM or another operation that must run outside a transaction, use `---- tern: disable-tx ----` in that direction. Grail requests exclusive file locking and records the version afterward. A crash can leave a completed operation without its version. Check the file before retrying. The rebuild and disable-tx directives are mutually exclusive.

### SQLite snapshots

`db:schema:dump` writes original table, index, view and trigger definitions plus the exact migration versions. Application data and the source environment are excluded. A virtual table owns its shadow tables. Restoring requires its SQLite module. `db:schema:load` requires an empty file and runs a foreign-key check before commit. Fresh `db:prepare` loads an available snapshot, runs pending migrations, initializes metadata and runs optional db/seeds.sql. An existing initialized file only receives pending migrations.
