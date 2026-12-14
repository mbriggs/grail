# Pending decisions

Record consequential changes to application code or compatibility here with a proposal, an example, a recommendation and the tradeoff. Routine extensions of existing behavior can proceed with regression tests.

## Resolved

D1. Grouped updates and deletes can use the existing relation methods when a filter and the complete primary key are present. See [grouped writes](AREL.md#grouped-writes) and the [Rails comparison](record/membership_rails_test.go).

D2. Keep explicit typed assignments for direct writes. Remove the public mutable
changeset and its setters. Reuse row comparisons for observation and saves.
Strong parameters select permitted input. Applications own operations
spanning several records. See the [comparison](PERSISTENCE.md#removing-the-mutable-patch).

### D7. Full records remember their persisted revision

Generated full reads and writes now capture revisions. Save works on both engines.
Full records carry an immutable snapshot of the attributes used by Save (D16).
Copies can share that snapshot. Associations stay out of it. Partial
projections, aggregates and plucked values need no tracking.

The caller edits ordinary fields and keeps the value returned by Save.
See D3 and D8 for table and execution syntax.

```go
revised := product
revised.Name = "Coffee"
saved, err := Products.Save(ctx, db, revised)
```

Save compares the proposal to its own revision and writes only changed,
writable columns. It leaves the proposal and its original intact. On success
the returned row includes database-generated values and a fresh revision.
Neither a later read nor a save through a different copy can replace the
original. A revision describes an observation and carries no commit guarantee.
There is no requirement for a session cache or automatic flush.

Optimistic locking follows the existing [schema convention](ACTIVE_RECORD.md).
The original key and version govern the write. Changing a public field cannot
redirect it or bypass the version check. With two copies of Tea at stock 5,
save Coffee through one and stock 10 through the other. Without locking,
both changes survive and the second save returns Coffee at 10. With a managed
`lock_version`, the second save returns `record.ErrStale` and the database keeps
Coffee at 5. Unversioned writes to the same field remain last writer wins.
Inventory arithmetic still needs atomic updates or appropriate locks.

Verify both histories on both engines, including stale unchanged submissions,
failed saves and rollback. Test that mutable attributes and values returned
by original-value inspection cannot alter the snapshot. Measure the extra
allocation and retained memory on Campfire timelines and batch reads.
Ordinary Go assignment still shallow-copies slices and pointers. The storage
layout remains open. See D9 for creation.

Compare Rails [dirty tracking](../rails/activerecord/lib/active_record/attribute_methods/dirty.rb)
and [optimistic locking](../rails/activerecord/lib/active_record/locking/optimistic.rb).

### D9. New records start with known literal defaults

Generated for common scalar literals. `New()` needs no database
handle. Populate literal defaults that the generator can represent faithfully.
Leave expressions, sequences, generated values and clocks to the database.
Save inserts a new draft and returns a persisted record with its own revision.

```go
product := Products.New() // inventory_count DEFAULT 10
product.Name = "Coffee"
product.InventoryCount = 0
saved, err := Products.Save(ctx, db, product)
```

An unchanged default can be omitted. Ordinary required writable fields
without defaults must still carry zero values on insert. Go cannot detect
an assignment equal to a placeholder. Keep typed Create assignments for
precise intent, including explicit zero over a computed default. Permitted
input must preserve presence through insertion. D5 covers sharing the
selection with a form.

The [creation trial](record/creation_test.go) compares a hand-written draft
with live Rails and exercises the existing stores on both engines. It covers
literal and computed defaults. Both adapters compile and run the
[generated draft checks](recordgen/testdata/index_test.go). Finite PostgreSQL
decimal defaults use exact arithmetic, including through nested domains.
[Array literals](ACTIVE_RECORD.md) cover empty arrays and common scalar
elements. More complex arrays still need a representation. Fixed dates and
timestamps use UTC values, with PostgreSQL rounding to the column precision.
Scalar PostgreSQL
enum defaults use the resolved type and its catalog labels. See [defaults and explicit null](PERSISTENCE.md#defaults-and-explicit-null).

### D5. The operation owns the permitted fields

Settled direction, internal trial under D12. Keep a named selection in application code. A scaffold can write it once.
Infer the parameter root from the model and allow an explicit override.
The controller selects fields and the view controls presentation. Proposed
syntax for Stockroom follows.

```go
var productParams = params.Permit(inventory.Products.Name, inventory.Products.InventoryCount)

// Create, after parsing the request
product, err := productParams.Expect(r.PostForm)
if err != nil {
    return err
}
saved, err := Products.Save(ctx, db, product)
```

Prefer a permitted field list that returns an ordinary record. A view can
consume the same list with `web.FormFor(productParams)`. Having the controller
define `web.FormFor(...)` directly would tie non-HTML callers to the renderer.
The [Stockroom trial](PERSISTENCE.md#permitted-input-on-a-record) also tests
`productParams.Apply(product, r.PostForm, submittedVersion)`. Prefer keeping
that last check in the versioned edit operation so simple input needs no
knowledge of locking. The conditional write still checks the loaded revision.

An alternative is an inline allowlist at each endpoint. It avoids a named
definition but duplicates the field list in the view. Prefer sharing the
selection when the request shape matches the form. Never let an empty
selection grant access, a hidden control authorize a field, or regeneration
expand the allowed input. Keep the submitted version separate.

Require checks the resulting value. Expect checks submission, including
unchanged zero. Preserve missing, null and malformed states separately.
Model invariants belong in SQL. Prefer operation messages over model
messages over generated defaults. See the [constraint trials](PERSISTENCE.md#inheriting-sql-constraints)
for ambiguous SQLite failures that must retain their native error.

### D3. Generated operations live on named table variables

Implemented for PostgreSQL and SQLite. Keep typed columns
and associations as fields. Group keyed reads and writes on the same table
handle. A record remains an ordinary value. D8 keeps context and database arguments explicit.

```go
product, err := inventory.Products.Find(ctx, db, id)
if err != nil {
    return err
}
saved, err := inventory.Products.Update(ctx, db, product.ID, product.LockVersion,
    inventory.Products.Name.Set("Coffee"))
```

Treat the generated variables as read-only. Go allows assignment to exported
struct fields. Keep request state and connection handles off the table.
A filtered relation must never silently discard its predicate to perform a
keyed operation. Reserve operation names using the existing Column suffix
and diagnose unresolved collisions at generation time.

The [Campfire measurements](PERSISTENCE.md#campfire-table-handles) show
185 exported package names became 22. See the [migration guide](ACTIVE_RECORD.md#what-changes-for-applications).

### D8. Pass context and the execution target separately

Use `ctx context.Context, db record.DB` for ordinary PostgreSQL operations.
The native pool, acquired connection, pgx connection and transaction all
satisfy the same interface. Require `pgx.Tx` when a caller must already
hold a transaction. Require a pool when work needs independent connections.
SQLite keeps its own database/sql handles and savepoints.

```go
func rename(ctx context.Context, db record.DB, id, version int64, name string) (Product, error) {
    return Products.Update(ctx, db, id, version, Products.Name.Set(name))
}
```

A session would make deadlines and cancellation harder to change independently.
The four-method interface costs custom adapters more than the old Query-only
contract. Keep smaller interfaces where a real caller requires them, including
Exec-only maintenance and BeginTx for explicit transaction options. The cache
continues to accept a Query-only adapter. See the [native handle tests](record/transaction_test.go).

### D15. Use Exists for both presence and absence

Both engines dropped Empty. Check the error before negating the result
of Exists. FirstN stays because Limit replaces the existing page bound.
SolePtr preserves inverse identity. Moving seven methods to package
functions saved only 1.27% of the Campfire chat archive. See the
[finder contract and measurements](docs/record.md).

### D16. Keep computed values on the public row

The private revision retains the original key, managed version and writable
attributes. Omit computed columns unless they participate in the primary
key. Preserve deep copies of mutable keys and writable values. Use Diff
on two full public observations to compare computed results.

Campfire saves 148,800 bytes per 50 messages in the
[64-lexeme trial](docs/record.md#revision-allocation-experiment).
This gives up recovering every original computed value from a single
edited record. Keep a separate observation when the operation needs it.

## Pending

### D17. Should SQL inspection always return an error result?

I recommend removing the two-result SQL helpers on selects, projections
and relations, including FirstSQL, CountSQL and ExistsSQL. Keep the
existing checked builders. For a Stockroom report this means one extra
Query call on the relation and a visible error path.

```go
q := inventory.Products.Where(inventory.Products.InventoryCount.Gt(0)).Query()
text, args, err := q.Build()
```

Use BuildFor(arel.SQLite) for SQLite, FirstQuery().Build() for a cap,
and BuildCount or BuildExists for probes. The short forms save a few
characters in diagnostics. They cannot explain an empty result. Commit
`6557989` prevents them from returning partial statements in the meantime.

### D18. Should relations expose Scope?

I recommend using ordinary typed functions. The same scoped relation can
pass directly into the next operation, as in Campfire's timeline.

```go
q := u.roomMessages(roomID)
page := beforeMessage(q, anchor.CreatedAt, anchor.ID)
```

Scope chains multiple unary functions conveniently, but callers need
closures to supply additional arguments. Both adapters implement the
same loop. The generated fixture can replace
`base.As("outside").Scope(withTags)` with `withTags(base.As("outside"))`.
No application in this tree relies on Relation.Scope. Either spelling
requires the function to preserve the caller's filters.

### D14. How should nullable PostgreSQL multiranges scan?

With pgx v5.13.0 a nullable `int8multirange` on a generated model can
panic on Find before decoding any data. To reproduce, remove `NOT NULL`
from `openings.blocks` in [TestAssociations](recordgen/association_test.go).
The generated field is a pointer to a slice-like pgx multirange. While
planning a scan into its address, pgx calls the value method
`ScanIndexType` on a nil pointer. Even a populated column triggers it.

I recommend using the pgx multirange directly for both nullable and
required scalar multiranges. The driver already distinguishes a nil
slice from a non-nil empty slice. Keep the column nullable for filters,
SQL writes and permitting input. Leave arrays of multiranges alone.

```go
row, err := Openings.Find(ctx, db, id)
if err != nil { return err }
row.Blocks = nil // SQL NULL
// To store an empty set instead
row.Blocks = pgtype.Multirange[pgtype.Range[pgtype.Int8]]{}
_, err = Openings.Save(ctx, db, row)
return err
```

This changes generated Go fields and breaks callers that dereference
them. Keeping the pointer convention would require an upstream pgx fix
or a connection-specific scan workaround for a built-in type. The former
preserves API consistency if it lands soon. Verify both text and binary
reads, empty and NULL round trips, defaults, Save and Pluck before
settling this. A required multirange is safe for applications whose
schema already rules out NULL.


### D13. How should rich text retain inline record references?

Campfire needs to distinguish a selected user from typed `@Ada`, including
when two members share a name. Rails Action Text verifies a signed GlobalID
and resolves attachments in batches in
`actiontext/lib/action_text/attachable.rb`.
Campfire then intersects those users with the message’s **current** room.
An edit keeps identity, a quote keeps text, and a later membership change
must affect notification recipients without rewriting history.

I recommend a trial of **one opt-in bulk resolver** alongside the existing
`richtext.Parse`. Keep the default sanitizer unchanged. For example, in a
Campfire write operation the proposed call would be

```go
doc, err := richtext.ParseWithAttachments(input.Body, func(tokens []string) (map[string]richtext.Attachment, error) {
    return chat.ResolveMentions(ctx, tx, verifier, tokens)
})
```

The parser owns escaping and restricts output to known markup. The application
verifies incoming tokens, loads canonical names in one query and supplies
stable record references and plain labels. Persist unsigned internal IDs
only after verification. Generate fresh signed tokens for editing. Keep
persisted references and incoming tokens distinct so a copied database ID
cannot forge a mention. Missing or invalid targets never notify. Ordinary
messages need zero resolver calls. A process restart or signing key rotation
must leave saved references readable.

The alternative is to keep the entire feature in Campfire, for example
`chat.ParseMessage(ctx, tx, verifier, input.Body)`, with its own tree walk
and a separate table of references. That can support indexed reverse lookup,
but duplicates part of the sanitizer and adds synchronization on edits.
Try the application behavior before committing to a public API. Check plain
text, quotes, duplicate names, forgery, rename, deletion, moves, membership
changes and query count. Revisit the abstraction with a second attachment
type before generalizing it.

### D12. Where does an operation declare permitted fields?

Both forms compile in the [Stockroom trial](examples/store/inventory/params_test.go).

```go
var edit = Products.Permit(Products.Name, Products.InventoryCount)
// Alternatively
var edit = params.Permit(Products.Name, Products.InventoryCount)

product, err := edit.Apply(product, r.PostForm)
```

Prefer the table method. It keeps the binding switch private and the
controller needs only the inventory package. It also reserves another name
on generated tables, so check column collisions in generation. The package
function infers Product from the columns but needs an exported GrailParams
method on each record to discover the root, constructor and binder. Either
way, a single selection can feed multiple renderers. Ship only one spelling.
The trial keeps explicit assignments for submitted zero values where the
database computes a default that New cannot know.

### D11. Should Save accept an untracked struct?

The implementation currently accepts New drafts and full generated reads
or write results. A struct literal, JSON decode into a fresh value or custom
scan has no revision and fails before SQL. Keep this restriction. A missing
revision cannot distinguish a new record from a partially loaded persisted
one. Inferring intent from an ID would also mishandle caller-supplied keys.

```go
draft := Products.New()
draft.Name = "Tea"
saved, err := Products.Save(ctx, db, draft)
```

The alternative is to treat every untracked value as an insert, allowing
`Products.Save(ctx, db, Product{Name: "Tea"})`. This saves one line but can
duplicate rows and overwrite literal defaults with omitted Go zero values.
Explicit Create and Update already work without a revision.

### D10. How should an operation inspect its last write?

Campfire starts a new session when this save changed the password digest.
A diff between a stale original and the returned row can wrongly attribute
a concurrent password reset to a profile edit. See the [two-reader trial](PERSISTENCE.md#two-readers-and-one-partial-write).

Prefer keeping Save's ordinary return type. For Rails-style dirty callbacks,
first try reusing the proposal's typed diff after success. Example syntax
for an operation where the digest is an ordinary writable column follows.

```go
changes := users.Changes(edited)
saved, err := users.Save(ctx, tx, edited)
if err != nil {
    return err
}
if changes.Changed(users.PasswordDigest) {
    return startSession(ctx, tx, saved)
}
```

This answers which attributes the application changed. It cannot tell
whether a trigger altered the result or a concurrent writer already set
the same value. For actual transitions, compare a locked preimage to the
returned row in the transaction, as Stockroom does. Alternatively, a
write-specific result could include the final assignment set, including
automatic stamps and version increments. Try that only if operations need
it. Avoid keeping a chain of previous revisions on every record.

### D4. What can an omitted child mean?

*Recommendation.* Explicit patch by default. Make replacement a separately
named, authorized operation over a complete set. Never infer destruction
from an absent or empty slice. Proposed application code follows.

```go
err := order.EditLines(ctx, tx, edits, removeIDs, expectedVersion)
err = order.ReplaceLines(ctx, tx, completeList, expectedVersion)
```

These are alternative requests. A single nested builder with an on-replace
policy is shorter, but hides a destructive decision from callers with only a
page of children. Require a version for both operations when the form is
based on a previous read. The [private editor](record/nested_history_test.go)
rejects unknown or repeated IDs and tests competing replacements on both
engines. See the [live comparison](PERSISTENCE.md#nested-edits-need-explicit-deletion-semantics).

### D6. Where should association writes enforce scope?

Prefer applying the scope to the write itself. Keep the permitted fields
independent of the parent key. Proposed caller syntax follows.

```go
messages := Rooms.Messages.For(room)
saved, err := messages.Create(ctx, db, input)
saved, err = messages.Update(ctx, db, current, input)
```

A table-only update by primary key is simpler but a prior scoped read can
become stale. Campfire currently locks the conversation and message inside
one transaction. Keep those locks for authorization and dependent writes.
For a direct update require the owner filter, key and any version in the
same statement. Creation can inherit equality values but cannot generally
enforce arbitrary predicates. [Direct bulk writes](AREL.md#scoped-execution)
now retain the owner check on both engines. [Two PostgreSQL connections](examples/store/lookup_test.go)
show why a subquery listing candidate IDs is insufficient after a transfer.
SQLite uses the parent comparison inside the statement. Returning a single
saved row, version checks and creation policy remain separate choices.
