# Pending decisions

Record consequential changes to application code or compatibility here with a proposal, an example, a recommendation and the tradeoff. Routine extensions of existing behavior can proceed with regression tests.

## Resolved

D1. Grouped updates and deletes can use the existing relation methods when a filter and the complete primary key are present. See [grouped writes](AREL.md#grouped-writes) and the [Rails comparison](record/membership_rails_test.go).

## Pending

### D2. What does an operation return?

*Recommendation.* Allow an exact-match form to use a row changeset directly.
For operations spanning several records, use a typed input and an
application-owned checked result. Share field decoding and ordered issues. Reuse record.Changes
for updates and Diff for observations. Allow prepared values spanning multiple
tables. The persistence method must refuse invalid input even when called
without rendering a form.

```go
edit := inventory.EditProduct(current, input)
saved, err := edit.Save(ctx, db)
```

For a matching form, infer the parameter root from generated model metadata.
Declare permitted fields once in application code, potentially written by the
scaffold. An explicit selection must never fall back to defaults when empty.

```go
cs := web.Bind(product, r.PostForm)
cs = web.BindOnly(product, r.PostForm, products.InventoryCount)
cs = change.Cast(product, web.Params(r, "restock"), products.InventoryCount)
```

These are alternatives. For a matching form prefer a named definition shared
between the controller and the view. The declaration belongs to the request
shape. The rendered instance owns values for a single request.

```go
func productForm() web.Definition[inventory.Product] {
    p := inventory.Products
    return web.FormFor(p.Name, p.InventoryCount)
}

form := productForm().Bind(product, r.PostForm)
page.Form = form
```

The template can render the whole form or select individual controls. Only
the server declaration grants permission. Rendering fewer fields does not
narrow a policy. Use a distinct definition for a more restricted operation.
An explicit all-writable selection would opt in to schema expansion. A
scaffolded list instead captures the fields at generation time.

[The private trial](PERSISTENCE.md#matching-forms)
uses an application-defined method for the default. A named form definition
would keep permissions off the model and allow several defaults per model.
Inferring all writable columns would silently expand access on regeneration.

**Agreed validation direction.** The controller selects the permitted request
shape. The view owns presentation. Stockroom already enforces nonblank
names and nonnegative stock in SQL. Generate constraint metadata so ordinary
writes can report these violations without handwritten validators. Prefer a
field issue for an unambiguous editable column and a form issue for a
multi-column rule. Preserve unexpected errors and their database causes.
The [constraint trials](PERSISTENCE.md#inheriting-sql-constraints) show
where this works. SQLite can return identical diagnostics for invalid
input and a broken audit trigger. Recommend keeping ambiguous failures
as database errors unless the operation provides further evidence.

Proposal for the ordinary case and an operation with additional rules

```go
func productForm() web.Definition[inventory.Product] {
    p := inventory.Products
    return web.FormFor(p.Name, p.InventoryCount)
}

cs := productForm().Bind(product, r.PostForm)
saved, err := inventory.Products.Update(ctx, db, cs)

func Restock(cs change.Set[Product]) change.Set[Product] {
    return change.Expect(cs, Products.InventoryCount)
}
```

The scaffold writes the selection once. No operation function is needed
until the operation adds behavior. Require checks the resulting value.
Expect checks whether the operation received the field. Explicit zero
counts as supplied even when unchanged. Null and malformed values keep
their specific errors. An omitted count on insert retains the database
default unless the operation explicitly requires input.

Resolve messages in order from per-change override to optional model
override to generated default. The scaffold can provide model overrides
in application-owned code. An override only changes the message after
attribution. Preserve the issue code, field and underlying database error.
The public spelling remains open. For example,

```go
cs = change.Message(cs, "products_inventory_count_check", "Enter zero or more units.")
```

See the [Stockroom experiments](PERSISTENCE.md#inheriting-sql-constraints).

Prefer functions that transform the changeset over a second builder for
rules. This keeps validation reusable from imports and jobs. It gives the
view less information about conditional rules before submission.
Check omitted fields, malformed stock, zero stock and blank names against
the [existing Stockroom cases](PERSISTENCE.md#stockroom-experiment).

A uniform row changeset makes table calls more predictable but requires
typed original-value readers, an insert policy for defaults, and another
shape for registration secrets and multi-table signups.

```go
cs := inventory.EditProduct(current, input)
saved, err := products.Update(ctx, db, cs)
```

[Stockroom](PERSISTENCE.md#stockroom-experiment) showed that a complete input
overlay can normalize omitted fields. [Campfire](PERSISTENCE.md#campfire-experiment)
needs preparation and a transaction that spans several tables. Keep presence
until assignment generation and let the operation own the commit boundary.

### D3. Where should generated operations live?

*Recommendation.* Prefer a named table accessor with typed column fields,
association methods and a zero-size receiver for keyed operations. Keep keyed
writes off scoped relations. This avoids mutable exported globals and copying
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
