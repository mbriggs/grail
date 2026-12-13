# Pending decisions

Record consequential changes to application code or compatibility here with a proposal, an example, a recommendation and the tradeoff. Routine extensions of existing behavior can proceed with regression tests.

## Resolved

D1. Grouped updates and deletes can use the existing relation methods when a filter and the complete primary key are present. See [grouped writes](AREL.md#grouped-writes) and the [Rails comparison](record/membership_rails_test.go).

D2. Use explicit typed assignments for writes. Remove the public mutable
changeset and its setters. Keep read-only row comparisons for observation.
Strong parameters select permitted input. Applications own operations
spanning several records. See the [comparison](PERSISTENCE.md#removing-the-mutable-patch).

## Pending

### D5. How should a form share the permitted request shape?

Keep a named selection in application code. A scaffold can write it once.
Infer the parameter root from the model and allow an explicit override.
The controller selects fields and the view controls presentation. Proposed
syntax for Stockroom follows.

```go
func productForm() web.Definition[inventory.Product] {
    p := inventory.Products
    return web.FormFor(p.Name, p.InventoryCount)
}

input, err := productForm().Expect(r.PostForm)
```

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

### D3. Where should generated operations live?

*Recommendation.* Prefer a named table accessor with typed column fields,
association methods and a zero-size receiver for keyed operations. Decide scoped writes separately. This avoids mutable exported globals and copying
the whole association graph.

```go
users := chat.Users()
user, err := users.Find(ctx, db, id)
others, err := users.Where(users.ID.Ne(id)).Preload(users.Avatar()).All(ctx, db)
```

A named exported variable preserves today's query spelling but remains
assignable. Package functions avoid column and method collisions but expand
the namespace. The [Campfire trial](PERSISTENCE.md#campfire-table-handles)
cut package names from 185 to 22 but added 232 generated lines in the small
handle variant. We still need a generator policy for operation names that
collide with columns and associations.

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
