# Port application behavior to Go

Grail should give every meaningful Rails application behavior a home in Go.
Rails and Solid set the breadth of work. Ecto and Ecto SQL are peers when
deciding how to represent data, plan queries and organize writes. Go decides
the shape callers use. The native engines decide what can actually be
guaranteed. When the references disagree, specify an observable result and
test it. A familiar method name is weak evidence of a successful port.

The [Record API specification](docs/record.md) maps Rails query entry points
and defines finder behavior. This document records the investigation.
Examples marked *proposal* are design sketches.
The [decision log](DECISIONS.md) tracks choices that affect application code.

## Keep the owner in the write

Campfire [looks up a message through its room](../once-campfire/app/controllers/messages_controller.rb).
Rails [adds the owner key to the scope](../rails/activerecord/lib/active_record/associations/association_scope.rb).
Ecto's [direct association query](../ecto/lib/ecto/association.ex) combines a
key predicate with declared filters. The [Grail message operation](examples/campfire/chat/message.go)
locks the room and checks membership inside its transaction. A relationship
alone cannot authorize that edit.

For a simpler case, Stockroom can use a [direct association update](AREL.md#scoped-execution).
Two connections race an email edit against moving a subscriber. The test
waits until PostgreSQL reports the writer blocked. If the transfer commits,
the direct predicate matches zero rows. If it rolls back, one row changes.
In the negative control an ID subquery still updates the transferred row.
This distinction matters when implementing ordered and grouped writes.

SQLite compares a child to the actual parent in the same statement. This
keeps the parent key's collation and affinity without a separate read or
an application-level comparison. A binary key is copied when bound.

| Measure | Direct association write |
|---|---|
| Application, concepts and generation | No application production edits, new public concepts or changes to generated files. The existing `For`, `Where`, `UpdateAll` and `DeleteAll` compose on both databases. |
| Framework | 81 lines added, 19 removed. 275 net lines of tests and benchmarks. The compiler emits the parent predicate directly instead of building a second query tree on each traversal. |
| SQLite inventory build | Three in-place compiles with three compiler workers. Median 2.71 to 3.05 seconds. Other workloads were running. Archives 84,324,694 to 84,587,586 bytes. |
| [Placement benchmark](examples/sqlite/associations_test.go) | Constructing the scope and reading two children took 95 allocations and about 5,565 bytes before, 71 and about 5,052 after. The first attempt with a nested select builder took 102 and 7,027. This is a small fixture. |
| Statements | One per read or write. The previous SQLite write was rejected before execution. |
| Evidence | [Direct association filters against Rails and both databases](record/association_writes_test.go), [PostgreSQL transfer](examples/store/lookup_test.go), [SQLite transfer](examples/sqlite/bulk_test.go), [generated key comparisons](recordgen/testdata/sqlite_test.go). Single-record scoped writes remain [open](DECISIONS.md). |

## Compare returned values consistently

[Rails](../rails/activemodel/lib/active_model/type/helpers/numeric.rb)
handles reassignment of NaN explicitly. [Ecto](../ecto/lib/ecto/type.ex)
applies an element type's equality rule to arrays. Grail compares instants
and floating-point values consistently across scalar, nullable and slice
columns. The [live PostgreSQL comparison](record/dirty_rails_test.go)
started with four false changes. Both implementations now report none
for equivalent values and all four after edits. The [independent cases](record/changes_test.go)
cover the cross-product of 27 value classes, including nil, empty, different
types, reordered elements and two NaN encodings.

The [Stockroom benchmark](examples/store/inventory/product_test.go) compares
two snapshots of an existing product. The edit changes stock, timestamp
and version. These are medians of three 300 ms runs with three Go workers.
No SQL runs during a comparison.

| Implementation | Unchanged | Restock | Package bytes |
|---|---|---|---:|
| Original | 139 ns, 14 allocations, 168 B | 239 ns, 20 allocations, 496 B | 49,784,816 |
| Value comparisons only | 61 ns, 6 allocations, 96 B | 163 ns, 12 allocations, 424 B | 49,859,434 |
| Additional column type parameter, discarded | 20 ns, 0 allocations | 133 ns, 9 allocations, 376 B | 51,068,556 |
| Generated addresses of existing columns | 19.5 ns, 0 allocations | 119 ns, 6 allocations, 328 B | 49,859,380 |

The last option keeps the public signatures and needs one extra byte per
generated field. Stockroom added 11 bytes, Campfire 67 and SQLite inventory
17, all with unchanged line counts. Median inventory compile times were
1.50 seconds before and 1.49 after. Treat timings as local samples.
Framework code grew by 27 net lines, tests and benchmarks by 153.
Applications need no new concepts or handwritten changes. Callers still
own mutable input snapshots. See [comparison limits](ACTIVE_RECORD.md#pending-and-saved-changes).

## Two readers and one partial write

The [revision histories](record/revision_test.go) run eight scenarios on
live Active Record with PostgreSQL and exercise the corresponding Grail
store calls on PostgreSQL and SQLite. They interleave two observations
sequentially. They test the underlying store contract, leaving generated
snapshot ownership and concurrent lock waits to separate tests.

A and B read Tea at 5. A renames it Coffee. Each row below starts again
from that point. Rails and Grail agree on every durable outcome.

| B's operation | Ordinary | With optimistic locking |
|---|---|---|
| Set stock to 10 | Coffee at 10 | Stale, Coffee at 5 |
| Rename to Milk | Milk at 5 | Stale, Coffee at 5 |
| Undo the edit before saving | Coffee at 5 | Coffee at 5 |
| Destroy | Deleted | Stale, Coffee at 5 |

Two differences in the caller's observations matter.

* [Rails partial writes](../rails/activerecord/lib/active_record/attribute_methods/dirty.rb)
  leave B holding Tea at 10 after the stock edit. Rails reports only stock
  in saved_changes. Grail returns Coffee at 10 through RETURNING. Comparing
  B's revision to that result would incorrectly include the rename.
  [Campfire profile updates](../once-campfire/app/controllers/users/profiles_controller.rb)
  use saved_change_to_password_digest? to decide whether to start a session.
  Keep application intent separate from observed database changes (D10).
* [Rails skips the update](../rails/activerecord/lib/active_record/persistence.rb)
  when the assignment list is empty. The stale reverted edit succeeds.
  Grail reads by key and version even for an empty update. Keep that extra
  read and return ErrStale. It checks the same precondition even when the
  user submits the current values. A browser's submitted version must also
  be checked against the loaded revision. Rails can assign a submitted
  [locking column](../rails/activerecord/lib/active_record/locking/optimistic.rb)
  directly. Grail keeps it outside the writable selection.

## Start with a failed edit

A Stockroom product has two units. A customer submits `bad` as the new count.
Should the application save zero? These are live results with a presence
validation, using [Active Record on PostgreSQL](record/testdata/operations/rails.rb)
and [Ecto.Changeset with an integer type](record/testdata/operations/ecto.exs).
Each test starts from two. Cells show effective value, change, validity.

| Input | Active Record | Ecto | Proposed Grail patch |
|---|---|---|---|
| absent | 2, unchanged, valid | same | preserve 2 |
| null | nil, changed, invalid | same | reject for this field |
| empty or whitespace | nil, changed, invalid | same | reject blank for this field |
| "0" | 0, changed, valid | same | write zero |
| "2" | 2, unchanged, valid | same | no assignment |
| "bad" | 0, changed, valid | 2, unchanged, invalid | reject, preserve 2 |
| "4" | 4, changed, valid | same | write four |

These results describe assignment to an integer attribute, not every Rails
form. A Rails validator can explicitly inspect the value before type casting.
The Ecto probe uses `get_field` before `validate_required`. Applying an invalid
changeset with `apply_changes` is possible in Ecto. Grail should make the
checked path as easy as Ecto's `apply_action` and keep invalid values out of SQL.

**Absence and equality answer different questions.** `inventory_count = 0`
on insert can override a nonzero database default. On edit it may equal the
current value. Preserve presence through casting, then choose assignments for
the operation. Never infer presence from a zero struct or from a diff. Distinguish
a required submission (full HTML edit) from a required resulting value
(partial JSON edit). Keep raw display text in the transport. Never retain a
generic copy of request parameters that might include secrets.

### The shape belongs to the operation

[Stockroom](examples/store/inventory/product.go) already has useful pieces.
The [controller](examples/store/web/products.go) binds an integer and checks
`form.Valid(input.Validate())`. Save validates again, normalizes separately
for insert and update, locks the current row, checks the submitted version,
and compares the returned row for restock jobs. The parse failure must survive
that handoff. An invalid integer currently looks like zero to code that takes
the input without checking the form.

*Proposal A, preferred.* Use a typed operation input and a checked result.
An input decoder knows about JSON nulls or repeated form values. The operation
owns normalization, requiredness, allowed fields and errors. Its output can
be a small prepared value, a patch or several writes. For an edit, pass the
original explicitly and derive the patch from it. Keep typed functions where
a method would need a fresh value type parameter.

```go
edit := inventory.EditProduct(current, in)
if err := edit.Err(); err != nil {
    return renderEdit(form, err)
}
saved, err := edit.Save(ctx, db)
```

### Removing the mutable patch

Keep the permitted input separate from the loaded record. Build typed
assignments once the operation knows the current row. Compare full rows
with [Diff](record/diff.go) when the application needs an audit or a list
of differences. Stockroom only needs to know whether inventory crossed
zero, so it reads that pair of values directly. A trigger can change
the result. Use the returned count to decide whether to enqueue.

The public mutable patch retained assignments and their before/after
history. Stockroom immediately discarded the history, then computed a
second diff to observe the write. Removing this state also removes the
risk of copying a patch and editing the shared backing array.

| Measure | Compared with 15bedba |
|---|---|
| Application | Stockroom product −1 line, SQLite product +4. |
| Framework | −106 net Go lines in record. Scaffold template +1 line. |
| Public concepts | Removed Changes, Set, SetFunc, SetNullable and SetNullableFunc. Keep typed column setters and read-only Diff. |
| Generated code | Schema output unchanged. For name and inventory count, the formatted scaffold model adds 3 lines and 29 bytes on each engine. |
| Compile | Stockroom inventory archive 49,853,412 → 49,667,348 bytes. Three direct compiler runs with cached imports and three workers, medians 1.52 s and 1.51 s. No meaningful speed claim. |
| Allocations | Two changed fields in BenchmarkProductAssignments, 400 → 144 bytes and 10 → 3 allocations. Matching form 880 → 448 bytes and 19 → 12 allocations. Typed edit 456 → 200 bytes and 14 → 7 allocations. |
| Statements | Same write paths. Stockroom locks and reads once, skips unchanged writes, otherwise updates once before any notification work. SQLite uses one versioned read or update. |
| Properties | Stale no-ops fail, missing fields survive, explicit zero can override a default, malformed input blocks writes, committed restocks use the returned stock. The Rails dirty comparison uses explicit row snapshots. |

The matching form and typed edit remain private alternatives with different
validation workloads. Compare each to its own baseline. Measurements used
three 150 ms benchmark runs on Apple M5 Pro. The new form retains one list
of submitted values. It filters unchanged fields against the locked row.
The production scaffold still uses full forms.

An immutable Elixir map and a Go
struct containing slices have different ownership. Snapshot mutable inputs
at the boundary or explicitly borrow them for the call. A struct copy alone
cannot guarantee a durable snapshot.

[model](model/model.go) can own ordered field and base issues without depending
on SQL. Copies now share an immutable history and can add issues independently.
The original slice allowed two branches to overwrite each other's fourth
issue, even after one had been returned through `Err()`. [Branch tests](model/model_test.go)
cover 65 prefix lengths, parallel appends and retained results.
[Ecto appends errors to immutable changesets](../ecto/lib/ecto/changeset.ex).
[Rails duplicates errors on copy](../rails/activemodel/lib/active_model/errors.rb).
Grail keeps insertion order by walking the history into a temporary pointer
slice when enumerating. Callers still need separate variables for concurrent
writes.

### Cost of independent validation results

[Design comparison](DESIGN.md#evaluating-a-change) for Stockroom on Go
1.27.3, Apple M5 Pro, `GOMAXPROCS=3`. The third option used a pointer to a
slice and `slices.Concat` on every add. The baseline is 9ba9db5.

| Measure | Original slice | Shared history | Copy on every add |
|---|---:|---:|---:|
| Application lines changed | 0 | 0 | 0 |
| Framework lines in model.go | 86 | 118 | 97 |
| Additional public concepts | 0 | 0 | 0 |
| Generated inventory lines / bytes | 257 / 12,754 | unchanged | unchanged |
| Inventory compile, seconds | 1.53–1.73 | 1.52–1.65 | 1.54–1.64 |
| Inventory archive bytes | 49,845,148 | 49,891,094 | 49,915,524 |
| Allocations / bytes, valid result | 0 / 0 | 0 / 0 | 0 / 0 |
| Allocations / bytes, one issue | 3 / 80 | 3 / 96 | 4 / 104 |
| Allocations / bytes, four issues | 8 / 416 | 9 / 336 | 13 / 656 |
| Allocations / bytes, 256 issues | 266 / 36,192 | 514 / 22,800 | 769 / 1,684,482 |
| Database statements for validation | 0 | 0 | 0 |
| Independent copies and retained errors | Fails | Passes | Passes |

Two reversed-order `go tool compile` passes used prebuilt dependencies.
Timing ranges overlap. [BenchmarkValidationIssues](model/model_test.go)
checks the empty result or adds, looks up and enumerates issues. The tests
and benchmark add 93 lines. Keep the shared history. It removes the need
for callers to manage ownership of validation slices without a clone API.
The shorter correct alternative copies a growing prefix on every append.
No application code was deleted in this fix.

The current value error can represent an empty non-nil interface. Test changing that
contract against existing `errors.As` callers before replacing it. Retain
[web.Form](web/form.go) for names, labels, raw text and presentation. Move
parsing out of rendering a control when a second transport needs it. Keep a
cast error ahead of a required error. Associate nested issues with stable
submitted paths, including indices for rejected rows. Do not make validation
depend on constructing an HTTP request.

### Registration spans more than a user

[Campfire registration](examples/campfire/chat/registration.go) is a stronger
argument for a separate input than a generic changeset over User. Password
and avatar are inputs. The password digest, role, avatar row, memberships
and session are outputs. [Join](examples/campfire/chat/invitation.go) obtains
a verified address, prepares a photo and digest before locking, then checks
the account under a shared lock, consumes the verification once, inserts
the member, grants memberships and starts the session. Keep that ordering.
An invalid submission must leave the token available. A failed membership
insert must roll back the user and token consumption together.

The [upstream routes](../once-campfire/config/routes.rb) organize a join,
a profile update, an import retry and a password reset as distinct requests.
[Profile](../once-campfire/app/controllers/users/profiles_controller.rb) and
[reset](../once-campfire/app/controllers/sessions/password_resets_controller.rb)
have different permissions even when both change a password. Group handlers
by shared input and authorization. A resource can express a retry or a read
receipt without requiring a model or seven actions. A job can call the same
operation with a typed input and an explicit actor. Never give a request the
ability to assign its own trusted role.

Ecto's [mapping guide](../ecto/guides/howtos/Data%20mapping%20and%20validation.md)
uses registration across multiple schemas. In a production example,
[Hexpm.User](https://github.com/hexpm/hexpm/blob/main/lib/hexpm/accounts/user.ex)
has distinct builders for profile, password and role updates, while
[Hexpm.Users](https://github.com/hexpm/hexpm/blob/main/lib/hexpm/accounts/users.ex)
coordinates account deletion. The useful division is who can authorize a
change, who can validate it and who can commit it.

## Nested edits need explicit deletion semantics

The probes start with two children, numbered 1 and 2. Rails uses
`accepts_nested_attributes_for` with destruction allowed. Ecto loads both
children and explicitly configures `on_replace: :delete`. The Ecto probe
applies changes in memory. The Rails probe saves and reloads rows.

| Submission | Rails remaining IDs | Ecto remaining IDs |
|---|---|---|
| association omitted | 1, 2 | 1, 2 |
| empty list | 1, 2 | none |
| edit only 1 | 1, 2 | 1 |

Ecto's default replacement policy raises. The explicit delete policy is
useful for a complete editor and dangerous for a paginated one. Recommend
patch semantics for partial edits with explicit removal IDs. Require a
separate replace operation over an authorized, complete set, with a parent
lock respected by other writers or an equivalent version check. Reject
duplicate or foreign IDs before writing. Validate the entire graph, then
persist parent, children, counters and jobs in one transaction. Treat
embedded JSON as a value owned by one column with its own codec and nested
errors. It has no independent child locks or database identities.

The identity probes submit child 1 twice with quantities 5 and 6, then try
child 3 from a different order in a separate request. Rails saves 6 and
raises `RecordNotFound` on the second request. Ecto matches child 1 once
and plans an insert for the second occurrence. It also plans an insert for
3. In this example the child changeset permits only units, so neither
insert has a primary key. In both Ecto plans the omitted existing lines
are marked for replacement. These results depend on that cast and
replacement policy.

[The private Grail editor](record/nested_history_test.go) treats identity
as a claim about an existing member. It rejects either submission with an
indexed error. New lines have a separate typed input with only a quantity. The operation
loads the complete membership using an authorized parent ID, checks the
parent version, validates the requested edits, then conditionally updates
the parent before writing children in ID order. A no-op checks the version
without advancing it. Swapping two quantities advances it even though the
total stays the same.

The test checks durable rows for 16 patches and 9 replacements per engine,
including the untouched second order. It injects a constraint failure on
the second write to a child and races two incompatible replacements. Exactly
one must succeed and its sibling must report `ErrStale`. PostgreSQL uses a
conditional parent update. SQLite takes the write lock at transaction entry
in WAL mode. The race leaves scheduling open. Neither test proves safety
against a writer that bypasses the parent version. The experiment assumes
parent authorization has already succeeded.

The mixed request edits line 1, removes line 2 and adds two seven-unit
lines. Rails uses explicit destruction. Ecto replaces the omitted row.
Both keep the two additions distinct. Grail tests both forms, checks the
generated IDs and total, rejects replay with the original version and
rolls back the graph if the second insert fails. PostgreSQL sequences can
advance on rollback, so the test never assumes contiguous IDs. A stale
error prevents another write but cannot tell a retrying client whether
its first request committed.

Keep [preload and inverse wiring](record/internal/assoc/association.go)
separate from these policies. An absent slice cannot authorize deletion.
Through writes need an explicit link policy. Polymorphic references need
an application-owned discriminator allowlist and a tested integrity story.
Rails autosave, dependent destruction and callbacks are obligations to
preserve observable ordering, atomicity and side effects. Start with named
domain functions, foreign keys and explicit graph operations. Extract reusable
lifecycle machinery when two domains actually need the same ordering.

### Which lines may the editor replace?

[Ecto's partial association example](../ecto/lib/ecto/changeset.ex) preloads
addresses from one country to constrain replacement. [Rails nested attributes](../rails/activerecord/lib/active_record/nested_attributes.rb)
resolve submitted IDs against the loaded association or query the association
scope. Grail shares preloaded children across duplicate owners and attaches
the inverse to the first, as Rails does. A form should derive separate input
values from that shared graph. Mutating the graph to stage edits can affect
other views of the same rows.

In the [scoped experiment](record/nested_history_test.go), actor 10 sees
line 1 and actor 20 sees line 2. The operation reads the full order in its
transaction and limits the edit to current assignments. Actor 10 can replace
their entire assigned set with an empty list. Line 2 survives and contributes
three units to the order total. A patch naming both lines fails as a whole.
Creation requires separate authority.

A permission check at save time handles reassignment away from the actor
before submission. It cannot protect a line newly assigned to that actor
from deletion by omission. The test advances the parent version when the
assignment expands, then verifies that the stale replacement fails. That
advance is an application responsibility. Where visibility can change
independently of the checked version, use explicit edits and removals or
guard the scope separately. A page of search results cannot represent the
complete authorized set.

The transfer tests intervene on another connection after the version read
and before the conditional parent write. On PostgreSQL the transfer commits,
so the edit must fail as stale. With SQLite WAL and immediate transactions,
the editor already owns the write lock. The competing version claim gets
`SQLITE_BUSY` with zero wait and affects zero rows after the editor commits.
Both cases reload the parent total, version, child quantity and assignee.
These schedules cover writers that claim the parent first.

## Transactions and failures

Keep explicit `pgx.Tx` and `*sqlite.Tx` handles. The existing result-returning
helper is `record.Transaction`. `TransactionFunc` returns only an error.
For example, this is the shape of a registration with a same-database job
(*proposal*, using application-specific prepared values and queue).

```go
return record.Transaction(ctx, db, func(tx pgx.Tx) (User, error) {
    user, err := prepared.create(ctx, tx, "member")
    if err != nil {
        return User{}, fmt.Errorf("create member: %w", err)
    }
    if err := enqueueWelcome(ctx, tx, user.ID); err != nil {
        return User{}, fmt.Errorf("queue welcome: %w", err)
    }
    return user, nil
})
```

[Ecto.Multi](../ecto/lib/ecto/multi.ex) checks static changesets before the
transaction, keeps ordered named operations inspectable, and reports the
failed step and earlier results. Dynamic functions still require execution.
A Go closure can prevalidate, use typed locals, wrap the failing operation
and discard provisional values on rollback. Keep closures. If imports need
preview, return a typed import plan containing rows and diagnostics. Compare
it against execution under changed data before generalizing a planner.
Avoid named result maps and implicit connection ownership via process state.

[Ecto prepares](../ecto/lib/ecto/repo/schema.ex) inside the repository write
and can open a transaction for associations or preparation. Use ordinary Go
functions in the explicit transaction for checks that need locks. Use
[managed savepoints](record/transaction.go) for recoverable database failures.
A PostgreSQL error translated to a field issue still aborts its transaction
until rollback. SQLite savepoints have their own [cleanup](record/sqlite/transaction.go).
Never promise successful commit before deferred constraints run.

Map only declared violations. PostgreSQL supplies a SQLSTATE and constraint
name. Match the affected table/schema too where names repeat. Unknown errors
stay database errors. SQLite extended codes can identify a kind without a
constraint name. Do not invent a field from a generic foreign-key failure.
Test simultaneous inserts and commit-time failures. For optimistic writes use
the submitted expected version, including zero, and increment only under the
write predicate. Check stale no-op submissions too. Pessimistic locks and
unique indexes protect invariants a preflight query cannot.

A job inserted on the same transaction becomes visible with its domain row.
Enqueue failure rolls back the write. An after-commit callback can fail after
the write is durable, and a crash can lose it. Keep commit hooks for local
effects and invalidation. A separate queue database needs an outbox or an
explicit weaker guarantee. Delivery still needs idempotence. See
[Solid Queue's transactional discussion](../solid_queue/README.md) and
[Stockroom delivery](examples/store/inventory/restock.go).

## Queries and generated code

Keep a typed frontend. [Ecto.Query](../ecto/lib/ecto/query.ex) uses macros
and binding positions. Its [planner](../ecto/lib/ecto/query/planner.ex)
resolves sources, associations, subqueries, combinations, windows and
parameters before the [SQL adapter](../ecto_sql/lib/ecto/adapters/sql.ex)
prepares and executes a statement. Rails [relations](../rails/activerecord/lib/active_record/relation/query_methods.rb)
carry composable scopes into Arel. Grail already has a structural Select
and a largely opaque expression layer. The grouped-write change had to
retain a column identity beside a renderer. Missing operands and dialect
checks must survive simplification even when a predicate folds to true.

Compare three representations before committing to a replacement.

| Candidate | Benefit | Cost or test |
|---|---|---|
| Existing closures with shared non-generic renderers | Small change, native escape hatches | Inspection requires new metadata for each rewrite |
| Typed expressions over private non-generic nodes for columns, binds, comparisons and logical operators | Inspect scopes and share planning across row types | Measure allocations, code size and ambiguous self joins. Keep explicit fragments opaque |
| Full visitor hierarchy or universal AST | Broad traversal | More nodes and interfaces for native features with no shared transform yet |

Prefer a measured experiment with the middle option. Preserve explicit
bindings for self joins, left join filter placement, correlated sources,
aggregates, set-operation pages and preload identity. Test invalid zero
nodes before SQL execution. Keep compilation errors on the checked build
path. Never inspect rendered SQL to infer a predicate or discard scope
to simplify a write.

Baseline on Go 1.27.3 darwin/arm64, Apple M5 Pro, GOMAXPROCS=3, after
b56778a. One [Campfire compile](bin/bench-compile) took 7.49 s and produced
230,197,534 archive bytes and 447,415 symbols. Three 300 ms runs of
[BenchmarkQuery](arel/benchmark_test.go) took 283–291 ns and 664 B in 22
allocations to compose, 722–728 ns and 1,568 B in 34 allocations including
rendering. This excludes database work. Repeat both variants on the same
machine with identical flags and interleaved trials. Include generated code
and binary costs separately. Do not infer application throughput from these
numbers.

[recordgen](recordgen/query.go) already knows keys, writable fields, defaults,
type capabilities, projection order and locking. Keep that knowledge there.
Test named table handles against generated package functions. Count method
collisions with columns and associations, check negative compiler tests and
measure rebuilds. An exported variable of a named type is still mutable.
Keep scoped relations separate from unscoped keyed operations. A table
accessor can return a value without rebuilding association closures. Avoid
copying a large descriptor on every read. A Repo wrapper would compete with
typed handles and explicit connection arguments without providing new
ownership. Keep the pool, transaction and driver visible.

Preserve SQL-first [migration planning](migrate/plan.go) and catalog-driven
[schema](schema/schema.go). Keep record and record/sqlite thin at execution
boundaries. Share planners for keys, batches, associations and callbacks.
Separate packages only when dependency or behavior tests demonstrate the
benefit. Preserve PostgreSQL ranges, arrays, custom codecs, native locks and
SQLite affinity, collation, generated values and file transactions. A custom
type needs separate input, comparison and database encoding rules. Encryption
needs explicit key, rotation, queryability and redaction policy. Multiple
databases need explicit routing and transaction ownership. Neither a common
SQL dialect nor a migration DSL solves these requirements.

## Evidence and next checks

The reference snapshots are Rails 72fd525d9c, Ecto fdf5a7cc, Ecto SQL
e131b2c, Campfire 8a58768, Solid Queue b9c646a, Solid Cache da70ef4 and
Solid Cable bba76c2. The local paths below assume sibling checkouts.

- [Cast and change](../ecto/lib/ecto/changeset.ex), [cast tests](../ecto/test/ecto/changeset_test.exs),
  [relation matching](../ecto/lib/ecto/changeset/relation.ex), [association tests](../ecto/test/ecto/changeset/has_assoc_test.exs)
  and [Rails nested attributes](../rails/activerecord/test/cases/nested_attributes_test.rb).
- [PostgreSQL lowering](../ecto_sql/lib/ecto/adapters/postgres/connection.ex),
  [adapter cases](../ecto_sql/test/ecto/adapters/postgres_test.exs) and
  [constraint integration](../ecto_sql/integration_test/pg/constraints_test.exs).
- Run the checked probes from the root with a disposable GRAIL_TEST_URL and
  Ecto plus its dependencies compiled. With a normal Mix checkout use
  `(cd ../ecto && mix run ../grail/record/testdata/operations/ecto.exs)`.
  For Rails use `ruby -I../rails/activesupport/lib -I../rails/activemodel/lib -I../rails/activerecord/lib record/testdata/operations/rails.rb`.
  These are explicit reference runs outside normal Go verification.

Stockroom exercises typed input and stale edits below. The three Campfire
operations now exercise different permissions over the same user table.
Check through-association edits before
committing to a nested API. Gate generated handles and query changes on
compile measurements, real database reads and writes, and negative type
checks. Retain CRAP alongside these checks. None of these experiments
establishes full Rails or Ecto parity.

### One user table, three operations

| Operation | What authorizes the write | What commits together |
|---|---|---|
| [Join](examples/campfire/registration_transaction_test.go) | Invitation policy and, when required, an address from a consumed verification link | Member, open-room grants, initial session and token consumption |
| [Edit profile](examples/campfire/profile_test.go) | Active session rechecked under lock, plus a current password for credential changes | Selected fields, optional avatar and session rotation on password change |
| [Recover password](examples/campfire/password_reset_test.go) | Unexpired single-use link consumed after locking its owner | Password change, revocation of sibling links and replacement of all sessions |

Registration uses explicit Create assignments. Profile and recovery edit a
freshly locked user and call Save. Their shared operation is session rotation.
A single allowlist for User would miss the distinction between a verified
address, an editable address and an address that only selects a recipient.
The profile's challenge and upload also have no assignable user column.
Keep those transformations in the consuming operation. Only the browser
layer needs to know how they arrive.

The recovery path adds no framework API. It adds 218 lines across the two
Go files for the controller and domain operation, plus wiring, markup and
a migration. The three-column token table adds 155 net generated lines,
even though the operation uses just its Create method. This is a concrete
cost to revisit when measuring generation. A successful redemption uses
one preliminary read, then a user lock, conditional token delete, user
update, session delete and session insert. The database trigger revokes
remaining links. This excludes transaction control, HTTP rate limits and
post-commit socket notifications. See [the port ledger](examples/campfire/PORT.md#password-resets)
for upstream checks, differences and boundaries.

### Stockroom experiment

The [private edit prototype](examples/store/inventory/edit_experiment_test.go)
feeds HTML values, JSON fields and trusted Go values into one typed operation.
It covers 48 input pairs and a live transaction, including stale no-ops,
a malformed count, repeated scalar fields and one restock delivery. This is
a patch experiment. The production full form still requires both fields.

The first implementation overlaid the patch on a complete ProductInput
then called SaveIfCurrent. Editing stock alone changed an existing name
from `" Tea "` to `"Tea"`. The complete form normalizes every name. Retaining
presence through assignment generation fixed it. The two paths now share
the locked-row write and compare the returned row for notifications.

The second version checks each field in declaration order. Decoding every
field before validation had reported a malformed count ahead of a blank
name. Each field now keeps its presence alongside its effective value.
An omitted value participates in validation of the resulting product but
skips normalization. A malformed value contributes a cast issue and skips
the field validator. An invalid edit exposes no assignments.

```go
var issues model.Errors[Product]
patch.name = checkField(&issues, Products.Name, old.Name,
    patch.name.normalize(strings.TrimSpace), validateName)
patch.count = checkField(&issues, Products.InventoryCount,
    old.InventoryCount, patch.count, validateStock)
```

This works with existing generated columns. It also works for the enabled
flag on a restock rule without a validator. The application still names
the original value and builds assignments against the locked row. Computing
only a diff at preview time would lose an explicit submission equal to the
preview value. The version check still precedes those assignments.

`BenchmarkProductEdit` measures checking typed inputs and constructing
valid proposals, excluding transport decoding and SQL. On Apple M5 Pro
with three processors, three 200 ms runs per case compared the same benchmark
on a556986 and this version. The field helper saved one allocation and eight
bytes per case. Passing a pointer into the entire result to the validators
instead of collecting issues locally cost an extra 56 bytes per case in
an intermediate version.

| Input | Previous bytes / allocations | Field helper bytes / allocations |
|---|---|---|
| Omitted | 80 / 5 | 72 / 4 |
| Count | 176 / 8 | 168 / 7 |
| Both changed | 400 / 14 | 392 / 13 |
| Invalid | 224 / 7 | 216 / 6 |

This supports sharing field preparation. The experiment leaves nullable
assignment and cross-field checks with the operation. It provides no evidence
that generating extra row accessors would pay for itself.

### Inheriting SQL constraints

The [Stockroom trial](examples/store/inventory/constraint_experiment_test.go)
uses the product form's permitted fields and a snapshot of the actual
PostgreSQL catalog. The test reads that snapshot once to stand in for
generation. No per-request catalog query or SQL expression interpreter is
needed. [Ecto SQL](../ecto_sql/lib/ecto/adapters/postgres/connection.ex)
recognizes the violation kind and name. [Ecto.Repo](../ecto/lib/ecto/repo/schema.ex)
then matches a changeset declaration. Grail can infer some of those declarations.

| Input or database event | Observed result in the trial |
|---|---|
| Omitted name | The NOT NULL violation identifies the required field. |
| Spaces in the name or negative stock | A CHECK violation identifies the rule. The catalog gives the field even after the rule is renamed. |
| A restricted name and stock combination | The issue belongs to the whole product. Even a NOT VALID check applies to new rows. |
| Omitted stock on a valid product | The database supplies zero. |
| Same rule name in another schema, unknown rule, managed lock column, or joined rollback error | The original failure propagates. |

The test rolls back each failed savepoint before retrying in the same
transaction. The returned validation error exposes both the issues and the
native cause through Go error traversal. The trial assumes a current schema
snapshot and ordinary database diagnostics. It cannot detect a changed rule
that reuses an old name or distinguish a trigger writing the same table.
Whole-row references and rules without identifiable columns need an explicit
policy.

The private Stockroom model supplies an optional constraint message.
The experiment branches one failed change into two operations with different
messages. Each overrides the model for the named rule only. An override
cannot attach an unpermitted field. The [edit trial](examples/store/inventory/edit_experiment_test.go)
separately checks that omitted names inherit the current name under Require
and fail Expect. Explicit zero can satisfy Expect without creating a dirty
assignment. Both trials use private methods and leave the public API open.

The subscription experiment exercises two policies on the same table.
Stockroom's public Subscribe operation accepts email and succeeds on a
repeat subscription. A strict import supplies both product ID and email.
It can report a missing product on the ID and a duplicate pair on the
record. The same errors cannot safely be assigned to the email field alone.
A single-column unique index on product name maps to that field. Token
collisions and expression indexes stay native errors.

[Ecto's deferred constraint caveat](../ecto/lib/ecto/changeset.ex) also
applies here. Both subscription inserts and savepoint releases can succeed
before a deferred foreign key or unique constraint rejects the first row at
commit. The outer transaction returns a zero result and the native error.
Each rollback callback runs once. Assigning that failure to the last form
would blame a valid submission.

[SQLite category histories](examples/sqlite/constraint_test.go) explore
all 16 combinations of two initially missing references and two possible
repairs after savepoint release. Commit succeeds exactly when every missing
category has been created. The tests check the returned row, durable product
count and each savepoint's commit and rollback callbacks.

The [SQLite counterexample](examples/sqlite/constraint_test.go) inserts a
blank product name, then a valid product whose audit trigger inserts a blank
audit name. The driver returns identical extended codes and messages for
both. Matching the expression text would blame a valid product field.
Preserve the native failure when ownership is ambiguous. A domain operation
can give earlier feedback for a known rule.

### Matching forms

[The private Stockroom trial](examples/store/inventory/matching_form_test.go)
accepts `bind(product, form)` with existing generated column types. Two
handwritten methods simulate generation of the model parameter key and a
switch mapping each recognized column to a typed reader and parser. A third
method declares the default permitted fields in application code. It can be
scaffolded once. Schema regeneration must leave that policy alone.
[Rails naming](../rails/activemodel/lib/active_model/naming.rb) likewise
derives a parameter key. [Strong parameters](../rails/actionpack/lib/action_controller/metal/strong_parameters.rb)
and [Ecto cast](../ecto/lib/ecto/changeset.ex) keep external write authority
explicit.

The test uses parsed POST values only. An explicit scope can read
`restock[inventory_count]` without falling back to unscoped or product fields.
An empty explicit permission slice selects nothing. PostgreSQL inserts
distinguish omitted stock from zero even when the Go model starts at zero.
Updates carry the original version, skip equal values and reject stale writes.
For the versioned Stockroom update, the application passes the version
seen by the browser separately from the permitted columns.

```go
input := bind(current, form)
saved, err := updateCast(ctx, db, current, input, expected)
```

[Rails recommends a hidden lock version](../rails/activerecord/lib/active_record/locking/optimistic.rb)
across requests. [Ecto optimistic_lock](../ecto/lib/ecto/changeset.ex)
uses the changeset's current field as an update filter. Reading a fresh
record on submission and relying only on its version misses changes made
since the form was displayed. Stockroom requires one nonnegative version
on edits and deletes. The experiment rejects a mismatch with the row used
for casting, then checks the version again against the locked row inside
Stockroom's transaction. Even an unchanged submission must be current.
A stale restock and a replay produce no job. A valid transition from zero
to five delivers one notification. This assumes writers advance the version
and casting starts from a complete, unmodified snapshot.

A temporary compiler overlay rejected a subscriber column on a product and
a string decoder for integer stock. A same-row field with a forged value type
can still enter the heterogeneous list. The generated switch rejects it at
runtime. These package-private methods would need a different visibility
contract across packages. The form experiment introduces no public API.

See [the assignment comparison](#removing-the-mutable-patch) for measurements.

### Reusing a named selection in the view

[The private view trial](examples/store/inventory/form_view_test.go) uses
Stockroom's existing [product template](examples/store/web/templates/products/form.html)
and the same dispatch method as the matching form. The selection owns the
permitted list. An individual bind produces two results.

```go
stock := formFor(Products.InventoryCount)
view, input := stock.bind(product, "/products", product.ID, r.PostForm)
```

Only the view needs the display text. A missing count shows the original
value and produces no assignment. A malformed count retains its submitted
text for HTML escaping and blocks the write. The view never receives a
reference to the submitted map. It renders the standard fields partial or
allows a hand-written template to select a field by its database name.

```html
{{with .Form.Field "inventory_count"}}
  <output id="{{.ID}}">{{.Value}}</output>
{{end}}
```

This avoids a second generated type. The tradeoff is that an unknown field
fails at template execution. Eight parallel renders share one definition
and template and check per-request text, errors and action paths. The
prototype covers text and integer controls. It still passes the route and
ID explicitly. Passwords and uploads would need separate redisplay rules.

Adding the optional display callback raised the binding-only benchmark to
832 bytes and 18 allocations per operation on the same host. This excludes
template execution. Keep the named selection private while comparing that
cost with a transport-independent field list and a separate renderer.

### Permitted input on a record

The [Stockroom trial](examples/store/inventory/revision_input_test.go) uses
a generated revision and a trial presence bit. It reuses the view trial's
selection and decoder. The controller could share a field list with the view
and skip constructing a form for a JSON endpoint. JSON casting is tested separately in the default histories.

The same product can have a stock-only editor. This proposed operation takes
the version from the form the user saw, even when the handler just loaded
the product. Stockroom's save also owns restock notifications.

```go
var stockParams = params.Permit(inventory.Products.InventoryCount)

func editStock(ctx context.Context, db record.DB, product inventory.Product,
    submittedVersion int64, values url.Values) (inventory.Product, error) {
    if product.LockVersion != submittedVersion {
        return inventory.Product{}, record.ErrStale
    }
    edited, err := stockParams.Apply(product, values)
    if err != nil {
        return inventory.Product{}, err
    }
    return inventory.SaveProductEdit(ctx, db, edited)
}
```

The operation checks the submitted version before casting. A second check during save
catches writes between load and save, including stale unchanged proposals.
Neither the ID nor the version is assignable through this selection.

Seven live [Rails expect](../rails/actionpack/lib/action_controller/metal/strong_parameters.rb)
cases agree on filtered scalar fields and whether the root survives filtering.
Rails leaves strings intact. Grail parses the permitted count as an integer
and rejects malformed or repeated scalars. A failed cast publishes no partial
edit. The view can redisplay the raw submission separately.

On PostgreSQL, omitting stock and submitting zero both produce a Go count
of zero before insert. With a computed default of abs(-7), the saved counts
must be 7 and 0 respectively. One presence bit for this field on the draft
preserves that distinction. The returned row needs only its revision.

In the original hand-written trial, casting two fields and computing assignments took 246 ns,
442 bytes and 10 allocations per edit. The earlier column list path took
306 ns, 560 bytes and 12 allocations. The hand-written operation took 96 ns,
200 bytes and 7 allocations with different validation rules. These single
runs exclude rendering, database work and loading a revision. Casting issues
no SQL. With generated revisions, casting two fields and computing a typed
diff took 291 ns, 472 bytes and 11 allocations on an Apple M5 Pro. This
measures inspection of changes. Save itself skips building that diff.

### One decoder for form and JSON scalars

The [internal selection](internal/params/params.go) visits only permitted
columns in declaration order. Expect constructs a draft and returns an
untracked zero value on failure. Apply preserves the original on failure.
Nullable replacements allocate fresh storage. A decoded JSON object can
distinguish omission, null and zero. Its caller owns duplicate-key detection
and size limits. Repeated HTML scalars fail, including hidden checkbox pairs.
The [scalar histories](internal/params/params_test.go) check 40 combinations
and the Stockroom default histories run through both databases.

The experiment replaces three local binding paths. It adds 238 framework
lines, removes 71 net lines from existing application trials and adds 64
lines of application fixtures and benchmarks. It introduces one selection
for application callers. Schema and Value are implementation details of
the trial. No production app or generated files changed, so this does not
measure the future cost of generating binders across a whole schema.

Three 300 ms runs on an Apple M5 Pro with GOMAXPROCS=3 gave these medians.
All exclude SQL, rendering, HTTP parsing and selection construction.

| Stockroom operation | ns | bytes | allocations |
|---|---:|---:|---:|
| Apply two permitted fields | 92 | 148 | 3 |
| Apply and inspect revision diff | 189 | 304 | 7 |
| Bind with explicit assignments and field metadata | 259 | 596 | 9 |
| Hand-written operation with different checks | 98 | 200 | 7 |

The presence test still matters for computed defaults. A bare record
cannot distinguish an omitted field from an explicit zero matching the
draft. The trial uses Create with assignments for that case. See D12.

### How far the field list goes

[Rails expect tests](../rails/actionpack/test/controller/parameters/parameters_expect_test.rb)
cover scalars, multiple roots, arrays, indexed children and free-form hashes.
The record selection covers matching attributes. The following cases still
need distinct evidence before claiming input parity.

* In live Rails, a user containing only an unpermitted id passes
  `require(:user).permit(:name)` with an empty result. `expect(user: [:name])`
  raises ParameterMissing. Keep the stricter rule for Expect. An operation
  allowing an empty patch must handle that intentionally.
* [Rails parses](../rails/actionpack/lib/action_dispatch/http/param_builder.rb)
  repeated scalar keys in order. A hidden 0 followed by a checked 1 yields
  1. Stockroom rejects duplicate scalars. Test checkbox pairs as a specific
  HTML convention before adding boolean binding. Keep repeated values
  available for lists. Test raw requests as well as prebuilt maps.
* [Campfire profiles](../once-campfire/app/controllers/users/profiles_controller.rb)
  include an upload, virtual password and separate challenge. Keep those
  in operation inputs. The account settings hash and indexed nested records
  need explicit shape and ownership checks. Filtering a child id gives
  no authority to modify it. See D4 and D6.
* JSON null, blank text, omitted fields and typed zero require distinct
  tests. Rails accepts false as a required scalar and rejects a blank
  scalar, while a permitted blank name inside a nonempty record survives.
  Keep transport decoding separate from validation of the resulting row.

### Defaults and explicit null

The [second private experiment](examples/store/inventory/defaults_experiment_test.go)
adds a test-only restock rule. The database supplies seven units and enables
the rule by default. An explicit null disables the threshold and zero means
empty stock. The same typed input supports insert and edit.

| Submitted units | Insert | Edit |
|---|---|---|
| omitted | omit assignment, read back database value | preserve existing value |
| null | assign SQL NULL | clear unless already null |
| zero | assign zero | write only when different |
| malformed | reject before SQL | reject before SQL |

A small independent model combines four threshold inputs with three boolean
inputs for both operations. All 144 histories run on each engine. Checks cover
returned values, durable rows, original values, version increments and stale
no-ops. This is scalar evidence. It says nothing about copying mutable blobs
or whether an HTTP endpoint should permit an empty submission.

The Rails probe persists omitted, null, zero and whitespace as 7, NULL, 0
and NULL. The Ecto probe starts from a nil schema field. Ordinary cast omits
an explicit nil from the changes map. With `force_changes: true` the nil is
present. These Ecto observations concern the changes map before SQL. Grail
can preserve intent until the operation chooses insert or update without
exposing a force flag. A request decoder must decide whether a blank string
is invalid, text or a request to clear the field.

[Generated compile tests](recordgen/source_test.go) reject cross-row fields,
wrong scalar types and wrong nullable pointer types. The same Arel column
type exposes `Null()` for both nullable and non-nullable storage. A left
join may also produce NULL for a required column. Keep request requiredness
in the operation, preserve the native database constraint, and evaluate
write-specific nullability with the generated table experiment. Do not infer
permission to clear a field from the existence of a SQL method.

### Campfire experiment

The [registration test](examples/campfire/registration_transaction_test.go)
delivers two verified links to the same address through the job queue. An
injected check constraint rejects session creation after token consumption,
user creation and membership grants. The transaction must preserve both
tokens and leave no new member, session or grant. Two independent PostgreSQL
transactions then start with different tokens and the same verified identity.
A barrier holds both after Begin until both have passed preparation. The
database unique constraint decides the winner. Exactly one token remains
usable, and it belongs to the failed signup.

This supports a small preparation result plus ordinary transaction control
flow. The barrier establishes overlapping transactions, without claiming a
specific lock wait or every possible schedule. The test checks the domain
error and durable state. It does not prove general callback ordering or
correct handling of arbitrary deferred constraints.

### Campfire table handles

At 5ce6d96, temporary Go overlays changed all eleven Campfire tables and
the callers in the chat package. Each method variant moved the 163 generated
package functions onto table handles. The number of exported package names
fell from 185 to 22, including the eleven model types. This counts names
visible at package scope. The methods still exist and need documentation.

| Campfire chat variant | Generated lines | Compile seconds | Archive MB | Symbols | Compose ns | Retained finder bytes |
|---|---:|---:|---:|---:|---:|---:|
| Existing package functions | 1,451 | 7.32 | 230.2 | 447,415 | 161 | 0 |
| Named global with value methods | 1,484 | 7.81 | 224.2 | 449,559 | 163 | 2,688 |
| Accessor returning the whole descriptor | 1,506 | 7.55 | 224.2 | 449,622 | 197 | 2,688 |
| Accessor with association methods and small operation receivers | 1,683 | 8.15 | 237.1 | 461,910 | 166 | 16 |

Same host and Go version as the earlier baseline. Compile times are medians
of three direct compiler invocations per variant with the same dependency
archives and three processors. The first three variants ran in rotating
order. The last ran separately. Times ranged from 7.30 to 8.63 seconds
overall, so these runs do not establish a compile speedup. Archive sizes
use decimal MB. Line counts use gofmt. The last prototype retained the
original association definitions privately and added a smaller view,
which duplicates some generated declarations.

Query timing covers an open room filter ordered by name and ID, limited
to 50, with repeated table selections. All four variants allocated 408
bytes in 12 allocations. Timings are medians of three 250 ms runs. The
callback measurement assigns the finder to an escaping function variable.
[UnreadHandler](examples/campfire/chat/notices.go) passes its finder to
Load immediately, so that number is a cost of retaining a callback, not
a measured per-job cost.

An accessor returning a value isolates replacements of individual fields.
Copying every association on every access made Rooms 3,336 bytes and Users
5,104 bytes. Returning associations via methods reduced those values to
528 and 544 bytes. An embedded zero-size operations type keeps bound Find
callbacks from retaining all those fields. The accessor trial used this syntax.

```go
rooms := chat.Rooms()
room, err := rooms.Find(ctx, db, id)
open, err := rooms.Where(rooms.Kind.Eq("open")).
    Preload(rooms.Messages()).Order(rooms.ID.Asc()).All(ctx, db)
```

The smaller variant also ran first setup, registration contention, room
administration, messages, message transactions and unread job rollback
against PostgreSQL, with callers in the web and test packages adapted.
This checks application behavior. Temporary source edits do not prove
that a generator handles arbitrary schemas. For example, the current
[reserved names](recordgen/query.go) allow a column named Find to shadow a
promoted method. Reserve operation names with the existing Column suffix
rule and diagnose collisions with an actual find_column or an association
before deciding on a generator change.

### Generated table handles in the applications

[D3](DECISIONS.md#d3-generated-operations-live-on-named-table-variables)
keeps named globals and field syntax. The generator embeds an unexported
zero-size receiver on each table. [Campfire](examples/campfire/chat/notices.go)
passes the promoted method directly to the job loader.

```go
return page.Message.Load(ctx, tx, Messages.Find)
```

The following runs used Go 1.27.3 on an Apple M5 Pro and three processors.
The baseline is de69130. Timings use three runs of `bin/bench-compile`.
They overlap, so treat the difference as noise.

| Campfire chat | Before | After |
|---|---:|---:|
| Exported generated package names | 185 | 22 |
| Generated lines | 1,484 | 1,517 |
| Compile seconds, median | 5.468 | 5.574 |
| Archive bytes | 184,144,586 | 186,766,928 |
| Symbols | 364,719 | 369,738 |
| Compose a room query | 384 bytes, 12 allocations | 384 bytes, 12 allocations |
| Retain a finder callback | 0 bytes | 16 bytes, 1 allocation |

A bound whole-descriptor finder retained 2,688 bytes in the same
[benchmark](examples/campfire/chat/handles_experiment_test.go). These
callback measurements force escape. They do not measure immediate calls.
All 163 generated operations remain available as methods. Application
production line count stayed flat. The generator lost 34 net lines.
Stockroom gained six generated lines and SQLite gained twelve. The same
stores execute the same statements with no extra database calls.

Both adapters reserve operation names. Negative compilation checks cover
mistyped keys, cross-model writes and the absence of unscoped keyed methods
on filtered relations. The generated stores retain key order, lock versions,
and the distinction between keyless tables and views.

### One row through the ordinary relation

In Rails, an unloaded `find_take` uses `limit(1).records.first` in
`activerecord/lib/active_record/relation/finder_methods.rb`. Grail can
also use its existing collection path. Preserve an explicit zero limit,
bound the SQL before reading, preload into the final slice and return
the address of its first element. Keep exact-one decoding for writes.
Passing the PostgreSQL build method into the reader avoided a measured
384-byte allocation when passing a full select through an interface.

| Measure | Before and after on the same checkout |
|---|---|
| Application and framework | Application unchanged. Removed 33 net framework lines including both special preload paths and the loading emptiness check. Added 75 net test and benchmark lines. |
| Public concepts and generated output | No change to callers, exported API, generated lines or generated bytes. |
| Compilation | Stockroom inventory, three direct compiler runs with cached imports and three workers. Median 1.52 s both ways. Archive 49,891,094 → 49,853,412 bytes. |
| PostgreSQL allocations | Stockroom product 32 → 32, with one subscriber 97 → 96. |
| SQLite allocations | Category 52 → 48, with two products and inverse pointers 193 → 188. |
| Statements | One bounded root query, one additional query for the collection. No inverse lookup when the parent can be reused. |
| Properties | Explicit order and offset survive. First defaults to primary key order. Take adds no order. Zero limit returns the native no-rows error. Child inverses point at the returned parent. |

Compare `BenchmarkProductFinder` in Stockroom and `BenchmarkCategoryFinder`
in the SQLite module with `-benchmem -count=3`. Each run uses a real database.
The small archive difference gives little reason to expect faster builds.

### Capturing generated revisions

For a table with a primary key, full reads and writes now capture the
persisted attributes on the fresh row before loading associations.
A copy shares the private revision. Editing a pointer, slice or nested
PostgreSQL value on the public row cannot change the revision. Copies of the
public fields still follow ordinary Go assignment rules. Compare column
values with the generated Diff method. Go equality on comparable models now
also compares revision pointers.

The [shared generated tests](recordgen/testdata/index_test.go) exercise
first, last, ordered keys, batches, preloads, individual writes and bulk
results on PostgreSQL and SQLite. [Native cases](recordgen/testdata/native_upsert_test.go)
mutate arrays, JSON bytes and polygon coordinates. Raw scans and projections
have no generated capture hook. No extra SQL or application setup is needed.
The snapshot adds one pointer per row and allocates a copy of the model plus
its mutable column storage. Empty association slots still occupy space.

[BenchmarkTimelineRevisions](examples/campfire/chat/handles_experiment_test.go)
isolates capture on 50 already decoded Campfire messages. On an M5 Pro with
three Go processors, no search vector cost 9,600 bytes and 50 allocations
per page. With 64 lexemes of one position each, copying each position slice
separately cost 171,200 bytes and 3,350 allocations. Packing the positions
into one buffer per vector reduced that to 158,400 bytes and 200 allocations.
Each term has its own bounded slice. These measurements exclude the database,
decoding and rendering. Generated files grew by 101 lines in Campfire,
12 in Stockroom and 32 in the SQLite example.

One in-place Campfire compile with Go 1.27.3 and GOMAXPROCS=3 produced
184,268,172 archive bytes and 371,562 symbols in 9.15 seconds. Verification
ran concurrently, so treat that time as a sample under load.

### Saving a proposal

The [generator](recordgen/save.go) now emits Save for keyed tables.
A New draft points at shared private defaults and owns its editable
attributes. A full scan points at its own snapshot. This distinction also
works for zero and caller-supplied primary keys. Untracked values return
an error before SQL pending [D11](DECISIONS.md#d11-should-save-accept-an-untracked-struct).
An update compares each writable field once, using the same equality as
Diff and the native column setter. Keys and managed versions come from the
revision. Creation still delegates defaults and timestamps to the existing
store. The explicit assignment APIs remain useful for computed defaults,
bulk writes and writes without a preceding read.

Rails [partial writes](../rails/activerecord/lib/active_record/attribute_methods/dirty.rb)
and [optimistic locking](../rails/activerecord/lib/active_record/locking/optimistic.rb)
inform the [two-reader comparison](record/revision_test.go). The generated
[engine tests](recordgen/testdata/index_test.go) explore every pair of
two-field edit masks, read the durable result, and check stale, unchanged,
nullable and composite-key cases. [SQLite](examples/sqlite/products_test.go)
retains a returned version across rollback and retries the original edit.
[Campfire](examples/campfire/chat/administration.go) keeps authorization and
membership updates around a single Save. [Stockroom](examples/store/inventory/product.go)
locks before deciding whether to notify subscribers. Its unchanged case
returns the locked value.

| Measure | Result |
| --- | --- |
| Production application lines | Stockroom −5, Campfire −2, SQLite +2 |
| Framework | +95 net Go lines including the generator. Two typed assignment helpers share comparison semantics with Diff. |
| Application concepts | New, Save and the row's revision. No separate edit object or implicit transaction. |
| Generated lines | Stockroom +51, SQLite +111, Campfire +302. The first version built a Diff before assigning and added 423 lines in Campfire. |
| Compile | One Campfire run per variant with Go 1.27.3 and three processors. Diff 5.73 s and 184,697,996 archive bytes. Direct comparison 5.63 s and 184,804,624 bytes. Timing too close to establish a speedup. |
| Allocations | [SQLite benchmark](examples/sqlite/products_test.go) on M5 Pro, one stock edit inside a transaction including RETURNING. Diff 6,136 bytes and 109 allocations. Direct comparison and hand-written Update both 6,080 bytes and 107 allocations at the median of three runs. |
| SQL | One INSERT or UPDATE with RETURNING. An unchanged Save issues one keyed SELECT to check the version and return current values. |

A draft cannot observe an assignment equal to an unknown default's Go
placeholder. The input trial still uses Create for that explicit case.
