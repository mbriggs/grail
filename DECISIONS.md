# Grail decision log

Use the [design principles](DESIGN.md#governing-principles) to evaluate alternatives. A resolved decision sets direction. The [coverage ledger](COVERAGE.md) records verified behavior.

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

### D5. Share a permitted request shape with the view

The controller owns the field selection. A scaffold can declare it once.
The view can use its Columns and Root for presentation. The operation
validates the resulting values for all callers. See [D12](#d12-declare-permitted-fields-in-the-controller)
for applying the selection to a draft or loaded record. The
[Stockroom trial](PERSISTENCE.md#permitted-input-on-a-record) checks
the submitted version before Apply. The write still checks the revision.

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

### D18. Reuse filters as typed predicates

Use a function returning a predicate for a condition. The caller keeps
the authorized relation and decides how to combine filters.

```go
q := u.roomMessages(roomID)
page := q.Where(afterMessage(anchor.CreatedAt, anchor.ID))
```

For ordering, limits or preloads, use an ordinary function taking a
relation, as in `ascendingPage(page)`. For a complete domain query,
use a function or method like `u.roomMessages(roomID)`. We removed
`Relation.Scope` from both adapters. The loop added a second way to
call functions and required closures for parameterized filters.

### D17. Inspect SQL directly on a relation

```go
q := inventory.Products.Where(inventory.Products.InventoryCount.Gt(0))
text, args, err := q.SQL()
```

The relation knows the database dialect. SQL compiles the main select
without executing it. Arel selects and projections use Build or BuildFor.
Use FirstQuery().Build(), BuildCount or BuildExists for PostgreSQL probes
and their dialect-specific builders for SQLite. All compilation failures
return an error, empty text and nil arguments. Remove the unchecked helpers.

### D14. Nullable PostgreSQL multiranges use nil slices

Generate scalar multiranges as pgtype.Multirange values. A nil slice
represents SQL NULL. A non-nil empty slice represents an empty set.
With pgx v5.13.0, scanning into a pointer field can panic in ScanIndexType
before the driver reads even a populated value. Arrays keep their existing
representation.

```go
row, err := Openings.Find(ctx, db, id)
if err != nil { return err }
row.Blocks = nil // Clear to SQL NULL. Use an empty slice for an empty set.
_, err = Openings.Save(ctx, db, row)
return err
```

Run `grail db:generate` and remove dereferences of nullable scalar
multirange fields. Use record.ChangeFor and record.Pluck for these values.
The [generated PostgreSQL tests](recordgen/testdata/association_test.go)
cover defaults, dirty tracking and round trips in text and binary formats.

### D11. Save requires a draft or a full record

Save accepts New drafts and full records returned by generated reads
or writes. A struct literal, JSON decode into a fresh value or custom
scan has no revision and fails before SQL. A missing
revision cannot distinguish a new record from a partially loaded persisted
one. Inferring intent from an ID would also mishandle caller-supplied keys.

```go
draft := Products.New()
draft.Name = "Tea"
saved, err := Products.Save(ctx, db, draft)
```

We rejected treating every untracked value as an insert, which would allow
`Products.Save(ctx, db, Product{Name: "Tea"})`. This saves one line but can
duplicate rows and overwrite literal defaults with omitted Go zero values.
Explicit Create and Update already work without a revision.

### D10. Inspect proposed edits before saving

Use the generated table's Changes method when the operation needs to know
which writable fields it edited. Act on the result only after Save succeeds.

```go
changes := Users.Changes(user)
saved, err := Users.Save(ctx, tx, user)
if err != nil {
    return err
}
if changes.Changed(Users.PasswordDigest) {
    return rotateSessions(ctx, tx, saved)
}
```

Save returns a fresh record with a clean revision. Keeping previous
revisions on every saved record would impose a cost even when unused.
The [Campfire regression](examples/campfire/profile_test.go) shows that
a refreshed row can include a concurrent password reset. Changes attributes
only the caller's edits. For actual transitions, compare a locked original
with the returned row using Diff. Keep authorization checks under lock,
as in [Campfire profiles](examples/campfire/chat/profile.go).

### D12. Declare permitted fields in the controller

```go
var edit = params.Permit(inventory.Products.Name, inventory.Products.InventoryCount)

// Start a draft
draft, err := edit.Apply(inventory.Products.New(), r.PostForm)

// Or edit a loaded product
edited, err := edit.Apply(product, r.PostForm)
```

The caller supplies the starting record. The [selection](params/params.go)
resolves its columns against existing db tags once and uses reflection
to address each selected field by index during binding. This removes
the need for a table method, generated binding switches or a constructor
on each model. The [Stockroom tests](examples/store/inventory/revision_input_test.go)
keep the submitted version separate and check presence for explicit zero
over a computed insert default. A failed Apply returns the original value.
Check the error before saving.

### D4. Separate partial edits from complete replacement

An edit leaves omitted children alone. Deletion requires explicit IDs.
A replacement declares the entire authorized collection. Reject a missing
collection before calling replacement. An explicitly empty replacement
clears only the authorized set. Never use a page of results as a complete set.

Example domain operations for two different requests follow.

```go
// Patch one page, keeping the rest.
err := order.EditLines(ctx, tx, edits, removeIDs, expectedVersion)

// Replace the full collection the caller can manage.
err := order.ReplaceLines(ctx, tx, completeList, expectedVersion)
```

A replacement policy hidden inside a shared editor makes a partial form
dangerous. Keep the choice visible at the call site. Check the parent
version for either operation when editing from a previous read.
The [private editor](record/nested_history_test.go) rejects unknown or
repeated IDs and tests competing replacements on both engines.
See the [live comparison](PERSISTENCE.md#nested-edits-need-explicit-deletion-semantics).

### D6. Enforce ownership in the write

A direct association supplies the foreign key on creation. An update
checks the owner, original key and any lock version in the same statement.
An unchanged Save must also check ownership on refresh. The controller
keeps the owner out of permitted input. Moving a child is a separate
operation. Keep Campfire’s transaction locks for authorization and
dependent writes.

The direct association API supports three alternative operations.

```go
messages := Rooms.Messages.For(room)
created, err := messages.Create(ctx, db, Messages.Body.Set(text))
updated, err := messages.Update(ctx, db, current, Messages.Body.Set(text))
saved, err := messages.Save(ctx, db, edited)
```

A prior scoped read can become stale. The [owner test](record/owner_test.go)
exercises creation, versioned edits and unchanged refreshes after transfer
on PostgreSQL and SQLite. The [Stockroom race](examples/store/lookup_test.go)
checks a transfer while PostgreSQL waits on a lock. Rails assigns owner
attributes in `ActiveRecord::Associations::ForeignAssociation`.
Grail also checks ownership at update time.

### D19. Keep single-record writes on direct associations

Generated reverse associations to keyed, writable children expose Create,
Update and Save on the immediate For or ForPtr result. Query composition
returns the ordinary relation. Through associations keep their link API.

```go
messages := Rooms.Messages.For(room)
recent := messages.Where(Messages.CreatedAt.Gt(since))
saved, err := messages.Save(ctx, db, edited)
```

A caller cannot invoke Save on recent. This avoids guessing how an
inequality should affect creation. Pass `messages.Relation` to helpers
requiring a concrete relation, as [Campfire search](examples/campfire/chat/search.go)
does. The [compiler tests](recordgen/association_test.go) check both adapters.

## Pending

### D13. Does Grail need a public rich-text attachment resolver?

Rails Action Text resolves embedded records in batches in
`actiontext/lib/action_text/content.rb`. Campfire's
`app/models/message/mentionee.rb` selects unique users from those records
and intersects them with room membership. Mention syntax, recipient rules
and notification timing belong to Campfire.

Start with an application operation such as

```go
doc, err := chat.ParseMessage(ctx, tx, verifier, input.Body)
```

Keep `richtext.Parse` unchanged. If a second attachment type would duplicate
parsing, escaping or batch resolution, compare the application code with
a shared hook such as

```go
doc, err := richtext.ParseWithAttachments(input.Body, resolve)
```

A hook could keep a single sanitizer and batch lookups, but would commit
Grail to a token and rendering contract. Defer that decision until the
trial shows what the applications share. Verify that forged references
cannot become trusted, plain messages need no lookup and multiple
references resolve in bounded queries.

The [two-type trial](examples/campfire/web/inline_test.go) resolves users
and custom emoji in one PostgreSQL statement. Rails accepts the Go-signed
GlobalIDs in the [comparison](examples/campfire/testdata/inline.rb).
Both preserve repeated slots and distinguish equal IDs across types.
Campfire needs membership for notifications, while emoji have no such
rule. Keep lookup in the application for now. The trial shares one walk
and adds no public API or production code. It compares plain labels and
recipients only. Revisit a sanitizer hook when preserving references
through editing and safe rendering would otherwise require parsing twice.

### D20. Which Rails capabilities should Grail own?

Proposed scope for the [roadmap](docs/roadmap.md). Keep common application
behavior testable even when an existing library supplies the implementation.

| Grail should cover | Leave configurable by applications or providers |
| --- | --- |
| Session rotation, revocation and request protection | Login methods, membership and authorization |
| Form binding, safe rendering, HTML and Turbo responses, asset URLs | Templates, browser controllers and JS bundlers |
| Attachment lifecycle, streaming and authorized retrieval | Storage backend, file policy and media processing tools |
| MIME composition, job delivery, test capture and inbound routing | Transport, provider credentials and recipient policy |
| Transactional jobs on PostgreSQL and SQLite | Engine-specific locking, worker topology and retry policy |

For example, a registration operation should be able to enqueue through the
same transaction on either engine. The application decides who gets mail.

```go
if user.ConfirmedAt == nil {
    return welcome.Enqueue(ctx, tx, user.ID)
}
return nil
```

This is illustrative. SQLite jobs and mail transport remain open work.
The [inventory trial](examples/sqlite/queue_test.go) supports a shared
transactional enqueue contract. Keep the worker implementation native.
Solid Queue's supervisor can fail orphaned executions. The trial instead
uses Grail's PostgreSQL redelivery rule for expired leases. This can repeat
external effects. The [storage code](internal/sqlitejob/queue.go) costs
72 lines, with no new public or generated code. Each enqueue, claim and
acknowledgement takes one SQL statement. The test adds a domain write and
transaction control at completion. This establishes semantics only.
Measure throughput, allocations and build impact before exposing a worker.
Owning more infrastructure increases deployment and compatibility costs.
Leaving all integration to each app repeats transactional and failure
handling. Start with the flows above and require a second caller before
generalizing provider interfaces.

Reserve names by responsibility before exposing new APIs. The existing
[mailbox](mailbox/mailbox.go) captures outbound deliveries in PostgreSQL.
Rails Action Mailbox routes inbound mail. Consider `mailer` for sending
and capture, `mailbox` for receiving. [Storage](storage/file.go) currently
provides filename and image helpers. Decide whether to move image processing
out before using `storage` for the attachment lifecycle. Defer renames until
the first delivery and attachment trials establish the package boundaries.

### D21. Should the SQLite example remain a separate module?

The [module trial](COVERAGE.md#sqlite-module-trial) found no driver isolation.
I recommend one module and keeping standalone scaffold tests. The application
still calls `products, err := inventory.Products.All(ctx, db)`. In the example
use `go run ../../cmd/grail db:generate --sqlite "$db"` like Stockroom.
Generated apps retain `bin/grail`. One module removes separate vet, race,
coverage, lint and Windows build invocations. Keep the SQLite required tests.

The nested module does exercise a newer SQLite driver. Preserve that comparison
in a generated app if supporting both versions matters. Both modules and
new apps now require Go 1.27. Either driver works with this minimum.

### D22. How should new installs acquire the job schema?

Prefer one clean pre-release schema for `grail g install job` if no
deployed application needs the old migration sequence. Inventory consumers
first. A squash can strand existing databases or cause migration version
collisions. If upgrades are required, test a transition with real pending
jobs before retiring the old path. Avoid maintaining two install schemas.

The repository has two consumers with their own copy of all 27 scripts,
[Stockroom](examples/store/db/migrate) and [Campfire](examples/campfire/db/migrate).
The [installer](cmd/grail/generate.go) copies embedded migrations and
[local delivery capture](mailbox/mailbox.go) relies on the original table.
No repository inventory can establish which released copies are deployed.
Keep the sequence until the owner confirms whether external upgrades matter.

[CLI tests](cmd/grail/job_install_test.go) run `g install job` and
`db:migrate`. One starts with an empty application. The other inserts a
version 1 payload, holds a row lock through a failed upgrade, checks the
version ledger and retries after release.
Both reinstall and check the applied files against the embedded sequence
before processing the original and a new job once, in order. These checks
cover the current sequence only.

The [single-script trial](COVERAGE.md#job-schema-baseline-trial) passed
fresh installation, a locked upgrade with queued work, and both example
apps. Keep the implementation of `finish_batch_v14` under a descriptive
name. Removing every versioned function broke Stockroom delivery.
[Reinstall trials](COVERAGE.md#reinstalling-into-an-existing-application)
showed that neither reusing the initial name nor choosing a new one
handles all three histories. If upgrades matter, keep existing app files
and have the job installer recognize the complete legacy sequence before
copying later upgrades. A partial history would need an explicit upgrade
path. A single matching filename cannot establish schema compatibility.

### D23. When should build cost block an abstraction?

Use the current 263 MB archive only for comparison in the structural
experiment. Establish fresh baselines on the selected representation with
fixed Campfire (14 tables) and 100-table schemas. Track schema and toolchain
changes separately. Do not reset the baseline at every commit.

Propose a review stop at 5% growth in a representative application's
package archive or a reproducible 5% rise in edit-to-test time. Compare
the same workload, toolchain and flags. Report repeated timings and host
load. An isolated slow run is inconclusive. Also compare cumulative growth
since the last accepted baseline so small changes cannot hide a trend.

For example, `Rooms.Messages.For(room).Save(ctx, tx, edited)` helped
enforce ownership in SQL. [D19](docs/record.md#direct-association-writes)
also grew the archive 7.2%. Under this proposal, compare a cheaper
representation preserving that guarantee before accepting the increase.
Document any exception with the measured alternative and the failure it
cannot prevent. A fixed megabyte limit would penalize larger schemas.
Calibrate on Campfire and the larger schema before automating any gate.

For D19, compare retaining `Rooms.Messages.For(room).Save(ctx, tx, msg)`
with `Rooms.Messages.WritesFor(room).Save(ctx, tx, msg)`. The
[separate accessor](docs/record.md#direct-writes-after-the-cost-review)
keeps the tested ownership checks and brings growth over the old D19
baseline down to 3.6%. I recommend trying to recover the same savings
without a second accessor before changing the application convention.

### D24. How should a dirty read handle the wrong field shape?

A generated SQLite inventory category changed both `ParentID` and `Name`.
Its diff listed both fields, yet these calls compiled and both reported false.

```go
d := inventory.Categories.Diff(&before, &after)
record.ChangeFor(d, inventory.Categories.ParentID).Changed()
record.NullableChangeFor(d, inventory.Categories.Name).Changed()
```

Both column types implement Set and Null. SQL nullability alone also cannot
select an accessor because some nullable PostgreSQL fields use Go values.
The [current contract](ACTIVE_RECORD.md) conflates a failed type assertion
with an absent change. This can silently suppress application work.

Keep `d.Changed(column)` for the common presence check. For code that needs
both values, one option is to return an error on a mismatched stored change
from the two existing accessors. An absent change still returns a zero
change and nil error. A sparse diff only knows the types of changed fields.

```go
parent, err := record.NullableChangeFor(d, inventory.Categories.ParentID)
if err != nil {
    return err
}
if parent.Changed() {
    return moveCategory(ctx, tx, parent.Before, parent.After)
}
```

This breaks callers and adds error handling. The [Campfire trials](docs/record.md#reading-typed-changes)
found that one inferred reader caught common mistakes, but selecting the
embedded numeric column bypassed the type check. Generating a getter per
field added 84 methods and changed the diff return types.

**Recommendation after measuring copies.** Keep `Changed`, `Any` and
`Names`. Remove both readers and `Change[V]`. Read typed fields directly
when both records are available, as Stockroom already does. When only the
edited record survives, consider one explicit baseline copy per table.

```go
if inventory.Categories.Changes(edited).Changed(inventory.Categories.ParentID) {
    before, ok := inventory.Categories.Baseline(edited) // proposed
    if !ok {
        return errors.New("missing category revision")
    }
    return moveCategory(ctx, tx, before.ParentID, edited.ParentID)
}
```

The [names-only experiment](docs/record.md#keeping-only-changed-names)
cut the allocation for a pending preview edit from 5 MiB to 64 bytes.
The proposed copy preserves access after an in-place edit. It costs 140
net generated lines across the examples and copies every tracked column
when requested. Callers holding only a diff would need to pass the
relevant values along with it. A baseline is an untracked comparison
value and can omit computed columns. Decide whether this tradeoff beats
the checked pair before changing callers.

### D25. Should explicit arel types use pointer row tags?

The [pointer trial](docs/record.md#pointer-row-tag-experiment) cut
Campfire's edit-to-test median by 22% and the 100-table archive by 30%.
Record values and generated column calls stayed the same.

```go
rooms := chat.Rooms.Where(chat.Rooms.Kind.Eq("open"))
var filter record.Predicate[chat.Room] = chat.Rooms.ID.Gt(10)
// Explicit low-level code in the trial
var pred arel.Predicate[*chat.Room] = filter
```

A pointer tag would break explicit arel types and change the FieldName
method needed to satisfy model attributes. It would also make the type
argument in low-level code look like the result type of a pointer scan.
[Moving 88 methods to functions](docs/record.md#moving-methods-in-real-queries)
made the application reach through a column to its embedded fields.
[Aliases](docs/record.md#preserving-explicit-types) retained existing
calls and explicit types. They also hid methods from go doc or required
an extra forwarding layer.

The [application migration trial](docs/record.md#migrating-explicit-row-tags)
left eight handwritten production lines needing pointer tags across
three apps after using existing record aliases. Explicit scalar subqueries
in tests also needed changes on both engines.

I recommend direct pointer tags for low-level arel types if we accept
the source break. Keep the generated API and record predicates unchanged.
That approach retained method discovery and saved 27.5% of chat archive
bytes without adding another layer. Moving methods as well saved more,
but required rewriting 30 calls in ten application files. If low-level
source compatibility takes priority, keep the current API while exploring
a smaller alias surface. Neither option is adopted.

### D26. Retire the fixed-name web.Flash map?

[Campfire](examples/campfire/profile_test.go) reproduced a profile notice
appearing in an account tab. Both screens consumed the same cookie.
Campfire now uses a fixed set of screen names with its existing cookie
helper. Stockroom checks a destination inside encrypted FlashStore data.

```go
// Campfire, fixed untrusted display code
profileAlert.set(w, r, "saved")

// Stockroom, encrypted application text
flash.Set("notice", notice{Path: path, Text: text})
```

I recommend removing web.Flash once we accept the source break. Its only
remaining repository caller is a proxy test. Keep FlashStore for encrypted
messages. If another app needs editable codes, compare sharing a named
cookie helper with keeping the short policy in the app. Neither approach
guarantees exactly-once delivery between tabs viewing the same screen.

### D27. How should an application port encrypted columns?

The [private URL trial](ACTIVE_RECORD.md#private-values-and-custom-types)
matches a Rails model's edit behavior using existing APIs. The application
owns the key ring, the meaning of a blank value and the plaintext comparison.

```go
fields, err := link.editTarget(keys, input)
if err != nil {
    return err
}
_, err = links.Update(ctx, tx, []any{link.ID, link.LockVersion}, fields...)
return err
```

I recommend keeping the operation explicit. The [offline import](record/encrypted_cutover_test.go)
uses Rails to decrypt existing rows and Grail to rewrite them in one
PostgreSQL transaction. It catches stale exports even when a raw update
preserves the version. It requires downtime and a trusted plaintext pipe.
A native Active Record codec would allow a rolling migration with both
applications sharing the column. That commits Grail to supporting Rails
message formats, compression, key providers and key rotation. Determine
whether simultaneous writers and deterministic lookups are required
before choosing a storage contract. Never treat a decryption failure as
a plaintext fallback.

### D28. Should applications share the HTML response preference helper?

Health and Campfire share a [private trial](internal/accept/accept.go).
External apps cannot import it. I recommend exposing the narrow comparison
in web if we keep HTML as the fallback for these endpoints.

```go
w.Header().Add("Vary", "Accept")
if strings.HasSuffix(r.URL.Path, ".json") || web.Prefers(r, "application/json") {
    return renderJSON(w, people)
}
return renderHTML(w, people)
```

The controller owns explicit paths and fallback behavior. The helper
would replace separate parsers for JSON and Turbo. It cannot distinguish
an HTML preference from a request that accepts neither representation.
If an API needs 406 or several alternatives, evaluate a selector returning
the chosen type and a match flag against that application first.
