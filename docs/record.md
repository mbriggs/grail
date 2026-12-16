# Record API specification

Apply the [design principles](../DESIGN.md) to observable persistence behavior. Keep proposed API choices in the [decision log](../DECISIONS.md) and implementation priorities in the [roadmap](roadmap.md).

Audit started at Grail `56ea693`. Start with what the application must be able
to observe. Two operations can share a spelling when they preserve the
selected rows, order, errors, locks, object identity and database work.
Require a counterexample or a measured improvement before adding a second way.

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
| `first_or_create`, `first_or_initialize`, `find_or_initialize_by`, `create_with` | Use First or Take and handle absence before building a draft with New or inserting with Create. Set draft fields explicitly. D6 covers direct owner keys. [Creation defaults](../COVERAGE.md#scoped-creation) have different precedence in Lookup and bulk writes. [Warehouse slots](../examples/sqlite/README.md#edit-one-warehouse-slot) use Take and generated New. The application copies the composite owner and product key explicitly. General inference of draft fields from predicates remains open. |
| `first_or_create!`, `find_or_create_by!`, `create_or_find_by!` | Omit exception variants. Preserve constraint errors. |
| `insert`, `insert_all`, `insert!`, `insert_all!`, `upsert`, `upsert_all` | Primitive insert and conflict policy. Keep skip, fail and update distinct even where Rails encodes policy in punctuation. |
| `delete`, `delete_all`, `delete_by`, `update_all`, `touch_all` | Composition of scope and direct mutations. Check ownership in the statement. |
| `destroy`, `destroy_all`, `destroy_by` | [Campfire room cleanup](../examples/campfire/rooms_test.go) verifies cancellation on rejoin, atomic cascade failure and retry. For [per-child work](../COVERAGE.md#nested-writes), use one transaction around the loop for association destruction. For relation destruction without an outer transaction, give each row its own transaction and continue only on a clean domain veto. |
| `find_each`, `find_in_batches`, `in_batches` | Primitive row and relation batches. Composition for iteration if early stop and errors survive. |
| `where`, `having`, `group`, `order`, `limit`, `offset`, `distinct`, `none`, `in_order_of` | Primitive typed query construction. |
| `and`, `or`, `invert_where`, `excluding`, `without` | Compose typed predicates and key exclusions. [Room scopes](#rules-for-transforming-a-query) keep owner checks outside alternatives and negation. |
| `reselect`, `regroup`, `reorder`, `rewhere`, `fallback_order`, `unscope`, `merge`, `except`, `only` | Project and Reorder replace their clauses. Branch from the authorized base to replace filters or grouping. [Compose joined scopes](#rules-for-transforming-a-query) explicitly and apply fallback order last. |
| `from`, `joins`, `left_outer_joins`, `with`, `with_recursive` | Primitive sources, joins and common table expressions. Generated association keys. |
| `left_joins` | Omit duplicate spelling. |
| `preload`, `extract_associated` | Primitive separate loading. Composition for extraction, retaining owner order. |
| `strict_loading` | Rails guards lazy reads. Grail field access never queries. [Campfire](../examples/campfire/web/message_view_test.go) checks the required graph before rendering. A nil collection signals a missing preload. Unlike Ecto's `NotLoaded`, a nil singular pointer cannot distinguish absent from unloaded. |
| `readonly` | [Rails](../record/readonly_rails_test.go) guards an instance. Ecto can omit repository writes. Grail uses [projections and read-only handles](../examples/store/readonly_test.go) for report data and database enforcement respectively. No sticky flag follows a full record to a writer. |
| `includes`, `eager_load`, `references` | [Join for membership and preload for contents](../AREL.md#matching-owners-by-association). Reuse the filtered edge to load only matches. Separate statements can observe different snapshots. A [singular join](../examples/campfire/PORT.md#session-activity) preserves two full revisions on PostgreSQL. For [paginated collections](../COVERAGE.md#permalink-snapshots), page the parents and preload inside one read-only repeatable-read transaction. General joined loading stays open. |
| `lock`, `optimizer_hints`, `annotate` | [PostgreSQL lock strengths and targets](../AREL.md#locking-one-side-of-a-join) require an explicit transaction for a lock spanning calls. Use native SQL for mixed strengths, hints and comments. |
| `extending` | Application functions over typed relations. |
| `select`, `pluck`, `pick`, `ids` | Primitive typed projections. Composition for key projection. Keep partial results separate from tracked rows. |
| `count`, `average`, `minimum`, `maximum`, `sum`, `calculate` | Primitive typed aggregates. Omit string dispatch. Check empty groups, NULL and native result types. |
| `find_by_sql`, `count_by_sql` | [Native filters](../AREL.md#editing-rows-selected-by-native-sql) and generated PostgreSQL table functions retain full revisions. Custom scans stay untracked under [D11](../DECISIONS.md#d11-save-requires-a-draft-or-a-full-record). Use native scalar queries for custom counts. |
| `async_ids`, `async_count`, `async_average`, `async_minimum`, `async_maximum`, `async_sum`, `async_pluck`, `async_pick`, `async_find_by_sql`, `async_count_by_sql` | Application concurrency with explicit context and a pool. Never assume concurrent use of one transaction. |

## Finder contract

Campfire's `app/controllers/concerns/tracked_room_visit.rb` at
`8a58768a38d3` looks up the remembered room through the current user's
memberships, then falls back. Grail can do both in one ordered selection
([LandingRoom](../examples/campfire/chat/room.go)).

```go
preferred := arel.Values(Rooms.ID, last).KeepOthers()
return u.AccessibleRooms().InOrderOf(preferred).
    Order(Rooms.CreatedAt.Asc(), Rooms.ID.Asc()).First(ctx, db)
```

The remembered ID influences rank only. It grants no access. Calling
`Rooms.Find(ctx, db, last)` first would lose the membership condition.
The separate redirect in Campfire's `rooms_controller.rb` uses
`Current.user.rooms.last`. Grail also has a [scoped Last caller](../examples/campfire/web/administration.go).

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
* Retain pointer results for preloaded inverses. After SolePtr the child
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
  [Rails comparisons](../record/membership_rails_test.go) cover membership,
  grouping and multi-key lookup. [Cardinality](../record/calculation_rails_test.go)
  checks boolean probes. [Planner tests](../record/internal/finder/finder_test.go)
  cover the fallback scan. No live Ecto comparison is claimed.
* Rails accepts two matches for one requested key when they hide a
  missing second key. Both Grail adapters reject that result with
  `ErrTooManyRows`, with and without an explicit order. Stockroom also
  checks that the failed lookup never starts the preload.
* Two Stockroom transactions check that `LastN` preserves the locks
  taken by the original PostgreSQL page with `FOR UPDATE SKIP LOCKED`,
  including rows skipped by offset. A unique key breaks expression ties.
* [Empty scopes](../record/empty_scope_test.go) check that both adapters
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
| Save a struct literal or partial scan | Reject before SQL under [D11](../DECISIONS.md#d11-save-requires-a-draft-or-a-full-record). No guess based on the primary key. |
| Full read or returned write | Capture keys, managed version and writable values before preloads. Exclude associations and non-key computed columns. An ordinary copy shares the private revision. |
| Edit a loaded row | Update only changed writable fields. Match the original key and managed version. Return a fresh observation including database-generated values. |
| No writable change | One SELECT checks the original key and any version. Preserve timestamps and version. A deleted or superseded versioned row gives ErrStale. |
| Two writers | With a version, the first change invalidates both changed and unchanged stale proposals. Without a version, disjoint changes compose and overlapping fields take the last write. |
| Rollback | Discard observations made inside the aborted transaction. Retry from a still-valid proposal or reload. Version numbers may be reused. |
| Observe a change | Use Changes before Save to inspect writable edits. Diff compares explicit values and can include a concurrent writer’s work. See [D10](../DECISIONS.md#d10-inspect-proposed-edits-before-saving). |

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

Campfire's [timeline benchmark](../examples/campfire/chat/handles_test.go)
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

[Full reads](../examples/campfire/chat/reads_test.go) compare
`q.All(ctx, db)` with `record.Scan[Message](ctx, db, q.Query())`
on the same PostgreSQL projection. Both use one SELECT and pgx name-based
decoding. The timeline uses the application's ascending order and 40-row
page size, without authorization, preloading or rendering. The file is a
separate 5 MiB message attachment. These are read benchmarks on fixture
data, not HTTP timings.

Medians of five 500 ms samples, Go 1.27.3 darwin/arm64, GOMAXPROCS=3.
Run with GRAIL_TEST_URL set and a disposable PostgreSQL server.

```sh
go test -run '^$' -bench '^Benchmark(FullReads|AvatarRead)$' -benchmem -benchtime=500ms -count=5 ./examples/campfire/chat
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

Campfire's [attachment query](../examples/campfire/chat/attachment.go)
already selects the requested payload within its membership check.
The [avatar handler](../examples/campfire/web/rooms.go) now picks only
Data using the existing user key. For 256 KiB of stored bytes, Find took
583,558 B and 35 allocations against Pick's 294,658 B and 34 allocations.
Median time fell from 301 to 279 µs. Both use one SELECT. This added two
application lines, including the import. Framework and generated code
were unchanged. Build cost for this handler was unmeasured.

Rails' Active Record calculations use a one-row pluck for an unloaded
pick. Grail reports pgx.ErrNoRows for absence, which preserves Campfire's
[default avatar redirect](../examples/campfire/directory_test.go).
Upstream Campfire serves a WebP variant or a generated fallback. The
Grail port retains its own PNG and static fallback behavior.

### Stockroom subscriber counts

The [index](../examples/store/web/products.go) follows the Rails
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

Campfire's `app/models/message.rb` combines presentation scopes. The
[Grail timeline](../examples/campfire/chat/message.go) starts with the
user's memberships and room. A search narrows that relation. A cursor
lookup must succeed inside the same scope before either page is fetched.

```go
q := u.roomMessages(roomID)
anchor, err := q.Where(Messages.ID.Eq(id)).First(ctx, db)
if err != nil {
    return nil, err
}
before := q.Where(beforeMessage(anchor.CreatedAt, anchor.ID))
after := q.Where(afterMessage(anchor.CreatedAt, anchor.ID))
```

The anchor filter belongs to one branch. Leaking it into either page
would discard the surrounding messages. Losing the room predicate could
show messages from a different conversation. The (created_at, id) pair
breaks ties. See [message page tests](../examples/campfire/messages_test.go).

### Rules for transforming a query

| Change | Contract |
|---|---|
| Where, Having | Append with AND. Group alternatives inside one predicate. Negate only the intended predicate. |
| Order, GroupBy, Join | Append in call order. Reorder replaces the whole order. Reorder with no arguments clears it. |
| Project, Limit, Offset, As | Replace that component. Project with no arguments restores default selection. Preserve other branches. |
| None | Add a permanent false condition. Limit(0) can be replaced. None survives later filters and limits. |
| Join with a scoped source | Preserve the right query's filters and page before matching. Keep outer-join conditions in ON. A WHERE on an unmatched child can remove the parent. |
| Cross followed by And | Honor every predicate. Use JOIN ON in PostgreSQL and retain CROSS JOIN ON in SQLite. An unconditioned sibling still yields a Cartesian product. |
| Preload | Populate the selected owners separately. Never use a preload to decide which owners qualify. |
| Relation.SQL, Build, BuildFor | Return SQL and arguments together on success. On compilation failure return an error with no SQL or arguments, even after earlier valid predicates. |

[Live Rails room scopes](../record/scope_rails_test.go) show why the
position of a filter matters. Upstream Campfire combines
`room.memberships.unread.or(room.memberships.connected)`. Both branches
carry the room restriction. Dropping it from the second branch admits
connected users in other rooms. In Grail, [the unread worker](../examples/campfire/chat/notices.go)
keeps the room, creation cutoff and page cursor outside the alternatives.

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

The [membership comparison](../record/scope_rails_test.go) exercises three
more choices with real Rails, PostgreSQL and SQLite.

* For a cross-model merge, [join the filtered source](../AREL.md#joining-and-nesting).
  Apply order and pagination on the outside when they describe the
  result. Rails merges those clauses into the receiving relation. Grail
  preserves a page inside the joined source if the caller puts it there.
* To regroup, branch before `GroupBy`. Keep any common `Having` predicate
  on that base. For example, counting memberships by room and by user
  can share `Having(arel.Count[*Membership]().Gte(2))`.
* Rails stores a fallback separately from explicit ordering. Grail's
  `q.Query().DefaultOrder(recent)` fills an empty order immediately.
  Apply it after all explicit ordering choices, just before projection.
  For a relation with preloads, check `!q.Query().Ordered()` before
  calling `q.Order(recent)`. Specify the required prefix explicitly for
  PostgreSQL `DISTINCT ON`, which `DefaultOrder` leaves alone.

Rails `arel/visitors/postgresql.rb` (122–126) chooses CROSS for an inner
join without a condition. Ecto SQL `lib/ecto/adapters/postgres/connection.ex`
(769–780) elides ON for a true cross condition. Grail resolves the final
join kind at compilation. [PostgreSQL tests](../arel/postgres_test.go)
execute a lateral join and a nested update. [SQLite tests](../arel/sqlite_execution_test.go)
check both the selected IDs and the explicit join order constraint.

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
* A [grouped write](../AREL.md#grouped-writes) selects a page of complete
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

Campfire's `app/models/user.rb` declares rooms through memberships and
reachable messages through rooms. In Grail, `user.RoomsThroughMemberships`
is a slice from an earlier load. `Users.RoomsThroughMemberships.For(user)`
builds a query. For the longer path, [reachableMessages](../examples/campfire/chat/message.go)
selects the user's room IDs from memberships inside the message query.
This works without fetching room objects or generating another handle.

A membership test needs each message once, regardless of the number of
paths to it. A through collection can preserve repeated links. Replacing
either one with the other requires a uniqueness proof. Apply reachability
before the search limit. The Rails implementation in
`app/models/message/searchable.rb` also handles a long suffix of private
messages before returning the requested number of visible hits.

The [reachability history](../examples/campfire/reachability_test.go)
keeps the original user graph while memberships move through all four
subsets of two rooms and back. Six messages share a timestamp. A table of
expected search hits determines the visible rooms. Each room and anchor
pair is checked against its full permalink window and both filtered page
directions. Missing, unauthorized and filtered-out anchors return
`pgx.ErrNoRows`. A visible anchor at the edge returns an empty page
successfully. This checks committed changes between calls. It cannot
establish a shared snapshot across statements during a concurrent revoke.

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
  [Through ordering](../AREL.md#through-associations) currently requires
  target-column ordering with Distinct on PostgreSQL. A unique intermediate key
  plus Sole checks one target in the [sponsor fixture](../record/sponsor_test.go).
  [Nested paths](../record/through_test.go) retain one result per route,
  matching Rails Author.tags. Ecto's Repo.Preloader.recur_through groups
  by primary key at each step. Grail callers can apply Distinct to the
  final projection when several intermediates lead to the same target.
  [Generated singular paths](../AREL.md#singular-through-reads) use
  the same loader when both steps are singular. [Forward paths](../AREL.md#starting-from-a-foreign-key) use the
  intermediate parent's comparison rules for joins and counts. Paths
  spanning more than two edges still need composition.
* For existing Rails polymorphic data, identity includes the type tag.
  Rails `associations/preloader/branch.rb` groups by target class and scope.
  Its `eager_test.rb` covers missing types and preloaded links of other
  types. The sponsor fixture scopes the link by type for both individual
  and preloaded reads. Member 1 and Team 1 reach different clubs.
  [The mixed page](../AREL.md#loading-mixed-targets) uses existing typed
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
| Add or remove a link | Keep both endpoints. [Link writes](../AREL.md#link-writes) require a unique pair and an unscoped path. Rails `through_association.rb` also restricts writes through nested paths. |
| Edit a child through its parent | Enforce ownership at write time. [D6](../DECISIONS.md#d6-enforce-ownership-in-the-write) sets the policy. [Direct associations](../DECISIONS.md#d19-keep-single-record-writes-on-direct-associations) expose Create, Update and Save on both engines. |
| Apply nested input | Rails `nested_attributes.rb` supports explicit destruction and rejection. Ecto `cast_assoc` can interpret omission as replacement. [Nested histories](../record/nested_history_test.go) exercise a private editor. [D4](../DECISIONS.md#d4-separate-partial-edits-from-complete-replacement) requires explicit removal IDs for patches and a separate operation for replacement. |
| Delete a parent | Upstream Campfire User deletes memberships, nullifies emoji attribution and destroys authored messages. Use foreign keys for unconditional deletion or nullification. When a child can refuse, [the order trial](../COVERAGE.md#nested-writes) runs each child operation inside the parent transaction. Place a cheap parent guard before the loop when it should prevent all child work. Register external effects only on commit or enqueue transactionally. General autosave remains open. |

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
| Application rejection, cancellation before commit or confirmed database rollback | Return the zero result and an error. Rollback callbacks run after confirmed rollback. |
| Commit outcome unknown | No success result. Neither set of callbacks can establish durability. Reconcile by durable operation identity before retrying a non-idempotent operation. |

Rails `active_record/transaction.rb` transfers callbacks to enclosing
transactions. Compare Grail's [savepoint histories](../record/history_test.go)
and [SQLite commit failures](../record/sqlite/transaction_test.go).
Grail's managed nested PostgreSQL calls create savepoints. SQLite has
explicit Savepoint. In Rails a nested transaction normally joins its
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

[The controller](../examples/store/web/products.go) takes the product ID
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
| [Room edit](../examples/campfire/web/administration.go) | Route chooses the kind. The domain operation locks and checks the actor and room. | One name for shared rooms. Repeated member IDs for closed and direct rooms. On rejection reload authorized choices before marking submitted IDs. |
| [Profile edit](../examples/campfire/web/profile.go) | Session chooses the user. Changing credentials requires a password challenge. | Omitted bio preserves concurrent edits. Empty bio clears it. Empty password leaves credentials alone. |
| [Profile display](../examples/campfire/rooms_test.go) | Viewer membership determines the rooms and whose name to exclude. | RoomList computes direct conversation names for the view. Never persist those labels as a shared room name. |

Upstream `Users::ProfilesController` permits a subset of user fields and
handles the challenge separately. Rails `strong_parameters.rb` filters
before requiring roots in expect. Ecto `Changeset.cast` selects permitted
external keys and converts them against existing data. Grail keeps
permissions operation-specific. See [room submissions](../examples/campfire/room_form_test.go)
and [concurrent profile edits](../examples/campfire/profile_test.go).

### What a shared binder must earn

The [Stockroom trial](../examples/store/inventory/params_test.go) uses
[controller-owned selections](../DECISIONS.md#d12-declare-permitted-fields-in-the-controller).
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
The [compile benchmark](../bin/bench-compile) used Go 1.27.3 on darwin/arm64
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

## Cost of shrinking the surface

Two independent experiments compiled the production Campfire chat package
with Go 1.27.3, GOMAXPROCS=3 and the [compile benchmark](../bin/bench-compile)
procedure. Resolve dependencies first, then time only go tool compile with
three compiler workers. Each pair ran baseline, variant, variant, baseline.
Counts include all go tool nm output lines. Each experiment used a temporary
source file or overlay. Neither variant was installed.

| Experiment | Archive bytes | Symbol lines | Seconds |
|---|---:|---:|---|
| Generated source control | 246,594,278 | 487,219 | 9.947, 10.064 |
| Remove 84 generated methods | 243,521,434 | 480,570 | 9.146, 9.388 |
| Relation control | 246,594,246 | 487,219 | 10.534, 10.516 |
| Move seven methods to functions | 243,459,256 | 481,771 | 10.496, 10.537 |

1. Remove the ops methods Diff, BuildInsert, InsertAll, CreateOrFind, Key,
   UpdateCountersWhere and TouchWhere from the generated chat file.
   This saves 420 of 2,489 lines and 1.25% of the archive. Compiling chat
   alone says nothing about consumers outside that package.
2. In PostgreSQL record, change FirstN, LastN, LastPtr, Nth, NthPtr,
   FindMany and Contains to generic functions taking the relation first.
   Adapt Last and Nth internally. The archive shrinks 1.27%. The timings
   overlap. This leaves the expression method sets untouched.

Two samples per variant cannot establish a reliable speedup. No handwritten
application changes were needed **inside chat**. Neither experiment measured
runtime allocations, statements, linked binaries or migration cost across
other callers. There is no basis here for changing public signatures to
speed up builds. The expression trial below tests a different source of cost.

### Expression methods

At `f4077ac` a separate overlay moved 15 Expr methods to generic functions
with the same receiver as the first parameter. It covered Sub, Mul, Div,
AddExpr, SubExpr, MulExpr, DivExpr, NeExpr, GteExpr, LtExpr, LteExpr,
Like, ILike, Matches and MatchesFold. Column methods stayed in place.

| Campfire chat | Archive bytes | Symbol lines | Seconds |
|---|---:|---:|---|
| Control | 246,319,854 | 486,676 | 9.226, 9.839 |
| Functions | 231,819,454 | 454,274 | 9.391, 9.190 |

The same paired procedure saved 5.9% of archive bytes. Timings overlap.
Handwritten chat and generated source were unchanged. The overlay
measured compilation only. It did not migrate external callers or
measure runtime. Keep the fluent methods for now. Splitting operators by
which ones Campfire happens to use would be hard to teach.

### Direct association writes

[D19](../DECISIONS.md#d19-keep-single-record-writes-on-direct-associations)
makes the immediate direct association result writable and keeps further
queries read-only for single records. Campfire added two handwritten lines,
including one caller that needed the embedded Relation. The runtime and
generator added 141 net lines. Regeneration added 201 lines to Campfire,
45 to Stockroom and 71 to SQLite inventory. Owner checks use the existing
insert, keyed update or unchanged refresh statement, with no owner lookup
round trip. SQLite compares through the parent inside the statement.

On Go 1.27.3 darwin/arm64, [Campfire compilation](../bin/bench-compile)
grew from 245,404,462 to 263,133,632 archive bytes and from 484,772 to
515,305 symbols. Three-run medians were 6.65 and 7.18 seconds, respectively.
The latter ranged from 7.06 to 8.77 seconds after verification finished.
Host load differed between runs, so treat timings as approximate. The
[Stockroom benchmark](../examples/store/inventory/product_test.go)
measured 1,064 bytes and 10 allocations constructing either the underlying
association query or the writable result followed by Query. This measures
construction only.

### Fixed compile workloads

Run `bin/bench-compile` for the Campfire chat package or
`bin/bench-compile scale` for [100 generated tables](../recordgen/testdata/benchschema/main.go).
Each run invokes the Go compiler directly with dependencies already built.
That excludes generation, dependency compilation, vet, linking and test
execution. Use the same toolchain, flags and worker count for both sides.
The default is five runs with six workers. The larger package can require
over 11 GB of compiler memory and a gigabyte of temporary disk space.

The synthetic package uses PostgreSQL types. Each table has a bigint key,
a name, an update timestamp and seven fields whose text and bigint types
encode its index. Odd tables reference their predecessor. This gives 100
distinct layouts and 50 independent parent-child pairs. It controls
the number of associations per table. It cannot predict a particular
application's build time from the number of tables alone.

The generator also emits a main function that filters, orders and limits
each table. Run the executable separately to verify the linked queries.

```sh
go run ./recordgen/testdata/benchschema > /tmp/grail-scale.go
go build -o /tmp/grail-scale /tmp/grail-scale.go
/tmp/grail-scale
```

### Pointer tag baseline

[D25](../DECISIONS.md#d25-use-pointer-row-tags-in-arel) shares query code
across models using pointer tags. Use the pointer rows below for future
[D23](../DECISIONS.md#d23-use-build-costs-to-guide-review) comparisons.
The value rows use the code at `0e2716b`. The fixed workloads above ran
with Go 1.27.3 on Apple M5 Pro, darwin/arm64, six workers and
`GRAIL_BENCH_RUNS=3`. Archive and entry counts use `bin/bench-compile`.
Executable sizes use a separate ordinary unstripped `go build`.

| Workload | Tag | Archive bytes | nm entries | Executable bytes | Compile seconds, median (range) |
| --- | --- | ---: | ---: | ---: | ---: |
| Campfire chat, 14 tables | T | 263,108,014 | 515,078 | 56,231,186 | 9.47 (9.33–9.55) |
| Campfire chat, 14 tables | *T | 190,659,292 | 379,725 | 49,850,930 | 4.69 (4.69–4.83) |
| 100 tables | T | 1,516,946,778 | 3,342,633 | 32,928,690 | 44.89 (40.47–86.26) |
| 100 tables | *T | 1,068,710,612 | 2,265,673 | 30,709,378 | 28.48 (28.39–28.72) |

Across Campfire's Grail dependencies, including chat, summed
`go list -deps -export` sizes fell from 544,076,362 to 401,221,514 bytes.
In those export archives the number of Expr text symbols in chat fell
from 18,700 to 10,340 and Column from 8,024 to 4,488. In the synthetic
package Expr fell from 132,000 to 66,660 and Column from 54,400 to 27,472.
Relation and StoreFor counts stayed flat on both workloads.

A temporary Go overlay changed a production ID literal and ran one
uncached test after each edit. After one warm-up, three edits took
a median 10.88 s (10.62–12.94) and 5.46 s (5.37–5.55) in chat, and
117.11 s (99.68–121.06) and 30.66 s (30.63–30.86) on 100 tables.
The value builds ran first under heavier load. The first scale compile
overlapped other compilation. One-minute load at scale compile start was
7.28 then 3.59, and 3.72 for pointer chat. Treat timings as observations.
Use the [paired experiments](#pointer-row-tag-experiment) for comparison.

The filter selected open rooms or first-table items named open with
ID above the edited literal, ordered by kind or name then ID, limited
to 50. Both queries matched SQL and all arguments across builds.
The synthetic executables also emitted identical SQL and IDs for all
100 tables. The room query used 1,944 bytes and 30 allocations per
build on both sides (three 500 ms samples). No database calls are
involved in these probes.

The migration changed eight handwritten application lines, added eight
net framework and generator lines including formatting, and left generated
line counts flat across the examples and 23,339-line synthetic program.
No new API or database statement is needed. [Explicit arel callers](../AREL.md)
must use the new tag. The [compiler tests](../recordgen/association_test.go)
reject both old tags and wrong models on both engines.

### Splitting the 100-table workload

At `0e8ee7f` both layouts produced identical SQL and IDs.
The benefit was peak compiler memory. Aggregate archive bytes grew 4.9%.
This does not change the D25 baseline.

| Generated packages | Serial compile | Peak RSS of one compile | Total archive bytes | nm entries | Linked bytes |
| --- | ---: | ---: | ---: | ---: | ---: |
| One of 100 tables | 30.16 s | 15,072,329,728 B | 1,136,920,710 | 2,265,683 | 31,249,730 |
| Ten of 10 tables | 27.75 s | 1,616,396,288 B | 1,193,004,352 | 2,416,301 | 29,044,674 |

One paired trial on Go 1.27.3, darwin/arm64, Apple M5 Pro. In the
[generator](../recordgen/testdata/benchschema/main.go) build the full
schema first. Pass contiguous slices to recordgen.Source with package
names group0, group10 and so on. Preserve the original query indices
and emit the query loop as exported Run in each package. Use a separate
main calling Run in order for both variants. This changes package names
and export data relative to bin/bench-compile.

Compile one package at a time with warm imports, GOMAXPROCS=6 and
`go tool compile -pack -c 6`. Sum wall time, archive bytes and nm entries
including main. Take the largest per-command maximum resident set from
`/usr/bin/time -l`. Link using `go tool link` and compare both programs'
100 output lines byte for byte. The fixture checks each first argument.
Generation and linking are outside compile time.

Each partition compiled in 2.74–2.81 s. This excludes downstream
recompilation and linking, so it cannot predict edit-to-test time.
All 50 association pairs stayed together. Parallel compilers can consume
more memory in aggregate. The [connected roster trial](#connected-roster-at-scale)
measures relationships crossing package boundaries.

### Where the archive bytes go

Campfire chat on Go 1.27.3 darwin/arm64, six workers, decimal MB.
The 263,129,212-byte compiler archive contains 15.6 MB of instructions.
To reproduce the breakdown on this toolchain, read the Go object inside
the archive using the block offsets in `cmd/internal/goobj/objfile.go`.
Partition the data block by consecutive data indices and symbol kind
(`cmd/internal/objabi/symkind.go`). Charge relocations separately.

| Archive component | MB |
| --- | ---: |
| String pool, almost entirely symbol names | 63.4 |
| Relocation records | 62.4 |
| Debug data | 40.9 |
| Symbol records | 27.4 |
| Other data | 17.6 |
| Machine code | 15.6 |
| Indices, auxiliary records and hashes | 34.9 |
| Export data, headers and remaining tables | 0.9 |

Of the 62.4 MB of relocations, 44.0 MB belong to debug symbols.
Stripping a linked executable cannot recover time already spent compiling
these records. Archive bytes measure compiler output and cache pressure.
Measure deployment size separately.

To isolate what triggers emission, compile subsets of the same source
under the same package path with the same import configuration. Keep all
14 model declarations including their association fields. For the two
declaration probes, add a table struct and a zero-valued package variable
per model. Omit all initializers and calls. The probes overlap.

| Campfire input | Archive bytes |
| --- | ---: |
| Model structs alone | 69,848 |
| Models plus the 84 typed column fields | 119,798,176 |
| Same fields with pointer row tags | 62,680,110 |
| Models plus embedded record.Relation fields alone | 69,664,280 |
| Complete records.gen.go alone | 255,125,482 |
| All production files | 263,129,212 |
| All production files with compiler -dwarf=false | 190,677,396 |

The generated file alone reaches 97% of the archive size. The column
probe emits 37,663 arel text symbols before application code uses a single
column. The pointer version cuts the count containing `go.shape.` from
18,979 to 2,111 but leaves 18,684 other arel text symbols in both builds.
A shared shape still leaves concrete method wrappers. The next experiment
should isolate which methods on a column pull the whole expression API
into the package. Deleting query calls in the application has little room
to help. Disabling debug information is a diagnostic control only.

### Inlining and compiler directives

At `6d96bba`, removing all 102 arel `//go:noinline` directives grew
Campfire chat from 263 MB to 387 MB. Go can copy a small function that
builds a closure into many generic callers. Adding directives to every
method on Expr, Column, Ordered, Number and Text instead reduced chat
to 257 MB. That saving was too small to justify the extra annotations.

Keep the 60 directives on helpers eligible for inlining. Go 1.27.3
already rejected the other 42 with costs of 90–1,859 against a budget
of 80. Recheck with `go build -gcflags='github.com/mbriggs/grail/arel=-m=2' ./arel` when
changing compiler versions or simplifying a large helper.

| Directives | Chat bytes | Chat symbols | 100-table bytes | 100-table symbols |
| --- | ---: | ---: | ---: | ---: |
| Original 102 | 263,141,308 | 515,319 | 1,516,651,020 | 3,342,130 |
| Retained 60 | 263,150,556 | 515,319 | 1,516,656,486 | 3,342,130 |

Single runs of both [fixed workloads](#fixed-compile-workloads) on
darwin/arm64 with six workers took 6.01 and 45.35 seconds before removal,
6.03 and 45.67 after. These runs cannot establish a speed difference.
Three 250 ms [benchmark](../arel/benchmark_test.go) samples per build
kept the same allocations for composition (22), composition and SQL
generation (34), grouped writes (37) and sum (12).

### Pointer row tag experiment

A temporary overlay changed the row tag on arel inputs from T to *T and
adapted FieldName to preserve typed field matching. Records and query
results remained values. Each pair used a warm-up followed by five runs
per side. Times below are medians. Counts include all go tool nm entries.

| Package | Tag | Archive bytes | Entries | Compile seconds |
| --- | --- | ---: | ---: | ---: |
| Campfire chat | T | 263,129,212 | 515,287 | 6.27 |
| Campfire chat | *T | 190,706,118 | 379,948 | 4.73 |
| 100 tables | T | 1,516,650,926 | 3,342,130 | 48.94 |
| 100 tables | *T | 1,068,407,548 | 2,265,170 | 29.94 |

In chat the expression text symbol count fell from 18,700 to 10,340.
Association (4,320), Relation (3,038) and StoreFor (3,010) stayed flat.
For each edit a fresh literal changed a production room filter. Running a
single test of that filter took 7.62 s (7.48–7.90) with values and 5.91 s
(5.80–6.14) with pointers. Both produced identical SQL and arguments.
Building the ordered, limited query took 1,944 bytes and 30 allocations on
both sides across five 500 ms samples. Times overlapped at 725–732 ns.
This probe excludes database execution. These are exploratory measurements.
See the [adopted baseline](#pointer-tag-baseline) for the shipped representation.

With ordinary go build settings the Campfire executable shrank from
56,267,154 to 49,853,842 bytes. Summing go list export archives under
grail/ across that build gave 543,820,710 and 400,962,290 bytes. The cost
did not simply migrate to another Grail package. The 100-table executable
shrank from 32,928,738 to 30,709,442 bytes. The executables emitted
byte-identical SQL and IDs for all 100 queries and checked the first bind.
This workload does not execute those queries against a database.

### Migrating explicit row tags

A second pointer trial at `a25bd91` checked the source changes required
by the three examples. Three Campfire filters and one Stockroom test
could use the existing record alias unchanged across builds.

```go
func afterMessage(at time.Time, id int64) record.Predicate[Message] {
    return Messages.CreatedAt.Gt(at).Or(
        Messages.CreatedAt.Eq(at).And(Messages.ID.Gt(id)),
    )
}
```

Eight handwritten production lines still needed pointer tags, seven in
Campfire and one in Stockroom. These used `Bind`, `Insert`, `Exists`,
`ClockTimestamp` and `Ref`. For example, Stockroom's count used
`arel.Ref[*inventory.Product]("s", inventory.Subscribers.ID).Count()`.
SQLite inventory needed changes only in tests and generated code.
Application line counts stayed flat. No extra query or conversion runs
when an alias replaces an identical type.

The initial run exposed two more breaks in generated-model fixtures.
`arel.Scalar[Subscription]` could no longer select from a generated
table and `arel.Scalar[Visit]` returned a predicate incompatible with
the SQLite relation. Both compiled and ran with pointer tags. Standalone
arel queries can still use value tags, but fixtures shared with record
must agree on the tag, including helpers taking `arel.Select`.

The temporary Go overlay adapted source and generator output. Tests
reading fixtures or generated files with `os.ReadFile` needed explicit
paths to the trial files because Go overlays only affect build inputs.
The SQLite CLI drift check also read the trial output. The run covered
arel, model, params, web, record and its subpackages, recordgen and all
three examples on PostgreSQL and SQLite. It passed 473 top-level tests,
including the negative compiler suites and regeneration checks.
A second run with Rails and Chrome passed all 48 previously skipped
tests and repeated two local comparisons. Both trial runs used ordinary
Go builds. Stockroom and Campfire also passed under the race detector
with the original value tags and the four alias changes.
This was a compatibility experiment. The archive and timing measurements
above remain from the earlier fixed workload.

### Linked size and function names

At `c2003d3`, Go 1.27.3 darwin/arm64 with `-trimpath` produced a
56,267,970-byte Campfire executable. Adding `-ldflags="-s -w"` reduced
it to 38,178,370 bytes. Both builds reused the same 263,128,640-byte
chat archive. [go-size-analyzer](https://github.com/Zxilly/go-size-analyzer)
v1.15.0 reads the executable and rejects the archive. Use
`gsa campfire -f json -o sizes.json` for binary sections and
`bin/bench-compile` for compiler costs. Package estimates can overlap.

In both builds the Go runtime's `__gopclntab` occupied 16,842,397 bytes,
larger than the 14,715,012 bytes of machine code in `__text`. The runtime
still needs names for stack traces. To isolate them, read the section
between `funcnameOffset` and `cuOffset` using this toolchain's
`runtime.pcHeader` layout. Of 8,078,016 bytes, names starting with
`grail/arel.` accounted for 4,202,607 bytes including NUL terminators.

Repeating that breakdown on the original unstripped pair above gives
these byte counts. Indented detail is included in its parent.

| Section | Value tag | Pointer tag |
| --- | ---: | ---: |
| Machine code | 14,713,140 | 13,856,852 |
| Runtime PC and line tables | 16,841,134 | 13,824,001 |
| ↳ Function name table | 8,077,720 | 5,571,224 |
| ↳ Of which arel names | 4,202,568 | 1,733,906 |

Shorter or fewer arel names account for 2.47 MB of the 6.41 MB linked
reduction. This measures what survives linking. The compiler also emits
methods that the linker can discard.

### What a field signature pulls in

In the same 84-field declaration probe, replacing Number, Text, Ordered
and TSVector with plain Column of the corresponding row and value type
left 73.2 MB. To separate signatures from implementation, declare each
field as a local named string type parameterized by row and value. Give
it just one method with a panic body, then compile without calling it.
Each line starts over with the same models and fields.

| Method on field[T, V] | Archive bytes |
| --- | ---: |
| None | 146,376 |
| Set(V) arel.Assignment[T] | 1,268,234 |
| Eq(V) arel.Predicate[T] | 2,210,514 |
| SelectFrom(arel.Source[T]) arel.Projection[V] | 24,256,670 |
| Expr() arel.Expr[T, V] | 55,264,082 |

A return type alone can bring in a large method set. Source also exposes
Select through Query. These numbers overlap and say nothing about the cost
of an actual SQL operation. Moving Expr to a function while leaving another
method returning the same Expr can still incur the cost. A useful trial
must account for all such paths, including assignments and aggregates.

### Shared execution trial

At `4da2045`, replacing store bodies and the internal batch and association
functions with panics while keeping their signatures took Campfire chat
from 190.7 to 163.6 MB. This diagnostic breaks execution and changes
inlining and reachability. It shows how much survives even an extreme
edit. Three overlays tested where sharing helps.

- **Plan** extracted table metadata into a non-generic write policy.
  Private functions shared pointer tags for keys, assignments, timestamps
  and conflicts. The existing typed stores still scanned and tracked rows.
- **Shared** added pointer-tagged batch traversal, a non-generic owner key
  loop and association matching independent of the owner type. It added
  eight net framework lines across nine files. Neither version changed
  application code, generated lines or public concepts.
- **Scan** independently generated pgx positional readers for PostgreSQL
  stores, `All` and finders. This added two construction paths, 28 framework
  and generator lines, and 85, 13 and 601 generated lines in Campfire,
  Stockroom and the scale fixture. Indexed preloads kept name matching.

| Workload | Variant | Archive MB | nm entries | Linked MB | Compiler peak GB | Compile s |
| --- | --- | ---: | ---: | ---: | ---: | ---: |
| Chat | Control | 190.69 | 379,767 | 50.51 | 2.57 | 4.73 |
| Chat | Plan | 185.89 | 374,689 | 49.82 | 2.43 | 5.30 |
| Chat | Shared | 184.06 | 372,382 | 49.69 | 2.48 | 5.45 |
| Chat | Scan | 191.30 | 379,967 | 50.88 | 2.50 | 4.83 |
| 100 tables | Control | 1,110.48 | 2,265,673 | 30.71 | 14.32 | 32.07 |
| 100 tables | Plan | 1,073.99 | 2,228,952 | 30.73 | 14.20 | 34.62 |
| 100 tables | Shared | 1,069.38 | 2,223,699 | 30.76 | 13.72 | 30.39 |
| 100 tables | Scan | 1,112.88 | 2,266,901 | 30.99 | 14.45 | 32.29 |

Go 1.27.3 on darwin/arm64, six workers, one fresh compile per variant
with warm imports. Peak RSS comes from `/usr/bin/time -l`. Chat links
the full Campfire app. The 100-table fixture compiled as `-p main` for
direct linking, so compare within this table. All four executables
emitted identical SQL and IDs for every table. Other builds ran during
measurement. Use sizes for screening and treat timing as exploratory.

After one warm-up, changing an ID literal and running one uncached test
took 5.46 s in chat and 31.73 s on 100 tables. Shared took 5.49 s and
30.46 s respectively. SQL and all three arguments matched. One edit
per workload cannot establish a speedup.

The [revision tests](../record/revision_test.go) exercise hand-written
stores as well. `NewStoreFor` accepts a custom decoder in
[lookup tests](../record/lookup_test.go) and [SQLite](../record/sqlite/relation.go)
supplies its own single and bulk readers. Replacing the exported store
with an untyped descriptor would affect these callers. Shared passed the
query and through negative compiler checks and the reordered read below.

[Stockroom](../examples/store/finder_test.go) reads a Product with
`lock_version` first and `id` last, then edits and saves it. Rails
`ActiveRecord::Result#map_rows` derives a layout from result column names.
Grail's shipped pgx reader also honors names. Scan silently read key 0
and version 1 in place of key 1 and version 0. Clearing the positional
reader when `ProjectRecord` replaces the projection passed the regression.

Across three 250 ms runs of [full reads](../examples/campfire/chat/reads_test.go),
Scan reduced tracked timeline allocations from 1,063 to 1,023 and
median bytes from 89,516 to 84,397 per page. Plan retained 1,063.
Stockroom plain and preloaded finds still issued one and two statements.
Scan saved one allocation on each. SQLite kept the same generated reader.
[Key grouping](../record/internal/assoc/keys_test.go) in Shared and the
control used 16 allocations for 64 unique keys and 25 for 1,024 unique
keys with either one or two columns.

Keep the shipped readers and planning code. Shared saved under 4% on
both archives and complicated the cursor and conflict signatures. Scan
grew both archives and needs projection invalidation. Revisit positional
scanning if application profiling justifies it. Use Shared as the comparison
when combining smaller column and query method sets.

### Smaller column method sets

The [field probe](#what-a-field-signature-pulls-in) measured the first
reference to a type. A real application already reaches many of those
types through other signatures. Three overlays at `46cce5c` used the
[shared execution control](#shared-execution-trial) and the same compile
and link procedure. The intervening commit changed only tests and docs.

1. **Scalar** gave `Value[T,V]` a private representation without expression
   methods. Projection, arithmetic, aggregate and window operations on
   ordinary columns moved to typed functions. Numeric columns retained
   distinct sum and average result types. Expressions kept their methods.
2. **Isolated** also removed trips through `Expr` inside membership,
   assignment and projection. SQLite date literals kept their encoder.
3. **Flat** then replaced the embedding chains for `Number` and `Text`
   with named strings and direct methods. It retained the numeric type
   parameters and left specialized fields such as SQLite text alone.

| Workload | Variant | Archive MB | nm entries | Linked MB | Compiler peak GB | Compile s |
| --- | --- | ---: | ---: | ---: | ---: | ---: |
| Chat | Scalar | 181.05 | 354,702 | 48.71 | 2.42 | 4.28 |
| Chat | Isolated | 175.67 | 340,013 | 48.04 | 2.40 | 4.31 |
| Chat | Flat | 170.81 | 325,232 | 47.57 | 2.18 | 4.07 |
| 100 tables | Scalar | 1,045.63 | 2,085,544 | 30.57 | 13.61 | 26.27 |
| 100 tables | Isolated | 1,011.62 | 1,984,971 | 30.29 | 13.07 | 24.95 |
| 100 tables | Flat | 977.02 | 1,873,066 | 30.14 | 12.12 | 30.96 |

Chat's defined text symbols for value and pointer methods on `arel.Expr`
fell from 10,340 to 9,120, then 7,280 in both remaining variants.
`arel.Select` stayed at 2,041 throughout. Removing `SelectFrom` from
columns alone cannot eliminate the queries that relations already use.
Single compile times include concurrent work.

All three overlays changed 24 production calls across 12 Campfire files
(+17 lines including imports), with no generated changes. For example,
`Users.Name.Lower().Asc()` became `arel.Lower(Users.Name).Asc()` and
`Rooms.ID.SelectFrom(rooms)` became `arel.SelectFrom(Rooms.ID, rooms)`.
Comparisons, ordering and ordinary assignments stayed fluent. The framework
grew by 12, 19 and 233 lines respectively. The 100-table programs emitted
identical SQL and IDs. Across three 250 ms [builder runs](../arel/benchmark_test.go),
Flat saved one allocation and 16 bytes for composition and for composition
with SQL rendering. Grouped writes stayed at 37 allocations and 2,632 bytes.
Flat passed the adapted [negative query checks](../recordgen/source_test.go)
and shuffled race tests for Arel, both record engines and all three apps.

Keep the public API for now. Flat saved 10.4% on chat and 12.0% at scale,
with most of that saving already present in Isolated. Carry Isolated into
the combined trial to see how much survives changes to relations.

### Query execution trial

Active Record puts `update_all` on the relation. Ecto's `Repo.update_all`
accepts a queryable and resolves the repository at execution. We varied
where callers find the operation and kept Grail's explicit database
argument and existing scoped write checks in every variant.

At `d39854f`, four PostgreSQL overlays used the [same control and compiler
settings](#shared-execution-trial). All preserved checked `q.SQL()`, typed
value rows and the generated sources. Go type information selected calls
by their original receiver, including methods promoted onto tables and
child collections. SQLite retained its native relation.

- **Small** kept fluent filtering, ordering, paging, preloading and the
  common reads. Less common operations became functions. Campfire wrote
  `record.UpdateAll(recipients, ctx, tx, fields...)`. Stockroom batched
  with `record.FindInBatches(subscribers, ctx, work, opts, visit)`.
- **Split** kept query composition on a pointer-tagged query and moved
  execution to typed functions. The Stockroom finder became
  `record.FirstPtr(record.WithPreloads(q, p.Subscribers), ctx, db)`.
  The query carried typed batch and preload metadata. A private method
  recovered the relation from embedded tables without type assertions.
- **Indirect** also passed preload metadata by pointer, copying on change.
- **Combined** used Small, [Isolated columns](#smaller-column-method-sets)
  and Shared execution together.

| Workload | Variant | Archive MB | nm entries | Linked MB | Compiler peak GB | Compile s |
| --- | --- | ---: | ---: | ---: | ---: | ---: |
| Chat | Small | 169.85 | 343,973 | 48.71 | 2.30 | 4.21 |
| Chat | Split | 182.89 | 355,564 | 50.12 | 2.33 | 5.68 |
| Chat | Indirect | 177.02 | 347,568 | 49.84 | 2.23 | 5.25 |
| Chat | Combined | 148.18 | 296,801 | 45.29 | 1.94 | 3.95 |
| 100 tables | Small | 966.83 | 2,034,365 | 29.84 | 12.03 | 28.75 |
| 100 tables | Split | 1,026.87 | 2,106,369 | 29.51 | 13.18 | 29.84 |
| 100 tables | Indirect | 986.98 | 2,047,273 | 29.07 | 11.81 | 38.24 |
| 100 tables | Combined | 826.64 | 1,711,489 | 29.46 | 11.12 | 23.85 |

| Variant | Framework lines added | Production calls changed | App files | App lines added | Exported methods on Products / after Where |
| --- | ---: | ---: | ---: | ---: | ---: |
| Control | 0 | 0 | 0 | 0 | 72 / 51 |
| Small | 77 | 42 | 21 | 4 | 35 / 14 |
| Split | 52 | 70 | 30 | 10 | 45 / 24 |
| Indirect | 63 | 70 | 30 | 10 | 45 / 24 |
| Combined | 104 | 66 | 24 | 21 | 35 / 14 |

`go/types` found `Preload`, `First` and `All` on both Small receivers.
Split and Indirect required discovering all three through the package.
The [negative query suite](../recordgen/source_test.go) produced the same
42 diagnostic lines with the same eight unavailable operations after
migrating calls. All scale binaries emitted identical SQL and IDs.
Shuffled race tests passed on Arel, both record engines and all three
apps. The first Combined and Indirect runs missed relation calls in
Arel tests. We migrated those tests and reran Arel and SQLite separately.

After warming each package, editing a cursor ID and running a single
uncached test took 7.06 s on chat and 32.28 s at scale. Combined took
5.03 s and 24.63 s respectively. Both SQL and all three arguments
matched. Only the control and Combined ran this edit test. Single timings
with concurrent work give a direction, not a reliable speedup estimate.

Across three 250 ms runs, [plain and preloaded finds](../examples/store/finder_test.go)
kept one and two statements and 34 and 87 allocations respectively.
[Tracked timelines](../examples/campfire/chat/reads_test.go) kept 1,063
allocations per 50 rows. Indirect added one allocation and 48 bytes to
each [subscriber scope](../examples/store/inventory/product_test.go).

Combined cut archive bytes by 22% on chat and 26% at scale. The latter
still needed 11 GB to compile. Keep the fluent API while testing package
boundaries and concrete generated columns. Moving locking, batching and
writes out of method completion would affect real workflows and still
leave most of the build cost.

### Package boundary trial

At `4d922af` two experiments separated the effects of **partitioning a
schema** and **moving all generated code below a domain package**.
Use Go 1.27.3 on darwin/arm64, `GOMAXPROCS=6` and `go build -p 6 -x`.
Start with warm dependencies and fresh application packages. Include the
link in wall time. Every 100 ms sample the sum of RSS in the build's
process group. This can miss short peaks and count shared pages twice.
Each cell is one run with other work on the machine.

| Layout | First build | Peak GB | Domain edit | Column edit | Key edit | Archives MB | nm entries | Linked MB |
| --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| 100 tables together | 30.70 s | 14.84 | 30.46 s | 31.06 s | 31.59 s | 1,095.71 | 2,265,701 | 28.33 |
| 10 groups of 10 | 10.93 s | 9.31 | 4.43 s | 4.44 s | 3.91 s | 1,151.06 | 2,416,346 | 26.17 |
| Campfire together | 10.59 s | 2.72 | 10.50 s | 11.51 s | Rejected | 381.35 | 774,130 | 50.51 |
| Campfire with chat/tables | 16.09 s | 2.49 | 9.44 s | 14.90 s | Rejected | 529.22 | 1,053,553 | 51.10 |

Archive totals cover the workload packages and main, including web for
Campfire. The [scale generator](../recordgen/testdata/benchschema/main.go)
used the [same groups](#splitting-the-100-table-workload) as the serial
trial. Regenerate each layout from the same inputs. Change a display
method on the first row, add an integer rating, then narrow the first
primary key and its referencing column to int4. Each variation starts
from the original schema. All 100 SQL strings and IDs matched between
layouts at each step. Every association stayed within a group. The
compiler ran only for group zero and main on each split edit.

For Campfire, inspect a migrated PostgreSQL database and regenerate both
configured through paths with package names `chat` and `tables`. The first
matched the checked-in source byte for byte. Swap the order of the two
checks in `User.Administrator`, then separately add an integer rating to
rooms or narrow users.id to integer. Both layouts rejected the latter
at the comparison with the bigint room creator key.

Go rejected methods on aliases of imported rows. The split used 14 type
aliases and 14 table variables in 30 lines. Generated volume stayed at
2,975 lines. Changing 41 methods and 79 calls across 28 Go files added
one net line before template integration. For example,
`u.AccessibleRooms()` became `UserAccessibleRooms(u)`. A domain edit reused
the tables archive but still compiled chat, web and main. Both layouts
used 1,063 allocations per [tracked timeline](../examples/campfire/chat/reads_test.go)
in three 250 ms runs.

The build measurements preceded a runtime failure in
[room notification settings](../examples/campfire/web/templates/involvement.html.grail).
The template still invoked `.Room.Involvements`. The split required a
helper there and in the legacy editor comparison. Private revision tests
needed accessors in the generated package for the trial. The adapted
Campfire suite passed under the race detector with browsers enabled,
including [timeline statement counts](../examples/campfire/timeline_queries_test.go).

Prefer colocating behavior with rows. Split independent groups at
existing application boundaries. A two-package probe with a room holding
memberships and a membership pointing back to a room failed with an
import cycle. Grail [keeps the scalar key](../cmd/grail/sqlite_test.go)
and generates associations only within a package. A through path crossing
that boundary fails generation. Independent groups are a poor predictor
of the savings for a connected schema.

### Connected package comparison

Splitting a three-table roster reduced the time from a regenerated user
column to a passing test on both engines. It also moved part of the
tenant isolation rule into the application. Prefer a local association
when callers need the same traversal often.

[The CLI test](../cmd/grail/connected_test.go) creates two tenants that reuse
room and user IDs. Rooms reference their hosts and users reference their
home rooms. Memberships have composite foreign keys to both. A second room
and nonmembers distinguish the wrong joins. Rails exercises explicit keys
in `belongs_to_associations_test.rb` and composite sources in
`has_many_through_disable_joins_associations_test.rb`. The independent
oracle here is the roster of names and the address of each inverse owner.

In [one package](../cmd/grail/testdata/connected/roster.tmpl), the generator
knows both foreign keys.

```go
members := rooms.Rooms.UsersThroughMemberships.For(*room)
```

In two packages the application joins through a typed subquery.

```go
u := people.Users
links := rooms.Rooms.Memberships.For(*room)
members := u.Where(u.TenantID.Eq(room.TenantID),
    u.ID.InQuery(rooms.Memberships.UserID.SelectFrom(links)))
```

The owner scope constrains the link tenant and room. The outer tenant
predicate prevents returning another tenant's user with the same ID.
The primary key makes each membership unique. An IN subquery would lose
multiplicity for a model allowing repeated memberships. Both versions
reject a User as the owner of Rooms.Memberships at compile time. Neither
can detect an omitted outer predicate in application code.

The two extra application statements and one import add no framework code
or public concepts. Loading two rooms and their memberships with inverse
identity takes two SQL statements. Looking up each roster separately adds
two more in either layout. The timings below cover this original single-owner
comparison. Runtime allocations were unmeasured.

| Engine and layout | Edit to test, median s (range) | Sampled peak RSS, median MB (range) | Initial generated lines | Initial archives MB |
| --- | ---: | ---: | ---: | ---: |
| PostgreSQL together | 2.100 (2.068–2.187) | 634 (612–639) | 628 | 44.14 |
| PostgreSQL split | 1.308 (1.292–1.441) | 403 (380–410) | 565 | 38.66 |
| SQLite together | 2.083 (2.060–2.462) | 614 (591–626) | 637 | 42.58 |
| SQLite split | 1.288 (1.269–1.299) | 385 (372–391) | 574 | 37.14 |

Go 1.27.3 darwin/arm64, GOMAXPROCS=6, 18 cores, initial load 2.15.
A timing overlay warmed each generated application, then added nullable
text columns nickname0 through nickname4 cumulatively. Regenerate both
layouts after each edit and alternate which runs first. Time
`go test -trimpath -count=1 -v .` through a passing TestRoster, including
linking and database reads. Exclude DDL, generation, race instrumentation
and archive inspection. Each timed run sampled the compiler and linker.
Summing process group RSS about every 50 ms can miss peaks and double
count shared pages. Timings include polling delay. Archive sizes sum
generated packages from `go list -trimpath -export`. The rooms archive
was reused across all five split edits. The combined package recompiled
all three tables each time. The split also generates fewer associations,
so this comparison cannot isolate the benefit of reuse alone.

### Batched rosters

The same external test now loads five rooms, including one empty room.
Two users each appear in two rooms. In both layouts three statements
read rooms, memberships and users. Each membership points back to the
exact owner in the result slice. The expected names and order come from
the fixture, independently of either lookup.

Within one package the extra traversal is one preload.

```go
q = q.Preload(r.UsersThroughMemberships.Order(rooms.Users.ID.Asc()))
```

Across packages the right lookup depends on what a missing target means.
The original scale trial used `people.Users.FindMany` for five composite
keys. It returns three distinct users or fails the whole page if any key
is missing. Use this when the operation requires every user.

For a display list, group membership IDs by tenant and fetch the users
still visible to the query. Start with an empty set so zero memberships
cannot turn into an unrestricted lookup.

```go
match := u.ID.In()
for tenant, ids := range byTenant {
    match = match.Or(u.TenantID.Eq(tenant).And(u.ID.In(ids...)))
}
found, err := u.Where(match).All(ctx, db)
```

Two independent IN lists would also read Dan, who shares Ada's local ID
but has no memberships. Index the results by both integer components,
walk memberships in order and skip missing entries. The
[deletion test](../COVERAGE.md#rosters-during-deletion) compares this
with a generated through preload and live Rails. Both read paths can
retain older membership rows. Use a consistent snapshot if the page
must describe one point in time. This small integer example assumes
Go equality matches database equality and fits one statement.

### Collated keys across packages

A map indexed by Go strings loses the connection between a subscription
for `news` and a channel stored as `News`. Let the database match them.
The [subscription example](../cmd/grail/testdata/connected/roster.tmpl)
keeps subscriptions in `people` and channels in `rooms`.

```go
s, c := people.Subscriptions, rooms.Channels
tenant := arel.Ref[*people.Subscription]("c", c.TenantID)
code := arel.Ref[*people.Subscription]("c", c.Code)
join := arel.JoinOn(c.Where(c.Visible.Eq(1)).As("c"),
    tenant.EqExpr(s.TenantID.Expr()), code.EqExpr(s.Code.Expr())).Left()
q := s.Join(join).Order(s.ID.Asc())
```

Project the subscription ID, submitted code and nullable channel code
with `arel.SelectInto` and `arel.IntoNull`. Filtering the right side
before the left join keeps subscriptions to hidden channels in the
result. Put the channel code on the left of the equality so SQLite
uses its NOCASE collation when the subscription column uses BINARY.
PostgreSQL uses citext for both columns in this example.

The [comparison](../COVERAGE.md#collated-channel-keys) reads one
projection in one query. Within a package a generated preload reads
full records in two queries. The projection suits a list view. Keep
the full records if the next step needs tracked edits.

### Connected roster at scale

The original trial predates the channel tables. We added 97 empty
tables to the [roster](#batched-rosters) in a temporary
overlay of TestConnectedPackages. Only the three roster tables contain
rows. All 100 tables compile and link. This exercises schema size and
a narrow edit, leaving write throughput and runtime allocations unmeasured.

Divide tables into ten groups of ten. Put rooms and memberships in the
first group and users in the second. Each extra table has a key, name,
timestamp, seven text or integer columns selected by the bits of its
index, and a parent. Twelve of the 101 foreign keys cross a boundary.
Three connect the roster and nine connect groups of supplemental tables.

* **Full** generates one package including all foreign keys and the
  through association. The application preloads the roster.
* **Matched** keeps one package but hides the twelve edges from the
  generator and omits the through declaration. All constraints remain
  in the database. The application uses the same explicit batch lookup
  as the split layout with one package qualifier changed. This control
  isolates the cost of leaving out associations.
* **Split** uses ordinary record targets in `grail.json`. Each package
  generates its local associations. The application imports all ten,
  including eight for initialization alone.

| Engine and layout | User edit to passing test, median s (range) | Sampled peak RSS, median GB (range) | Initial generated lines | Initial archives MB |
| --- | ---: | ---: | ---: | ---: |
| PostgreSQL full | 38.70 (37.71–40.84) | 15.78 (15.36–16.68) | 24,600 | 1,219 |
| PostgreSQL matched | 37.20 (36.72–37.80) | 15.63 (15.33–15.73) | 24,363 | 1,183 |
| PostgreSQL split | 6.38 (6.34–6.83) | 1.74 (1.71–1.76) | 24,617 | 1,231 |
| SQLite full | 40.24 (39.24–41.36) | 15.89 (15.56–16.06) | 24,803 | 1,181 |
| SQLite matched | 38.92 (37.76–39.74) | 15.16 (15.03–16.03) | 24,566 | 1,146 |
| SQLite split | 6.53 (6.41–6.70) | 1.72 (1.71–1.82) | 24,820 | 1,190 |

Go 1.27.3 darwin/arm64, 18 cores, GOMAXPROCS=6, initial load 3.17.
Warm each layout once. Add nullable text columns label0 through label4
to users cumulatively, regenerating after each edit and rotating which
layout runs first. Time `go test -trimpath -count=1 -v .` through a
passing roster test, including compilation, linking and database reads.
Exclude schema changes, generation, race instrumentation and archive
inspection. Sample process group RSS every 90 ms plus polling overhead.
This can miss peaks and double count shared pages. Sum generated package
archives from `go list -trimpath -export`. MB and GB are decimal.

Only the people archive changed in each split edit. Nine archives were
reused. The matched and full timing ranges overlap on each engine.
Dropping associations alone cannot explain the sixfold difference. The
split still produced slightly larger total archives than full generation.
On the initial build the split sampled 10.78 GB on PostgreSQL and 10.11 GB
on SQLite (one observation each). Provision for a fresh build even when
edits are cheap. Keep frequently traversed associations together and
split where most edits can reuse the other packages.

### Parallel application builds

Go 1.27.3 darwin/arm64 on 18 cores, GOMAXPROCS=6, `go build -trimpath`
through link. Campfire uses its real chat package. The PostgreSQL roster
has three tables plus 37 or 97 empty tables and one view. Each extra
table has a primary key, name, timestamp, seven integer or text fields
selected by index bits and a parent FK. Put users in slot ten, after
rooms, memberships and eight extras. Connect each chain to rooms or
users. In the split layouts each package owns ten tables. The first
also owns the view. Import every package. The same main queries memberships
and batches users in two statements, then reads the view in one. All
builds returned the same three ordered rows. SQL and EXPLAIN JSON matched
between variants per layout. The tiny result leaves
database throughput unmeasured.

The smaller variant moves eight Number arithmetic methods to typed
functions and routes the two column window shortcuts through Expr.
For example `score.Add(1)` becomes `arel.Add(score, 1)`. Generated
files, application lines and database statements stayed the same.
The overlay removes six framework lines and rewrites the arithmetic
calls in tests. Arel and recordgen tests passed including negative builds.
Compose, compose and build, and grouped writes stayed at 22/648, 34/1552
and 37/2664 allocations/bytes in BenchmarkQuery. Failure allocations
were unmeasured.

Cold invalidates each measured domain package once with dependencies
available. Then warm once and alternate the order of five pairs. Change
one private function in chat or the package owning users. Sample the
build process group every 80 ms plus ps overhead. RSS can miss brief peaks
and count shared pages twice. Each pair of GB figures gives peak single
compiler and peak summed process group RSS. MB and GB are decimal.
Archives sum domain packages. Linked size includes the application.
The host was shared, with initial one-minute load 43.14. Use ranges for
variation and treat single cold observations as descriptive.

| Layout | Methods | Cold s | Cold GB | Edit median s (range) | Edit GB | Edit whole GB range | Archives MB | Linked MB |
| --- | --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| 40 one | Current | 22.29 | 6.35 / 6.36 | 18.89 (17.43–19.61) | 6.81 / 6.83 | 6.65–6.86 | 514.2 | 27.2 |
| 40 one | Smaller | 22.49 | 6.05 / 6.07 | 19.60 (16.84–20.42) | 6.71 / 6.73 | 6.44–7.12 | 509.3 | 27.1 |
| 40 split | Current | 7.46 | 1.79 / 7.15 | 4.91 (4.90–4.98) | 1.76 / 1.80 | 1.78–1.83 | 517.7 | 25.9 |
| 40 split | Smaller | 7.38 | 1.79 / 7.02 | 4.88 (4.80–4.90) | 1.73 / 1.77 | 1.75–1.85 | 512.4 | 25.8 |
| chat | Current | 12.06 | 2.70 / 2.75 | 12.02 (11.80–12.11) | 2.72 / 2.76 | 2.71–2.86 | 212.6 | 55.1 |
| chat | Smaller | 11.82 | 2.67 / 2.72 | 11.98 (11.85–12.03) | 2.70 / 2.75 | 2.72–2.83 | 210.7 | 54.7 |
| 100 split | Current | 15.78 | 1.83 / 10.52 | 5.15 (5.13–5.22) | 1.77 / 1.81 | 1.80–1.83 | 1288.1 | 42.7 |
| 100 split | Smaller | 16.62 | 1.87 / 10.48 | 5.08 (5.06–5.18) | 1.73 / 1.77 | 1.72–1.83 | 1274.7 | 42.6 |
| 100 one | Current | 80.57 | 11.89 / 11.90 | 59.69 (55.97–90.32) | 12.26 / 12.28 | 11.30–13.41 | 1266.5 | 47.2 |
| 100 one | Smaller | 63.79 | 11.92 / 11.94 | 65.14 (57.38–78.17) | 12.59 / 12.61 | 11.64–13.44 | 1254.3 | 47.1 |

Keep the methods. On 40 tables, median warm time rose 3.8% and summed
RSS fell 1.5%, inside the ranges. The trial required a gain of 10%
outside variation and no regression over 5% on any layout. The single
100-table median time also rose 9.1%. These cutoffs apply only to this
trial. Timing pairs alternate within layouts. Host load changed between
layouts, so use the [earlier domain tests](#connected-roster-at-scale)
as a separate check. Splitting reuses unchanged archives on edits. The
parallel cold peak remains substantial. A cohesive large domain remains
expensive even with the smaller API.

#### Application and tool dependencies

For the same checkout and toolchain, build the first onboarding shops
and CLI separately. Count packages with `go list -deps`. Use
`go tool nm -size` on each executable and sum symbol sizes whose names
contain the pgx/v5 path. This is a reachability indicator. Shared code,
metadata and linker effects prevent attributing exact savings by symbol.

| Target | Packages | pgx | modernc.org/sqlite | Linked MB | pgx symbols MB |
| --- | ---: | ---: | ---: | ---: | ---: |
| CLI | 347 | 12 | 3 | 26.52 | 1.34 |
| PostgreSQL web | 292 | 12 | 0 | 25.03 | 1.56 |
| PostgreSQL worker | 266 | 12 | 0 | 22.91 | 1.56 |
| SQLite web | 331 | 12 | 3 | 30.56 | 1.33 |
| SQLite worker | 305 | 12 | 3 | 28.48 | 1.33 |

A diagnostic overlay hardwired Runner.Check to sqliteStatus. The SQLite
web and worker executables fell to 25.64 and 22.62 MB with 0.11 MB of
pgx symbols each. The overlay breaks PostgreSQL and leaves the compile
graph intact. It isolates the startup branch for a future experiment.

### Build and application check before controller work

At `650b7fa` the fixed [pointer tag workloads](#pointer-tag-baseline)
still compile large archives. Retain typed queries and keep checking
both workloads before expanding the generated surface. A connected
schema with localized edits can benefit from the package split above.
It does little to reduce total bytes.

| Package | Median compile s (range) | Archive bytes | nm entries |
| --- | ---: | ---: | ---: |
| Campfire chat | 4.841 (4.771–4.951) | 192,822,466 | 384,314 |
| 100 tables | 30.408 (30.090–31.241) | 1,079,919,104 | 2,288,849 |

Run `bin/bench-compile chat` then `bin/bench-compile scale` with five
runs each on Go 1.27.3 darwin/arm64, six workers, 18 cores. Initial
loads were 3.41 and 4.88. The compiler reads warm dependencies and
rebuilds the target each time without linking. Both archives grew about
1% since the pointer baseline. The scale median rose about 7%. The
runs span revisions and host loads. They cannot attribute the time
difference to one change.

Measure application work separately. With a private PostgreSQL instance,
run `go test -p=1 -run '^$' -bench '^BenchmarkProduct(Index|Edit|Save)$' -benchmem -benchtime=300ms -count=5 ./examples/store ./examples/sqlite`.
Medians below include Go allocations and exclude database server memory.

| Operation | Median µs (range) | Bytes/op | Allocs/op |
| --- | ---: | ---: | ---: |
| Stockroom index, no subscribers | 351 (348–353) | 231,433 | 6,023 |
| Stockroom index, 10,000 subscribers | 1,371 (1,369–1,433) | 292,194 | 6,724 |
| Stockroom committed edit | 69.1 (67.1–75.6) | 8,418 | 117 |
| SQLite assignment | 13.29 (13.20–13.83) | 6,136 | 107 |
| SQLite tracked save | 13.48 (13.28–13.52) | 6,184 | 108 |

The [index](../examples/store/index_test.go) renders 100 products from
one projected query in either case. The [edit](../examples/store/product_input_test.go)
alternates positive counts to avoid restock jobs. Each transaction
locks the row, checks its version, saves the change and commits. The
benchmark checks the stored version against the iteration count.
[SQLite](../examples/sqlite/products_test.go) executes one UPDATE RETURNING
per iteration inside an open transaction. Its timing ranges overlap.
These different transaction and rendering boundaries preclude comparing
the engines or inferring the isolated cost of a revision from Stockroom.
Only a benchmark was added. Application, generated and framework production
lines and public concepts stayed unchanged.

### Concrete columns and checked SQL

At `a3d9530` we tested two ways to reduce the amount of generic code
that an application compiles. Both were temporary overlays. The
[shared execution trial](#shared-execution-trial) gives the control and
compiler settings. The intervening changes affected tests and docs.

**Concrete columns.** Generate one named struct per distinct column
kind and value signature on each row. Generate its methods directly.
For example, the same concrete type served both Name and JoinCode on
Account. Each method forwarded to a typed package function over a thin
generic field carrying the name, row and value types. This removed the
Number, Ordered and Text embedding chains. Expressions and relations
remained typed, and specialized columns such as tsvector kept their
existing implementations.

The trial added 318 framework and generator lines, including the
forwarding targets. Counter helpers accepted a typed numeric interface.
Production callers kept their syntax. A test that assigns an arbitrary
text column to a copied table had to change the underlying field instead.

| Generated Go lines | Shipped | Concrete |
| --- | ---: | ---: |
| Stockroom | 426 | 1,426 |
| Campfire | 2,975 | 8,500 |
| SQLite inventory | 851 | 3,165 |
| 100 tables including query harness | 23,339 | 66,039 |

| Workload | Archive MB | nm entries | Linked MB | Compiler peak GB | Compile s | Edit to test s |
| --- | ---: | ---: | ---: | ---: | ---: | ---: |
| Chat, shipped | 190.69 | 379,767 | 50.51 | 2.57 | 4.73 | 6.41 |
| Chat, concrete | 184.45 | 364,455 | 48.82 | 2.48 | 5.17 | 5.40 |
| 100 tables, shipped | 1,110.48 | 2,265,673 | 30.71 | 14.32 | 32.07 | 38.96 |
| 100 tables, concrete | 1,069.40 | 2,153,766 | 29.58 | 13.39 | 33.74 | 32.59 |

One warm-up preceded each cursor edit. The SQL and three arguments
matched, as did every scale query and ID. Concurrent work and single
timings limit speed conclusions. The [negative suite](../recordgen/source_test.go)
kept all 42 diagnostic lines, including the same eight unavailable
operations. Shuffled race checks passed on Arel, record, Stockroom,
Campfire with browsers and SQLite inventory. SQLite needed a separate
rerun after the trial initially omitted the configured through paths.
Keep the shipped generator. A 3–4% archive saving leaves most of the
cost in place and more than doubles generated volume.

**Checked SQL.** Replace the candidate query in
[SuggestPeople](../examples/campfire/chat/directory.go) with one static
PostgreSQL statement. Require active users and, for a room, use EXISTS
over both memberships. Keep the typed Go input and Person result, the
empty-page authorization check and the Unicode folding loop. Bind the
viewer and room IDs, optional limit and offset. The application grew
by one line. No generator or framework changes were needed.

An additional 42-line test prepared the statement against the migrated
database. It checked the parameter OIDs, result types, table and source
column numbers. It rejected a missing column, reordered output, changed
types and email aliased to name. Replacing the viewer check with a
second check of the candidate's membership still passed preparation.
The [HTTP and paging tests](../examples/campfire/directory_test.go)
both caught the revoked viewer receiving results.

For page two of 100 equal names, all versions issued one statement and
returned IDs 21–40. Across three 250 ms runs, shipped and concrete used
144 allocations unfiltered and 284 for `STRASSE`. Static SQL used 72
and 212 respectively. It changed both the query plan available to
PostgreSQL and the amount of Go query construction. The chat archive
fell by only 18,280 bytes with the same 379,767 entries. A single fixed
query can justify application SQL on runtime grounds. Its database check
cannot enforce the meaning of two bigint IDs or replace caller type checks
across changing scopes. Keep the composable directory query and the new
application regression.

### Sharing generated operations

Three separate overlays compiled all production chat sources. All kept
the application spelling and the same schema-specific fields, keys and
write plans. The first two replaced 98 methods (seven per table) that
forward Create, InsertAll, UpsertAll, both builders and both lookup orders
to an existing record.Store. The third shared only the insert-or-update
branch of Save.

| Implementation | Generated lines | Archive bytes |
| --- | ---: | ---: |
| Existing concrete methods | 2,849 | 263,129,212 |
| Embed a generic struct holding a store pointer in each ops type | 2,495 | 264,574,726 |
| Embed a generic seven-method interface backed by the store pointer | 2,481 | 263,024,620 |
| Private generic saveRow taking the store and typed writePlan method | 2,763 | 263,296,240 |

Each version passed a PostgreSQL probe with the Campfire migrations.
It rejected an untracked Account, inserted a draft, edited and reloaded
it while preserving the previous revision, created a User directly and
surfaced a failed Message insert. This covers the common path only.
The build comparison measures bytes. It cannot distinguish small timing
differences or establish runtime allocation parity.

The embedded versions add state to the formerly empty ops receiver.
The interface also needs dynamic dispatch. The Save helper moves eight
lines of control flow out of each model, but the generator already has one
template for that logic. Keep the existing forwarding code while testing
smaller field signatures. None of these three trials removed appreciable
compiler work.

### Direct writes after the cost review

An independent overlay replaced the embedded relation and writes pair
with separate accessors. Reads used `Rooms.Messages.For(room)` and writes
used `Rooms.Messages.WritesFor(room).Create(ctx, tx, fields...)`. The
update path had to request the owner scope again. It saved 8,823,618
bytes (3.4%) in chat, leaving 254,305,594 bytes with value tags and
181,881,426 with pointer tags. This recovers about half of the original
[D19 increase](#direct-association-writes).

The pointer, separate accessor and combined variants all passed the
query and through compile rejection suites, ownership checks on both
engines and Stockroom's PostgreSQL transfer and scoped-save tests.
For the accessor variant, the negative cases used the new write spelling
where applicable.
Both versions prevent the tested owner transfers. Keep the single accessor
under [D23](../DECISIONS.md#d23-use-build-costs-to-guide-review).

The synthetic edit test changed a literal on the first table and ran
one uncached test of a filtered, ordered, limited query. Each side had
one warm-up, then three pairs alternating the first build. The median
fell from 48.21 s (46.06–48.76) to 31.01 s (30.80–33.02) with the direct
pointer tag. The SQL and arguments matched within every pair.

### Moving methods in real queries

Three overlays moved method bodies into typed package functions. Each
function received the original receiver as its first parameter. Calls were
rewritten by method identity, including promoted methods. For example,
one Campfire membership filter changed from

```go
Users.ID.InQuery(Memberships.UserID.SelectFrom(members))
```

to this mechanical spelling in the widest trial.

```go
arel.ColumnInQuery(Users.ID.Column, arel.ColumnSelectFrom(Memberships.UserID.Column, members))
```

The first trial moved 48 public Expr methods, retaining Expr() for
interface satisfaction. The second also moved 40 methods across Column,
Ordered, Number and Text. It kept Eq, Set, Asc, Desc, common comparisons,
form metadata and the numeric aggregate interface. The third combined
that set with pointer tags. All three compiled the production chat
package with unchanged generated models. Go 1.27.3 darwin/arm64, six
workers, one warm-up and five timed rounds in table order, same machine.

| Representation | Archive bytes | nm entries | Median seconds (range) |
| --- | ---: | ---: | ---: |
| Current | 263,129,212 | 515,287 | 6.22 (6.09–6.36) |
| Move 48 | 213,317,660 | 401,390 | 5.19 (5.01–5.35) |
| Move 88 | 177,424,524 | 317,448 | 4.35 (4.27–4.72) |
| Move 88 and use pointer tags | 146,722,266 | 261,091 | 3.75 (3.72–4.07) |

Moving 48 methods changed six calls in five handwritten chat files.
Moving 88 changed 30 calls across ten files, adding five lines and
587 bytes. Both trials added names callers have to discover. The wider
trial also exposed embedded Column fields to callers. This was a build
experiment only. It did not verify the revised API's behavior, SQL,
allocation cost or negative diagnostics. Avoid adopting those spellings
on the strength of a smaller archive.

### Private method costs

Can we shrink the method sets without moving public calls? Compile all
production Campfire chat files at `b83393e` with Go 1.27.3 on darwin/arm64,
six workers and warm dependencies as in [bench-compile](../bin/bench-compile).
Use overlays when resolving imports for each variant. Count all entries
from `go tool nm` on the resulting application archive.

| Private methods removed | Archive bytes | nm entries |
| --- | ---: | ---: |
| None | 263,132,614 | 515,320 |
| Six on arel columns and expressions | 257,250,978 | 500,919 |
| 23 on record.StoreFor | 258,860,656 | 507,496 |
| Both sets | 252,979,022 | 493,095 |

The arel trial moved both `compare` methods, `param`, `binary` and
`membership` to generic functions taking the receiver first. It copied
the literal encoder directly in the four callers of `inherit`. The store
trial moved every private StoreFor method except `result`, whose callers
pass both results of a scan directly. Application code, generated source,
public types and SQL statement counts stayed the same.

The combined overlay passed arel tests with PostgreSQL, query and through
compiler rejection tests, and Stockroom's subscriber transfer and scoped
save tests. [Query benchmarks](../arel/benchmark_test.go) retained 22
allocations for composition, 34 including compilation and 37 for grouped
writes. Both [subscriber scopes](../examples/store/inventory/product_test.go)
retained 10 allocations. One timed compile after warm-up per variant gives
too little evidence to claim a speedup.

Keep the methods. The combined edit touched 13 files and added 54 net
framework lines for a 3.9% archive reduction. That falls well short of the
[pointer trial](#pointer-row-tag-experiment). This screening run only
measured chat and does not reset either workload's baseline.

### Preserving explicit types

A different overlay left application code, record, generated files and
public query calls untouched. It moved arel into an internal package and
used 37 aliases and 82 forwarding functions to pass a pointer row tag.
For example, `type Predicate[T any] = e.Predicate[*T]`. This kept the
typed expression methods and produced a 195,138,574-byte chat archive
with 384,275 nm entries. It adds 220 lines to maintain. Reflection and
diagnostics can expose the implementation package and pointer tag.

The alias trial passed all 56 arel tests with PostgreSQL available, the
query and through compiler rejection suites, ownership on both engines,
Stockroom transfer and scoped save, and Campfire's Messages,
MessageTransaction and MessageTrace tests. The experiment did not run
the entire repository. See [D25](../DECISIONS.md#d25-use-pointer-row-tags-in-arel).

A single-package variant used 18 aliases such as
`type Select[T any] = tagSelect[*T]` and four forwarding functions.
It retained value tags on specialized structs embedding Column or
Ordered, preserving the public embedded field names. It added 100 lines
after gofmt and produced 211,100,364 bytes and 417,896 nm entries. It
passed the same query, compile rejection, transfer and message checks.
Neither alias timing was measured under controlled load. Neither variant
changed the generated source or required callers to change query syntax.

The alias has a discoverability cost. Running `go doc . Select.Where`
directly on the single-package probe sources could no longer find the
method, even though calling it compiled. The method now belongs to
tagSelect. Check docs directly against the files because go doc with
an overlay can still show original source. No variant here establishes
the long-term baseline.

## Reading typed changes

Campfire's nullable creator ID stores a pointer, while its query column
takes an integer. Can the compiler select the right change type for us?

Two temporary builds of chat at `6f51dbe` kept the query and form types.
The first added a method marking the stored Go type to columns and wrapped
four pointer fields. The second gave each table a diff wrapper with typed
getters, 84 getters across 14 tables.

| Chat build | Generated lines | Archive bytes | nm entries | Median compile |
| --- | ---: | ---: | ---: | ---: |
| Existing pair | 2,849 | 263,141,308 | 515,319 | 6.081 s |
| Column marker | 2,878 | 265,140,820 | 520,754 | 6.042 s |
| Generated getters | 3,123 | 264,370,462 | 518,610 | 6.007 s |

Go 1.27.3 on darwin/arm64 compiled the production package three times
per build with warm dependency exports and six compiler workers. Times
overlapped. Formatted trial line counts include a small compile probe.

With the marker, the compiler rejected a scalar result for `CreatorID`,
a pointer result for `Name` and a column from Users. Both lines below
still compiled. Selecting the embedded number bypassed the wrapper.

```go
var _ record.Change[*int64] = record.ChangeFor(d, chat.CustomEmojis.CreatorID)
var _ record.Change[int64] = record.ChangeFor(d, chat.CustomEmojis.CreatorID.Number)
```

The getter `d.CreatorIDChange()` selected the correct reader, but callers
passing a diff to a function expecting `record.Diff[T]` had to unwrap it.
Neither approach protects hand-built columns.

All three builds preserved before and after values and change presence
for nil to 9, 9 to nil and both unchanged cases, alongside a name edit
or unchanged name. Reading both fields from an existing diff took two
allocations with columns passed by value and zero with their addresses
(1,000 runs per case, no SQL). The getters passed addresses internally
in the second run.

### Keeping only changed names

Rails exposes both change predicates and value pairs in
`active_record/attribute_methods/dirty.rb`. Upstream Campfire uses the
password digest predicate to decide when to rotate sessions. Stockroom
already reads the count from a locked original and the saved row. No
production example calls either typed reader. The important exception
is an in-place edit when the only old value lives in a private revision.

Two Go overlays at `2acde22` removed `Change[V]`, `ChangeFor` and
`NullableChangeFor`. The diff kept an ordered slice of changed names.
That removed 44 lines in record and let Changes compare directly against
the private revision without exposing its contents. One variant also
generated `Baseline(row) (T, bool)` to copy that revision on request.
This copy is untracked and omits associations and non-key computed
values. A draft yields its defaults and an untracked input returns false.

| Check | Current bytes / allocations | Names only bytes / allocations | Current → names only |
| --- | ---: | ---: | ---: |
| Stockroom unchanged Diff | 0 / 0 | 0 / 0 | 24 → 21 ns |
| Stockroom restock Diff | 328 / 6 | 112 / 3 | 113 → 65 ns |
| Rename emoji with 128 KiB image | 131,345 / 6 | 64 / 3 | 8.99 → 2.05 µs |
| Clear preview with 5 MiB original | 5,243,094 / 8 | 64 / 3 | 212 → 88 µs |

Medians of three 500 ms runs, Go 1.27.3 darwin/arm64, six processors.
[Campfire](../examples/campfire/chat/reads_test.go) and
[Stockroom](../examples/store/inventory/product_test.go) exclude the
initial scan. These checks execute no SQL. Comparing equal file bytes
still reads the whole file. Explicitly copying a baseline also copies
the bytes. Neither trial changed the cost of loading a row.

| Variant | Generated lines across three examples | Chat archive bytes | Median compile |
| --- | ---: | ---: | ---: |
| Current | 4,072 | 263,141,308 | 5.989 s |
| Names only | 4,052 | 262,794,884 | 6.093 s |
| Names and optional baseline copy | 4,212 | 263,090,186 | 5.987 s |

Three warm-export compiles each with six workers. Times overlapped.
The overlays edited generated output directly. No generator or production
caller changed. The [SQLite parent histories](../examples/sqlite/associations_test.go)
checked all nine transitions between NULL, zero and one in the current
and baseline builds. The latter also passed Stockroom edit histories,
the Rails revision input comparison and checks that mutating a returned
pointer or image leaves the private baseline intact. [D24](../DECISIONS.md#d24-keep-changed-names-and-copy-the-original-on-demand)
selects the copy variant and names the method `Original`.

### Generated originals

The generator now emits `Original` on tracked tables. An application
that already has two rows reads their fields directly. A pending diff
retains only names. In Campfire, the `original` column remains
`file.Original` on a row and becomes `MessageFiles.OriginalColumn` on
the table to leave room for `MessageFiles.Original(file)`.

The [pending edit benchmark](../examples/campfire/chat/reads_test.go)
used 64 bytes and three allocations per operation in both cases.
Medians over three 500 ms runs with six processors were 3.16 µs for
the emoji and 170 µs for the file during concurrent verification.
Compare allocation counts with the earlier trial. Host load differed.
Neither case issues SQL or requests a copy of the original.

The implementation removes about 30 net framework and generator lines,
adds 180 generated lines across 20 models and changes two lines in
Campfire's attachment writer. The chat archive was 263,108,014 bytes
with 515,078 symbols. Three warm-export compiles on Go 1.27.3 darwin/arm64
took 9.33–9.55 s with a 9.47 s median during verification. This run
does not establish an isolated build baseline.

## Audit sequence

1. **Records and persistence.** Follow New, Find, edit, Save, conflict,
   reload and rollback in Stockroom. Compare the cost of tracking writable
   attributes, read-only generated fields and large mutable values. Preserve
   D7 snapshot isolation and optional locking while testing alternatives.
2. **Queries.** Follow a Campfire room scope through joins, projection,
   calculation, pagination and bulk mutation. Specify which transformations
   can remove a predicate. Check both engines and native extensions.
3. **Associations.** Trace inverse identity, through and polymorphic links,
   omitted children, nested writes and dependent destruction against Rails
   fixtures beyond Campfire.
4. **Execution.** Inject failures around savepoints, commit callbacks and
   job enqueue. Compare Ecto.Multi step failures with ordinary Go functions.
5. **Application integration.** Compare the same operation through Stockroom
   forms, Campfire authorization and trusted background work. Keep transport
   parsing outside persistence.

For each proposed deletion show the replacement at a real caller, the
behavior that could be lost and an executable check. Record application,
framework and generated line deltas separately, concepts taught, compile
times, archive size, allocations and SQL statement counts. Report unknowns.
Route consequential changes through the [decision log](../DECISIONS.md).
