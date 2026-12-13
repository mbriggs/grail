# Persistence architecture review

Keep a shared Go representation of query structure and model shape. Give each engine ownership of key comparisons, native expressions, result decoding and transaction boundaries. The existing Arel tree and inspected catalog are sufficient intermediate representations. A second portable SQL format would still need to express each engine’s comparison rules and would give us another compiler boundary to maintain.

## Caller contract

```go
users, err := Users.Preload(Users.RoomsThroughMemberships).All(ctx, db)
// Given a loaded user and room, remove only their relationship.
removed, err := Users.RoomsThroughMemberships.DeleteLinks(ctx, tx, user, room)
```

Keep those signatures. The application chooses the engine when generating its package and passes its native connection or transaction. A change to a key’s Go type should reach callers. A different SQL strategy for matching that key should stay inside the engine.

## Implementation status

The findings below describe the reproductions before the fixes. Regenerate each application to pick up parent key metadata and pinned PostgreSQL projections. The generator now checks inspected catalog provenance. Hand-built tables without engine metadata remain supported.

- [SQLite generated tests](recordgen/testdata/sqlite_test.go) cover both collation directions, different affinities, reverse and through loading, and deletion.
- [PostgreSQL generated tests](recordgen/source_test.go) change schema between writes. [Association tests](recordgen/testdata/association_test.go) exercise additive changes on three tables.
- [Change tracking](record/changes_test.go) compares dynamic blobs by contents and distinguishes storage classes. Use SetFunc for custom equivalence.
- [Dialect tests](arel/sqlite_test.go) cover incompatible nested expressions. Use BuildFor for checked SQL. Raw fragments and user-defined function names remain caller-owned.
- [SQLite guidance](examples/sqlite/README.md) documents version ownership.

## Original findings in priority order

1. **SQLite can delete another owner’s link.** With foreign keys enabled, create two users with BINARY text keys `a` and `A`, one room, and a membership for `a`. Give the membership’s user key NOCASE collation and make the pair its primary key. Foreign key checks pass. Both users receive the membership and room on preload. Deleting the pair for `A` reports one removal and leaves zero rows. [Shared link predicates](record/internal/assoc/through.go#L133) compare child columns to endpoint values. The [SQLite count guard](record/sqlite/association.go#L65) proves only that one row matched. Until fixed, avoid generated link deletes and authorization based on reverse loads for mismatched keys.
2. **PostgreSQL writes can commit and return an error after an additive migration.** Add a nullable text column to Stockroom’s products table while using the old generated package. On a fresh connection, CreateProduct and UpdateProduct both returned pgx mapping errors under autocommit. A separate query found the insert and the incremented version. A warmed insert instead hit cached-plan error 0A000. [Wildcard RETURNING](arel/mutation.go#L339) changes shape under the [strict scanner](record/relation.go#L94). Pin generated reads and writes to the same column list, including association queries. [SQLite already does this](record/sqlite/relation.go#L27). Rails also selects returning columns in active_record/persistence.rb. Test warm and cold connections and verify stored state before retrying a failed write.
3. **SQLite STRICT ANY can panic in change tracking.** Comparing two blob values from a generated any field with [record.Set](record/changes.go#L52) reached interface equality on []byte. Use SetFunc with an explicit comparator today. Give dynamic fields an engine-owned comparison policy and test blobs, mixed storage classes, NULL and reversion.
4. **Native expressions can cross engine boundaries silently.** BuildFor accepted [GLOB](arel/sqlite.go#L9) for PostgreSQL and [BindAs](arel/expression.go#L74) with PostgreSQL cast syntax for SQLite. Require a matching engine when rendering these nodes, including inside subqueries. Leave explicit raw SQL under caller control.
5. **Version ownership needs a documented rule.** A SQLite AFTER UPDATE trigger that also incremented lock_version produced returned version 1 and stored version 2. Let one writer own the version. Applications needing post-trigger state should reload inside the same transaction.

## Proposed boundaries

- Keep [migration planning](migrate/plan.go) shared. Keep PostgreSQL advisory locking and SQLite BEGIN IMMEDIATE with history rechecks inside their runners.
- Keep key bucketing, fan-out and inverse assembly in [assoc](record/internal/assoc/association.go). Pass ordered parent and child column pairs to engine-owned match builders. Resolve the parent by its key and correlate the child using the parent’s comparison semantics, including affinity. Use the same rule for direct loads, batch loads, through joins and deletes. Keep identity checks, the cardinality guard and deletion in one statement. Withhold writable links if the engine cannot establish identity.
- Have [recordgen](recordgen/query.go#L15) derive one ordered projection per generated record for reads, writes and scan destinations. Keep pgx and database/sql decoding separate. Preserve custom projections for callers requesting other result types.
