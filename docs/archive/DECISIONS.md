> **Historical record.** This document describes an earlier checkout. For current contracts see the [package map](../../DESIGN.md#system-map) and [Guides](../../examples/guides).

# Grail decision log

Use the [design principles](../../DESIGN.md#governing-principles) to evaluate alternatives. A resolved decision sets direction. The [coverage ledger](https://github.com/mbriggs/grail/blob/d5bbce92/VERIFICATION_MATRIX.md) records verified behavior.

Record consequential changes to application code or compatibility here with a proposal, an example, a recommendation and the tradeoff. Routine extensions of existing behavior can proceed with regression tests.

Paths marked `PG/` refer to the historical PostgreSQL Campfire prototype
under `internal/campfirepg/` at `516acf76`. For example, read `PG/PORT.md`
with `git show 516acf76:internal/campfirepg/PORT.md`. Run commands that
name that directory at the same revision.

## Resolved

D1. Grouped updates and deletes can use the existing relation methods when a filter and the complete primary key are present. See [grouped writes](AREL.md#grouped-writes) and the [Rails comparison](../../record/pg/membership_rails_test.go).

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

Compare Rails [dirty tracking](../../../rails/activerecord/lib/active_record/attribute_methods/dirty.rb)
and [optimistic locking](../../../rails/activerecord/lib/active_record/locking/optimistic.rb).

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

The [creation trial](../../record/pg/creation_test.go) compares a hand-written draft
with live Rails and exercises the existing stores on both engines. It covers
literal and computed defaults. Both adapters compile and run the
[generated draft checks](../../recordgen/testdata/index_test.go). Finite PostgreSQL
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
Model invariants belong in SQL. Operations supply user-facing validation
messages. See [D53](#d53-where-should-sql-failures-become-input-errors)
for the limits of inferring messages from database errors.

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
continues to accept a Query-only adapter. See the [native handle tests](../../record/pg/transaction_test.go).

### D15. Use Exists for both presence and absence

Both engines dropped Empty. Check the error before negating the result
of Exists. FirstN stays because Limit replaces the existing page bound.
SolePtr preserves inverse identity. Moving seven methods to package
functions saved only 1.27% of the Campfire chat archive. See the
[finder contract and measurements](../record.md).

### D16. Keep computed values on the public row

The private revision retains the original key, managed version and writable
attributes. Omit computed columns unless they participate in the primary
key. Preserve deep copies of mutable keys and writable values. Use Diff
on two full public observations to compare computed results.

Campfire saves 148,800 bytes per 50 messages in the
[64-lexeme trial](../record.md#revision-allocation-experiment).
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

### D13. Preserve rich-text references and let applications resolve them

Grail owns parsing, sanitization, signature verification, preservation of
inline references through editing, safe HTML output and plain-text conversion.
Applications resolve records in batches, enforce access, render each type
and choose notification recipients. A valid signature alone grants no access.

For example, Campfire can collect user and emoji references when parsing a
message, look them up together and intersect mentions with room membership
before notifying anyone. Repeated mentions keep their positions in the
message while the recipient list contains each eligible user once.

The two-type trial (`PG/web/inline_test.go`) used one query
and Rails accepted the Go-signed GlobalIDs (`PG/testdata/inline.rb`).
It compared labels and recipients only. Keep `richtext.Parse` unchanged
while testing the full Campfire edit and render cycle. Choose the public
API once the trial shows where the sanitizer and application need to
exchange verified references.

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
multirange fields. Read these fields directly or use record.Pluck.
The [generated PostgreSQL tests](../../recordgen/testdata/association_test.go)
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
The Campfire regression (`PG/profile_test.go`) shows that
a refreshed row can include a concurrent password reset. Changes attributes
only the caller's edits. For actual transitions, compare a locked original
with the returned row using Diff. Keep authorization checks under lock,
as in Campfire profiles (`PG/chat/profile.go`).

### D12. Declare permitted fields in the controller

```go
var edit = params.Permit(inventory.Products.Name, inventory.Products.InventoryCount).Must()

// Start a draft
draft, err := edit.Apply(inventory.Products.New(), r.PostForm)

// Or edit a loaded product
edited, err := edit.Apply(product, r.PostForm)
```

The caller supplies the starting record. The [selection](../../params/params.go)
resolves its columns against existing db tags once and uses reflection
to address each selected field by index during binding. This removes
the need for a table method, generated binding switches or a constructor
on each model. The [Stockroom tests](../../examples/store/inventory/revision_input_test.go)
keep the submitted version separate and check presence for explicit zero
over a computed insert default. A failed Apply returns the original value.
Check the error before saving.

[Stockroom](../../examples/store/web/controllers/product_updates_controller.go) passes the permitted edit into
the transaction. [Campfire](../../examples/campfire/web/controllers/account/accounts_controller.go) applies its
selection to a zero value with `web.Permitted`. Both keep HTTP out of
params. See [D116](#d116-how-does-a-write-accept-json-and-forms).

Stockroom applies the parsed values to the version-checked row inside
the transaction. This holds the lock during scalar conversion but avoids a
second product read. A complete input would normalize an omitted name.
The HTML editor still needs raw strings for redisplay and uses D44.

Retire `Selection.Columns`. Stockroom and generated editors declare
controls in display order with their own labels and control types.
They use `selection.Key(column)` to check permission. Returning a second
list of untyped attributes served no renderer. A caller building controls
from a list can retain the slice passed to `Permit`.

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
The [private editor](../../record/pg/nested_history_test.go) rejects unknown or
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

A prior scoped read can become stale. The [owner test](../../record/pg/owner_test.go)
exercises creation, versioned edits and unchanged refreshes after transfer
on PostgreSQL and SQLite. The [Stockroom race](../../examples/store/lookup_test.go)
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
requiring a concrete relation, as Campfire search (`PG/chat/search.go`)
does. The [compiler tests](../../recordgen/association_test.go) check both adapters.

### D20. Grail owns conventions and lifecycle

Deliver Rails capabilities through [framework packages, generators and
integrations](../../DESIGN.md#scope-and-non-goals). This sets scope. The
[coverage ledger](https://github.com/mbriggs/grail/blob/d5bbce92/VERIFICATION_MATRIX.md) records what works today.

| Grail provides | Applications or providers choose |
| --- | --- |
| Session rotation, revocation, cookies and request protection | Login methods, membership and authorization |
| Form binding, permitted inputs and validation integration | Request shapes and business rules |
| Safe rendering, layouts, partials, helpers, Turbo frames and streams | Templates and browser interactions |
| Asset URLs, fingerprinting and invalidation | Bundlers and frontend tooling |
| Attachment lifecycle, streaming and signed access | Storage backend, access policy and media processing tools |
| Outbound MIME composition, delivery jobs, previews and test capture | Transport, credentials and recipients |
| Inbound routing and processing lifecycle | Message handling |
| Transactional jobs on PostgreSQL and SQLite with native locking | Worker topology and application retry policy |

Follow Rails' authentication generator for workflows that applications
customize. Generate editable session and password reset handlers that use
shared cookie and request protection. The application owns those files
after generation. Keep schema-derived records separately regenerable.

Reserve `mailer` for outbound delivery, `mailer/deliveries` for capture, `mailbox` for inbound
mail and `storage` for attachments. [Local capture](../../mailer/deliveries/capture.go)
stores one outbound message per PostgreSQL job. Both examples retain
their `mailbox` command to inspect those deliveries.

For example, a registration operation should be able to enqueue through the
same transaction on either engine. The application decides who gets mail.

```go
if user.ConfirmedAt == nil {
    return welcome.Enqueue(ctx, tx, user.ID)
}
return nil
```

See [SQLite queues](../../job/sqlite/queue.go) and [mail delivery](../../mailer/README.md) for the shipped boundaries.
The [inventory trial](../../examples/sqlite/queue_test.go) supports a shared
transactional enqueue contract. Keep the worker implementation native.
Solid Queue's supervisor can fail orphaned executions. The trial instead
uses Grail's PostgreSQL redelivery rule for expired leases. This can repeat
external effects. The [storage code](../../job/sqlite/lease.go) costs
90 lines at 9aad7be including renewal and release, with no new public or generated code. Each enqueue, claim and
acknowledgement takes one SQL statement. The test adds a domain write and
transaction control at completion. This establishes semantics only.
Measure throughput, allocations and build impact before exposing a worker.
Owning more infrastructure increases deployment and compatibility costs.
Leaving all integration to each app repeats transactional and failure
handling. Start with the flows above and require a second caller before
generalizing provider interfaces.

### D21. Use one Go module for Grail and its examples

Move `examples/sqlite` into the root module. Use Go 1.27 and a single
SQLite driver version. Run verification once from the root, retaining
the required SQLite tests. Keep standalone generated apps as the test
of external consumption. They still use `bin/grail`. In the example use
`go run ../../cmd/grail db:generate --sqlite "$db"` like Stockroom.

The [module trial](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#sqlite-module-trial) found that either
layout compiles the same 12 pgx packages. Driver isolation is a separate
package design question. The example will stop exercising a second
driver version by default.

### D22. Ship one pre-release job schema

Until 1.0, Grail can require a fresh database when a baseline changes.
Squash the 27 job migrations into one script for `grail g install job`.
Replace the copies in Stockroom and Campfire. Retire obsolete functions
and test incremental upgrades from the new baseline. We can squash again
before 1.0. The installer must never reset an existing database itself.

The [single-script trial](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#job-schema-baseline-trial) showed
that Stockroom still needs the logic in `finish_batch_v14`. Keep it under
a descriptive name. [Reinstall trials](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#reinstalling-into-an-existing-application)
showed why a renamed script cannot safely upgrade existing histories.
The [shipped baseline](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#shipped-job-baseline) preserves the live helper and guards rollback.

### D23. Use build costs to guide review

Treat growth around 5% in package archive size or reproducible edit-to-test
time as a reason to investigate. Use judgment at any size. A smaller cost
can accumulate across changes, and a larger one can earn its place through
correctness or simpler application code. No automatic cutoff applies.

Use the [D25 baselines](record.md#pointer-tag-baseline) for Campfire
and the 100-table schema. Compare individual and cumulative changes using the
same toolchain and flags. Repeat timings and report host load. Track schema
and toolchain changes separately.

For example, [D19](record.md#direct-association-writes) grew the old
Campfire archive by 7.2%. A [separate accessor](record.md#direct-writes-after-the-cost-review)
reduced growth to 3.6% and preserved the tested ownership checks. Keep
`Rooms.Messages.For(room)` for reads and writes. The measured savings
do not justify a second `WritesFor` accessor.

### D24. Keep changed names and copy the original on demand

Keep `Changed`, `Any` and `Names`. Remove `ChangeFor`, `NullableChangeFor`
and `Change[V]`. Choosing the wrong reader can silently report no change.
Read typed fields directly when both records are available. After an
in-place edit, request the original only when its values matter.

```go
if Users.Changes(user).Changed(Users.ManagerID) {
    original, ok := Users.Original(user)
    if !ok {
        return ErrUntracked
    }
    return notifyManagers(ctx, tx, original.ManagerID, user.ManagerID)
}
```

Generate `Original(row) (T, bool)` on tracked tables. Return an independent,
untracked copy of the last revision, or the initial defaults for a draft.
Omit associations and non-key computed fields. An untracked input returns
false. Mutating the copy must leave the private revision intact. For a
concurrent database transition, follow D10 and compare a locked original
with the saved result.

The [names-only trial](record.md#keeping-only-changed-names) reduced
a preview edit diff from 5 MiB to 64 bytes. Requesting the original still
copies every tracked field, including attachments.

### D25. Use pointer row tags in arel

Use `*T` for the low-level arel row tag so the compiler can share more
implementations across models. Preserve the generated API, query methods
and value-based record predicates. Rows still scan into values.

```go
rooms := chat.Rooms.Where(chat.Rooms.Kind.Eq("open"))
var filter record.Predicate[chat.Room] = chat.Rooms.ID.Gt(10)
var pred arel.Predicate[*chat.Room] = filter
```

Accept the source break for explicit arel types. Adapt FieldName while
preserving typed model attributes. The [application trial](record.md#migrating-explicit-row-tags)
required eight handwritten production lines to change across three apps.
The [pointer trial](record.md#pointer-row-tag-experiment) reduced
Campfire archive bytes by 27.5%, median edit-to-test time by 22% and
100-table archive bytes by 30%. [Aliases](record.md#preserving-explicit-types)
obscured method discovery or required forwarding code.
[Moving methods to functions](record.md#moving-methods-in-real-queries)
required more application changes.

### D26. Retire the fixed-name web.Flash map

Remove `web.Flash` and accept the source break. Keep `web.FlashStore[T]`
for encrypted, typed messages. Campfire can keep its screen-specific
display codes in application code.

[Campfire](../../examples/campfire/web/profiles_controller_test.go) reproduced a profile
notice appearing in an account tab when both screens consumed the same
cookie. Rails sweeps messages on the next participating request. Keep
that lifecycle in Load and Commit. For a destination message, FlashStore.Redirect
validates one target for both Location and the cookie. Take matches the
escaped path. Campfire uses TakeFor when a room finishes a redirect
through `/`. Two tabs visiting the same screen can still read the message.

Stockroom drops a four-line helper. Campfire keeps its alert and notice
constructors. Both drop a second declaration of the destination. Web adds
25 production lines and one net public method. Generated code and SQL
are unchanged. Build and allocation costs are unmeasured.

### D27. Keep encrypted column migrations application-owned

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

Keep encryption explicit in the domain operation. Shared ciphertext during
a rolling Rails migration is optional. Accept compatibility where it comes
cheaply through existing primitives. Skip a dedicated Active Record codec
and any storage contract driven solely by simultaneous Rails and Go writers.
A decryption failure must never trigger a plaintext fallback.

The [offline trial](../../record/pg/encrypted_cutover_test.go) used Rails to decrypt
a small table and Grail to rewrite it in one PostgreSQL transaction. It
caught stale exports even when a raw update preserved the version. It
requires downtime and a trusted plaintext pipe.

### D28. Negotiate among the formats a controller offers

Use one explicit selector for HTML, JSON, Turbo Streams and custom media
types. The first offer is the default when the client has no preference.
Respect Accept quality weights, exclusions and wildcards. Preserve a
distinct no-match result so the controller can return 406. Rendering and
fallback policy belong to the controller.

In a controller, use `c.Negotiate(web.HTML, web.JSON)`. The controller
stages `Vary: Accept` once, preserving other fields and wildcards as
Rails does in `_set_vary_header`. Only Accept affects Grail's selector.
Stockroom and Campfire keep different rejection bodies and status
policies. A plain HTTP handler owns its headers.

```go
w.Header().Add("Vary", "Accept")
switch web.Negotiate(r, web.HTML, web.JSON) {
case web.HTML:
    return renderHTML(w, people)
case web.JSON:
    return renderJSON(w, people)
default:
    w.WriteHeader(http.StatusNotAcceptable)
}
```

[Negotiate](../../web/README.md#response-formats) replaces the private HTML
comparison in Health and Campfire. It returns an offered media type or
the empty string. It does not infer a routed format.

### D30. Return typed view data from request-scoped controllers

Keep HTTP handlers as the server and middleware boundary. A conventional
controller gets a fresh instance per request and embeds `web.Controller`,
by value, directly or through a value-embedded application controller.
[Copying a pointer parent](view-study.md#request-dispatch-trial)
would share the request between instances. Pass context explicitly.
An action can return typed data for its implicit view. That value becomes
`data`. The [controller is available as view](#d38-expose-the-request-controller-as-view).
Keep direct HTTP handlers available.

Illustrative signatures, with a validated ID prepared before dispatch:

```go
type ProductsController struct {
    ApplicationController
    ID int64
}

func (c *ProductsController) Show(ctx context.Context) (inventory.Product, error) {
    return inventory.Products.Find(ctx, c.DB, c.ID)
}
```

A view with several variables can receive an action-specific struct.
For example, `ProductShow` can carry the product, categories, suppliers,
price and edit permission. This avoids accumulating unrelated fields
across actions. Return an error
to skip implicit rendering. [Public dispatch](../../web/controller.go) uses
`web.Action(base, (*Products).Create)` at registration or `web.Dispatch`
with an already prepared controller. Use `web.Page("products/show", (*Products).Show)`
and bind its Run method for typed HTML (D48).

### D31. Return explicit responses for dispatch after the action

When an action chooses a redirect, a different view or a specific status,
return a response value and an error. Keep D30's typed result for implicit
rendering and ordinary HTTP handlers for direct access to the writer.

Illustrative syntax for a Stockroom create action:

```go
func (c *ProductsController) Create(ctx context.Context) (web.Response, error) {
    form, input := c.ProductForm()
    if !form.Valid(input.Validate()) {
        return web.Render(c, "products/new", form, http.StatusUnprocessableEntity), nil
    }
    product, err := input.Save(ctx, c.DB, 0)
    if err != nil {
        return nil, err
    }
    return c.Redirect(c.Paths.Show(product.ID)), nil
}
```

The dispatcher executes the response once the action succeeds. An action
error skips the proposed response. Prepare buffered views before committing
headers so a render failure can still produce an error response. This adds
one response concept and gives implicit and explicit views a shared place
to handle cookies, flash and headers. A `web.Response` writes to a staged
writer and returns an error. Stockroom stages its typed flash before redirecting.
D48 supplies the named render with an explicit request receiver.

### D32. Select HTML layouts by convention

For an HTML page, look for the controller's layout, then follow its
embedded controller chain back to the application layout. Stockroom's
`ProductsController.Show` uses `views/layouts/products` when present
and otherwise falls back to `views/layouts/application`. Adding the
products layout changes every conventional product page without edits
to the actions.

Allow a controller to choose a layout explicitly. An individual response
has the final say and can omit the layout entirely, as Campfire does
when loading another page of messages. Keep lookup independent of the
template engine.

Bind a required layout to a typed page with `Page(...).WithLayout(path)`.
Like Action View's explicit layout selection, it overrides discovery.
The sign-in form and its rejected submissions share a layout. Showing
the signed-in account still uses conventional lookup. Registration and
reload validate the named layout before serving requests.

### D33. Let pages and partials contribute named content to layouts

Render the page and its partials before the layout. A contributor can
set a named section or append to it in render order. The layout yields
the body and named sections wherever it needs them. Keep contributions
local to the request. Applications choose the section names.

For example, Campfire's room page adds metadata to the head, its
navigation partial supplies the nav and its composer supplies the
footer. Neither partial needs to pass markup back through the room's
view data. This requires buffering the page before emitting the head.

Treat the title as plain text with replacement semantics. A controller
can call `c.Title(product.Name)` or a view can set it directly. The
layout owns the default, branding and escaping. Template syntax remains
open.

### D34. Validate reloadable views before serving them

Allow dynamic template evaluation. Validate supported fields, helper
signatures and types against the action's declared data at startup and
on reload. Reject invalid views before publishing them. A failed edit
should identify the template location and leave the last good version
available. Under `grail server`, controllers show the error instead, because
the browser can now display it. Changing markup or calling an existing helper should avoid
rebuilding the application. Changing Go helper code requires a rebuild.

Applications need the same extension mechanisms Grail uses. For example,
a Stockroom helper could supply a local form builder. Illustrative syntax:

```jinja
{% render "editor", view.ProductForm(data) as form do %}
    {{ form.Text("name") }}
{% end %}
```

Dynamic evaluation trades Go compiler checks for view validation and
can add work per render. Measure helper calls inside collections against
direct Go and compiled templates, including allocations and concurrent
HTTP throughput. The [view study](view-study.md) informs this
choice. Engine, syntax and helper signatures remain open.

[Development reloads](../../web/README.md#development-reloads) follow Rails’
Action View initializer. Once selects reloading by environment. Grail’s
CLI sets the switch and `web.MustLoadApplicationViews` selects the source
at startup. The generated shop and Campfire each drop 18 formatted lines
and three imports. One startup helper adds 24 framework lines, including
imports. Both loaders remain available for custom paths and diagnostics.
No extra queries or per-request work. Build size, time and startup
allocations are unmeasured.

Check the bytes of the
last compilation's dependencies on each snapshot, including absent
layout candidates. This catches equal-size edits within a filesystem
timestamp tick. Track rejected inputs so a syntax error reports once
until a relevant edit. Keep current requests pinned and report errors
outside the compiler lock. A [small measured cost](view-study.md#development-snapshot-cost)
on local requests avoids a watcher lifecycle and platform-specific events.
The regular loader keeps the atomic read path.

### D36. Reserve data for the current view input

In an implicit view, `data` is the value returned by the action. For an
explicit render or a partial, it is the value passed by the caller. A
product view reads `data.Name`. A view receiving a struct with a Product
field reads `data.Product.Name`. Neither case needs a type declaration or
an inferred variable name.

```jinja
{% for product in data %}
  {% render "product", product %}
{% end %}
```

Here `data` stays the collection throughout the loop. Inside the product
partial, `data` is one product. Caller locals do not cross that boundary.
Loops, blocks and helpers cannot bind the name `data`. Call registered
helpers by name and methods through their receiver. Reject bare field
names at load time. The extra prefix makes the source of a value clear
even when a helper and a field share a name.

### D37. Require boolean conditions in views

Check `if` and `else if` at load time using Go's boolean rules, including
short-circuit evaluation of `&&` and `||` when rendering. Use explicit
checks such as `data.Discount != nil` and `len(data.Subscribers) > 0`.
An empty collection can still take the `else` branch of a loop.

Give complex predicates names in Go. A Campfire view can use
`{% if data.ShowLatestLink() %}` to combine anchor, search and pagination
state. Keep presentation choices on the view data and domain predicates
such as Stockroom's `Product.InStock()` with the domain. This costs a few
extra characters for simple checks and prevents implicit tests of prices,
optional booleans and always-true struct values.

### D38. Expose the request controller as view

During HTTP rendering, `view` is the request's controller. Layouts, loops and nested
partials keep the same instance even when a partial receives new
`data`. Use exported fields and methods, including those promoted by
ordinary Go embedding. Put shared request helpers on ApplicationController and
specialized helpers on the controller that uses them.

```jinja
{% if view.SignedIn() %}
  <p>Welcome, {{ view.CurrentUser.Name }}</p>
{% end %}
<p>{{ view.StockStatus(data) }}</p>
```

This removes the separate view hierarchy, factories and registration
lists for ordinary helpers. Treat templates as trusted application
code. Exported controller dependencies and methods can be reachable.
Keep infrastructure private where practical. Apply ordinary argument
checks without injecting a context or filtering methods by signature.
Revisit a diagnostic or restriction for context-taking methods if
application experience shows a problem.

### D39. Render partials by name

Use the short form inside templates. Supply a body with `do`.

```jinja
{% render "products/product", product %}

{% render "shared/card", "Inventory" do %}
  {% render "products/table", data.Products %}
{% end %}
```

The card receives the title as `data`. Its `{% yield %}` runs the body
with the caller's data and locals. A conditional can skip the body.
Keep the same `view` throughout. The [wrapper trial](view-study.md#wrapper-partials)
tested this behavior with an earlier `block` spelling. The spelling for
binding a builder in the body remains open.

Allow the same partial to be rendered from a helper or returned by a
controller action. Keep full page layout selection separate.

### D40. Scaffold ApplicationHelper and accept ordinary Go receivers

The renderer accepts an ordinary Go value as `view`. Scaffold a shared
home for application helpers and promote Grail's standard presentation
helpers through embedding.

```go
type ApplicationHelper struct {
    web.Helpers
}

type ApplicationController struct {
    web.Controller
    ApplicationHelper
}
```

A standalone render can supply a receiver or use data alone. For
example, Campfire can render a message with its application helpers
without constructing an HTTP request.

```go
views.With(ApplicationHelper{}).Partial("messages/message", card)
```

Validate each entry point and its nested partials against the receiver
actually supplied. Campfire shares rendered changes by room and event.
A reference to `view.CurrentUser` must fail validation when only
ApplicationHelper is available. Check the data itself for viewer-specific
content too. Rails' ActionController::Renderer builds a synthetic request
and controller. Grail needs neither for this case.

Keep helpers that work from explicit inputs available outside HTTP.
A link to a supplied path needs no request. A form that obtains a CSRF
token from the current request does. Keep request dependencies on the
controller. Share compiled templates across renders and give each
top-level render its own state.

During a request, helpers share the
controller, named content and pinned template version. Return nested
render errors through the helper. An action can defer a partial response
to the dispatcher under D31. Illustrative calls in those two contexts:

```go
func (c *ProductsController) Badge(p inventory.Product) (template.HTML, error) {
    return c.Partial("products/badge", p)
}

func (c *ProductsController) Preview(ctx context.Context) (web.Response, error) {
    p, err := inventory.Products.Find(ctx, c.DB, c.ID)
    if err != nil {
        return nil, err
    }
    return web.Partial("products/product", p), nil
}
```

Verify shared articles, nested viewer dependencies, failures before
headers and reload during rendering. Exact signatures and standalone
input declarations remain open.

### D42. Pass typed blocks as synchronous Go callbacks

Pass the block as the final argument. Infer the block parameters
from its argument types, including zero or multiple parameters. Keep the
caller's data, receiver and locals in scope.

```jinja
{% view.Editor(data.Product) do |form| %}
  {{ form.Submit() }}
{% end %}
```

```go
func (c *ProductsController) Editor(p inventory.Product,
    yield func(ProductForm) (template.HTML, error),
) (template.HTML, error) {
    form := c.ProductForm(p)
    body, err := yield(form)
    if err != nil {
        return "", err
    }
    return c.Partial("products/editor", EditorData{Form: form, Body: body})
}
```

Allow skipping or repeating the body during the call. Do not retain the
callback or run it concurrently. Require complete HTML fragments in
element content. Reject wrong arity, invalid field access and use inside
attributes, scripts or styles before serving a template. Propagate body
errors even if a helper drops one. The [internal renderer](../../internal/view/view.go) checks the callback contract.
Synchronous use is the helper author’s responsibility.

A writer callback avoids some copies but complicates capture and error
handling. Go iterators work well for loops and cannot directly return
rendered content to a wrapper. The [callback trial](view-study.md#typed-block-callbacks)
supports keeping ordinary loops on the existing range path.

### D29. Where should explicit response formats live?

Rails gives a routed format priority over Accept. Campfire already
registers `/autocompletable/users.json` explicitly. Let the route
select JSON. Reserve negotiation for routes offering a
choice. For example, `GET /people.json` selects JSON even with
`Accept: text/html`, while `GET /people` negotiates. This leaves dots
in identifiers and filenames alone. Inferring suffixes globally saves
route declarations but can reinterpret application data.

### D35. How much syntax should a view need?

Use HTML with escaped expressions, a small set of
directives and application-defined helpers. Translate at load time to
Go's html/template. Keep one executor and let it see the surrounding
HTML, including wrapper markup, for contextual escaping.

A simplified Campfire timeline would read like this:

```jinja
{% for message in data.Messages %}
  {% render "article", data.Article(message) %}
{% else %}
  <p>No messages yet.</p>
{% end %}
```

Use [the reserved input name](#d36-reserve-data-for-the-current-view-input)
and ordinary Go call syntax for helpers. Keep Go code, imports and arbitrary
statements in Go files. [Conditions require booleans](#d37-require-boolean-conditions-in-views).

The alternative is to expose standard Go template syntax directly.
It avoids maintaining a translator, but callers must manage changes to
dot, helper pipelines and variable scope themselves. The [language
trial](view-study.md#can-the-view-language-use-one-executor)
covers the two applications. Verify source errors, named capture and cached blocks
without exposing the translation machinery.

### D41. How should a one-button form share submission behavior?

Use the controller helpers directly in views. Use a form partial when
the button needs custom markup. Both paths use the same method override,
action validation and CSRF protection. Keep ordinary anchors in HTML.

```jinja
{{ view.ButtonTo("Sign out", "/session", "DELETE") }}

{% render "shared/form", view.Submission(data.DeletePath, "DELETE") do %}
  <button class="boost-delete" data-action="boost-delete#perform">
    <span aria-hidden="true">−</span>
    <span class="for-screen-reader">Delete this boost</span>
  </button>
{% end %}
```

Rails captures a block for custom buttons. Grail compiles a partial and
its body together. A [callback trial](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#controller-form-helpers)
more than doubled allocations for 50 buttons. Keep CSS classes, data
attributes and accessible labels in the template. Standalone renders
can supply a masked token explicitly with `web.FormHelpers`.

### D43. How does an explicit render declare its types?

Implicit actions supply a result type. A dispatcher inspecting an action
that returns a response interface cannot infer every render from that
interface. Infer implicit entries. Require a typed
declaration only for entry points hidden inside Go code. Illustrative Go:

```go
var newProduct = web.Page[*ProductsController, ProductForm]("products/new")

// In Create, after the form fails validation.
return newProduct.Render(form).Status(http.StatusUnprocessableEntity), nil
```

Include the descriptor in application setup so startup and reload see it
even if Create has never run. Validate a shared layout or nested partial
for each reachable data and receiver pair. A standalone message renderer
must pass with ApplicationHelper alone. Keep dynamic names out of the
validated set unless callers enumerate them. Compare the declaration and
registration cost with generating an inventory from conventions. A runtime
type check alone loses diagnostics on uncommon branches.

### D44. How should HTML share the controller's permitted fields?

[Stockroom and generated controllers](view-study.md#scalar-form-binding)
use the same selection for permitted field names and the same scalar
conversion as a partial edit. Finish static selections with `.Must()` so a
misspelled field fails at setup. Check `.Err()` for dynamic selections.
A shared [response handler](../../model/README.md#shared-responses) can define
its own interface around `All`. This keeps the choice between grouped
messages and ordered issues with the application and avoids a second
public validation type. Choose the target according to the request.

```go
var edit = params.Permit(Products.Name, Products.InventoryCount).Must()

// Complete HTML input
form := web.Bind(edit, paths, product.ID, r)
in := ProductInput{
    Name: web.Text(&form, Products.Name, "Product name", product.Name),
    InventoryCount: web.Integer(&form, Products.InventoryCount, "Inventory count", product.InventoryCount),
}
if !form.Valid(in.Validate()) {
    // Redisplay form with status 422. Discard in.
    return
}

// Separate partial edit
edited, err := edit.Apply(product, r.PostForm)
```

A missing count rejects the complete form and leaves a partial edit
untouched for that field. A malformed count rejects either request.
The form preserves submitted text and can still validate the other
fields. Apply returns the original on failure. Keep passwords outside
echoing fields. A new column cannot expand a selection.

Invitation checkboxes (`PG/PORT.md#account-settings`)
accept the hidden fallback alone or followed by the checked value.
Reject extra values, reversed pairs and repeated ordinary scalars.
For a partial edit, `Apply` also accepts a single boolean scalar. Only
a boolean field can consume the hidden and checked pair.

Use `WithCheckboxes()` for [partial switch forms](../../examples/campfire/web/controllers/account/accounts_controller.go).
Once sends the inverse of the stored value in a hidden field. Grail sends
the actual checked state using the Rails checkbox helper convention.
One selection option keeps the ordered pair check out of four controller
branches and works for nullable switches. It applies to every boolean in
the form. Keep a separate selection for clients sending scalar booleans.
No change to JSON, queries or generated code. Build and allocation costs
remain unmeasured.

`ApplyMultipart`
reads both maps of a parsed body because text values alone cannot expose
file collisions. A collision rejects the entire edit. Keep JSON null
distinct from omission for nullable fields.
Campfire member lists (`PG/PORT.md#filtering-closed-room-members`)
accept repeated IDs and require at least one member. Rails' hidden blank
adds an invalid ID. A separate presence marker avoids that extra element
but serves no purpose when both absence and an empty list fail.
[SQLite placements](../../examples/sqlite/locations.go) preserve omitted children
and use explicit removal. Keep these policies with the operation. Reject
file collisions before interpreting omission in either case.

### D45. What should redirects and frame responses guarantee?

Require a local absolute path for ordinary redirects, with a separate
explicit choice for external destinations. Default to 303 following a successful
write, preserving explicit status overrides for existing ports.

```go
return c.Redirect(c.Paths.Show(product.ID)), nil
```

Test path-relative, network-path, backslash, control and encoded inputs
through the browser and trusted proxies. Reuse the destination policy for
return paths and form tokens. Local-only rejects some legitimate same-origin
absolute URLs but avoids deriving trust from forwarded hosts. Compare
Campfire's 302 redirects with Stockroom's 303 under POST and DELETE.
When frame selection changes the representation, append Turbo-Frame to
Vary and render the fragment without a layout. Preserve Accept variation
when negotiation also matters.

### D46. Can shared fragments contribute layout content?

Rails CaptureHelper warns that content_for is ignored on cache hits.
Cache only self-contained output in shared fragments.
For example, place a title contribution outside a cached message card.

```go
c.Title(room.Name)
card, err := views.With(ApplicationHelper{}).Partial("messages/message", message)
```

Validate shared entries against data and a receiver without
request-specific helpers. Reject named contributions inside them. Include
nested template revisions in the cache key and test helper changes across
deployments. Check for private data in inputs too. Capturing and replaying
named contributions would allow more reuse but adds ordering and
invalidation rules. Compare cache hits and misses against uncached renders for two viewers.

### D47. Return sql.ErrNoRows for invalid route IDs

Use `sql.ErrNoRows` for invalid route IDs and match it with `errors.Is`
in `web.Failure`. The pinned pgx error wraps the same sentinel.

```go
id, err := web.ID(r)
if errors.Is(err, sql.ErrNoRows) {
    http.NotFound(w, r)
    return
}
```

This removes a driver import without adding a sentinel. Code explicitly
matching pgx.ErrNoRows on bad IDs must migrate. A web.ErrNotFound
would avoid SQL vocabulary for routing but add another error to map.
[Route tests](../../web/report_test.go) exercise both wrapped errors.
The production dependency graph of web drops from eleven pgx packages
to zero. The test still imports pgx to detect changes to its error chain.

### D48. Infer scaffold views and let responses choose a body

The [generated pages](view-study.md#generated-typed-pages) replace
the page struct and screen switch together. Scaffold ApplicationHelper once. Infer ordinary action entries
and layouts through D30–D32. Keep direct HTTP handlers available.

Use `products/show.html.grail`. The controller selects a logical view,
the negotiated or routed format selects HTML and the final extension
selects the registered handler. Reserve `.jinja` for a compatible engine.
Keep handler extensions out of action code.

A response can render a body, redirect or return a status alone.
An ordinary typed result implies a render. When New already returns
ProductForm, Create can reuse that view on rejection without calling
New or registering another entry.

```go
return web.Render(c, "products/new", form, http.StatusUnprocessableEntity), nil
```

Validate the template against New at startup and reload. Check the
supplied value before committing any response headers. A string target
trades compile-time checking of this call for one fewer declaration.
Keep typed entries for standalone calls and targets without an inferred
entry (D43). When an action chooses between a redirect and its own
page, `RenderView` accepts the typed entry directly. Once Campfire makes
this decision in ImportsController#show. Grail can do the same without
passing data through a filter. Stockroom uses the same response after
staging its flash cookie. Both render paths share response staging.

Register this card once and use the same file from Show
via `{% render "card", data %}`.

```go
const card web.View[ApplicationHelper, domain.Product] = "products/_card.html.grail"

func StockCard(product domain.Product) (string, error) {
    html, err := card.Render(views.Snapshot(), ApplicationHelper{}, product)
    return string(html), err
}
```

The [fresh shop trial](view-study.md#fresh-scaffold-helper-trial)
saved 13 application lines over extending html/template. It cost 37
framework lines, four extra files and one more allocation per standalone
render. Keeping both renderers added the most application code. Staying
with html/template avoids a public entry API but leaves standalone calls
dependent on the whole page struct in the tested version.

[Stockroom's four pages](view-study.md#stockroom-page-rendering)
now share a wrapper with a single yield. It fits pages where the action
already knows the title. The 100-row index avoided a second buffer for
the rendered table. A scaffold can start with this pattern, leaving
layout selection available when the body contributes named content.

Keep the explicit snapshot for standalone Go calls. The [live set trial](view-study.md#passing-a-live-template-set)
mixed revisions when a helper entered another template during reload.
Dispatch can supply the snapshot to the controller. Keep today's scaffold
until dispatch and the generator tests exercise the chosen API.

### D49. How should applications resolve inline references?

Keep extra link destinations opt-in. Once links replies to a room and
keeps Slack email links. Inventory galleries need local product links
only. A value of [LinkPolicy](../../richtext/README.md#links) carries those
choices through HTML repair and every attachment render. Share the
local path check with redirects. The application owns access to the
destination and Grail owns filtering the submitted URL.

Keep `richtext.Parse(source)` for ordinary markup. The [document API](../../richtext/document.go)
verifies each signature once per scan. The application supplies only the
labels it authorizes. A rejected signature has an empty identifier and
can never select a label. Missing labels use the escaped fallback.

```go
doc, err := richtext.Scan(source, attachables.Verify)
if err != nil {
    return err
}
labels, err := room.VisibleLabels(ctx, db, doc.References())
if err != nil {
    return err
}
display, err := doc.Display(labels, "[unavailable]")
```

For an atomic batch, ScanMany stops on the first malformed document.
For independent records, LinkPolicy.ScanEach lets the application
choose a fallback per record. Both share verification across the batch.
Keep authorization separate for each room. DisplayWith passes the visible
ID, label and surrounding link, quote and code flags for each occurrence. This keeps
HTML traversal in the sanitizer. Campfire chooses when to show a file
preview and Inventory chooses when to link a photo. Returning empty
HTML keeps the escaped label. A helper error
discards the whole render. Editor includes authorized tokens. Stored returns
canonical markup and search text derived from that markup, using a caller
supplied placeholder to separate words. Keep errors on all three outputs
because the reader (`PG/PORT.md#inline-readers`) reparses
the source. Retaining parsed nodes cost more memory (`PG/PORT.md#inline-lookup-memory`).

Campfire (`PG/PORT.md#signed-message-workflow`) authorizes
again inside the write transaction. Its index uses # because a space
fails the standalone message constraint and U+FFFC joined adjacent words
under PostgreSQL's C locale. This sacrifices name searches to avoid
stale labels in snippets. Replay (`PG/PORT.md#replaying-a-mention`)
shares the raw message load. Concurrent delivery (`PG/PORT.md#concurrent-mention-delivery`)
closes the group before reading room visibility. Already waiting callers
share that lookup. A replay during lookup starts again, so a revoked
mention cannot inherit the earlier snapshot. Each recipient still needs
a final visit check. Notification eligibility remains a separate application
decision.

### D50. What should an outbound message own?

Use one `mailer.Message` for composition, preview, local capture and
delivery. Plain text needs only a recipient, subject and body. Support
HTML, ordered attachments, Reply-To and display names. Keep MIME encoding
separate from delivery. Field and helper names below are illustrative.

Mailers follow controller conventions for view lookup. Share the renderer,
helpers, layouts and partials. A mailer action returns a message and needs
no HTTP request. [Stockroom](../../examples/store/inventory/mailer.go) uses
`mailer.LoadViews[RestockMailer, restockPage](templates, "restock_mailer/available")`
once for capture, preview and delivery. The action supplies the receiver,
data and envelope to `views.Render`. Both formats must compile for an
action name. For a single format, pass the complete template filename,
as in Campfire (`PG/chat/verification.go`) with
`invitation_mailer/verification.text.grail`. A filename selects exactly
one binding even when its sibling exists. Rails discovers the available
templates. Grail keeps the selected formats fixed across reloads so a
deleted file cannot silently change a delivery.

Empty strings denote absent alternatives in a message. A rendered
template that produces zero bytes fails before capture or delivery.
This keeps selection explicit without storing another field on the
message or in the database. Re-encoding HTML with an empty text body
now produces one HTML part. A direct empty plain message still encodes
as text. See [single-format checks](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#single-format-mail).

A plain message needs no templates. Surface rendering and encoding
failures before delivery. Supply a stable message ID across retries.
The application selects a transport and retry policy. Enqueue the intent
to send and look up current recipients and permissions on each external
attempt. Keep local transactional capture separate. Never send externally
inside a transaction that can roll back.

[Stockroom](../../examples/store/README.md#preview-and-delivery) now uses the
same message for capture and MIME. Adding ordered attachments breaks
struct equality. Keep recipient selection, provider credentials and
attachment size policy in the application.

Use [To, Cc and Bcc](../../mailer/README.md#shared-messages) for one shared
message. A ticket reply can copy a team and privately include an archive.
Use `To: []mail.Address{{Address: user.Email}}` even for one recipient.
This costs a longer literal in reset jobs. A second spelling required
both callers and capture code to reconcile two possible destinations.
Using `mail.Address` for From and ReplyTo also keeps each display name
with its address. The message now has five address fields instead of nine.
Capture maps one To address to the scalar columns so the recipient-list
migration remains reversible for simple deliveries. Destinations preserves the order and
duplicates used by Ruby Mail. The application owns list membership.
Separating the envelope from encoded bytes means a MIME-only sender
cannot deliver blind copies. Never make Bcc visible as a workaround.

[WithParent](../../mailer/thread.go) copies only the thread identifiers.
Ruby Mail's reply also chooses the sender, destination and subject.
For a ticket update, let the worker load the current owner even if a
message claims a different ticket or supplies a new Reply-To. Typed
fields let both capture and encoding validate the same IDs. This costs
two nullable columns and leaves unusual ID syntax to an application
parser. The [retry example](../../mailbox/thread_test.go) shows the separation.

Capture explicit parts for local tests. This lets an assertion read
`messages[0].Attachments[0].Data` directly. Exact delivery bytes belong at
the transport boundary, where tests can already intercept them. Revisit
raw MIME if replaying the original wire becomes a requirement.

A temporary Stockroom overlay at 172fc2a ran each storage layout against
a fresh PostgreSQL job schema. Add nullable columns to grail_jobs.deliveries
for either the wire as bytea or HTML, sender, message ID, date and ordered
attachments as JSONB with base64 data. Both kept the existing text fields.
Each write used one INSERT with the existing conflict rule. These are
`pg_column_size(d)` bytes per delivery row, excluding indexes and table
overhead. The file contained successive SHA-256 hashes of decimal byte
offsets starting at zero, with the filename résumé.bin.

| Stockroom preview | Explicit parts | Full MIME |
| --- | ---: | ---: |
| HTML and text | 432 | 1,162 |
| Plus a 256-byte file | 864 | 1,965 |
| Plus a 64 KiB file | 87,904 | 91,295 |

Both retained a plain row from before migration, accepted a plain insert
after migration and kept the first committed rich delivery through rollback
and conflicting retries. Only bytea reproduced the exact wire. Re-encoding
identical parts picked new MIME boundaries. Three shuffled race runs read
the mixed rows through a typed projection with `coalesce(html, '')` and
nullable attachments. The old All projection returned only plain text in
both layouts. The [Stockroom](../../examples/store/store_test.go) and
Campfire (`PG/invitation_test.go`) commands now share a
[text reader](../../mailer/deliveries/mailbox.go) that streams plain alternatives without loading
attachment data. The [installed migration](../../mailer/deliveries/migrations/postgres/002_delivery_parts.sql)
adds nullable fields. [Upgrade tests](../../mailer/capture_test.go) keep old and new
plain rows through rollback and reject downgrade with rich data. The public
message and attachment replace the trial wrapper. Capture still uses one
INSERT. Production Go grew by 49 framework lines and three application
lines. The migration adds 30 SQL lines. Generated Go is unchanged.
Build cost was unmeasured.
On Go 1.27.3, M5 Pro, three 250 ms runs of `BenchmarkEncode` gave medians
of 2.29 µs and 37 allocations for plain MIME, 45.9 µs and 132 allocations
with HTML and a 64 KiB file. These measure encoding alone.

Paired rendering added 110 framework Go lines, eight application Go
lines and four template lines against `eb9ac47`. The new public concept
is a typed pair of views. Generated Go and statement counts stayed
unchanged. The same three-run preview benchmark on Go 1.27.3, M5 Pro
(`BenchmarkRestockPreview`, 400 ms) went from 5.14 to 5.71 µs, 8,978
to 9,395 bytes and 132 to 143 allocations. The plain body now includes
the name. Mailer and inventory archives grew from 520,722 to 539,132
and 35,360,574 to 35,583,864 bytes. Compile time was unmeasured.
[Reload and format checks](../../mailer/views_test.go) cover independent
escaping, helper failure and publication of both alternatives together.

Relative to a411423 the trial added 104 net application Go lines and 157
internal lines, with no new generated code or public framework types.
On macOS arm64 the Stockroom binary grew by 34,688 bytes and the inventory
archive by 120,026. Three 300 ms BenchmarkRestockPreview runs used 132
allocations and about 9 KB per preview. Preview issues no SQL. Each send
attempt uses one subscriber read in addition to the job protocol.
Recheck these costs when removing the trial wrapper.

### D51. Where does inbound delivery commit?

Acknowledge a relay request after committing the source and
a routing job together. Let the application route the parsed message in
a separate transaction. [Public receipt handling](../../mailbox/README.md) uses a pool at ingress and
a transactional function in the worker.

```go
mux.Handle("/inbound", mailbox.Relay{DB: pool, Password: password, MaxBytes: 1 << 20})
// In the worker
router := mailbox.Router{Attempts: 2, Wait: job.Fixed(time.Hour, 0)}
worked, err := router.ProcessOne(ctx, pool, routeStop)
```

Create a fresh mailbox per processing attempt. Embed an application-owned
`ApplicationMailbox` for shared helpers. Keep the durable receipt separate
from its parsed MIME message. Match routes in declaration order and run
the first match. Support ordinary Go handlers alongside mailbox methods.
Use Go composition for shared processing steps. Illustrative Go:

```go
type TicketsMailbox struct{ ApplicationMailbox }

func (m *TicketsMailbox) Process(ctx context.Context) error {
    sender, err := m.Sender(ctx)
    if err != nil {
        return err
    }
    return m.AddReply(ctx, sender, m.Mail)
}
```

Require a pool for the HTTP relay. With a caller-owned transaction the
trial returned 204 after savepoint release and the caller then rolled
back both writes. Keep transaction support in `Receive` for callers that
own acknowledgement. If the [commit reply is lost](../../mailbox/inbound_test.go),
return 500. A sender retry before purge either finds the committed pair
or creates it after the failed transaction.

A synchronous handler would avoid a queue but make the provider wait for
application work and own its retries. Rails enqueues routing after commit
and stores raw mail through Active Storage. Keeping bytes and jobs in
PostgreSQL closes the gap between acceptance and scheduling. It costs
database space and requires a worker on the same database. External
effects still need separate delivery jobs or idempotency.

The worker sees processing inside the handler transaction. Other sessions
see pending until success commits or the runner records a bounce or
exhausted failure after rollback. ErrBounce records rejection without
sending mail. Return [BounceWith](../../mailbox/bounce.go) to queue a notice
for an independently authorized recipient. The router passes attempts and delay through to job.Rule.
Like Active Job retry_on, the budget includes the first attempt. The
zero value allows five attempts with a three-second delay. [Stockroom](../../examples/store/inventory/mail_test.go)
chooses one retry after an hour. Exposing an entire rule would let the
caller replace the terminal receipt update or move the job to a queue
that the router never polls. Keep those responsibilities together.

[Recovery tests](../../mailbox/inbound_test.go) distinguish a bounce
from a bounce joined to another failure. Only the first ends routing
immediately. If PostgreSQL rejects a terminal status update, the job
parks and the receipt remains pending. After repair, retry by failure ID
runs the handler again. It can succeed even after earlier exhaustion.
[Rails mailbox tests](../../../rails/actionmailbox/test/unit/mailbox/state_test.rb)
cover the terminal states. The parked job and pending receipt are Grail's
recovery contract.

For example, return `mailbox.BounceWith(rejections, ticket.ID)` after
checking the ticket. The job runner's terminal callback runs after
rollback and can commit the bounced receipt and typed enqueue together.
A failed enqueue parks the routing job on the same path as a failed
receipt update. Rails also offers immediate delivery. Grail leaves
external effects outside the transaction because a provider cannot
roll them back. Waiting for a worker costs a queue turn and gives the
application a fresh authorization check. Mark the outgoing message
as an automatic reply. Incoming markers can suppress a notification
but cannot authorize one. See [the recovery trial](../../mailbox/bounce_test.go).

When exhaustion commits a failed receipt, the job is gone. Allow an
operator to retry that receipt by ID before purge. Reset the failed
receipt to pending and enqueue once in one transaction. Concurrent
retries must not duplicate work. Keep this separate from retrying a
parked job whose receipt is still pending.

Delete the raw source and duplicate marker together at an
explicit cutoff, as in the [Stockroom](../../examples/store/README.md#preview-and-delivery).
Late repeats can then run again. Retaining digests longer would need a
second retention policy. Unlike Rails' end-of-day rounding, equality at
the cutoff preserves the receipt.

[Stockroom](../../examples/store/replies_test.go) uses a single function.
[Overlapping routes](../../mailbox/routes_test.go) use a Go switch, a fresh
embedded receiver and an ordinary function. Both Go and Rails select
the first matching mailbox. That leaves route predicates in application
code. [Retry](../../mailbox/retry_test.go) competes with purge or a second
operator under real PostgreSQL row locks.

Promotion added 39 framework Go lines and 18 application Go lines,
plus a 24-line installation script replacing inline test DDL. No
generated Go changed. The inventory archive measured 35,588,958 bytes
against 35,583,864 at the preceding slice. The mailbox archive measured
1,579,212 bytes. Compile latency and allocations were not remeasured.
Retry uses one conditional UPDATE plus enqueue on success. The ordinary
delivery path retains the trial's statement count.

The original trial replaced a test-only receipt insert and inline delete with 139
internal Go lines and a 29-line application handler. It adds no public
framework or generated types. An overlay omitting the handler measured
16,716 fewer inventory archive bytes and 16,512 fewer Stockroom binary
bytes on macOS arm64. Compile latency remains unmeasured. Beyond job SQL,
a new delivery inserts one receipt and updates it twice on success. Three
300 ms local PostgreSQL runs accepting distinct short messages and routing
each to an empty handler used 174 allocations and about 13.5 KB per pair.
That excludes HTTP, TLS and application SQL.

### D54. Give Application Cable a connection and a channel

Follow Rails’ two application bases. Use an application-owned connection
per socket for authenticated identity, session checks and disconnects.
Give each subscription its own channel with access to that connection.
Share authorization helpers through embedding. For example, in a
`channels` package:

```go
type ApplicationConnection struct {
    Session chat.Session
}

type ApplicationChannel struct {
    Connection *ApplicationConnection
}

type RoomMessagesChannel struct {
    ApplicationChannel
    RoomID int64
}
```

Keep subscription state off the connection. A socket can subscribe to
two rooms at once. Recheck membership when subscribing, including after
reconnect. A signed stream name identifies the room but grants no access.
Rejecting a room leaves other subscriptions live. Revoking the session
ends the socket.

Campfire (`PG/web/cable.go`) implements both lifetimes with
private structs and ordinary [connection](../../actioncable/server.go) and
[channel](../../actioncable/channel.go) callbacks. Keep the [connection and
channel lifetimes](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#application-cable) explicit. For a retained
topic with one access rule, [Forward](../../actioncable/stream.go) runs the
application check before subscribing and before every delivery. Campfire
uses it for text and JSON. Use `StreamFrom` for payload-dependent access.
It accepts an open subscription so the caller can choose a live or
resumed cursor and use the event position during rendering. This removes
Campfire’s second delivery loop while keeping visibility checks in the
application. Simple forwarding still needs only one call. See the [revocation tests](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#retained-topic-authorization).

### D52. How should a SQLite queue fit into a worker?

Use `job.Queue[T]` for PostgreSQL and a typed queue in `github.com/mbriggs/grail/job/sqlite`
for SQLite. Keep native transaction arguments. Reuse `job.Worker` for polling,
grace and lifecycle. The inventory worker uses this pattern.

```go
const labels sqlitejob.Queue[StockChange] = "inventory.labels"

// In the transaction that edits stock
if err := labels.Enqueue(ctx, tx, change); err != nil {
    return err
}

// In the worker process
worker := job.Worker{Queues: []job.Poll{
    labels.Poll(db, printLabel),
}}
return worker.Run(ctx)
```

Here `printLabel(ctx, id, change)` returns an error and uses the stable
job ID to deduplicate external sends. Offer a transactional completion
path separately for short database effects. Never hold the SQLite writer
during an external call. A single queue type accepting either engine
would defer a wrong transaction choice until runtime. Separate types cost
an import and a declaration when one application runs on both engines.

Both engines should support scheduling, configurable attempts and delay,
failure inspection, operator retry, renewal and graceful shutdown. Keep
SQLite's single writer and PostgreSQL's concurrent claims visible.
Use `sqlitejob.Runner[StockChange]{Queue: labels, Attempts: 3, Wait: time.Minute}`
for a consumer override. Rails scaffolds an ApplicationJob base with
commented retry and discard examples. Ordinary Go handlers and this
consumer value cover the inventory policy. There is no shared application
behavior yet that needs a base type.

The [public queue](../../job/sqlite/queue.go) wraps the byte runner.
The [inventory example](../../examples/sqlite/queue_test.go) now passes a
StockChange directly to Enqueue and receives one in its handler. The
runner still owns retries and reporting. A malformed label
used to report a poll outage and leave a valid label waiting for the
idle interval. Both engines now share [attempt reporting](../../internal/jobrun/attempt.go).
The example checks quiet handler retries, one terminal report, operator correction
of the payload by SQL and another attempt under the original job ID.
[Failure inspection](../../job/sqlite/failure.go) skips payload decoding.
Retry checks queue, job ID and failure generation in one update. Payload
repair belongs to the application.

In a separate generated shop using the local module replacement, a race
test rolled back a product with its label, committed a second pair, parked
the label, retried it and read the product in PollTx. The compiler rejected
a wrong payload, a pgx transaction and a mismatched handler. No direct
private imports were needed. This checks local distribution only.

For short local writes, `labels.PollTx(db, recordLabel)` gives the handler
a `*sqlite.Tx` after renewing the claim under the writer lock. Completion
checks the deadline again. A clean rollback permits retry. A failed
rollback leaves recovery to lease expiry. [Process exits](../formal.md#sqlite-lease-ownership)
still consume attempts because the claim commits separately.

Promotion from e4b03eb added 35 net production Go lines across the two
queue packages and one in the CLI. Inventory added 12 lines for opt-in
printing. The schema gained one 21-line migration and generated records
were unchanged. The public package archive measured 111,682 bytes on
Go 1.27.3 darwin/arm64, excluding caller instantiations. Edit-to-test
cost was unmeasured. Three 250 ms runs on one Go processor gave medians
of 109 allocations and 4,783 bytes per typed delivery, 92 and 4,128 for
manual delivery. PollTx kept the same five statements as the trial.

The original transaction trial added 63 internal lines.
[BenchmarkLabelTransaction](../../examples/sqlite/queue_test.go) includes enqueue,
claim, label insert and deletion. Typed delivery adds a fifth statement
for renewal. On M5 Pro, five 350 ms WAL runs gave medians of 93 allocations
and 4,122 bytes manually versus 110 and 4,915 with PollTx. Times overlapped
(151–511 versus 158–548 µs). The manual path omits the pre-handler check
and failure policy. These runs give no reliable throughput ranking.

The initial trial at 90d9b24 added 38 internal lines and removed nine net lines from the
inventory test while extending it to all five attempts. No shipped
application, generated code or public package changed. A compile probe
rejected a string payload, a pgx transaction and a string handler for
the stock queue. The type checks each call. Two programs can still give
the same name to incompatible payloads. SQLite stores JSON bytes and can
round-trip an embedded NUL. PostgreSQL JSONB cannot.

Park malformed arguments on the first attempt. Active Job
deserializes before perform and allows explicit exception rules. Solid
Queue records an unhandled failure. The [shared decoder](../../internal/jobrun/decode.go)
now gives SQLite the same default as PostgreSQL. Bad JSON,
a wrong value type and a panicking unmarshaler all bypass the handler.
An ordinary JSON error from a handler still gets five attempts. The
[WAL comparison](../../job/sqlite/typed_test.go) checks the durable row
and report count after each attempt. Moving from five attempts to one
saves four claims and four outcome updates per invalid job. It cannot
correct an incompatible deployment. Retry by failure ID after repair.

An overlay compared manual JSON with Queue on a serial WAL connection
at 48fda13 plus the trial. Both encoded and decoded the same three
integer fields and ran three statements per delivery. Five 500 ms
samples per variant with one Go processor on M5 Pro measured medians
of 428 and 385 µs respectively, both 84 allocations. Ranges overlapped
(304–780 and 283–654 µs). Five warm Go 1.27.3 compiles with six Go
processors took median 21.4 and 21.7 ms for the internal package,
368,520 and 371,046 archive bytes. These exclude caller instantiation.

Use five attempts by default, including crashed claims. Expiry after the
last permitted attempt parks the row on the next claim without calling
the handler. Retry resets the budget. A clean interruption during worker
shutdown restores one attempt. The [lease investigation](../formal.md#sqlite-lease-ownership)
shows why that restoration requires a new token. Active Job counts the
original execution in retry_on. Solid Queue can fail an orphan immediately.
Here an external effect may occur more than once before exhaustion.

Compared with 9aad7be, the trial adds 112 SQLite implementation lines.
The shared timing and error code moves 74 net lines out of job into 103
internal lines. No public or generated API changes. Five warm dependency
compiles on macOS arm64 measured median 22 ms and 299,858 archive bytes
for the previous SQLite package, 24 ms and 370,804 bytes for the trial
and 17 ms and 77,136 bytes for the shared package. These are isolated
Go compiler invocations, excluding linking and the PostgreSQL package.

Run `go test -run '^$' -bench BenchmarkDelivery -benchmem -benchtime=500ms -count=5 ./job/sqlite`.
A serial WAL enqueue, claim and delete used three statements in both
paths. Five runs on an M5 Pro measured median 311 µs and 62 allocations
for storage alone and 399 µs and 80 allocations through the empty handler
(about 3,200 and 2,500 jobs/s). Timing ranges overlapped. This excludes
JSON decoding, polling sleeps, competing writers and periodic renewals.

Compared with 4d095c7, sharing attempt reporting added 26 net implementation
lines across the two runners and jobrun. Application, generated code and
SQL counts stayed fixed. A Go test overlay ran the previous and revised
SQLite runners on one WAL connection without subscribers. Six 500 ms
samples each with one Go processor and an empty handler gave medians
of 300 and 405 µs, both 3,736 bytes and 80 allocations per delivery.
In five runs of 2,000 pairs with randomized execution order, the revised
runner was slower twice and faster three times. With synchronous writes
disabled only for diagnosis, six 300 ms samples gave 46.6 and 46.4 µs.
The durable latency difference remains inconclusive. This comparison
excludes the cost of a subscriber and did not measure compilation.

### D53. Where should SQL failures become input errors?

Translate automatically at the failed single-row write **only when the
database evidence reliably attributes the failure to input**. Explicit
configuration customizes messages. Callers need no second field list or
manual translation step. The application call stays ordinary Go.

```go
saved, err := Products.Save(ctx, tx, product)
```

Use the actual write plan, operation, engine diagnostics and verified
schema facts. Prefer an operation message, then a model message, then
a safe generated default, as in [D5](#d5-share-a-permitted-request-shape-with-the-view).
A message override grants no permission to translate a failure. Attach
a proven single-field violation to that field and a proven composite
violation to the record. Keep the native cause inspectable. Never put
database diagnostics in the rendered message.

Preserve the native failure when ownership is uncertain. Neither the
form allowlist nor a revision diff establishes causality. A normalized
Campfire address (`PG/profile_test.go`) can stay unchanged.
Even a submitted, changed value can be rewritten by a BEFORE trigger
that leaves no statement context. A matching schema, table, SQLSTATE
and rule name still cannot distinguish that case from invalid input.
[SQLite](../../examples/sqlite/constraint_test.go) can produce identical
diagnostics from another table.

Prove each eligible class on both engines separately. Exercise concurrent
writes, trigger rewrites, changed schemas under old binaries, reused rule
names, ambiguous diagnostics and deferred failures. Inspection at generation
time alone cannot rule out a later trigger. Keep bulk and commit failures
native. If no class qualifies, ship no automatic mapping for that engine.

Expose issues through As with a single Unwrap to the original error.
A joined rollback failure must reach reporting even if errors.As still
finds a validation issue. Check this through a fresh external application
and [Stockroom](../../examples/store/web/rollback_test.go).

**Result.** The [engine comparisons](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#sql-failure-attribution)
disqualify automatic attribution for every tested class under the current
contract. Preserve native errors on both engines. No message precedence
API ships. The [explicit trial](PERSISTENCE.md#constraint-attribution-costs)
added 210 generated lines without removing a production check. The
counterexamples now exercise shipped operations directly.

### D55. What should installing authentication do to existing routes?

Installing authentication makes sign-in the default for every existing
and new action that inherits ApplicationController. This follows Rails'
generated Authentication concern. The generator must tell the developer
which controllers this affects. Preserve ordinary HTTP handlers and
existing route declarations. A webhook registered directly with the mux
keeps its own authentication policy.

The application controller declares the session requirement. Controllers
declare narrow exceptions. For a shop, the catalog can be public while
edits and every new action require a session. Use method
expressions so the checks run on the current request's controller.

```go
func (*ApplicationController) Filters() web.Filters[*ApplicationController] {
    return web.Filters[*ApplicationController]{
        {Name: "session", Before: (*ApplicationController).requireAuthentication},
    }
}

func (*Products) Filters() web.Filters[*Products] {
    return web.Filters[*Products]{
        {Skip: "session", Only: []string{"Index", "Show"}},
        {Before: (*Products).loadProduct, Only: []string{"Show", "Edit", "Update", "Destroy"}},
    }
}
```

Allow login and password recovery explicitly. A skip removes only the
named check on the selected actions. Keep rate limits, CSRF protection
and independent authorization. Run authentication before private lookups.
Missing credentials can lead to login with a safe local return. An error
reading the session must reach error handling.

This deliberately changes the audience of existing controller actions.
The [generator](../../cmd/grail/authentication.go) installs the filter on the
base without rewriting each controller. Like Rails' authentication
generator it exempts session New and Create. It names the four public
password actions individually so a new password action starts private.
Grail carries a local GET destination through login in a query parameter.
Rails stores the request URL in the session.

### D56. How should routes and controller filters compose?

**One route tree by default.** Keep paths, nesting, resource selection,
verbs and exposed actions in the application's editable `web/routes.go`.
Developers may extract groups when useful. Controllers own request
preparation and action behavior. They should have no need to accept a
mux or register routes. Keep explicit dependencies, ordinary handlers
and the existing resource vocabulary. For example, a typed binding could
return `web.Actions` for the existing router.

```go
routes := web.NewRoutes(mux)
rooms := routes.Resources("rooms", "room", Rooms{DB: db}.Actions())
rooms.Resources("messages", "message", Messages{DB: db}.Actions())
```

Conventional resource binding may select only the standard actions.
Additional endpoints require an explicit route. Adding an exported helper
must never publish it. Preserve the action's identity through typed page
wrappers and route aliases. A URL, template name or function address is
insufficient. Prefer typed references where practical. Validate any names
at startup and reject unknown actions or skip targets.

Use `web.Custom[*Searches]{"Clear": (*Searches).Clear}` for Once’s
collection DELETE. This replaces the repeated map and function signature
in Stockroom and both Campfire ports. An alias retains the same type,
compile-time checks and runtime representation. The explicit collection
route keeps Clear distinct from Destroy for filters and leaves member
DELETE unregistered. No generated code or additional dispatch is needed.

**Controller filters.** Compose inherited and local declarations in order,
base first. A Go method shadowing a promoted method must never suppress
the parent chain. Bind callbacks to the current request's controller.
Support before, after and around behavior, action selection with only and
except, and explicit inherited skips. A before filter can continue,
return a response or fail. Halting skips subsequent preparation, the action
and success callbacks. Entered around filters unwind in reverse order.
Keep cleanup safe on errors and panics. Pass context explicitly.

Verify ordering against Action Pack's `test/controller/filters_test.rb`.
Campfire's MessagesController scopes room lookup, message lookup and
administration differently and wraps index in a read cache. Grail's
[Send](../../web/controller.go) renders after the method returns. Include
buffered rendering in the success boundary so a failed render cannot
publish cached content or leak a staged response.

[Stockroom](../../examples/store/web/controllers/products_controller.go) passes its controller to
`notices.Commit(c, c.Request, &flash)` before returning a redirect.
Campfire (`PG/web/profile.go`) expires an alert in the page
action. Both use `Header() http.Header`, the part of http.ResponseWriter
needed to stage cookies. This also lets after filters edit the rendered
headers without giving a filter a second way to send a body. Fetch the
header map again after rendering because the writer takes a snapshot on
its first write. Keep transport concerns and streaming in HTTP handlers.
Authorization that depends on mutable membership still belongs in the write transaction.

### D57. Which import path should a released application keep?

**Settled.** Use the repository path `github.com/mbriggs/grail`. This keeps installation independent of
a separate domain and redirect service. A generated shop would use the
same module version for its CLI and library. For example, with an
illustrative first tag, an application author could run

```sh
go run github.com/mbriggs/grail/cmd/grail@v0.1.0 new shop
cd shop
go tool grail server
```

```go
import "github.com/mbriggs/grail/web"

func routes(mux *http.ServeMux, products web.Actions) {
    web.NewRoutes(mux).Resources("products", "id", products)
}
```

Keep explicit `--source` for checkout development. Prove install and
upgrade using a local module proxy, an empty application directory and
queued work before any public release. Choosing a path does not authorize
publishing a tag.

### D58. Keep resource registration in the route tree

Remove the package function `web.Resources`, the `web.Resource` interface
and `Paths.ResourcePath`. Keep `web.Paths` for links. Use `Routes.Resource`
for singletons and `Routes.Resources` for collections.

Move a seven-handler controller's path into the route file without
changing its handlers.

```go
// Before
web.Resources(mux, c)

// After
web.NewRoutes(mux).Resources("products", "id", web.Actions{
    Index: c.Index, New: c.New, Create: c.Create, Show: c.Show,
    Edit: c.Edit, Update: c.Update, Destroy: c.Destroy,
})
```

The old interface checked that all seven methods exist. Explicit selection
can omit a route accidentally and costs more lines for a complete resource.
It also makes the exposed endpoints visible alongside nested routes and
uses the same registration as [Stockroom](../../examples/store/web/routes.go),
where the controller already supplies `products.actions()`. The [shared fixture](../../web/routes_test.go)
checks all seven actions, including PATCH and PUT, against Rails.
Campfire's overlapping route precedence stays unchanged.

### D59. How should a mailer refer to an inline attachment?

Keep one `mailer.Attachment` type and one ordered `Message.Attachments`
collection. An empty `ContentID` means an ordinary download.
`mailer.Inline` returns an attachment with an ID generated immediately,
so the application can use it in the view before encoding.

```go
badge := mailer.Inline("badge.png", "image/png", png)
msg.Attachments = []mailer.Attachment{badge, invoice}
return views.Render(m, badge, msg)
```

```html
<img src="{{ data.URL() }}" alt="In stock">
```

`Attachment.URL()` supplies a validated `cid:` URL. Rendering and encoding
must use the same ID. Callers can also set `ContentID` directly. For a
stable ID when rebuilding a message on retry, assign it before copying
the attachment into the message or view data.

```go
badge.ContentID = fmt.Sprintf("badge-%d@store.example.org", deliveryID)
```

The [public renderer](../../mailer/views_test.go) also supports a literal
`cid:{{ data.ContentID }}` and escapes attribute input. Restrict IDs to a URL-safe ASCII subset of
local@domain, without angle brackets. Reject duplicate IDs, malformed
IDs and inline parts without HTML before encoding or capture. The
application owns matching its references to parts. Avoid parsing HTML
to infer intent.

Action Mailer's BaseTest covers inline alone and with downloads. A live
Mail readback of both shapes put text and HTML alternatives first in
multipart/related, followed by the image. A download wraps that group in
multipart/mixed. Preserve order within each group. Keep local capture
in caller order using the existing JSON attachments column.

Adding a field breaks unkeyed attachment literals. A separate
`msg.Inline = []mailer.Image{{ID: id, File: badge}}` preserves those
literals but adds a second collection and capture representation.
Passing the attachment to the view avoids lookup by filename and lets
two images share a filename while keeping distinct IDs.

### D60. When can a private response skip rendering?

**Settled.** Authorize first. Use `web.ServePrivate` for existing bytes.
Use [web.Private](../../web/README.md#private-conditional-responses) when a
version can identify every input to expensive rendering. Both allow
private storage with mandatory revalidation. Keep no-store for pages
that must never be retained.

For example, Campfire (`PG/web/messages.go`) checks room
access and builds the visible message cards before checking the ETag.
Include paging controls, edit permissions, resolved mentions and the
digests of the pinned timeline and article templates. Changing an author
name alone changes the result. A message timestamp would miss that.
Bump the fragment revision for a change in Go helper behavior.

Action Controller's `stale?` guards a render branch. Grail passes a
deferred reader to `http.ServeContent` inside the buffered response so
Go owns precondition order, HEAD and range handling. This also keeps a
failed render from committing a validator. The [measured cost](view-study.md#timeline-revalidation)
is extra work on a miss in exchange for avoiding both template executions
on a hit. The validator skips no authorization or database reads.

The [SQLite port](../../examples/campfire/web/controllers/messages/messages_controller.go) reads a fresh database
snapshot and shares only bounded, viewer-independent HTML. Once uses
a persistent SQLite observer, serialized records and per-page render
locks. [Four concurrent reads](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#campfire-message-page-costs)
took 3.12 ms for Grail's room page and 6.50 ms for warm Once on the
measured fixture. Keep parallel cold renders and avoid caching session
or membership state. Revisit if duplicate work dominates under load.

### D61. What belongs in a request test session?

Use [webtest](../../web/webtest/README.md) for the mechanics that repeat
across generated tests. Like Action Dispatch's `open_session`, each
client keeps cookies independently. Set its origin once, dispatch to
the application's handler and return the original response recorder.

```go
handler, err := web.Routes(db)
if err != nil {
    t.Fatal(err)
}
client := webtest.New(t, handler, "https://shop.example")
client.Post("/products", url.Values{
    "authenticity_token": {client.GetToken("/products/new")},
    "product[name]":      {"Tea"},
}, 303)
```

Use `GetToken` for a fresh form. Keep `webtest.Token(t, form)` for an
existing response, including a failed submission or a saved login page.
Keep the database, expected status and submitted fields visible in Go.
In particular, silently supplying a fresh token would hide stale forms
after a session change. Following redirects automatically would hide
the 303 and its cookies. Use `Do` with a standard server request for
multipart fields, headers or a custom context. Use Chromium when the
question is which fields the browser actually submits.

The shared package costs 142 Go lines. The resource test template loses
21 lines per scaffold and the session test loses 12. The password and
upload acceptance fixtures lose another 36 together. A single small
shop saves less code than the library costs. The additional benefit is
one tested implementation of cookie scope and HTML parsing across
applications. These dependencies stay in test binaries. The helper
does not own database setup, assertions on domain state or job draining.

### D62. How should a test observe committed jobs?

Use a [private database](../../testdb/README.md) when requests and workers
need independent transactions. Pass the native handle to both. For
example, in a PostgreSQL shop's web tests use

```go
db := testdb.Postgres(t, adminURL, os.DirFS("../db/migrate"))
handler, err := web.Routes(db)
if err != nil {
    t.Fatal(err)
}
client := webtest.New(t, handler, "https://shop.example")
poll, err := delivery.Poll(db)
```

Use `testdb.SQLite(t, os.DirFS("../db/migrate"))` in a SQLite shop.
Let the test own the mail capture slice and call the poll function
synchronously. This keeps commit visibility, scheduling and the actual
delivery boundary observable. Sharing a rollback transaction with
the worker would hide whether a separate connection could claim the job.

Creating and migrating a database per test costs extra setup, and the
PostgreSQL role needs CREATEDB. Keep rollback for ordinary PostgreSQL
resource tests. SQLite resource tests already used temporary files, so
they share the new helper. Application tests never opt into the internal
verification pool, even when launched under Grail's own test environment.
Cleanup runs after ordinary test failures. A killed process can leave
a database behind.

### D63. Which asset URLs survive a deployment?

Load a flat public directory with `web.LoadAssets(files, "assets")`.
`assets.Path("logo.svg")` identifies exact bytes. A server without that
revision returns 404. Reserve the fingerprint suffix even when the
original asset has disappeared, so a later logical file cannot reuse
an immutable URL. Applications with long-lived pages must retain old
bytes and coordinate publication. For compatible updates like Campfire's
avatar script, a stable path and an ETag work across overlapping instances.

Turbo can retain an entire module graph without revalidating the entry
point. Rails Campfire tracks the import map and stylesheets. Grail already
computes each asset fingerprint, so `Assets.Version()` hashes their sorted
manifest once. Campfire tracks that value in one shared head tag. Even an
image change can trigger a reload on the next Turbo visit. This avoids a
second dependency graph and covers indirect imports without a bundler.

This costs startup time and a resident copy of the public files. It
removes file reads and digest computation from every request, including
304s. Both policies use Go's range and precondition handling. D20 leaves
dependency rewriting, bundling and hosting to applications.

### D64. What crosses the request and job boundary?

`web.RequestIDs` issues a random ID for each request. Rails accepts
sanitized caller IDs. A customer could deliberately reuse someone
else's correlation key, so Grail generates its own even behind a proxy.
A trusted ingress can keep its own identifier separately.

Once calls `PasswordsMailer.reset(user).deliver_later`. Active Job
serializes locale and time zone and Solid Queue stores that payload.
Grail also carries the server-generated ID into jobs on both engines.
Mounting `web.RequestIDs` opts in. A private context key removes the
copy step from Campfire, Stockroom and generated password controllers
without a dependency between web and job. A later `WithEnvironment`
can replace or clear the ID. Each correlated job stores one JSON field.
A job ID identifies one subscriber's delivery, while the request ID groups every delivery
from the edit. Store neither the request context nor its cancellation,
headers or arbitrary report fields. An unrelated nested attempt clears
the outer request field.

Use pgx's tracer on the existing pool and context-scoped job observers.
This preserves transaction identity and leaves timing, output and
redaction policy visible in the application. It costs some setup per app
and does not provide a universal SQL hook across drivers.

### D65. Which attachment operations belong in storage?

Share the HTTP transfer rules. Campfire calls `storage.ServeDownload`
after checking membership and revision. Both apps use `storage.ServePNG`
for previews. The default single range follows Active Storage. Keeping
every original binary avoids a second policy for interpreting untrusted
media. Applications that need an inline original can choose a separate
handler after validating its format.

For a Rails browser upload, parse SHA-256 metadata, sign the returned
`storage.DirectUpload` with a server-selected key, then use `Accepts` to
check PUT headers. Applications choose keys and expiries, inspect the
bytes, publish and authorize attachment. A PUT grant alone cannot edit
a record. Keep a separate purpose for the final form and bind that grant
to its editor and expected revision.

PostgreSQL revokes access between chunks by checking membership and row
identity. Local files need atomic publication and a sweep synchronized
with attachment. Putting those operations behind one provider interface
would conceal which writes can roll back.

Use [storage.Disk](../../storage/README.md#local-disk) for private local files.
Rails DiskService copies to the final path before checking integrity.
Stage and validate first, then use a hard link so a delayed writer cannot
replace the winner or recreate a swept reservation. The application must
serialize its final reference check and removal with attachment.

SQLite photos fell from 288 to 221 lines. Disk adds 161 framework lines,
127 test lines and three operations on one type. A second caller in the
[generated shop](../../cmd/grail/testdata/portrait.go) uses the guide directly.
Generated code and database statements are unchanged. On Go 1.27.3 arm64,
the combined storage and inventory archives grew 0.15% to 97.76 MB.
Three alternating warm inventory rebuilds per version took 2.02–2.05 s.
For a 64×64 PNG padded with 512 KiB, two 30-upload runs used 54–55
allocations on success and 25 on checksum failure, down from 60 and 29.
Bytes rose from 639 to 645–648 KB and from 567 to 575–576 KB. Passing
the staged size allows one allocation for the input buffer. Growing it
with io.ReadAll took 1.19 MB on success.

[Remote mirroring](../../examples/sqlite/README.md#mirror-originals-to-a-private-bucket)
stays in the shop. When two products share an original, the first detach
revokes one link and leaves one private copy. Only local sweep makes
the key impossible to reattach. Use that fact to authorize remote deletion
without holding the SQLite writer during network calls. A lost PUT reply
can outlive a delete. Reconcile periodically from a fresh listing even
after a successful cleanup. This costs a full key scan and delays physical
removal. It preserves local reads through outages and keeps provider
authentication outside Grail.

For a [remote primary](../../examples/sqlite/README.md#publish-an-original-to-a-private-bucket),
reserve a fresh key in SQLite before uploading. A timeout after writing
`tea.png` leaves its outcome unknown. Retry conditional creation with
the same key and compare the stored SHA-256 and size even after a
precondition failure. Consume the reservation in the transaction that
attaches the verified object. A rollback restores the reservation.
Sweep checks both tables in one snapshot after expiring old reservations.
Once neither table contains a key, it cannot be attached again. This
costs a reservation write, a HEAD and periodic listing. It keeps network
I/O outside the writer lock and allows a late write to be collected.
The shop owns this protocol because it controls every attachment path.

For an [already published original](../../examples/sqlite/README.md#download-a-private-remote-original),
authorize before sending a bucket request and again before releasing
the bytes. Use `storage.ServeDownload` with a HEAD request to resolve
the single range. Pin the GET to the ETag observed on the bucket HEAD.
The shop trades an extra round trip and bounded staging memory for
the ability to discard a partial response after revocation or transfer
failure. The ETag protects the interval between those requests. It
does not authenticate the original upload. Keep keys immutable.

[Database snapshots](../../examples/sqlite/README.md#archive-an-inventory-snapshot)
use a separate private prefix. Rails delegates multipart uploads to
the Ruby SDK. The shop sends one part at a time through the existing
signing transport, keeping SDK dependencies in the reference bundle.
For an 8 MiB copy, a lost completion reply can leave the full snapshot
available. Check the stored bytes against the local digest before
accepting that result. This adds a local hash pass and can cost a full
download. It avoids treating a multipart ETag as a file checksum.
Keep the 5 MiB photo limit independent of archive size.

### D66. Which SQLite jobs can a batched clear remove?

Keep the original job ID for external deduplication. Limit each clear to
the jobs ready at its start. If a printer takes label 42 and releases it
between pages, the next page must leave 42 alone. Even a timestamp plus
the job ID cannot distinguish two admissions in one millisecond. The
[regression](../../job/sqlite/clear_test.go) deleted both a released job and
a retried one with that strategy.

Solid Queue bounds the operation by execution ID. PostgreSQL uses
admission IDs. SQLite increments a single generation at the start of
each batched clear and captures the highest job ID and clock in the
same statement. A [trigger](../../job/sqlite/migrations/003_clear_sqlite_jobs.sql)
records the current generation when a lease or failure returns to waiting.
Earlier clears skip those rows. A later clear can select them again.
This costs a column, a counter and an extra update on readmission.
It avoids copying a backlog into memory or holding the writer between
pages. Use `Labels.ClearReady(ctx, tx)` for all-or-nothing deletion.

### D67. How do SQLite jobs share capacity?

Use the [same group and key](../../examples/sqlite/README.md#limit-work-per-printer)
on both engines. A print job and a stock check can share one printer
even though their payloads differ. Count indexed holders inside SQLite's
single writer transaction. A separate semaphore would need another
lifecycle for creation, expiry and cleanup. Counting costs grow with
the configured capacity. Use small limits and measure large ones.

[Triggers](../../job/sqlite/migrations/005_limit_sqlite_jobs.sql) reserve a slot
on immediate enqueue and promote a waiter on success, failure, reschedule
or clear. Promotions record the current [clear generation](#d66-which-sqlite-jobs-can-a-batched-clear-remove).
An expired holder rejoins the queue when a waiter takes its place.
A live token's deadline supersedes the ready timeout.

Pollers probe for due schedules and expired holders before claiming.
Dispatch takes separate writer turns, so a competing worker can claim
the promoted job. Each admission rechecks eligibility. Select up to 500
due IDs by time and admit them by priority then ID in one transaction.
An ordered subquery in a bulk update admitted ID 1 before urgent ID 3
on SQLite. The [same regression](../../job/sqlite/concurrency_test.go) now
agrees with [PostgreSQL](../../job/concurrency_test.go).

The [standalone SQLite dispatcher](../../job/sqlite/dispatcher.go) uses the same
admission path as worker polls. An operator can dispatch just the labels
queue while every worker is offline. A shared printer slot still goes to
the best waiter across queues. Restricting promotion to labels would let
an operator bypass a more urgent invoice. SQLite serializes writers, so
probe candidates before reserving the writer, recheck deadlines and
eligibility inside the transaction, and interleave batch maintenance
between pages. Competing dispatchers may duplicate reads and return
an empty page after losing a race. They cannot double-admit the same
schedule.

### D68. What survives a SQLite scheduler restart?

Persist the next UTC instant with the task. A daily check due Monday
morning stays due after Tuesday's restart. Each tick advances one
occurrence per task. A payload edit keeps Monday's deadline and uses the
new payload. An expression change calculates a fresh deadline.

[SQLite](../../job/sqlite/tick.go) reads a page without holding the writer.
An occurrence updates its deadline only if the task ID, old deadline,
schedule and queue still match. This makes a stale selection harmless
even after deletion and re-creation under the same key. Serialize
the deadline change, job insert and occurrence marker in one writer
transaction. Keep the marker after completion to suppress replay. A
discard on a full concurrency key advances the schedule without a marker.

PostgreSQL can skip locked tasks and enqueue concurrently. SQLite
serializes writes, so use short transactions and expose contention
to the caller. A separate worker pool per scheduler would compete for
the same writer. Bound reads by page and freeze the highest task ID and
time at the first read. The [tests](../../job/sqlite/recurring_test.go)
cover overlapping selections, rollback and new tasks between pages.

### D69. When does SQLite finish a batch?

Use one counter row per batch. SQLite already serializes writers. Count
membership before admission so even a conflict discard contributes one
resolved job. A parked failure detaches once. Retrying that job manually
cannot change a report that another worker might already have delivered.

A batch of stock checks starts inside the stock transaction. An empty
batch attempts completion immediately. For later completions, register
`sqlitejob.BatchMaintenance(db)` with the worker. This adds up to a poll
interval of latency and requires a running poller. It keeps callback
serialization and recovery out of every job acknowledgement, administrative
clear and concurrency trigger. PostgreSQL can do this work inside a
trigger with exception handling. SQLite triggers cannot establish a
savepoint around a pair of inserts.

[Finalization](../../job/sqlite/batch.go) rechecks the pending count in the
write that claims completion. A late addition either joins before that
write or receives `job.ErrBatchFinished`. Both callback inserts share a
savepoint. On insertion failure, keep the member results and delay the
pair three seconds. A transaction failure leaves the batch eligible
again. Delivery can retry independently of the batch.

When a selected callback needs application code, defer the whole pair
to [BatchCallbacks](../../job/sqlite/callback_producer.go), including for empty
batches. For example, a printer failure raises the report priority.
Persist the producer requirement with the callback. This costs a JSON
check on drained rows and requires upgrading sweepers first. It keeps
a replica without the rule from silently delivering a routine report
once all binaries understand the flag. A separate savepoint per hook
allows a veto to skip one delivery without canceling its partner.

### D70. What does a SQLite checkpoint commit?

Keep the same job ID and batch membership until the last page. For
example, the [shop stocktake](../../cmd/grail/testdata/release_sqlite.go)
creates a product before pausing. Its new worker must resume after
that product and enqueue one audit for the entire stocktake.

Share the [continuation rules](../../internal/jobrun/steps.go) with PostgreSQL.
Charge each successful pause to the resumption counter under the reserved
empty retry key. This keeps the crash budget available even for thousands
of pages. A manual retry resets the budgets and keeps the last cursor.

Use the [same fenced update](../../job/sqlite/resolution.go) as retry
routing. In a transactional handler, a pause commits page effects and
progress together. A failed checkpoint rolls them both back. This
holds the SQLite writer for one page, so bound the amount of work.
An external handler may advance after an error. External effects can
repeat if the worker loses its lease before saving progress. Use the
job ID and page position together as an idempotency key.

### D71. How do browser and native sockets authenticate?

Keep the same-origin browser default. A shop and a staff console can
share a socket endpoint by listing both origins in one [predicate](../../actioncable/README.md#browser-origins-and-native-clients).
It replaces the default so the backend Host never grants additional
access. Keep the exact Origin setting for a single public frontend.
Use the scheme verified by TrustProxies. Ignore forwarded hosts because
the proxy contract does not validate them.

Give a scanner without Origin its own `ConnectNative` callback. It must
authenticate the device. Reject cookies on that path. This costs one
extra callback in a mixed application and prevents a missing header
from reaching the browser session handler. Rails allows disabling the
origin check globally. Grail keeps the check on every browser request.
Both callbacks return the same connection type and run on every reconnect.

Campfire keeps its single origin and session handler unchanged. The
mixed endpoint adds one origin predicate and a device authenticator.
No scaffold output or database work changed. The [handshake and
reconnect checks](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#action-cable-origins) add 267 test and
fixture lines against 57 net framework lines. Under the same local Go
build, a source overlay measured the web and actioncable archives at
3,255,970 bytes before and 3,263,014 after. The shared forwarding
package adds 118,428 bytes. This keeps web and its view compiler out
of actioncable's import graph. Build time, linked size and handshake
allocations remain unmeasured. Origin parsing runs once per upgrade.

### D72. Where do translated messages live?

Keep the catalog in the application. A form can pass one function to
`Form.Localize`. [Stockroom](../../examples/store/locale/messages.go) looks
up a field and code, then a product-wide code. An empty translation
preserves the original issue. The same editor selects the locale for
staff reports with `job.WithEnvironment`. A buyer receives separate copy
even when a French editor triggers the delivery.

Use Go fields and maps for fixed labels. Use a private `x/text` catalog
for interpolated mail with a French subject and Canadian French plural
forms. For example, the count in “1 avis non livré sur 2” selects the
singular. The product ID stays ungrouped in the link. This keeps the
locale explicit across goroutines and avoids a new framework API.
Revisit shared lookup rules when another app needs the same behavior.

The [editor and mail tests](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#regional-editor) added 229 net
test and fixture lines. Application code grew by 60 lines. Framework,
scaffold output and SQL statement counts were unchanged. A local source
overlay compared 1,000 rejected edits per language, including form binding
and rendering. Formatting every label raised French allocations from 256
to 343. With fixed labels, French took 274 and English 272 (previously
254). The Stockroom executable built with `-buildvcs=false` grew from
28,201,010 to 28,252,770 bytes. Compile time and delivery allocations
remain unmeasured.

### D73. Which upload does an inline quote name?

Sign a file identity. Resolve it within the destination room on every
write and read. For example, replying to an image in message 3 stores
an attachment tag whose signed value identifies
`gid://campfire/MessageFile/<uuid>`. The displayed image points to
`/rooms/1/messages/3/preview?file=<uuid>`. Both endpoints check membership.
The UUID selects the file and grants no permission.

Campfire keeps one file per message. Its ordinary download URL follows
edits, so storing that URL could show replacement bytes. A message
timestamp changes on unrelated edits. A sequence can reuse identifiers
after a migration rollback. The upsert (`PG/chat/attachment.go`)
takes the database's fresh UUID only when the original or preview changes.
A rename keeps the reference and updates its label. This costs one UUID
and unique index per file and an extra request when quoting a file.
Direct SQL replacements must also rotate the UUID.

Keep this lifecycle in the application. Rails can retain a blob through
a second attachment. Campfire intentionally stops showing a quote when
the original is removed. Keeping a second copy would change who controls
retention. Use the [existing document API](../../richtext/document.go) for
signature checks, ordering and presentation. The room lock serializes
changes, and one batched query resolves visible references without
fetching file bytes. [Verification](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#quoted-files) covers
replacement, access changes and stale editors.

SQLite follows [Once’s menu](https://github.com/basecamp/once-campfire/blob/8a58768a38d3a6e77cdedcf4a0d39fef66e0fe93/app/views/messages/_actions_menu.html.erb#L26-L39).
Only text messages offer Reply. This removes the extra signing endpoint
and the race between a file lookup and typing a new draft. For existing
rich text, the [blob partial](https://github.com/basecamp/once-campfire/blob/8a58768a38d3a6e77cdedcf4a0d39fef66e0fe93/app/views/active_storage/blobs/_blob.html.erb)
shows the name and size even inside a blockquote. The same batched
lookup that resolves mentions checks the room and random 128-bit file
ID. It reads no preview data. No caller needs a quote flag on
`richtext.Inline`.

### D74. What authorizes a delayed dependent deletion?

Keep deletion policy in the application. Enqueue work in the transaction
that retires the owner. Capture the IDs the operation covers and check
ownership again at execution. Use the existing typed queues and a short
transactional handler for each bounded batch.

For example, retiring order 1 captures line IDs 1 and 2. If line 2 moves
to order 7, the worker's `DELETE FROM lines WHERE id=$1 AND order_id=$2`
leaves it there. Rails' default job deletes both. If the second deletion
fails, Grail rolls the batch back with its acknowledgement. Rails may
already have committed the first deletion. A restored owner cancels
the trial's pending work. Rails raises an owner error. See the
[comparison](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#delayed-dependent-destruction).

This costs an ID scan during retirement, durable IDs in the queue and
one owner check per batch. Use immutable identities or include generation
keys if IDs can be reused. Coordinate restores and attachment changes
with the worker when they can overlap. A hard delete cannot leave rows
behind an immediate foreign key. Keep database cascades where the
application needs immediate cleanup.

Campfire (`PG/chat/administration.go`) instead revokes
memberships immediately and queues the room ID. The worker locks the
room and checks for new members before deleting it. A generated callback
could not infer whether to preserve a rejoined room or remove a fixed
set of lines. Neither case requires a new public association API.

For [shared tags](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#delayed-through-deletion), decide who owns
the target. Deleting post (1, 7) cascades to its links. Rails also queues
the tag keys (1, 1) and (1, 2). Use that policy when deleting a tag should
remove it from every post in tenant 1. When other posts own their uses,
delete only unreferenced tags. This costs a target lock and a fresh
reference check on PostgreSQL. Carry the tenant once in each job and
include it in every lookup, ownership check and delete. A foreign key
alone cannot choose the retention policy.

For [singular targets](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#delayed-singular-deletion), a cover
carries its current story ID, so check it directly in the delete. A
polymorphic writer needs both kind and ID. Map the kind to a closed
set of statements. A reference to studio 7 says nothing about author 7.
Without a foreign key to acquire a lock, PostgreSQL claimants must take
`FOR KEY SHARE` on the author and abort if it is missing. Cleanup takes
`FOR UPDATE` first and checks references in the next Read Committed
statement. A single conditional delete can wait on the right lock and
still use a stale snapshot. Use separate foreign keys if writers cannot
cooperate.

For example, suppose cover 7 has identity key 70. Capture 70 in the job.
A new cover 7 gets key 71, so retrying the old job cannot remove it.
Allocate these keys once per target lifetime. If the story itself can
be recreated, a row lock on a missing story protects nothing. In the
PostgreSQL trial, both creation and cleanup take the same transaction
advisory lock for the story ID. Cleanup reads the owner in the next
statement. SQLite's transactional worker already holds the writer
reservation. Keep this coordination local to applications that reuse
IDs. Campfire relies on generated room IDs staying unique over time.

### D75. Who schedules cache expiry?

Use [Maintenance.Run](../../cache/expiry.go) with a pool-backed Prune method.
For example, four new labels per interval and two batches of four can
clear eight old labels per interval. Solid Cache schedules expiry from
write counts and samples candidates. A timer also cleans up quiet
namespaces and leaves request latency independent of scheduling work.

Keep a one-batch default and return failures unless the application
explicitly chooses to retry. The [printer](../../examples/sqlite/labels.go)
reports SQLite writer contention and tries again after a full rest.
A fixed rest costs throughput during a backlog but prevents a slow
capacity scan or recurring lock failure from starting a tight loop.
One scheduler replaces the PostgreSQL, SQLite and sharded Maintain
methods. Call Prune directly for an application-owned write trigger.

### D76. When can a stream authorize the next message?

Wait for the socket write result before returning from Transmit unless
canceled. A slow reader can otherwise hold up message one while the
producer approves message two with stale permissions. The
[regression](../../actioncable/pressure_test.go) revokes access during the first
write. That frame can still arrive. The next check rejects the reader.

This costs a buffered result channel per frame and gives up read-ahead
within a sequential producer. The writer can finish after cancellation
without waiting for the caller. Concurrent producers still check access
independently. A successful write cannot establish what a client applied.
Use replay positions and deduplicate on reconnect. The change requires
no new public types, generated code or database state.

### D77. When has SMTP accepted a message?

Use [Message.SendSMTP](../../mailer/smtp.go) with an application-configured
standard client. Keep the connection policy in Go and give the worker
one submission result. This avoids duplicating envelope extraction,
recipient checks and final reply handling across senders. Stockroom can
keep its existing HTTPS provider.

On the [loopback peer](../../mailer/smtp_test.go), Action Mailer and Go's
`smtp.SendMail` both returned EOF when the server disappeared before
acknowledging DATA and when it disconnected during QUIT after accepting
the message. Retrying the second case can send a second copy.
Finish submission at the positive DATA reply. Treat a lost reply as
`ErrDeliveryUnknown` and leave the retry decision with the application.
Keep 4xx and 5xx codes while discarding potentially private reply text.
The caller sets deadlines and closes a failed connection. After success
it can reuse the client or quit without changing the submission result.

### D78. What does a SQLite worker registration own?

Keep process registration and replacement in `job`. The SQLite adapter
owns its scheduler, dispatcher and queue SQL. Moving the supervisor to
`job/sqlite` would require exporting registration, heartbeat and Unix
child coordination across the package boundary or duplicating them.
A wrapper around `RunSQLite` would add a second way to start the same
group. The shared startup transaction does pull `record/sqlite` into
`job`. It does not import the modernc driver. Keep this cost visible
when measuring application builds.

Keep the declared package name `sqlitejob`. Eleven of sixteen Go files
and templates importing the adapter also imported `record/sqlite` in
the ownership trial. A package rename overlay broke an external
`queue.PollTx` caller with `sqlite redeclared`. An explicit import alias
restored compilation with the same 7,315,346 executable bytes. It would
add that alias to generated authentication and require source edits
without changing SQL, runtime allocations or payloads. Both process
modes passed two shuffled race runs including registration rollback,
contention, pruning during a claim and child replacement.

Use the same goroutine supervisor on both engines. For a standalone
Unix command, `(job.ExecSupervisor{}).RunSQLite(ctx, db, printer.Process("labels"))`
isolates each service in a fresh process. Each child opens the same
file. This costs a pool per process and adds competing writers. It
lets a printer crash without taking down the scheduler. Keep the
scheduler sync in the parent so replacing a service preserves edits.
In-process registration can share one startup transaction. Each Unix
child must register itself after launch to record its actual PID.
See [the process checks](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#sqlite-unix-child-processes).

The application
selects the pool explicitly and gives each worker its polls. For example,
`supervisor.RunSQLite(ctx, db, printer.Process("labels"))` registers the
printer and runs its start, stop and exit hooks. A plain `printer.Run(ctx)`
still needs no registration. The extra writes and writer contention buy
operator visibility, lease-independent recovery and service replacement.

Keep each registration ID unique. Validate names when starting the
group. A unique constraint on group and name prevented a replacement
from starting when the expired row survived a failed delete. The old
service must finish draining before replacement. Its row can wait for
the next successful prune.

Solid Queue fails claims when pruning a dead process. In Grail a
registration samples activity. The job token and deadline determine
who may finish the attempt. An operator pruning a stale printer cannot
release its live label to a second printer. This delays redelivery after
a crash until the job lease expires. See the [worker checks](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#sqlite-worker-registration).

A group can also own a scheduler and dispatchers. For example,
`supervisor.RunSQLite(ctx, db, clock.Process("daily"), dispatch.Process("admit"))`
updates static tasks and registers both services in one transaction.
A rejected registration restores the previous schedule. Replacement
starts a new loop against the committed rows. Reapplying the original
list on each restart would silently undo another replica’s edits.
Keep the dispatcher settings on its registration and inspect recurring
tasks in the shared table. This avoids duplicating mutable task lists
at heartbeat time. It cannot tell an operator which keys an individual
scheduler last observed. See the [restart checks](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#sqlite-scheduler-and-dispatcher-supervision).

### D79. How should PostgreSQL handle a large list of IDs?

Choose `arel.EqAny(Users.ID, ids)` for a scalar column and one bound
PostgreSQL array. Keep `Users.ID.In(ids...)` for an expanded list on
either engine. Ecto SQL distinguishes an interpolated list from literals.
Go’s variadic argument loses that distinction. An automatic cutoff also
depends on other parameters in the statement and whether pgx can encode
the array. The caller chooses explicitly. A package function avoids
adding a method to every generated column.

Campfire (`PG/chat/administration.go`) uses the predicate
for a room-scoped delete and the [grant](#d80-how-should-a-query-expose-a-write).
Empty input is a domain error before deletion. See the
[measurements and limits](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#large-room-memberships).

### D80. How should a query expose a write?

Choose `With(arel.Write("granted", insert))` for a PostgreSQL write.
The caller supplies the same guarded mutation used by `record.Exec`.
Only the top-level statement can own it. This keeps a reusable scope
from carrying a mutation into a subquery. A known empty result cannot
skip execution. Use `Returning` when another operation needs new values.

Campfire sorts and compacts a copy of the requested IDs and compares
the count of active matches with the distinct input length. Counting
inserted rows would reject members already in the room. Checking before
the insert in a separate statement would use a different snapshot.
The enclosing transaction rolls back any grants on a mismatch.
The [grant comparison](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#data-changing-ctes) favored this
over repeating the previous set difference in the query builder.
It spends more Go memory on distinct IDs and avoids sending duplicates.

### D81. Register template handlers per view set

Pass a `web.ViewHandler` value alongside the typed entries at load time.
In the [generated shop](../../cmd/grail/new_test.go), `_card.html.card` expands
`[[stock]]` to a call to the existing Go helper. Changing the file format
requires no edit to a controller, partial call or standalone entry.
The original `.html.grail` key still identifies the checked contract.
A native file wins, then registration order breaks ties within a format.

Rails registers handlers globally and lets them generate Ruby. Grail
translates trusted files into Grail source once per file per snapshot.
This keeps registration local to the app or mailer, preserves Go type
checks and contextual escaping, and adds no handler dispatch to rendering.
It limits extensions to what the compiler can express. A translator that
changes line counts owns the resulting diagnostic mismatch. Reserve
`.jinja` for an implementation that supports its semantics.
See the [handler comparison](view-study.md#template-handlers).

### D82. Choose validators for a representation before rendering

Keep `web.Private` for a versioned private response. A published catalog
can return [web.Conditional](../../web/README.md#modification-dates-and-public-responses)
with `Public: true` and a publication time. Use `net/http` for precondition
order, range checks and HEAD. Retain the modification date alongside
the strong ETag on a 304 to match Action Controller.

Rails' `fresh_when` can infer a timestamp from a record. A record rarely
knows when its template or associations changed. Require the caller to
supply the date and version it can defend. Distinct public and private
ETag prefixes prevent accidental reuse when changing policy. Shared
responses always require revalidation. Reject form protection and staged
cookies on the public path, including cookies added after rendering.
The application still owns viewer isolation and cache variation. These
checks cannot identify personalized bytes or control outer middleware.
The [shop and Action Pack checks](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#conditional-catalog-responses)
exercise the distinction.

### D83. Who owns a photo inserted through Trix?

SQLite inventory gives each new upload a [gallery attachment](../../examples/sqlite/db/migrate/20261216060000_gallery_photos.sql)
owned by its destination product. Inserting a second photo leaves the
product's primary image and existing quotes intact. Repeating an image
can give it a second caption without storing its bytes again. The owner
can revoke all quotes by removing its last occurrence.

Rails' [attachment uploader](https://github.com/rails/rails/blob/72fd525d9c012ecfe8177eeeb7988000a7cd873b/actiontext/app/javascript/actiontext/attachment_upload.js)
returns an attachable SGID and blob URL after a direct upload. Inventory
uses Rails' Active Storage client with SHA-256 and gives Trix a temporary
grant and preview URL. Only a successful versioned save issues the
durable reference. This costs a second attachment lookup in the same
SQL statement and requires periodic file cleanup. It keeps abandoned
uploads out of the catalog and allows the application to recheck the
editor and product at save time. The ownership rules live in the
[shop](../../examples/sqlite/README.md#upload-directly-from-trix).

### D84. Where does worker configuration get checked?

The application owns the check command. For example, a generated
`cmd/passwords` builds its real mail poll before choosing between
`worker.Check()` and `worker.Run(ctx)`. A standalone framework command
cannot reconstruct closures over the application's database and mailer.

Library checks share validation with startup. A supervisor checks all
children before writing the first registration or synchronizing static
tasks. SQLite prepares the resolved schedule outside the writer lock.
The application can also test its own dependencies during boot. This
costs a database connection in the generated command. It catches pending
migrations without running a poll that could consume a queued reset.
Pool sizing stays with the application because a poll can use several
connections, a separate pool or no database at all.

### D85. When can a direct bucket upload enter a gallery?

SQLite Inventory hands the browser a short-lived create-only URL and
signed headers. The application supplies the [provider signer](../../examples/sqlite/README.md#send-gallery-originals-to-a-private-bucket).
The shop independently reads the immutable object, checks its size,
digest and image type, and builds a thumbnail before entering a writer
transaction. Only a verified reservation can become an attachment.
The save transfers its thumbnail and consumes its key atomically.

This costs a bounded read per verification and stores a PNG in SQLite.
It avoids granting permanent access to unchecked uploads, keeps bucket
latency outside the writer lock and lets other shop processes serve
previews without shared disk. A lost PUT response can leave an object
until cleanup. Keep a single private primary per prefix and use the
reservation-aware sweeper.

### D86. What commits when a bulk submission fails?

Pass a managed transaction to both queues. For example,
`Labels.EnqueueAllWith(ctx, tx, changes, job.Options{Batch: id})`
submits a set of snapshots. Batch membership remains explicit.
Independent jobs can use the same operation without a batch ID.
An observer receives one provisional event for the submission.

Keep PostgreSQL COPY streaming. SQLite uses bounded multi-row inserts
inside one savepoint. This adds a clock read and savepoint commands
but caps the number of payloads held during encoding. If the last label
fails to encode, a caller that handles the error and commits cannot
publish a prefix of the run. Return the error to roll back the entire
transaction on either engine. A deliberate discard on a full key
counts toward batch completion, as in [Solid Queue](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#bulk-label-runs).

### D87. When does a through path load a pointer?

Infer cardinality from the two direct edges at generation time. A
unique room feature referencing a channel gives
`room.ChannelThroughRoomFeature *Channel`. Keep the existing collection
type whenever either edge can return multiple rows. A scope can hide
a result but cannot prove uniqueness. A change to the supporting key
requires regeneration and may require updating the declared path.

Use the existing through loader and query methods. This keeps the
[scoped preload](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#singular-through-reads) at two queries
without a new runtime type or configuration flag. Reading the final
pointer leaves the intermediate field alone. Replacing a singular link
can involve application-owned fields such as who enabled the feature.
Require an explicit write to that row and reject `writable` on the path.

A [shared intermediate](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#through-a-shared-parent) can
also be reached by following an owner's foreign key. For example,
`Subscriptions.RoomFeaturesThroughChannel` is a collection because a
channel can feature in many rooms. Keep this path read-only as well.
Relinking the subscription and editing the shared channel are separate
operations. Use explicit preload after a key change to keep SQL visible.

### D88. How does a receipt sweep progress past locked rows?

Keep `mailbox.PurgeBatch` for a single deletion and give a serial worker
one `mailbox.Sweep{Before: cutoff}` per pass. Call `sweep.Next(ctx, db, 500)`
once per worker turn. Order by processing time and ID so two receipts at
the same instant can straddle a page. The cursor advances only after the
database returns the deletion count and final key. Discard it on rollback
or restart. The next pass revisits locks and late commits.

[Stockroom](../../examples/store/retention.go) holds the cursor in memory.
Repeating the independent page scanned the same locked rows on every
turn. A durable checkpoint would require coordination with retries and
could strand older rows. The [contention test](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#locked-receipt-backlogs)
measures the gain and guards the query plan. The cost is a wider partial
index, an index rebuild on upgrade and a bounded sort of deleted keys.
Keep the database clock, cleanup cadence and retention interval explicit.

### D89. How can one Action Cable command send several messages?

Return `actioncable.Replies{rows, cursor}` to send two messages to the
invoking subscription. A normal slice remains one array. Only the outer
result has this meaning. Keep the existing action signature and the
single socket writer. This avoids passing a writer through every action
and prevents a retained callback from writing after the action returns.

[Rails transmits during the action](https://github.com/rails/rails/blob/72fd525d9c012ecfe8177eeeb7988000a7cd873b/actioncable/lib/action_cable/channel/base.rb#L245-L256).
Grail starts sending only on successful return. An error rejects the
whole result before encoding. After writing starts, failure can leave a
prefix visible. Bound the result in application code because the entire
series stays in memory and shares the command loop with heartbeats.
Use Stream for incremental production and changing permissions.
[Socket checks](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#ordered-action-replies) exercise both the
Rails channel and the receiving JavaScript client.

### D90. How does a channel switch a source?

Return a [StreamChange](../../actioncable/README.md#switching-streams) from an
action. A room picker replaces the producer named `room` while `alerts`
continues. The application authorizes topics and chooses bounded slot
names. Rails tracks broadcasts with `stream_from` and `stop_stream_from`.
Naming the role separately lets a Go producer change topics or transports
without exposing a client-controlled registry.

Resubscribing would tear down unrelated sources. Keep `Streams` for fixed
groups. Independent replacement costs a child context and completion
channel per producer plus a map on streaming subscriptions. The socket
waits for cleanup before replacement, so a slow producer delays commands.
This lets revocation win the race with replacement. Applications that need
gap recovery must retain a cursor. See the [comparison](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#switching-live-sources).

To pause a whole feed, return `actioncable.StopAllStreams{Reply: "paused"}`.
An explicit action result avoids reserving a wildcard slot or giving
callbacks mutable access to the registry. Cancel every source before
waiting for any single one. Otherwise two producers that coordinate their
cleanup can deadlock. The writer makes two passes over the active slots,
keeps the subscription and runs no channel teardown on success. If errors
compete, choose the wire outcome independently of map iteration order.
[Pause tests](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#pausing-a-channel) cover the competing outcomes.

### D91. How do validation failures cross a JSON boundary?

Encode `model.Errors[T]` as an object of message arrays, matching
Active Model. A client can display `errors.name` or `errors.base`
without parsing a sentence. Preserve duplicates. This allocates a map
when encoding and loses ordering across keys. Keep `All` for ordered
issues, codes and custom responses. A field named `base` and an object
error share a JSON key. In Go, `issues.HasCode(nil, "closed")` checks
only object errors. Exact field and code checks walk the immutable list
without building a map or depending on translated text.

The [Stockroom action](../../examples/store/web/controllers/product_updates_controller.go) chooses its response
format before writing and only exposes a single validation failure.
A failed rollback remains a server error even when the validation issues
can be extracted. [Comparisons and fault checks](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#validation-messages)
cover this boundary.

### D92. Which child does a validation error identify?

A client correcting an existing page needs the position in the submitted
collection. A newly rendered page needs the position in its rebuilt
collection. In [inventory](../../examples/sqlite/README.md#locate-a-rejected-child)
a blank addition followed by a bad pack yields `packs[1].label` in JSON.
The HTML form can show that same pack first if no packs were saved.

Use `issues.Import("packs[1]", pack.Form.Issues...)` to copy messages
and codes without changing the child. The application supplies the path
after resolving ownership. A number in that path never selects a record.
Go cannot type-check composed path strings. Keep typed errors on each
child and construct paths only when combining rejected inputs. This
costs an ordinal per row and a copy per imported issue. It avoids
retaining an association graph or allocating by the largest client key.
[Both Rails modes](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#indexed-validation-errors) exercise this choice.

### D93. When can a loader change cache expiry and version?

Use [FetchWith](../../cache/README.md#expiry-discovered-during-a-fetch)
for a supplier quote whose revision or deadline arrives with the price.
Keep ordinary Fetch and bulk callbacks unchanged. Active Support gives
the single-key block a private copy of its options. Grail exposes only
write settings there. The lookup and lease still use the original request.
A second method costs an extra callback signature and keeps the common
path free of mutable configuration shared between callers.

Pass the absolute deadline to the database in the same conditional update
as the value and revision. Converting it to a duration before waiting for
a connection can extend validity. Rails can reject a negative duration or
discard it during option merging. Grail stores an already elapsed deadline
as expired, preserving the explicit stale-read policy. Bind encryption
to the published revision. A late writer can return its own result but
cannot change the winner's metadata. See [the engine comparisons](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#loader-selected-expiry).

### D94. How should a worker deliver mail to local files?

Pass `mailer.FileDelivery(outbox)` to the generated password mailer
on either database. Keep the directory in application ownership.
Action Mailer's file adapter appends a copy for each distinct envelope
recipient. A reset retry should replace the old link, and a blind
recipient should never appear in a pathname. Preserve one complete
MIME file per message ID. Hash the ID so valid mail syntax such as a
slash or a long local part cannot determine a filesystem path.

Publication costs one encoded buffer and a same-directory rename.
Concurrent attempts with the same ID leave the last successful rename.
This assumes local filesystem replacement semantics and makes no crash
durability promise. File delivery runs outside a database transaction.
[Local file checks](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#local-file-delivery) cover application
retries and the [D50](#d50-what-should-an-outbound-message-own) separation
between the MIME message, private recipients and committed capture.

### D95. Who owns local SQLite mail capture?

Import `github.com/mbriggs/grail/mailer/deliveries` only for durable capture.
Call `deliveries.CaptureSQLite(ctx, tx, id, message)` inside `PollTx`.
PostgreSQL workers use `deliveries.Capture(ctx, tx, id, message)`.
The queue supplies the identity and transaction. Install the table
through the job migrations as on PostgreSQL. This costs one empty table
for workers without mail and avoids coordinating two installers for a
single operation. Keep the job ID after removal from the pending queue.
A foreign key with cascading deletion would erase every completed letter.

The PostgreSQL baseline creates the table and four subsequent migrations
extend it. SQLite adds it at version 14. Splitting the installer would
require coordinating existing migration histories and the PostgreSQL
schema rollback for one optional table. Keep the SQL with jobs and
verify [installation](../../cmd/grail/install_test.go), [PostgreSQL upgrades](../../mailer/capture_test.go)
and [SQLite downgrade refusal](../../mailer/sqlite_test.go). Neither queue
needs the delivery package to run.

A standalone Go 1.27.3 arm64 app encoding one fixed message went from
245 to 195 dependencies (12 pgx packages to zero) and 5,562,994 to
5,091,858 executable bytes. Three forced `go build -a -p 4` runs per
layout took 4.71–5.52 s and 2.47–2.52 s respectively. These sequential
local runs include toolchain work and background load. MIME bytes matched.
Encoding stayed at 36 allocations and 1,209 bytes. Capture against a
stub transaction stayed at 14 and 504, with one insert on either engine
and no additional queries. The split adds four framework lines, four
example lines, 27 test lines, a package and `Message.CheckCapture` for
validation without transport fields. Generated code is unchanged.
Injecting a record import failed [dependency verification](https://github.com/mbriggs/grail/blob/d5bbce92/tools/testlog/inventory_test.go).

Give the first committed message for each job a stable place in the
mailbox. Repeated content from distinct jobs remains visible, as with
Action Mailer's test adapter. Job order makes inspection repeatable
when priorities change execution order. An open mailbox can gain an
earlier entry, so an offset cannot serve as a delivery cursor.
Use [file delivery](#d94-how-should-a-worker-deliver-mail-to-local-files)
when the application needs MIME bytes outside a transaction.

### D96. How does a SQLite mailbox handle competing writers?

Keep [D51](#d51-where-does-inbound-delivery-commit) on SQLite. Install
`job` and `mailbox` together. A relay takes a pool and owns its commit.
The application receives a native transaction from
`Router.ProcessOneSQLite`. Share relay validation, parsing, suppression
and retry policy across engines. Keep transaction and notification
queue types specific to each engine. A mismatched notification must
fail the terminal operation so an operator can recover the job.

Use a unique digest and a monotonic receipt ID. A late retry must never
select a new message after the old one was purged. Each bounded purge
takes the SQLite writer once. PostgreSQL can skip locked rows and needs
a cursor to avoid revisiting them. SQLite can restart at the oldest
remaining index entry. A concurrent relay may need to retry the whole
request. The [writer checks](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#sqlite-inbound-mail) cover
both commit and rollback of a competing purge.

### D97. How does a handler read original mail?

Keep the parsed `*mail.Message` argument. Like `job.Current(ctx)`,
`mailbox.Current(ctx)` exposes the identity of the current unit of work.
The receipt ID survives retry even when an operator creates a new job.
Use `receipt.Source()` for a byte-exact archive. Rebuilding headers loses
line folding, duplicate field order and original whitespace.

This keeps both handler signatures and avoids a second query. The cost
is [two small allocations](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#original-receipt-source) per
parsed message and the lifetime of the source in the handler context.
Copy only on explicit access. The caller can change the returned bytes
without changing the parser input. Ordinary formatting redacts the
receipt. Applications control any additional storage and its expiry.

### D98. Which recipients select a mailbox?

Use `mailbox.Recipients(msg.Header)` once per attempt and a Go switch
in route priority order. This replaces repeated parsing for every
candidate mailbox. It costs a full parse even when the first To address
would match. That lets a malformed later field invalidate the whole list.

[Action Mailbox comparisons](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#mailbox-recipients) show that
Ruby Mail retains the last repeated To, Cc or Bcc. The old ticket example
considered every occurrence and could pick a different desk. Reject
ambiguous headers with `ErrBounce`. Keep repeated forwarding hops, one
address each. Compare parsed addresses for all fields, including a
forwarded address with a display name. Rails string routes compare
forwarding fields verbatim. Its address objects expose the mailbox.

This helper is optional. The handler decides whether forwarding headers
are meaningful. Stockroom deliberately accepts just one To field with a
single token-bearing address. Neither the sender nor a matched route
identifies an authorized user.

### D99. Where should a browser preview run?

Mount `preview.New(message)` from `mailer/preview` in the development
server. An explicit route takes the place of class discovery. The
sending package keeps HTTP and the HTML parser out of its build.
The application chooses which synthetic examples to expose.

Rails rewrites matching source strings in an HTML part. A probe also
rewrote a sample attribute in visible prose. Resolve only HTML image
source attributes in a parsed copy. Parsing can normalize markup.
Store the prepared tree and Base64 images once per example. Repeated
references still cost response bytes. Limit the preview to the body,
keep the delivery message intact and give each response a sandbox
policy. [Browser tests](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#inline-mail-previews) cover the
trusted outbound case. The ticket desk separately authorizes and
rebuilds inbound content.

### D100. Where do generated associations stop?

Generate associations, inverses and through paths only within a Go package.
Choose packages around domain ownership. A foreign key across packages
still belongs in the database. Preserve its scalar or composite columns,
catalog metadata and constraints. Moving a table must never silently
weaken referential integrity. Reject a declared through path that crosses
packages with a useful diagnostic.

For example, fulfillment owns orders and line items. Accounts owns users.
Preload line items locally. Keep `orders.user_id` referencing `users.id`.
An operation needing both domains can call the accounts package explicitly,
passing the same transaction. For a list, batch the keys or use a typed
join. Decide what a missing or inaccessible target means for that operation.

For an order dashboard, fulfillment can own a SQL view joining orders
to the permitted account columns. Assign `order_summaries` to fulfillment
in `grail.json`. Query its generated fields without importing account
records. Include tenant keys in the join and apply the caller's visibility
rules. A view still depends on its source schema. Coordinate changes in
migrations and plan refresh and acceptable staleness for materialized data.

[Shop measurements](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#order-views-across-domains) found one
query for the view or typed join and four for batch reads. Keep generated
views read-only. Inferring an identity from projected columns risks
writing the wrong rows, and PostgreSQL can accept writes through simple
views even without an inferred key. Update the owning table explicitly.

Generating edges in both directions can create Go import cycles. Generating
only one direction makes the package dependency a consequence of schema
layout. Keep dependencies explicit even when a single generated edge would
compile. Frequent bidirectional navigation is a reason to reconsider which
package owns the tables. The cost is explicit query composition and a
choice of consistency boundary for multi-query reads.

The [connected build](record.md#connected-roster-at-scale),
[roster deletion](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#rosters-during-deletion) and
[collated joins](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#collated-channel-keys) support this choice.

### D101. Is Windows a supported platform?

No. Grail does not promise Windows compatibility for development or
deployment. The CLI uses POSIX shell scripts and process supervision
relies on Unix facilities. Keep the platform scope explicit in the
[setup guide](../../README.md#scaffold-a-web-app). Windows portability checks
are informational for release planning. A Windows result is not required
for release readiness.

### D102. Where do named times belong?

Use [calendar.ZonedTime](../../calendar/README.md#named-time-zones) in a report
and `calendar.LoadLocation` for Rails display names. Jobs keep execution
locale, request IDs and scheduler offsets. Keeping the time type in job
made even a standalone JSON report depend on both record adapters.
The move adds five production lines and one public lookup function. Generated files
change only in package name for the Rails mapping. No application glue,
database statements or generated record changes are required.

On Go 1.27.3 darwin/arm64, a standalone caller marshaling the second
Toronto 01:30 on 2025-11-02 dropped from 240 to 81 dependencies and
6,120,786 to 4,161,474 executable bytes. A duration-only binary stayed
at 3,073,634 bytes. Three sequential forced builds per layout with
`go build -a -p 4` took 3.24–3.29 s before and 1.67–1.83 s after.
UTC encoding stayed at seven allocations and 248 bytes. Named instant
JSON matched byte for byte. [Both workers](../../examples/store/report_window_test.go)
read the prior wire value including nanoseconds. A [live Rails check](../../calendar/rails_test.go)
compares all 156 zone names. Historical and future offsets still depend
on installed time zone data.

### D103. Should build costs change the query or driver APIs?

Keep the current column methods and native transaction types. The
[paired builds](../research/builds.md) failed the
40-table adoption test. Making callers write `arel.Add(score, 1)` saved
about 1% of archive bytes. The 100-table edit still compiled over a GB.
Organize around D100 and budget for concurrent compilers on a cold build.

A PostgreSQL shop compiles the SQLite driver for the CLI alone. SQLite
applications do compile pgx. The [startup experiment](../research/builds.md#application-and-tool-dependencies)
isolated most linked pgx code to migration checking. Moving record, job
and cache adapters would change imports and generated signatures while
leaving that path live. Keep one Runner.Check for either engine in v0.1.
Investigate a narrower startup boundary first if distribution size matters.
Require identical pending, missing-file and error handling before changing
it. No production, generated or application code changes follow from this
trial. The existing database and allocation costs stand.

### D104. Where should WebP encoding live?

Use `storage/webp` for applications choosing lossy thumbnails. Share
orientation and scaling through `storage.Fit`. Campfire selects a 512px
limit at upload and keeps its existing transaction, signed links and
fallbacks. `storage.Preview` serves generated PNG and WebP bytes without
a format switch in either controller. Existing PNG callers keep their API.

On [three Once fixtures](https://github.com/mbriggs/grail/blob/d5bbce92/VERIFICATION_MATRIX.md), mayahiro/go-webp at quality 75
produced 14,014 bytes in total, versus 16,412 with gen2brain/vpx and
19,084 with KarpelesLab/gowebp. The latter two encoded faster but also
register global image decoders. Prefer the smaller encoder-only dependency
and cancellable writes. On darwin/arm64 the stripped Once build grew
723,152 bytes. The largest observed allocation total per thumbnail was
13.2 MiB including source decode, across three runs per fixture. This is
neither peak memory nor a bound on concurrent uploads. The base storage
package does not compile the encoder.

### D105. Who owns offline notifications?

Use [webpush](../../webpush/README.md) for Web Push encryption, VAPID and
pinned HTTPS delivery. Once delegates those tasks to the web-push gem
and WebPush::Connections. Grail uses the Go standard library. The
application lists provider domains, chooses urgency and manages
subscription expiry. Use `webpush.Providers.Resolve` at registration.
Pass that policy to `Sender.Send`, which resolves the request endpoint
at delivery and pins the result. Applications no longer carry an address
between calls. The transport pools by IP and host, preserves TLS hostname
checks and never follows redirects.
The worker closes idle connections on exit. As in Once's web-push
3.1.0, only 410 signals expiry. A 404, rate limit or TLS failure
cannot establish that the device unsubscribed. Expose HTTP status
without logging subscription URLs or response bodies.

A generated SQLite shop rejected a stock alert after the service address
changed between registration and delivery. Campfire adds membership
and signed mention checks, browser badges and session revocation. Its
worker keeps the private key out of the web process, so even the test
button queues a job.
Message publication checks for devices once and enqueues one job in
the same transaction when present. Once queues a batch on a thread pool.
Campfire reads only the ten devices it can send to concurrently. It
releases the snapshot before sending and waits for that group before
checking the next. This limits stale access decisions at the cost of
more local reads and waiting for the slowest device in each group.
Paging by member and device keeps SQLite from sorting the whole room
for each group. Provider failures are reported per device. A worker
crash can repeat a delivery.

Compared with `a55d60cb`, one `Send` with a `Notification` replaces
manual resolution, request preparation and IP handoff. Tests can capture
the encrypted request after provider checks. Campfire drops 14 production
lines. Grail adds 23, with no SQL or generator changes. The webpush archive
grew by 5,918 bytes on Go 1.27.5 darwin/arm64. Build time and binary impact
remain unmeasured. Over 300 attempts with a fixed resolver and an existing
payload, both versions used eight allocations for a rejected address and
207 through a failed dial. Preparing before checking DNS cost 183 on
rejection. `TestPinnedPush` caught reuse after failed resolution.

### D106. How should Grail fetch a pasted link?

Use [publichttp.Transport](../../publichttp/README.md) with the standard
HTTP client or directly for one hop. Once shares Surfguard between
Open Graph and push. Grail shares address selection across those two
paths. A preview gets a fresh connection per hop so a redirect always
checks DNS again. Push retains its provider allowlist and bounded pools.

This adds 140 framework lines. Campfire removes 17 net lines from push
and adds a new preview workflow. The generated shop can use an ordinary
HTTP client with one transport option. No generator or database changes.
Literal address checks allocated zero bytes on accepted and rejected
paths on darwin/arm64. DNS, HTTP, build and binary costs are unmeasured.
[Verification](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#public-http-destinations) covers a changed
DNS answer and stalled reads.

For preview text, keep valid UTF-8 even when the page omits its charset.
Once drops non-ASCII bytes in that case, including names and emoji.
Strip invalid bytes and Latin-1 fragments containing C1 controls.

### D107. Where can an unsigned attachment become a signed one?

Only an explicit archive reader can call [richtext.Import](../../richtext/import.go)
with application signing authority. Rails Action Text converts Trix figures
and Once interprets Open Graph attributes or embedded Lexxy HTML. Grail
shares the tag and JSON parsing across applications. Campfire chooses
which fields to trust and checks each URL against the request host.
The normal submission path still requires a verified token.

Once also extracts a User ID from an invalid Rails 7 signature after
key rotation. Keep Rails Action Text's signature check for identities.
An archived number alone cannot identify a user in the destination
database. Render an unverified mention as `@someone` and reject it on
submission. A trusted import must map users and issue fresh tokens.

This adds one callback and one data type. It avoids a second Trix parser
in Campfire and leaves the generated shop free to supply its own photo
lookup. Archived previews incur an extra parse and signature on read
until edited. No additional per-card queries, schema or generated code.
Build time, binary size and allocation changes remain unmeasured.

### D108. How does a file-only form satisfy the allowlist?

Rails permits an UploadedFile as a scalar. Grail accepts an explicitly
selected `*multipart.FileHeader` in the operation input. A Campfire
message can now contain just an attachment. Previously the same POST
failed as missing input. A second typed scalar or a fabricated empty
body should never be required. Text and files competing for one key
reject the whole edit. The application authorizes the request and
chooses a byte limit before reading. The domain can receive bytes or
an open [upload](../../storage/README.md#identifying-an-upload).

This adds 17 net lines in params and no new public type or generated
code. The shop can bind one photo. Campfire's message controller gains
29 net lines including its new input and authorization filter. A file
post adds one membership check before decoding and one insert inside
the message transaction. History needs no extra statement. The SQLite
file table adds 191 net generated lines. Build, binary and allocation
costs remain unmeasured. See [verification](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#campfire-message-files).

Once permits an avatar alongside the user fields. The Go HTTP input
embeds the domain edit by value and adds a file header. Only explicitly
selected fields participate. Following an embedded pointer could change
the original on a failed edit. The [shop example](../../params/README.md#file-fields)
and Campfire registration, profiles and bots use the same rule. This
removes the controller's exception for a missing scalar edit and rejects
malformed avatar keys before saving siblings. It adds ten net framework
lines and five application lines, with no new public API, generated code
or database operations. Build and allocation changes are unmeasured.

### D109. How can a download keep its controller filters?

Rails `ActionController::DataStreaming#send_file`
installs a file body for later delivery. Campfire needs the same ordering
for an authorized SQLite reader. [Stream](../../web/controller.go) adds one
response constructor and one callback slot per buffer. It keeps the
same routes, filter chain and status handling until delivery. The
callback owns subsequent writes. A direct handler would duplicate
authentication or require a second dispatch path. There is no goroutine,
new dependency, generated code or extra SQL. The response buffer no
longer copies the body. Build and binary costs are unmeasured.

[TestStreamDispatch](../../web/stream_test.go) checks the original writer,
flush, filter cleanup, cancellation and failed filters. An external
generated shop served bytes 8–9 of a 15-byte catalog with HTTP 206.

### D110. How large can a Campfire upload be?

[Once](https://github.com/basecamp/once-campfire/blob/8a58768a38d3a6e77cdedcf4a0d39fef66e0fe93/config/initializers/max_attachment_size.rb)
defaults to unlimited files and logs malformed limits. Keep the SQLite
port's 1 MiB default, reject invalid configuration at startup and accept
explicit zero. Multipart parsing can consume temporary disk before the
application checks membership. A typo should never silently remove
the operator's disk budget. One optional FormProtection field keeps
large multipart requests separate from ordinary form bodies.

Apply the file limit on replacement too. Once validates size only on
creation, but replacing a file consumes the same storage as posting it.
Bot credentials and edit rights are checked before parsing. Reserving
a shared upload slot at that point bounds temporary file use by bots.
A slow bot can occupy a slot for the duration of the upload.

Campfire owns the SQLite schema. A [part](../../examples/campfire/chat/files.go)
is at most 1 MiB. This adds one generated table and a statement per
part on write and sequential read. It preserves atomic message creation,
broadcast and cleanup without a separate object store. A slow reader
holds one part between reads and releases its database connection.
A large write still occupies SQLite's single writer. See the
[upload tests](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#campfire-message-files). Peak RSS, build
cost and binary growth remain unmeasured.

### D111. Who identifies uploaded media?

Rails hands an UploadedFile to Active Storage. Pass one open
`storage.Upload` into Campfire instead of copying its name, type,
size and reader separately. The controller owns Close. Grail chooses
a media hint and Campfire decides whether to decode a preview. Using
ReadAt preserves the caller's offset. Before storing an 8 MiB audio
file we read 512 bytes instead of 8 MiB. Images within budget incur
an extra prefix read. No change to SQL, generated code or dependencies.
Campfire loses 36 production lines across three files. The new type,
opener and method add a second caller in the generated shop test.
Build and binary costs remain unmeasured. See [verification](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#campfire-message-files).

Rails derives each logo variant from the original. Grail decodes once
during upload and stores both PNGs atomically. `storage.DecodeImage`
returns a `*storage.Image` implementing `image.Image`. It carries the
detected format and JPEG orientation. This changes the function type
for callers assigning the decoder itself. Callers that need only one
size still use `storage.Thumbnail`. The two Campfire emoji handlers
drop their separate format probes. No new dependency, generated code
or query. See [account tests and allocation costs](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#account-settings-and-logo-variants).

### D112. Where does media preparation run?

[Once](https://github.com/basecamp/once-campfire/blob/8a58768a38d3a6e77cdedcf4a0d39fef66e0fe93/app/models/message/playable_video.rb)
schedules a copy and selects codecs in its model. Rails extracts a
poster in Active Storage. Put both operations in [storage/media](../../storage/media/README.md)
so Campfire and a generated shop can pass one reader. Keep ffmpeg out
of the HTTP process. The SQLite supervisor runs a separate serial video
worker so a long encode leaves mail and cleanup free to progress.

A video post adds one transactional enqueue. The worker reads and writes
one statement per MiB and publishes the current caption, preview and
optional copy with a single broadcast. No additional history query.
The immutable parts table adds about 220 generated lines. The extra
worker polls when idle and conversion uses temporary disk. Build time,
binary growth and peak memory remain unmeasured. The copy limit and
PNG poster differ from Once. See [verification](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#campfire-video-playback).

Use Once’s five-second frame selection and ten-second poster deadline.
Ignore cover art and convert H.264 outside yuv420p for browser playback.
Once tries transcoding even when poster extraction fails. Keep one
staged original, one worker call and one publication transaction.
`Result.Warning` lets the caller report a codec failure while saving
the other output. Either stored output fences duplicate deliveries.
This can spend the remaining conversion budget after a poster failure
without adding a retry, a second job or a schema change.

Once analyzes audio on upload. Use the same worker and reader for
audio and video. An external shop can read `media.Prepare`'s duration
in seconds without learning a second API. Campfire adds one queued
job per audio upload, one lookup, a read per MiB and a conditional
update keyed by file identity. No new timeline query or idle poller.
Players already on screen can use browser metadata without a playback
reset. A busy encoder can delay duration display in a new session.

The shared package adds 43 production lines. Campfire adds about ten
handwritten lines and nine generated lines for one nullable column.
Build size, compile time and allocations remain unmeasured.

### D113. Who checkpoints a SQLite application database?

Use `sqlite.Open` in generated apps and testdb. Campfire explicitly
chooses `sqlite.OpenWithBackgroundCheckpoints`. Both return a standard
`*sql.DB`. One call replaces the URI, connection settings and startup
probe in each caller. SQLite retains FULL synchronization in both modes.

Once extends Rails' WAL defaults with a leader thread and a lock file
to coordinate across forks. Grail starts independent processes. Each
opted-in pool owns one extra connection, tries PASSIVE every 250 ms
and backs off on errors. SQLite serializes checkpoint work. This costs
four attempts per second per idle pool but adds no application query
per write. Close joins the worker and attempts one last checkpoint.

The [write trial](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#sqlite-checkpoint-ownership) improved p99
at the cost of median latency and substantially more disk during bursts.
The 64 MiB reuse limit cannot bound live WAL growth. Build size, memory
and performance on production traffic remain unmeasured.

### D114. How should developers run HTTP and jobs together?

Once starts jobs from Puma and uses `bin/boot` to keep Redis alive while
clients drain. Campfire on SQLite has no Redis dependency. The generated
shop and Campfire both need a worker command with the same environment
and a coordinated stop.

Use `bin/grail server --worker ./cmd/worker` in development. The shop
uses `./cmd/passwords`. This replaces a second terminal or a background
shell job with one command. The CLI builds both before launch and waits
for both on shutdown. A worker exit stops the server, so failures remain
visible. The cost is a second build and process. Web-only startup still
builds one program. No new dependencies, generated signatures, database
queries or application configuration are required.

Keep production restart policy and orphan reaping with the service
manager or container init. Grail manages two direct children. It does
not parse shell commands or act as PID 1. The job supervisor still owns
the worker queues and their drain behavior.

### D115. Who changes the session cookie?

Once and the Rails authentication generator centralize cookie handling
in the authentication concern. Grail's generated shop and Campfire
repeated the host prefix, flags, deletion and CSRF reset. A password
change, transfer or sign-out could easily omit one step.

Give the unprefixed name one type, `web.SessionCookie`. Use it for form
protection, reading an untrusted token and setting or clearing the cookie.
A string variable needs an explicit conversion. The application still
checks the opaque token, commits session changes, chooses the redirect
and handles revocation. Once uses a permanent signed cookie. Grail keeps
a browser-session cookie and enforces expiry in the database.

Campfire loses 13 production lines and the generator loses 16 template
lines. Web gains 52 production lines including validation and shared
cookie encoding. No new queries or dependencies. Generated output size,
build cost and allocation changes are unmeasured. Both generated shops
and Campfire exercise rotation. Omitting the CSRF reset fails
`TestSessionCookie` even when the session itself still rotates.

### D116. How does a write accept JSON and forms?

Rails parses the body before Once permits subscription fields or
requires a link URL. Inside form protection, `web.JSONOrForm` makes that
choice explicit. Its result and ordinary parsed form requests work with
`Permitted`, `Edit`, `ParamText` and `ParamInt64`. A direct request reads
only form fields. JSON keeps its native types. Applications still choose
the JSON root, authorize records, check versions and format errors.

This removes the format branches from Campfire push registration,
link previews and Stockroom patches, plus Stockroom’s version parser.
The three workflows shed 32 lines. Web gained 49 production lines,
an input type and an integer reader. Scaffold calls changed names with
no extra lines. No SQL or generated record changes. A nested JSON edit
kept 18 allocations on success and 21 on a bad field. The web archive
grew by 19,676 bytes on Go 1.27.5 darwin/arm64. Rebuild time unmeasured.
`TestJSONOrForm` checks parsing and limits. `TestJSONOrFormEdit` checks
the same allowlist, omitted values and atomic failures in both formats.

### D117. How does a worker deliver account mail?

Once reads EmailSettings at boot and passes relay settings to Action
Mailer. Both Grail workers required editing Go code to replace local
capture. Use `mailer.OpenDelivery(os.Getenv, "RESET_OUTBOX")` in Campfire
and the generated shop. The worker owns one destination and passes its
`Send` method to the existing jobs. Keep `Message.SendSMTP` for callers
with their own connection policy. Keep the public link origin and the
decision to offer account mail in the application.

Require a verified TLS connection before credentials or message data.
One connection per message bounds cancellation to one delivery. This
costs a handshake per message. D77 still determines acceptance. A
loopback peer checks both TLS modes, cancellation, refusal to upgrade
and dropped replies. No external provider was used.

The worker template loses three lines and 178 bytes. Campfire's worker
gains six lines including display names and the public domain fallback.
Mailer adds 150 lines and 197 test lines. Queue queries and transactions
are unchanged. Generated output size, build and allocation costs remain
unmeasured.

### D118. Who repairs Campfire room counts?

Once extends Rails schema load and migration tasks because its Ruby
dump omits SQLite triggers. Grail's SQL dump includes the triggers.
Keep the counter invariant in [Campfire's database package](../../examples/campfire/db/counts.go).
The migration supplies both the original definitions and the repair
script. Checking at startup also catches later damage without adding
application hooks to the CLI. Use worker check after a table rebuild.

A healthy boot adds one catalog read. A repair takes the SQLite writer,
rechecks, recounts every room and restores the triggers atomically.
The binary embeds the SQL migrations for use outside the checkout.
Development launches check the on-disk migrations for pending changes.
No per-post queries, generated record changes or public APIs are needed.

### D119. When should room membership changes reset sockets?

Once disconnects users after membership removal and carries former
member IDs into the room deletion job. Rails Action Cable builds a
reconnect command for each identity. Solid Cable batches broadcasts.
Expose `RemoteID.DisconnectCommand` so callers can include the same
typed command in an existing batch without knowing the topic or wire
format. Single disconnects use the same implementation.

Campfire commits these commands with sidebar refreshes on SQLite.
Removing many users writes more data under the writer lock, but needs
no additional database calls or worker loop. The deletion job now
takes just the room ID. Drain outstanding prototype jobs before switching.
The PostgreSQL app batches session disconnects after revocation. A failed
batch loses the entire notification attempt. Both apps still check access
on delivery because publication cannot confirm socket closure.
No generator or dependency changes. Large-room latency and allocation
costs remain unmeasured.

### D120. How does SQLite compose a domain write?

Once tests message creation inside a transaction that later rolls back.
Rails normally joins a nested transaction. Its `requires_new: true`
option isolates a failed step with a savepoint. Use the latter behavior
for both Grail engines so a caller can recover and keep working.

Call `sqlite.Transaction(ctx, db, run)` for a pool and pass the managed
transaction as `db` to nest. The same rule covers `TransactionFunc`,
inventory edits, Campfire posts, job batches and scheduler ticks.
This removes the separate Savepoint, UpdateIn, StartBatchTx and TickTx
entry points. Keep explicit transaction options on the pool. A savepoint
cannot change isolation. The existing query interface admits native
transactions and wrappers at compile time, so reject unmanaged handles
before running the callback.

The application changes remove seven production lines overall, the
framework ten. No generated code changes. Both paths reuse the same
transaction and savepoint SQL, without probing the connection. Only the
outer commit runs commit callbacks. [Creation faults](../../examples/campfire/chat/creation_test.go)
and [callback histories](../../record/pg/history_test.go) check both rollback
boundaries. Build time, artifact size and allocations remain unmeasured.

### D121. Batch search labels by room and reference

Once preloads message presentation data. Rails groups signed attachments
by model. In Grail, richtext.ScanMany already verifies repeated tokens
once per page. Only Campfire knows who can see a name or file in each
room. Pass the distinct room and reference pairs to SQLite together and
resolve them in the search snapshot. This pays for lookup even on cached
cards but keeps authorization current and query count independent of room
count. The application adds 24 production lines. Public APIs and generated
code stay unchanged. Build cost and allocations remain unmeasured.

### D122. Match the requested Turbo Frame on a typed page

Turbo Rails chooses a minimal layout on any frame request. The original
Campfire editor checks a specific message ID and branches in its renderer.
Keep that exact match and the form's CSRF field. A plain Page still
renders its layout. InFrame selects the body from the same compiled
snapshot and adds Vary. PageAction.Render applies the same rule to a
422 without rerunning the action. Headers never select template paths.

The shop uses one page for its basket and full document. Campfire shares
one editor registration across GET and rejected PATCH. The latter used
to return an empty 422 and now reloads one authorized message snapshot.
Successful reads and writes add no queries. Net changes are 32 framework
lines, 16 application lines and 80 test lines. Generated code is unchanged.
Build costs and allocations remain unmeasured.

### D123. Count SQLite calls on a dedicated test pool

Once counts SQL during boosts and search through Active Support
notifications. Grail can isolate a request by passing a measured
`*sql.DB` to the application and leaving fixture writes on the original
pool. Use `testdb.SQLiteQueries` for file-backed SQLite tests. Each
call to the returned function takes the count and starts a new interval.
Keep pgx tracing for PostgreSQL. No global subscriber or SQL capture is
needed. Tests that inspect bind widths or inject faults still own those
probes.

The generated shop counts one read. Campfire removes 88 lines across
three tests, including the driver wrapper and two query-only counters.
Inventory checks the commit and rollback paths. The helper adds 158
framework lines and one optional function. Application binaries and
generated code are unchanged. Opening the measured pool adds one file
lookup and connection setup outside the count. It cannot see another
pool's uncommitted state or distinguish statements within one script.
Test build costs and allocation changes remain unmeasured.

For access paths, `testdb.SQLitePlan` returns the detail lines from one
bound EXPLAIN QUERY PLAN. Rails prints all four columns. The generated
shop checks a primary key lookup and Campfire checks ranges across joins.
Each test decides which scans and sorts matter. The optional helper adds
18 framework lines and 14 test lines, removing a net 103 lines from eight
test files. Statement counts, generated code and application binaries
stay unchanged. Test build and allocation costs remain unmeasured.

### D124. Declare writable fields on operation-specific request types

Once permits body, attachment and client message ID in message_params.
With `params.Tagged`, those three field declarations carry the same
allowlist. Read tags once at setup and reuse Selection for rendering,
form edits and JSON. A database column, promoted field or route ID
never grants write access. Keep Permit for shared records where the
allowed subset depends on the operation, such as verified signup.

Campfire drops four lines and a repeated list of names and types.
The shop still repeats scalar names for redisplay. One public function
adds 55 net framework lines, no generated code or database work.
Applying two valid fields took 163–167 ns and one 24-byte allocation
with either declaration on arm64. Invalid tagged input took 212 ns
and four allocations. Build and binary deltas remain unmeasured.

### D125. Keep route exposure in executable application code

Rails discovers public action methods separately from the routes that
publish them. Once selects index and create for searches and adds clear
on the collection. Grail can infer a typed page from a method signature
without giving the generator authority to publish it.

In the [controller trial](../research/builds.md#controller-bindings),
removing Destroy from a generation directive left DELETE working until
regeneration. Selecting handlers in the route rejected DELETE immediately
with the same stale adapter. Keep that property for any optional generator.
Use generated code for mechanical bindings only. Keep access checks,
filter order and response exceptions visible. A generated file check is
useful for drift but cannot be the only protection against stale routes.

The [link-only trial](../research/campfire.md#generating-links-without-registering-handlers)
kept that guarantee. Stale output still sent users broken password links
and left message editors unreachable from the page. Keep shared segment
constants and ordinary Go helpers. Reconsider generation if route nesting
and parameter types become available directly from one declaration.

### D126. Keep typed controller bindings and explicit path filters

Keep `web.Methods` and `web.Actions` as the declarations for now.
The [second trial](../research/builds.md#controller-bindings) made
route removal effective with stale bindings, but replaced checked Go
field names with strings and left shared forms, frame handling and
filter configuration in the controller. Fifteen lines saved across
three controllers do not justify that trade or a regeneration step.
The broader factory trial retained checked selections and removed
the method tables. In Campfire it traded two ordinary `actions` methods
for five conventionally named hooks, a separate factory and a regeneration
step. Keep generating editable bindings with the scaffold. A future
generator should remove those hooks too. Put factories on a separate
application value to avoid shadowing embedded controller methods.
Keep content negotiation explicit at the mount or in a filter.

The fourth trial discovered an exported helper as a custom action.
After the controller split, [typed action selection](../research/builds.md#typed-action-selection-after-the-controller-split)
kept deletion disabled with stale generated output. It saved nine lines
across three Campfire controllers. The generator needed to know which
method saves bot edits and which page omits the layout. Keep those
choices next to the actions. The [path helper trial](../research/campfire.md#generating-links-without-registering-handlers)
also left the mount and its access policy explicit.

Bind numeric member actions with `web.WithID`. The method signature
requires the caller to supply the ID. Omitting the binding now fails
compilation instead of passing zero to a write. This removes the public
controller field and a separate filter list from scaffolded CRUD.
Use `PathID` for named parents and `Request.PathValue` for opaque values. The tagged alternative saved
one small parent filter and exposed a transfer credential as a controller
field. A shared parent filter already serves messages, attachments and
involvement. Keep access checks and redirects ahead of parsing where the
application requires that order.

### D127. Separate permission to edit from permission to redisplay

Rails text fields use the value before conversion when the user supplied
it. For a partial shop edit, `web.TaggedForm` assigns once through
`params.Tagged` and retains raw text only for labelled controls. A file or
password can be writable without appearing in the form fields. Keep
`Permit` for Campfire signup. Like Once's UsersController, verified
signup excludes the email field and takes its value from the token.

In the external SQLite shop two labels and one binding call replaced
two repeated field names, manual file collision checking and a separate
edit. The helper adds 117 production lines and 110 test lines. No SQL
or generated code changes. Go 1.27.5 arm64, two runs with a photo and
two scalars, including validation. Valid input fell from 648 bytes in
seven allocations to 424 in four. Invalid quantity fell from 704 bytes
in nine to 592 in eight but took 477–485 ns versus 425–446 ns. The old
path stopped before file assignment on conversion failure. Build time
and artifact deltas remain unmeasured.

Dropping input errors and echoing an unlabelled secret each failed
TestTaggedEdit. TestVerifiedSignup and 18 Once signup and first-run
tests passed.

### D128. Parse controller queries once

Stockroom reads locale and search text. Campfire checks for bot credentials
before using message cursors. Repeated `URL.Query()` calls silently lost
malformed fields. Give filters and actions one validated `c.Query` at
dispatch, even when the action ignores the query. Keep repeated values
for explicit scalar or list handling. Direct handlers retain control
over opaque or binary queries.

Application line counts stayed flat. The password scaffold changed one
expression. Dispatch gained 38 lines and one field, with 34 lines of tests.
No database or generated record changes. On Go 1.27.5 arm64 a two-read
handler fell from 1,360 bytes in 19 allocations to 912 in 14. Empty-query
route checks stayed at 600 bytes in 12 allocations for a valid ID and
1,323 in 18 for an invalid ID. Build and binary costs remain unmeasured.

### D129. Publish SQLite backups to fresh paths

Once uses Ruby's SQLite backup API. Rails structure dumps omit data.
Use Inventory's single `VACUUM INTO` statement on a free connection
and publish a private temporary file with a hard link. This keeps
driver details out of applications and prevents a failed copy from
replacing the last good one. Require explicit keys where identity must
survive compaction. Operators own scheduling, storage and restore policy.

Use `bin/grail db:backup NEW_FILE` for an operator copy. The CLI opens
the configured source read-only without changing its journal mode. This
removes Campfire’s 30-line command and its separate path accessor. The
CLI gains 18 lines. Inventory calls `sqlite.Backup` directly for in-process
copies. Both paths use one `VACUUM INTO`. Generated apps need no extra
files or settings. Build size, time and allocations remain unmeasured.

[Campfire recovery](../../examples/campfire/backup_test.go) exercises a concurrent
writer through the launcher. A [new shop](../../cmd/grail/new_test.go) checks
the copy against its migrations. [CLI tests](../../cmd/grail/sqlite_test.go)
caught an opener that created a missing source.

Check the destination and its SQLite sidecars before copying and again
before publication. A stale WAL silently changed a restored row. Preserve
the files for recovery. Rails removes sidecars when dropping a database,
which assumes ownership of the old data. The hard link excludes competing
main files. Callers still need a private destination because filesystem
checks cannot reserve all four names atomically.

### D130. Keep the push identity across a Campfire move

Once's web-push gem emits padded base64url. Accept either padding style
for deployment keys and compare canonical public points. Leave browser
subscription decoding unchanged. The web process needs only the public
point. The worker checks its identity before delivery. Campfire owns
the environment names and writes a new private file on explicit request.

Two optional functions add 42 framework lines and 31 test lines.
Campfire removes eight net lines from registration and delivery checks
before adding the mismatch test and a 45-line operator command.
The generated shop used the same functions without changes to generated
code or database traffic. Build, binary and allocation costs remain
unmeasured. [Checks](https://github.com/mbriggs/grail/blob/d5bbce92/VERIFICATION_MATRIX.md) cover Ruby interoperability and
local Chromium delivery. Provider acceptance remains open.

### D131. Bind broadcasts to a typed view and a snapshot

Rails Campfire renders the message once for both the reply and broadcast.
Rails can construct a controller and request for an off-request render.
Grail needs the bytes inside the transaction, including in workers with
no browser session. Use `web.Renderer(c, entry)` in an action and
`web.Renderer(snapshot, entry)` in a worker.
The view fixes the data type and the compiler requires an empty helper
struct. A stateful view can still use `Render` or `Execute` with an explicit
receiver. The constraint cannot prevent a helper from reading globals.

Inventory binds its locations page at startup. Campfire registers its
three message views together and binds only the requested action. Workers
bind all three to the same revision. This removes nine application lines
and replaces one method with one function at equal framework size.
Generated code and SQL stay unchanged. [Measurements and checks](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#bound-renderers)
cover the two applications.

The controller already pins the revision before dispatch. Standalone
views, fragments and renderers accept it directly through `PinnedViews`.
A live view set cannot satisfy that interface. A renderer takes the
snapshot once so the callback can outlive its request. Campfire drops
12 explicit lookups across five files at the cost of 21 framework lines.
No generator, database or transaction changes are needed. A fresh SQLite
shop exercised both Turbo paths under race. Deferring the lookup until
rendering failed [TestControllerRenderer](../../web/views_test.go).
Against `17ca8091`, three alternating 20,000-render runs kept 12 allocations
for a small card and 13 for a message. Concurrent builds obscured timing.

When a controller answers a Turbo submission, the same distinction
matters. `RenderTurboView` renders a typed entry into the staged response.
`RenderTurboStream` sends trusted bytes already rendered for broadcast.
A second render could disagree with the committed update. These two
functions keep media handling out of three Campfire files and remove
12 application lines at a cost of 26 framework lines. They share the
existing response buffer and add no routing, SQL or generation step.
Campfire and a generated shop exercised both paths under race. Returning
ordinary HTML failed [TestTurboResponses](../../web/views_test.go).

### D132. Admit API uploads after authorization

Rails Campfire reads the attachment from parameters parsed by Rack and
Action Dispatch. Grail bots must prove room access before consuming an
upload and share a processing limit with browser forms. Use
`UploadLimit.Multipart` on unparsed API requests. The caller selects the
request limit, file policy and optional size response. Grail reserves the
slot, parses through the end of the bounded body and gives the caller one
cleanup function. Browser forms still check CSRF before taking a slot.

This adds one method and 51 framework lines, removes 16 net controller
lines and adds 75 test lines. No generated code or database work changed
on accepted requests. Against `a7b671cc` the combined web and Campfire
web archives grew by 17,560 bytes on Go 1.27.5 arm64. Build time and
allocations remain unmeasured.

### D133. Recheck remote sessions before welcome

Rails Action Cable connects, subscribes to its internal channel and sends
welcome. Rails Campfire checks sessions every minute because logout can
precede subscription. Grail already has both the disconnect cursor and
the application’s session check. Run that check once before welcome when
both are present. A heartbeat alone keeps its original schedule. Channel
membership still needs independent authorization at delivery.

TestRemoteCheckBeforeWelcome got welcome on the old server. The new
server rejects the socket and runs cleanup. Campfire removes seven lines
and the PostgreSQL fixture removes nine. Action Cable adds eight net
lines including comments and 31 test lines. No new API or generated
code. Campfire keeps the same two session reads. Callers that previously
omitted the second check now pay one extra check per successful setup.

A generated SQLite shop compared manual and server checks on Go 1.27.5
arm64. Both called the check once. Two runs of 50 socket handshakes used
486–498 allocations before and 482–501 after for active sessions,
433–435 and 437 for rejected sessions. Action Cable’s archive grew from
901,908 to 902,452 bytes. Campfire stayed at 94,434,914 linked bytes.
Build time was not measured.

### D134. Check SQLite migrations before opening the application pool

Rails checks pending files in a checkout. A standalone Go binary must
also know which migrations it needs. An empty checkout hid Campfire’s
embedded migrations and sent startup into room repair without a rooms
table. TestEmbeddedMigrationsAtBoot reproduced that failure. A generated
worker previously required the checkout even with an absolute DB path.

Use `migrate.CheckedSQLitePath` in both apps. Check both sources against
one read-only snapshot of applied versions. The same version can occur
in both. Checksums and concurrent file replacement remain outside this
contract. Keep checkpoint choice and counter repair in the app (D118).
Backup can open a database independently of the application schema.

Campfire drops 14 lines. The generated SQLite shop goes from 40 lines
and 919 bytes to 37 and 746 across two files, including the embed
declaration. Each SQL file adds its contents to the binary. The framework
adds one public function, 57 net production lines including templates
and 69 test lines. The migration history read and transaction count
stay the same. Against `0f30549e` on Go 1.27.5 arm64 the combined boot
and migrate archives went from 2,186,736 to 2,164,782 bytes and Campfire
from 94,434,914 to 94,262,162 linked bytes. Two 30-boot checkout runs
used 1,271–1,276 allocations before and 1,550–1,555 after (97–98 KB
and 143–145 KB). The second catalog walk only occurs at startup in a
checkout. Build time remains unmeasured. TestNewApp exercised both
engines and checked the SQLite worker outside the app directory.

### D135. Configure worker logging once

Active Job and Solid Queue install log subscribers at boot. Grail workers
opt in with `job.WithLogging(ctx, logger)`. The same context carries job
events and error reports. Campfire adds one field for webhook failures
and Stockroom adds a receipt ID. Keep separate hooks for custom sinks.
Preserve the report allowlist and keep job IDs, process IDs and attempts
numeric in both streams. Stockroom’s JSON reader caught the previous type
mismatch on a failed delivery. The logging test rejects the same mutation.

The two applications drop three production lines including two imports. The password worker template drops two lines and
166 bytes. Grail adds one function, 29 production lines and 29 unit test
lines. There are no database calls. Two Go 1.27.5 arm64 JSON benchmark
runs with a discard sink measured 560 bytes and three allocations per
started event either way. A failure report went from 11 to 21 allocations
at 3,593 bytes and from 3.4–3.5 to 3.9–4.6 μs. Preallocating attributes
saved one allocation. Keep the conversion local to the failure path so
general report fields retain their string types. Build time and artifact
size changes remain unmeasured.

### D136. Separate browser forms from independently authenticated API routes

Use `web.Forms(mux)` for ordinary browser apps. Use `web.BrowserRoutes`
when a separate API overlaps forms. Rails Campfire orders messages before
bots and skips forgery checks for bot credentials. Campfire on Grail
selects bot actions explicitly. Grail checks the original method against
every browser group before passing a body to the API. The API never
receives a browser method override. Both groups contribute to Allow.

Campfire drops seven production lines and the separate rules for
overlap and OPTIONS. Grail adds one optional function, 38 net production
lines and 35 test lines. No generated code or database calls change.
In a generated SQLite shop, POST to a shared path required a token,
direct DELETE reached the API and an overridden POST stayed in the
browser group. Removing the precedence or override guard independently
broke TestRouteGroupProtection. Campfire also checks HEAD and actual bot writes.

Two Go 1.27.3 arm64 runs against `9136b82b` included request construction
and SQLite in the full handler. The overlapping anonymous GET stayed at
113 allocations and 14.6 KB. A bot GET without credentials rose from
112 to 138 allocations (10.9 to 11.3 KB) to check the remaining groups.
OPTIONS rose from 196 to 244 (14.5 to 16.2 KB) because browser middleware
now covers explicit OPTIONS handlers and misses. Build time and artifact
size remain unmeasured.

### D137. Limit raw browser uploads separately from forms

Rails Campfire uses Active Storage direct upload. Its disk controller
checks the signed request before passing the body to the service.
Campfire streams an export to its own action. Keep CSRF, session binding
and body limits in one `FormProtection` handler. An optional `StreamLimits`
entry pairs a ServeMux write pattern with a positive byte count for exact
`application/octet-stream` requests. Check the matched handler because
a trailing slash redirect can report the same pattern. The app chooses
the size, authorization and concurrency policy. Campfire allows archives
up to MaxInt64 and checks admin access before reading. Other requests
keep their caps.

The [import workflow](../research/campfire.md) drops 15 net application
lines including the extra mux and second form handler. Grail adds 37
production lines and 57 test lines. Generated code and SQL stay unchanged.
Moving the resource to `settings/history/transfers` passed the Chromium
and upload checks under race. Removing the media check or accepting the
redirect broke TestStreamLimits. In a generated SQLite shop a 1 KiB PUT
including request setup took 52 allocations and about 8.4 KB with either
approach on Go 1.27.3 arm64. Concurrent builds made timings noisy
(7–11 μs with separate handlers, 14–15 μs with stream limits). Build
time and binary size remain unmeasured.

### D138. Select static browser error pages before writing a response

Rails `ShowExceptions` delegates to `PublicExceptions`. In Grail, let
`Failure` and the router select optional [static pages](../../web/README.md#browser-error-pages)
where they already know the status. A generic response interceptor would
have to distinguish missing routes from deliberate 404s and preserve
streaming, hijacking and partially written responses. The writer stays
untouched. A panic still propagates. The application chooses the HTML
and where to install it.

[Campfire](../research/campfire.md) adds seven Go lines for two embedded
documents on browser routes. A generated shop used two strings and wrapped
its mux once. Neither needs a catch-all route, a second error classifier
or negotiation per controller. The framework adds 67 net production lines
and 97 test lines. No generated code or queries change. The failed room
visit still uses six calls. The shop and Campfire passed the 404 and 500
checks under race. TestErrorPageAfterCommit checks a failed body write.

Three 200 ms shop runs on arm64 included a request clone and recorder.
Wrapping a bare mux raised a successful 204 from 10 allocations and
1,104 bytes to 13 and 1,488. A missing path went from 25 and about
2,098 to 39 and 3,587. The direct mux adapter pays for route matching
and probing the standard miss handler to preserve redirects and 405s.
Build time and binary size remain unmeasured.

### D139. Render a bound field’s default control once

Action View’s `Tags::CheckBox` supplies the hidden fallback and
`TagHelper` preserves a textarea’s leading newline. Grail already knows which
control a bound field needs. [Field.Control](../../web/control.go) also pairs
invalid inputs with their error IDs. Views own labels, messages and
layout. Campfire’s auto-submitting switches still need custom markup.

One optional method adds 42 production lines and 50 test and benchmark
lines. The scaffold partial shrank from 1,143 to 397 bytes. Stockroom
and Inventory removed 1,007 bytes across two partials. No record generation
or query changes. On Go 1.27.3 arm64 the web archive grew from 3,464,432
to 3,485,198 bytes and Stockroom from 30,641,778 to 30,658,610. A warm
editor test took 1.34 and 1.58 seconds during other builds. These single
runs do not establish a build speed change.

Three runs of BenchmarkFormFields rendered six controls. Moving the
branches into one template raised allocations from 520 to 568. Selecting
a prepared template by kind cut them to 306 (13,201 to 9,714 bytes).
With six errors, allocations fell from 628 to 409 (15,508 to 12,213
bytes). Removing the newline failed TestTextArea. TestRailsCheckbox and
TestBrowsersTaggedEdit check the hidden input order and rejected retries.

### D140. Bind complete forms from the parsed request

Stockroom and generated controllers had to call `CheckMultipart` after
adding the last control and before `Valid`. Omitting it let valid text
hide a file of the same name. Rails builds one parameter collection in
`ActionDispatch::ParamBuilder`. Go separates files from text.

Pass the parsed request to `Bind`, as with `TaggedForm`. A nil request
displays defaults. Even an empty submission uses body values only.
The selection and typed controls still determine which fields to read.
Keep `NewForm` for prepared text such as Inventory’s reindexed rows.

This deletes a public method and one ordering rule per controller.
Inventory now extracts text separately for its row parser. Forms with
uploads index file names without retaining the request or file headers.
No new dependencies, generated types or database work. Build and
allocation changes are unmeasured. Disabling the file check failed
both TestMultipartControls and TestMultipartEdit.

### D141. Let SQLite tests opt into a shared starting state

Once seeds users once and Rails reuses fixtures with transactional tests.
Campfire needs real commits across requests and workers. Keep `testdb.SQLite`
fresh by default. [SQLiteFixture](../../testdb/README.md#reuse-a-sqlite-starting-state)
lets a suite choose which setup can run once. The app supplies domain data
and returns immutable handles. Grail owns checkpointing and private copies.
No global migration cache, fixture format or reduced password cost.

The helper adds 65 net Go lines and 41 test lines. Campfire adds 11 lines
at one setup site for 134 calls. Generated code and production builds are
unchanged. Each helper retains one database image and writes one file per
call. Only the first call runs migrations, seed SQL and a checkpoint.
[Isolation tests](../../testdb/testdb_test.go) and a separate generated SQLite
shop verified independent commits. With Go 1.27.5 and `-race -count=1`,
PresenceIdentity, SocketSession and PrivateRoomStreams together took
7.14s before and 2.98s after including setup. This measures test execution.
Test binary size, compile cost and allocation counts remain unmeasured.

### D142. Select the SQLite file by environment

Once has four SQLite paths. Active Record resolved all four from
`config/database.yml`. With only `GRAIL_ENV` set, Campfire opened the
development file in production and a new shop prepared development for
staging. An explicit file still wins. Otherwise use `db/<environment>.sqlite3`
in both the generated launcher and [standalone boot](../../cmd/grail/scaffold/database.tmpl).
Keep file selection separate from migration metadata checks. An override
can still point at the wrong file. File names follow filesystem case rules.

The launcher supplies `--sqlite` before the command. A user still runs
`bin/grail db:prepare`. The launcher and boot file together fall from
35 lines and 810 bytes to 32 and 692 in `example.com/shop`. Campfire
loses three lines. The framework adds 32 net production lines including
templates, plus 61 test lines across the CLI and Campfire. File selection
adds no queries or public Go functions.
On Go 1.27.5 arm64, the Campfire binary grew by 128 bytes. Two sets of
30 development boots used 1,047–1,052 allocations before and 1,048–1,053
after. Warm relinks varied under load. Cold compilation is unmeasured.

[TestSQLiteEnvironmentAtBoot](../../examples/campfire/internal/boot/counts_test.go)
checks the file SQLite actually opened. [TestNewApp](../../cmd/grail/boot_test.go)
starts with a working development database. Both production binaries
must refuse to run until the launcher prepares a separate file.

### D143. Give bound and custom editors the same form target

Rails `form_with` uses persistence to choose POST or PATCH. Once supplies
the bot URL and lets Rails resolve room URLs. In Grail, the controller
already knows the collection and ID. [FormFor](../../web/submission.go) uses
the target that `Bind` prepared. A custom editor can embed `FormTarget`
and set it with `paths.Form(id)`. Neither template needs to choose a verb.
Keep explicit `Submission` for other operations, including bot key rotation.
The editor carries the ID and URL. The renderer supplies the
current request token and checks the final URL, including locale changes.

Against `abf5a830`, Campfire and Stockroom lost 268 bytes with unchanged
line counts. The gain is removing two copies of the create/update rule and
five template choices. Framework code grew by 24 lines and tests by 22.
Scaffolded new and edit templates together save 50 bytes per resource,
55 with locking. No database calls changed.

On Go 1.27.5 arm64, Stockroom's web archive grew 0.14%. Median warm
edit to `TestEditorBlock` took 2.40 s before and 2.38 s after across
three alternating edits per version. Cold builds remain unmeasured.
Rendering the editor went from 232 allocations and 9,306 bytes to 227
and 9,250. Rejected creates held at 330 allocations and grew from
18,309 to 18,477 bytes. Forcing POST on edit failed both
`TestControllerSubmissions` and `TestEditorBlock`. Chromium exercised
Campfire's custom editors and generated PostgreSQL and SQLite shops.

`FormTarget.EditorPath()` uses the same identity for the return link.
Rails Campfire names the new and edit routes separately in its bot rescue
handlers and four open/closed room templates. Grail had two copies of
`if id != 0` to choose the link. Both now call `paths.Form(id).EditorPath()`.
Stockroom uses `data.Form.EditorPath()` and drops the reload field and
second locale assignment. The caller still chooses the collection.

Against `db3d89a0`, this optional method removes 12 application lines,
adds 18 framework lines and 30 test lines, and changes no generated code
or queries. Three alternating warm Stockroom controller rebuilds on Go
1.27.5 arm64 took 1.10 and 1.11 s median. The archive grew 12,752 bytes.
The stale editor partial went from 245 allocations and 9,978 bytes to
249 and 10,082. Dropping the query broke `TestEditorPath` and the
PostgreSQL `TestRegionalEditor`. The 32 editor comparisons now expect
`/products/new` for a new form with an alert, fixing the old link to
`/products/0/edit`.

### D144. Close SQLite results before the next query

Rails’ SQLite adapter reads a result and releases the statement in
`perform_query`. In Campfire, history, search and reactions all need
to finish one query before resolving attachments on the same connection.
Inventory groups photos by token before checking visibility.

Use [Collect](../../record/sqlite/README.md#reading-custom-sql) for a slice.
For grouping or building several results together, `ForEach` scans into
the same destinations on each visit, as `pgx.ForEachRow` does. Copy values
before retaining them. Keep the native cursor for the mention picker,
which can stop early after 20 matches without scanning a large directory.

Against `4346d2cb`, ten application files lost 47 lines. Grail gained
25 production lines and 35 test lines. Generation was unchanged.
On Go 1.27.5 arm64, the chat archive stayed within 0.01% of 229.36 MB.
Two 40-iteration runs of a 40-message bot page took about 119 KB and
1,622 allocations per page before the change. Giving each callback a
row to scan took 125 KB and 1,665 allocations. Reusing destinations took
111 KB and 1,475 allocations. The page still issued one query. A missing
cursor took two queries and about 4 KB and 72 allocations in both versions.
Build time and latency remain unproven under concurrent verification.

## Pending

None.
