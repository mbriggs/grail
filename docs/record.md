# Record API specification

Apply the [design principles](../DESIGN.md) to observable persistence behavior. Keep proposed API choices in the [decision log](../DECISIONS.md) and implementation priorities in the [roadmap](roadmap.md).

Audit started at Grail `56ea693`. Start with what the application must be able
to observe. Two operations can share a spelling when they preserve the
selected rows, order, errors, locks, object identity and database work.
Require a counterexample or a measured improvement before adding a second way.

## Database handles

Choose the adapter at application startup. `pg.Wrap(pool)` borrows a
PostgreSQL pool. `sqlite.Open(ctx, path)` opens an existing SQLite database and
the caller closes it. Register the SQLite driver in the application. For
an existing pool or connection, use `pg.Wrap` or `sqlite.Wrap`.

Pass the resulting `record.DB` to generated methods. For example, a
shop can load products and their reviews in one transaction.

```go
func catalog(ctx context.Context, db record.DB) ([]Product, error) {
    return record.Transaction(ctx, db, func(tx record.Tx) ([]Product, error) {
        products := Products.Order(Products.ID.Asc())
        return products.Preload(Products.Reviews).All(ctx, tx)
    })
}
```

The transaction owns the commit and rollback boundary. A helper can
accept the same `record.DB` whether the caller passes a pool or a
transaction. Passing a transaction to another `record.Transaction`
creates a savepoint. Keep any native handle borrowed through `pg.Unwrap`
or `sqlite.Unwrap` inside the callback. A generated relation used with
the wrong database returns `record.ErrDialectMismatch`.

See the [transactions guide](../examples/guides/web/content/transactions.md)
for rollback and after-commit behavior, and the
[query guide](../examples/guides/web/content/find-records.md#sql) for
typed SQL queries that use the same handles.

## What belongs where

The first pass accounts for all 113 delegated methods in Active Record's
`activerecord/lib/active_record/querying.rb` at `72fd525d9c01`, plus
the public methods defined below the delegation list. These are proposed
homes for behavior. The detailed contracts cover finders, tracked saves, query composition, associations and transaction outcomes.
A row here makes no claim that the whole family ships.

* **Primitive** means a shared operation with its own observable contract.
* **Generated** requires schema knowledge to express a useful Go type.
* **Composition** uses existing operations. **Application** leaves policy
  or sequencing with the caller. **Native** uses the engine directly.
* **Omit** drops a spelling. **Open** needs a design or proof.

| Rails entry points | Grail direction |
|---|---|
| `find` | Generated scalar or composite key signature. Primitive ordered multi-key lookup. |
| `take`, `first`, `last`, `sole` | Primitive selection modes. Keep the page and cardinality contracts below. |
| `find_by`, `find_sole_by` | Composition of a predicate with Take or Sole. |
| `second`, `third`, `fourth`, `fifth`, `forty_two`, `third_to_last`, `second_to_last` | Composition with Nth at 1, 2, 3, 4, 41, −3, −2 respectively. |
| `find_by!`, `take!`, `first!`, `last!`, `second!`, `third!`, `fourth!`, `fifth!`, `forty_two!`, `third_to_last!`, `second_to_last!` | Omit exception variants. Handle absence explicitly. |
| `exists?`, `one?`, `many?` | Primitive bounded cardinality probes. |
| `any?`, `none?` | Composition with Exists for SQL predicates. Application iteration for arbitrary Ruby blocks. |
| `find_or_create_by`, `create_or_find_by` | Primitive read-first and insert-first protocols. Preserve different race and conflict behavior. |
| `first_or_create`, `first_or_initialize`, `find_or_initialize_by`, `create_with` | Use First or Take and handle absence before building a draft with New or inserting with Create. Set draft fields explicitly. D6 covers direct owner keys. [Creation defaults](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#scoped-creation) have different precedence in Lookup and bulk writes. [Warehouse slots](../examples/sqlite/README.md#edit-one-warehouse-slot) use Take and generated New. The application copies the composite owner and product key explicitly. General inference of draft fields from predicates remains open. |
| `first_or_create!`, `find_or_create_by!`, `create_or_find_by!` | Omit exception variants. Preserve constraint errors. |
| `insert`, `insert_all`, `insert!`, `insert_all!`, `upsert`, `upsert_all` | Primitive insert and conflict policy. Keep skip, fail and update distinct even where Rails encodes policy in punctuation. |
| `delete`, `delete_all`, `delete_by`, `update_all`, `touch_all` | Composition of scope and direct mutations. Check ownership in the statement. |
| `destroy`, `destroy_all`, `destroy_by` | [Campfire room cleanup](../examples/campfire/chat/destroy_room_test.go) tests failure and retry. A [separate check](../examples/campfire/chat/import_test.go) covers rejoining during cleanup. For [per-child work](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#nested-writes), use one transaction around the loop for association destruction. For relation destruction without an outer transaction, give each row its own transaction and continue only on a clean domain veto. |
| `find_each`, `find_in_batches`, `in_batches` | Primitive row and relation batches. Composition for iteration if early stop and errors survive. |
| `where`, `having`, `group`, `order`, `limit`, `offset`, `distinct`, `none`, `in_order_of` | Primitive typed query construction. |
| `and`, `or`, `invert_where`, `excluding`, `without` | Compose typed predicates and key exclusions. [Room scopes](#rules-for-transforming-a-query) keep owner checks outside alternatives and negation. |
| `reselect`, `regroup`, `reorder`, `rewhere`, `fallback_order`, `unscope`, `merge`, `except`, `only` | Project and Reorder replace their clauses. Branch from the authorized base to replace filters or grouping. [Compose joined scopes](#rules-for-transforming-a-query) explicitly and apply fallback order last. |
| `from`, `joins`, `left_outer_joins`, `with`, `with_recursive` | Primitive sources and joins. Generated association keys. Use native SQL for common table expressions. |
| `left_joins` | Omit duplicate spelling. |
| `preload`, `extract_associated` | Primitive separate loading. Composition for extraction, retaining owner order. |
| `strict_loading` | Rails guards lazy reads. Grail field access never queries. A nil collection signals a missing preload. Unlike Ecto's `NotLoaded`, a nil singular pointer cannot distinguish absent from unloaded. |
| `readonly` | [Rails](../record/pg/readonly_rails_test.go) guards an instance. Ecto can omit repository writes. Grail uses [projections and read-only handles](../examples/store/readonly_test.go) for report data and database enforcement respectively. No sticky flag follows a full record to a writer. |
| `includes`, `eager_load`, `references` | [Join for membership and preload for contents](archive/AREL.md#matching-owners-by-association). Reuse the filtered edge to load only matches. Separate statements can observe different snapshots. For [paginated collections](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#permalink-snapshots), page the parents and preload inside one read-only repeatable-read transaction. General joined loading stays open. |
| `lock`, `optimizer_hints`, `annotate` | [PostgreSQL lock strengths and targets](archive/AREL.md#locking-one-side-of-a-join) require an explicit transaction for a lock spanning calls. Use native SQL for mixed strengths, hints and comments. |
| `extending` | Application functions over typed relations. |
| `select`, `pluck`, `pick`, `ids` | Primitive typed projections. Composition for key projection. Keep partial results separate from tracked rows. |
| `count`, `average`, `minimum`, `maximum`, `sum`, `calculate` | Primitive typed aggregates. Omit string dispatch. Check empty groups, NULL and native result types. |
| `find_by_sql`, `count_by_sql` | [Native filters](archive/AREL.md#editing-rows-selected-by-native-sql) and generated PostgreSQL table functions retain full revisions. Custom scans stay untracked under [D11](archive/DECISIONS.md#d11-save-requires-a-draft-or-a-full-record). Use native scalar queries for custom counts. |
| `async_ids`, `async_count`, `async_average`, `async_minimum`, `async_maximum`, `async_sum`, `async_pluck`, `async_pick`, `async_find_by_sql`, `async_count_by_sql` | Application concurrency with explicit context and a pool. Never assume concurrent use of one transaction. |

## Finder contract

Campfire's `app/controllers/concerns/tracked_room_visit.rb` at
`8a58768a38d3` looks up the remembered room through the current user's
memberships, then falls back. [LastRoom](../examples/campfire/chat/rooms.go)
combines both lookups in one SQLite statement.

```go
id := Memberships.RoomID
visit := Memberships.Where(Memberships.UserID.Eq(user), id.Eq(preferred))
first := activeMemberships(user).Order(id.Asc())
return arel.Scalar[*Membership](id.SelectFrom(visit)).Coalesce(id).SelectFrom(first)
```

The scalar subquery checks the preferred room against the user’s
memberships. The outer query checks the user is active and supplies
the fallback without sorting all memberships by preference. A direct
`Rooms.Find(ctx, db, preferred)` would lose the membership condition.
The separate index redirect in `rooms_controller.rb` uses
`Current.user.rooms.last`. [TestBrowserLastRoom](../examples/campfire/web/shared_rooms_test.go)
checks the distinction between Home and the room index.

### Selection

* Keep `Products.Find(ctx, db, id)` for a known table key. Generate the
  complete argument list and typed Key constructor. A filtered relation
  can select by any predicate with `q.Where(p).Take(ctx, db)`.
* Take preserves explicit order and adds none. First defaults to ascending
  primary key order when available, including composite key collations.
  Never inject an incompatible prefix into PostgreSQL DISTINCT ON. Supply
  a total order when stable selection matters. Last needs a usable order.
* Nth counts from zero, with −1 the last row. FirstN and LastN clip to
  the existing page and preserve forward order. Zero yields an empty
  slice. Negative counts are errors. Preserve explicit NULL placement
  on reversal. Ties without a tiebreaker have no stable identity.
* Sole checks for a second row **within the page** before loading
  associations. Zero yields the native no-rows error, two yield
  `record.ErrTooManyRows`. A prior Limit(1) removes evidence of duplicates.
  One returns a boolean without loading the record. Use a unique database
  constraint for invariants across concurrent writes.
* For single-row misses, test the error with `errors.Is`. Only translate
  absence to an optional result at a caller that accepts absence.
* Contains (Rails `include?` and `member?`) compares the complete key
  after grouping, representative selection and pagination. Pushing a
  predicate below LIMIT can turn an absent member into a match.
* FindMany deduplicates typed input keys before pagination. Without an
  explicit order, use request order. With one, apply the database order
  before slicing. Do not split a globally ordered page at bind boundaries.
  Missing required rows and excess matches fail before preloading. Go key
  deduplication cannot assume database collation equivalence.
* Retain pointer results for preloaded inverses. After Sole the child
  can point to the exact parent returned. Taking the address of a copied
  value cannot provide that guarantee. No identity across separate reads
  is implied.

### A counterexample to a smaller API

```go
q := Products.Order(Products.Name.Asc()).Offset(1).Limit(1)
head, err := q.FirstN(ctx, db, 3) // Green
rows, err := q.Limit(3).All(ctx, db) // Green, Mug
```

For Black, Green, Mug the first call reads the bounded page. The second
replaces its limit. Reversing the whole query and then applying the same
offset can likewise change which rows survive. Keep page selection as a
distinct operation. A derived table is safe for reversible key orders.
Preserve the original scan for unsafe rewrites, including row locks.

Rails `relation/finder_methods.rb` lines 127–155 and 196–243 uses Take
for find_by and handles an existing page specially for last. See
`activerecord/test/cases/finder_test.rb` for order and offset cases.
Ecto `fdf5a7cc3aa7`, `lib/ecto/query.ex` lines 2923–2955, replaces the
limit and reverses order for last. Ecto SQL `e131b2c3de02`,
`lib/ecto/adapters/postgres/connection.ex` all/2 renders the resulting
query. Grail chooses page-relative retrieval. Ecto Repo.one checks
cardinality and returns a row or nil (`lib/ecto/repo/queryable.ex` line
164). Its closest Grail operation is Sole with explicit miss handling.

### Evidence and remaining work

* [SQLite fixture oracle](../examples/sqlite/finder_test.go) checks
  125 offset, limit and count triples against independently ordered IDs.
  Warehouse cases cover collated composite keys and inverse addresses.
* [Stockroom](../examples/store/finder_test.go) checks statement counts,
  tail execution and preload identity on PostgreSQL.
  [Rails comparisons](../record/pg/membership_rails_test.go) cover membership,
  grouping and multi-key lookup. [Cardinality](../record/pg/calculation_rails_test.go)
  checks boolean probes. [Planner tests](../record/finder_test.go)
  cover the fallback scan. No live Ecto comparison is claimed.
* Rails accepts two matches for one requested key when they hide a
  missing second key. Both Grail adapters reject that result with
  `ErrTooManyRows`, with and without an explicit order. Stockroom also
  checks that the failed lookup never starts the preload.
* Two Stockroom transactions check that `LastN` preserves the locks
  taken by the original PostgreSQL page with `FOR UPDATE SKIP LOCKED`,
  including rows skipped by offset. A unique key breaks expression ties.
* [Empty scopes](../record/pg/empty_scope_test.go) check that both adapters
  still reject malformed queries before short-circuiting finder reads.

## Tracked saves

A full read answers two separate questions. What did the database return?
Which fields should the next save write? The caller owns the first answer.
The generated [Save method](../recordgen/save.go) uses a private revision
to compute the second.

```go
draft := Products.New()
draft.Name = "Tea"
tea, err := Products.Save(ctx, db, draft)
if err != nil {
    return err
}
edit := tea
edit.InventoryCount = 5
stocked, err := Products.Save(ctx, db, edit)
```

Follow the returned value for subsequent edits. A Go assignment copies
slice headers and pointers. Two public values can still share mutable
storage. The [revision](../recordgen/revision.go) must remain independent
even when a caller mutates a slice element in place.

| State or action | Required behavior |
|---|---|
| New | Seed known literal defaults. Retain draft identity even when the caller supplies a key. |
| Save a draft | Insert required values including zero. Leave unchanged server defaults to the engine. Use explicit Create assignments when presence matters, such as overriding a server default with NULL. |
| Save a struct literal or partial scan | Reject before SQL under [D11](archive/DECISIONS.md#d11-save-requires-a-draft-or-a-full-record). No guess based on the primary key. |
| Full read or returned write | Capture keys, managed version and writable values before preloads. Exclude associations and non-key computed columns. An ordinary copy shares the private revision. |
| Edit a loaded row | Update only changed writable fields. Match the original key and managed version. An edited primary key is an error, since Save can't move a row. So is the same key in another form, such as `CHAR` without its padding, so don't copy a key from a request onto a loaded row. Return a fresh observation including database-generated values. |
| No writable change | One SELECT checks the original key and any version. Preserve timestamps and version. A deleted or superseded versioned row gives ErrStale. |
| Two writers | With a version, the first change invalidates both changed and unchanged stale proposals. Without a version, disjoint changes compose and overlapping fields take the last write. |
| Rollback | Discard observations made inside the aborted transaction. Retry from a still-valid proposal or reload. Version numbers may be reused. |
| Observe a change | Use Changes before Save to inspect writable edits. Diff compares explicit values and can include a concurrent writer’s work. See [D10](archive/DECISIONS.md#d10-inspect-proposed-edits-before-saving). |

[Stockroom](../examples/store/inventory/product.go) locks a product, checks
the submitted version, applies permitted fields and enqueues restock work
on a transition from zero to positive stock. Keep that comparison in the
operation. It uses the returned count, which a trigger can change. Its
early return for identical input saves a second SELECT under the lock.
Deleting that branch would cost a statement.

### Where the references differ

Rails at the revision above separates pending and saved changes in
`activerecord/lib/active_record/attribute_methods/dirty.rb` (93–192).
`persistence.rb` (995–1020) skips an empty UPDATE and retains callback
state. Ecto `lib/ecto/repo/schema.ex` (592–658) requires explicit changes
for updates and can skip an unchanged write. Its `optimistic_lock`
in `lib/ecto/changeset.ex` adds a filter and prepares an increment.
Grail derives the writable fields from typed values, keeps the version
predicate in [the store](../record/write.go) and checks freshness even
when no UPDATE is needed. This makes stale no-op saves observable.

[Stockroom histories](../examples/store/revision_test.go) exercise all 16
ordered pairs of no edit, name, count and both. Two reads precede both
saves. The test changes the public ID and supplies the latest public
version, checks the SQL verb and statement count, then reads durable state.
The schedule is serial. It makes no claim about overlapping SQL execution.
[SQLite](../examples/sqlite/products_test.go) covers rollback and retry.

### Revision allocation experiment

The Campfire measurements in this section and the later compiler trials
used the PostgreSQL prototype. Paths marked `PG/` refer to
`internal/campfirepg/` in Grail at `516acf76`. Run those benchmarks there. The [current comparison](research/builds.md#campfire-cutover)
measures both versions of the application.

Campfire's timeline benchmark (`PG/chat/handles_test.go`)
isolates snapshotting 50 already decoded messages. A temporary Go overlay
replaced the SearchDocument clone in snapshotMessage with
`original.SearchDocument = nil`. Go 1.27.3, GOMAXPROCS=3, two runs of
100 ms each. Allocation counts agreed across both runs.

| Lexemes per message | Before D16, bytes / allocations | After D16, bytes / allocations |
|---:|---:|---:|
| 0 (nil vector) | 11,200 / 50 | 11,200 / 50 |
| 8 | 30,400 / 200 | 11,200 / 50 |
| 64 | 160,000 / 200 | 11,200 / 50 |

The generated implementation reproduced the allocation counts above.
Campfire dropped 22 generated lines including an unused clone helper.
No application edits, extra database statements or API changes were
needed. The generator added seven lines. Compile time and archive size
were unmeasured. This isolates snapshot work from decoding and rendering.

[Generated application tests](../recordgen/testdata/index_test.go) check
PostgreSQL stored and SQLite virtual columns across Find, Save and Diff.
[PostgreSQL cases](../recordgen/testdata/native_upsert_test.go) exercise
a mutable computed primary key and writable search vector. The revision
must own independent copies of both.

### Cost of tracked reads

Full reads (`PG/chat/reads_test.go`) compare
`q.All(ctx, db)` with `record.Scan(ctx, db, q.Query(), messageDestinations)`
on the same PostgreSQL projection. Both use one SELECT and positional decoding. The timeline uses the application's ascending order and 40-row
page size, without authorization, preloading or rendering. The file is a
separate 5 MiB message attachment. These are read benchmarks on fixture
data, not HTTP timings.

Medians of five 500 ms samples, Go 1.27.3 darwin/arm64, GOMAXPROCS=3.
Run with GRAIL_TEST_URL set and a disposable PostgreSQL server.

```sh
go test -run '^$' -bench '^Benchmark(FullReads|AvatarRead)$' -benchmem -benchtime=500ms -count=5 ./internal/campfirepg/chat
```

| Read | Allocated bytes | Allocations | Extra live revision bytes | Time |
| --- | ---: | ---: | ---: | ---: |
| Page, full records | 89,516 | 1,063 | 8,640 | 63.7 µs |
| Page, raw scan | 80,940 | 1,024 | 0 | 61.4 µs |
| File, full record | 14,767,856 | 29 | 5,242,936 | 5.31 ms |
| File, raw scan | 6,505,489 | 25 | 0 | 5.00 ms |

Live revision bytes count the extra structures and backing arrays in
the result, excluding shared strings and allocator rounding. Bytes
allocated include driver buffers and vary between samples. The tracked
file detects an in-place byte edit. The scan has no revision and Save
rejects it. The raw scan also bypasses association loading. Keep tracked
full reads for editable records and use projections for read-only data.

Campfire's attachment query (`PG/chat/attachment.go`)
already selects the requested payload within its membership check.
The avatar handler (`PG/web/rooms.go`) now picks only
Data using the existing user key. For 256 KiB of stored bytes, Find took
583,558 B and 35 allocations against Pick's 294,658 B and 34 allocations.
Median time fell from 301 to 279 µs. Both use one SELECT. This added two
application lines, including the import. Framework and generated code
were unchanged. Build cost for this handler was unmeasured.

Rails' Active Record calculations use a one-row pluck for an unloaded
pick. Grail reports `sql.ErrNoRows` for absence, which preserves Campfire's
default avatar redirect (`PG/directory_test.go`).
Upstream Campfire serves a WebP variant or a generated fallback. The
Grail port retains its own PNG and static fallback behavior.

### Stockroom subscriber counts

The [index](../examples/store/inventory/summary.go) follows the Rails
Active Record Query Interface guide's left outer join example. Group by
product ID and count the joined subscriber ID. A product with no
subscribers has one null-extended row, so counting all rows would return
one. The [request test](../examples/store/index_test.go) checks totals,
zero and nonzero counts, ordering ties, escaped search and a single
query for empty, filtered and complete results. Both the product fields
and their counts now come from one PostgreSQL statement snapshot.

The same HTTP benchmark rendered 100 products with zero or 100 subscribers
each. Each alternative ran five 400 ms samples with Go 1.27.3 darwin/arm64,
GOMAXPROCS=3 and local PostgreSQL. Both count variants used the same typed
projection. The correlated variant used Subscribers.CountExpr(). These
medians include the request and template. Selective searches and skewed
fan-out can favor other plans.

| Subscribers | Implementation | Queries | Allocated bytes | Allocations | Time |
| ---: | --- | ---: | ---: | ---: | ---: |
| 0 | Preload | 2 | 372,372 | 7,973 | 488 µs |
| 0 | Correlated count | 1 | 274,913 | 7,625 | 430 µs |
| 0 | Grouped count | 1 | 275,115 | 7,632 | 412 µs |
| 10,000 | Preload | 2 | 7,965,237 | 99,781 | 4.02 ms |
| 10,000 | Correlated count | 1 | 335,009 | 8,327 | 1.93 ms |
| 10,000 | Grouped count | 1 | 335,206 | 8,334 | 1.45 ms |

The grouped version added 16 net application lines including the local
summary type. No generator, framework or public API changes were needed.
The web package archive grew from 35,865,084 to 36,128,558 bytes (0.73%).
Direct compile medians were 787 and 789 ms with overlapping ranges
(four workers, warm dependencies, one warm-up and five alternating pairs).
Run `go test -run '^$' -bench '^BenchmarkProductIndex$' -benchmem` in
examples/store with GRAIL_TEST_URL set to measure the current query.

## Query composition

Rails Campfire’s `Message.ordered` sorts by creation time. The before and
after scopes in `app/models/message/pagination.rb` use strict timestamp
comparisons, so neither side includes another post at the same instant.
[Grail’s timeline](../examples/campfire/chat/messages.go)
checks membership in the outer query and scopes the cursor lookup to
the requested room. It compares `(created_at, id)` pairs to break ties.
The cursor identifies the boundary. Applying its ID as a filter on the
outer query would discard the surrounding messages.

A nonempty page proves the cursor belongs to this room. For an empty
page, `History.checkCursor` distinguishes an authorized reader at the
end of the conversation from one using a missing or foreign cursor.
[The paging tests](../examples/campfire/chat/reachability_test.go)
exercise both directions as memberships change.

### Rules for transforming a query

| Change | Contract |
|---|---|
| Where, Having | Append with AND. Group alternatives inside one predicate. Negate only the intended predicate. |
| Order, GroupBy, Join | Append in call order. Reorder replaces the whole order. Reorder with no arguments clears it. |
| Project, Limit, Offset, As | Replace that component. Project with no arguments restores default selection. Preserve other branches. |
| None | Add a permanent false condition. Limit(0) can be replaced. None survives later filters and limits. |
| Join with a scoped source | Preserve the right query's filters and page before matching. Keep outer-join conditions in ON. A WHERE on an unmatched child can remove the parent. |
| JoinOn followed by And | Honor every predicate on both engines. An unconditioned sibling still yields a Cartesian product. |
| Preload | Populate the selected owners separately. Never use a preload to decide which owners qualify. |
| Relation.SQL, Build, BuildFor | Return SQL and arguments together on success. On compilation failure return an error with no SQL or arguments, even after earlier valid predicates. |

[Live Rails room scopes](../record/pg/scope_rails_test.go) show why the
position of a filter matters. Upstream Campfire combines
`room.memberships.unread.or(room.memberships.connected)`. Both branches
carry the room restriction. Dropping it from the second branch admits
connected users in other rooms. [Campfire](../examples/campfire/chat/presence.go)
scopes both unread updates and live direct-room refreshes to the room.
In a typed query, keep the shared restriction outside the alternatives.

```go
base := Memberships.Where(Memberships.RoomID.Eq(roomID))
unread := Memberships.UnreadAt.IsNotNull()
recipients := base.Where(unread.Or(disconnected().Not()))
read := base.Where(unread.Not())
```

Branch from `base` to replace a filter, or reuse it directly to drop
the optional filter. Rails `rewhere` and `merge` can replace a same-column
owner condition. `invert_where` can negate it. Ecto `exclude(:where)`
discards the whole clause and `or_where` can widen the preceding filter.
Accept a typed predicate when a caller supplies an alternative. A function
accepting a relation can return a fresh, unrelated relation.

The [membership comparison](../record/pg/scope_rails_test.go) exercises three
more choices with real Rails, PostgreSQL and SQLite.

* For a cross-model merge, [join the filtered source](archive/AREL.md#joining-and-nesting).
  Apply order and pagination on the outside when they describe the
  result. Rails merges those clauses into the receiving relation. Grail
  preserves a page inside the joined source if the caller puts it there.
* To regroup, branch before `GroupBy`. Keep any common `Having` predicate
  on that base. For example, counting memberships by room and by user
  can share `Having(arel.Count[*Membership]().Gte(2))`.
* Apply a fallback order when building the scope. Choose the default
  only if the caller did not supply an order. For PostgreSQL
  `DISTINCT ON`, specify the required prefix explicitly.

`arel.JoinOn` emits `ON TRUE` without a predicate. Adding a predicate
with `And` limits the pairs in the resulting join. The [PostgreSQL
tests](../arel/postgres_test.go) and [SQLite tests](../arel/sqlite_execution_test.go)
check both forms against the resulting rows.

### Writes through a scope

Ecto's planner rejects grouping, pagination and sorting for update_all
and delete_all (`lib/ecto/query/planner.ex` 2825). Rails `relation.rb`
(606–640) compiles updates with key metadata and adds a lock increment
to hash updates on versioned models. Grail makes two paths explicit.

* Direct UpdateAll and DeleteAll require a filtered table for ordinary
  writes. Reject unsupported clauses before execution. The assignments
  control timestamps and versions. A bulk edit that must invalidate older
  proposals can include `p.LockVersion.SetExpr(p.LockVersion.Add(1))`.
  Add a version predicate when the caller also needs a freshness check.
* A [grouped write](archive/AREL.md#grouped-writes) selects a page of complete
  primary keys, then rechecks direct base-column comparisons on the
  target. A transfer while waiting for a lock can disqualify a row.
  Keep its slot empty. Joined data and general expressions belong to
  the earlier snapshot. Protect mutable dependencies in the transaction.

[Stockroom's transfer test](../examples/store/lookup_test.go) includes
a negative control where a subquery of IDs alone allows a stale update.
[Boolean scope tests](../arel/persistence_test.go) compare read and write
membership for AND, OR and NOT. [SQLite grouped writes](../examples/sqlite/finder_test.go)
check composite keys, pagination and rejected shapes. Direct columns
keep their origin through `Expr()`. A comparison with a second expression
requires both operands to be direct columns or binds. A joined reference
on either side stays inside the page. [Slot checks](../arel/slots_test.go)
verify that the repeated predicate reuses its parameters on both engines.

The transfer regression reproduced stale updates with equality and list
membership and stale deletes with a range and a bound expression. One
private flag on `Expr` preserves the row check with no application,
generator, public API or statement count change. On Go 1.27.3 darwin/arm64
the Campfire chat archive grew from 190,695,680 to 192,388,018 bytes
(+0.9%). Single compiles took 4.58 and 4.64 seconds. These timings are
indicative only. In three 200 ms runs of `BenchmarkQuery`, composition,
composition with rendering and grouped writes retained 22, 34 and 37
allocations respectively.

### Representation

Keep typed columns and expressions at the application boundary. The
existing non-generic select and join structures already expose ordering,
grouping, predicate locality and pagination to the planner. The [partial SQL regression](../arel/invalid_test.go) and the cross-join
fix needed no new tree or public concept. A future
representation should prove a specific additional property, such as
identifying which computed predicates are safe to repeat, before replacing nodes.
Retain native operators and negative compile tests for incompatible rows
and values.

## Associations

### Separate the query from the loaded graph

Campfire’s `app/models/user.rb` declares rooms through memberships and
reachable messages through rooms. In Grail a generated association lives
within one domain package. For example, Inventory’s
`product.WarehousesThroughPlacements` contains rows from an earlier load.
`Products.WarehousesThroughPlacements.For(product)` builds a query.
[Campfire](../examples/campfire/chat/messages.go) checks the viewer’s
membership in the message query without fetching room objects.

A membership test needs each message once, regardless of the number of
paths to it. A through collection can preserve repeated links. Replacing
either one with the other requires a uniqueness proof. Apply reachability
before the search limit. The Rails implementation in
`app/models/message/searchable.rb` also handles a long suffix of private
messages before returning the requested number of visible hits.

The [reachability history](../examples/campfire/chat/reachability_test.go)
visits all four membership subsets of two rooms and returns to the
original set. Six posts share a timestamp. A post outside the search
results still makes a valid cursor in its own room. A foreign cursor
fails a directional read with `sql.ErrNoRows`. A foreign permalink
falls back to the latest page of the requested room if the viewer has
access. The [write race](../examples/campfire/chat/reachability_test.go)
separately checks a post and edit during member removal.

### Identity and loading

* Rails `associations/preloader/association.rb` assigns each fetched record
  to every matching owner and sets its inverse from the first. Keep this
  behavior within one load. Duplicate owners in Go can share mutable
  children. Editing a child through one copy can affect what another sees.
  Ecto's `Repo.Preloader` also groups by key, but Elixir values have no
  mutable pointer identity. [Generated PostgreSQL tests](../recordgen/testdata/association_test.go)
  check duplicate owners, nested identity and bind counts.
* A complete unfiltered inverse can reuse loaded rows. A filtered inverse
  needs its own query. A single child gives no evidence about its siblings.
  [SQLite histories](../examples/sqlite/associations_test.go) check repeated
  paths. Preserve the base page when preloading. Joining can multiply rows.
* A through load groups by owner even under Distinct. Sorting a distinct
  target by several competing link values needs a rule for choosing one.
  [Through ordering](archive/AREL.md#through-associations) currently requires
  target-column ordering with Distinct on PostgreSQL. A unique intermediate key
  plus Sole checks one target in the [sponsor fixture](../record/pg/sponsor_test.go).
  [Nested paths](../record/pg/through_test.go) retain one result per route,
  matching Rails Author.tags. Ecto's Repo.Preloader.recur_through groups
  by primary key at each step. Grail callers can apply Distinct to the
  final projection when several intermediates lead to the same target.
  [Generated singular paths](archive/AREL.md#singular-through-reads) use
  the same loader when both steps are singular. [Forward paths](archive/AREL.md#starting-from-a-foreign-key) use the
  intermediate parent's comparison rules for joins and counts. Paths
  spanning more than two edges still need composition.
* For existing Rails polymorphic data, identity includes the type tag.
  Rails `associations/preloader/branch.rb` groups by target class and scope.
  Its `eager_test.rb` covers missing types and preloaded links of other
  types. The sponsor fixture scopes the link by type for both individual
  and preloaded reads. Member 1 and Team 1 reach different clubs.
  [The mixed page](archive/AREL.md#loading-mixed-targets) uses existing typed
  associations on both engines. Return no key for other tags and assign
  into separate fields. A nonempty unknown type gets no lookup. Rails
  instead resolves a class by name. Automatic generation and mixed-type
  joins remain open.
  For new schemas Ecto.Schema's alternatives include separate foreign keys
  with a database constraint on which is present. That option preserves
  referential integrity but cannot by itself read an existing type/ID pair.

### Write boundaries

| Application intent | Required behavior and status |
|---|---|
| Add or remove a link | Keep both endpoints. [Link writes](archive/AREL.md#link-writes) require a unique pair and an unscoped path. Rails `through_association.rb` also restricts writes through nested paths. |
| Edit a child through its parent | Enforce ownership at write time. [D6](archive/DECISIONS.md#d6-enforce-ownership-in-the-write) sets the policy. [Direct associations](archive/DECISIONS.md#d19-keep-single-record-writes-on-direct-associations) expose Create, Update and Save on both engines. |
| Apply nested input | Rails `nested_attributes.rb` supports explicit destruction and rejection. Ecto `cast_assoc` can interpret omission as replacement. [Nested histories](../record/pg/nested_history_test.go) exercise a private editor. [D4](archive/DECISIONS.md#d4-separate-partial-edits-from-complete-replacement) requires explicit removal IDs for patches and a separate operation for replacement. |
| Delete a parent | Upstream Campfire User deletes memberships, nullifies emoji attribution and destroys authored messages. Use foreign keys for unconditional deletion or nullification. When a child can refuse, [the order trial](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#nested-writes) runs each child operation inside the parent transaction. Place a cheap parent guard before the loop when it should prevent all child work. Register external effects only on commit or enqueue transactionally. General autosave remains open. |

## Transaction outcomes

[Stockroom](../examples/store/inventory/product.go) locks the product,
compares the submitted version, saves it and decides whether to notify
subscribers from the returned stock level. The [fan-out](../examples/store/inventory/restock.go)
uses the same transaction for each page of jobs. Keep the row and
transaction as ordinary typed Go values. A caller may branch on the
returned record inside the transaction. The outer commit still decides
whether any of those changes survive.

| Outcome | What the caller can rely on |
|---|---|
| Savepoint released | The parent can use the result. Callback registrations transfer to the parent. Another connection still sees the previously committed state. |
| Savepoint rolled back | Discard that scope's commit callbacks and invoke its rollback callbacks. A failed rollback requires separate handling. |
| Outer commit confirmed | Publish the result and invoke commit callbacks. A callback panic cannot undo the write. |
| Application rejection, cancellation before commit or confirmed database rollback | Return the zero result and an error. Rollback callbacks run after confirmed rollback, or once the connection is gone and no commit was sent. PostgreSQL may take a moment longer to undo the work then. The callbacks of a savepoint wait for the outer transaction. |
| Commit outcome unknown | No success result. Neither set of callbacks can establish durability. Reconcile by durable operation identity before retrying a non-idempotent operation. |

Rails `active_record/transaction.rb` transfers callbacks to enclosing
transactions. Compare Grail's [savepoint histories](../record/pg/history_test.go)
and [SQLite commit failures](../record/sqlite/transaction_test.go).
Passing a managed `record.Tx` to `record.Transaction` creates a savepoint on either database. In Rails a nested transaction normally joins its
parent unless the caller requests a separate scope.

Ecto.Multi exposes a named plan and can return a failed step with earlier
results. Ecto's `repo/transaction.ex` and Ecto SQL's
`adapters/sql.ex` execute the plan with a checked-out connection.
Grail leaves ordering and dependencies visible in the function body.
Wrap errors at the domain step when callers need that distinction.
A closure offers no general plan inspection. Stockroom has no consumer
for a named plan or a map of rolled-back results.

### Notification durability

Active Job's `enqueue_after_transaction_commit.rb` can defer enqueue
until all transactions commit. The worker then cannot see a rolled-back
change, but a failure after commit can leave the record without a job.
Solid Queue's README describes the tradeoff under Jobs and transactional
integrity. Stockroom requires the stock update, batch and pending jobs
to commit together. That guarantee depends on passing the same PostgreSQL
transaction. It does not extend to external delivery or separate databases.

[Restock tests](../examples/store/batches_test.go) reject the third page
of jobs and separately observe the transaction from a second connection
after a successful nested save. They check rejection, cancellation,
a deferred foreign key failure at commit and success. In the one-subscriber
fixture the observer sees either the original version with no jobs or the
new version with one job and one batch. Enqueue events alone cannot prove
commit. These tests do not simulate losing the commit response.

## Application inputs

Keep three decisions visible at the call site. Which fields may this
operation accept? Who can change the row now? Which effects must commit
with it? A form can help with the first. It cannot answer the other two.

### Stockroom

[The controller](../examples/store/web/controllers/products_controller.go) takes the product ID
from the path and a single edit version from the form. Name and stock are
the editable values. The same [Go operation](../examples/store/inventory/product.go)
can take trusted input without constructing a request.

```go
edit := inventory.ProductInput{Name: "  茶  ", InventoryCount: 1}
saved, err := edit.SaveIfCurrent(ctx, db, id, version)
```

A version of zero is meaningful. The operation compares it under a row
lock. Save without an expected version is appropriate only when the
caller intends to edit the latest row. A malformed count must stay
available for redisplay and must never become a zero-stock write.
PostgreSQL text validation belongs on the Stockroom input so direct
callers get the same errors. Keep SQLite's native text behavior separate.

[Paired edits](../examples/store/product_input_test.go) run the form
and the Go operation against separate products with one subscriber each.
Blank and malformed names leave both products untouched. A valid edit
normalizes both names and schedules one job each. Replaying an older
version changes neither product. Injecting a nested ID or lock version
cannot override the path and version.

[Delivery](../examples/store/inventory/restock.go) illustrates why even
trusted jobs need an explicit input shape. The product name is captured
at restock time. The subscriber ID is resolved under a shared lock
at delivery time, scoped to the same product. Active Job's
`arguments.rb` resolves GlobalID references during deserialization.
Grail lets this handler supply the lookup scope and discard missing
subscriptions. A serialized copy of the subscriber would miss an unsubscribe.

### Campfire

| Operation | Source of authority | Input behavior |
|---|---|---|
| [Room edit](../examples/campfire/web/controllers/rooms/room_forms_controller.go) | Route chooses the kind. The domain operation checks the actor and room inside the write transaction. | One name for shared rooms. Repeated member IDs for closed and direct rooms. On rejection reload authorized choices before marking submitted IDs. |
| [Profile edit](../examples/campfire/web/controllers/users/profiles_controller.go) | Session chooses the user. Changing credentials requires a password challenge. | Omitted bio preserves concurrent edits. Empty bio clears it. Empty password leaves credentials alone. |
| [Profile display](../examples/campfire/chat/shared_rooms.go) | Viewer membership determines the rooms and whose name to exclude. | `RoomsForProfile` separates direct and shared rooms. Never persist those labels as a shared room name. |

Upstream `Users::ProfilesController` permits a subset of user fields and
handles the challenge separately. Rails `strong_parameters.rb` filters
before requiring roots in expect. Ecto `Changeset.cast` selects permitted
external keys and converts them against existing data. Grail keeps
permissions operation-specific. See [room submissions](../examples/campfire/web/shared_rooms_test.go)
and [profile challenges](../examples/campfire/web/profiles_controller_test.go).

### What a shared binder must earn

The [Stockroom trial](../examples/store/inventory/params_test.go) uses
[controller-owned selections](archive/DECISIONS.md#d12-declare-permitted-fields-in-the-controller).
A selection should
replace a duplicate list of fields in the common case. It must preserve
an omitted key, an explicit zero, a nullable JSON null and a cast failure
as distinct outcomes. Repeated scalars need a deliberate rule. The trial
rejects them while web.Form reads the first value. Neither rule should
silently apply to a list. Keep credentials, file uploads and membership
policy in the operation unless a shared implementation proves simpler.

This pass adds four production lines for Stockroom validation and replaces
one Campfire query call. Framework and generated code are unchanged.
The profile adds a batched participant load when direct rooms exist.
No new public concepts. Compile time, archive size and allocations were
not measured for these application fixes.

## Public module path

D57 changes the module name from `grail` to `github.com/mbriggs/grail`.
The [compile benchmark](https://github.com/mbriggs/grail/blob/d5bbce92/tools/verify/bench.go) used Go 1.27.3 on darwin/arm64
with six compiler workers, before and after changing imports at `aaf3bfd`.

| Workload | Archive bytes before → after | Symbol lines on both | Compile seconds before → after |
| --- | ---: | ---: | ---: |
| Campfire chat | 192,822,466 → 206,984,884 | 384,314 | 6.014 → 4.813 |
| 100 tables | 1,079,919,104 → 1,166,066,862 | 2,288,849 | 30.989 → 30.451 |

Chat times are medians of three runs. Scale used one run per side.
A separate scale run overlapping lint took 101.569 seconds with identical
output size. These timings cannot establish a speedup.

Archive growth of 7.3% and 8.0% triggered D23 review. The chat archive
from `go list -export` alone contains 831,012 copies of the new module
path. Its extra 19-byte prefix occupies 15.8 MB before accounting for
other changes in encoding. Keep the canonical path for Go distribution.
No new methods, queries or public concepts were needed. The three checked-in
record files gained 133 bytes across seven imports and no lines.
Runtime allocations were unmeasured.

See the [build and API trials](archive/record.md#cost-of-shrinking-the-surface) for earlier measurements.
