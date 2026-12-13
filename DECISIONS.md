# Pending decisions

Record consequential changes to application code or compatibility here with a proposal, an example, a recommendation and the tradeoff. Routine extensions of existing behavior can proceed with regression tests.

## Resolved

D1. Grouped updates and deletes can use the existing relation methods when a filter and the complete primary key are present. See [grouped writes](AREL.md#grouped-writes) and the [Rails comparison](record/membership_rails_test.go).

## Pending

### D2. What does an operation return?

*Recommendation.* Start with a typed operation input and an application-owned
checked result. Share field decoding and ordered issues. Reuse record.Changes
for updates and Diff for observations. Allow prepared values spanning multiple
tables. The persistence method must refuse invalid input even when called
without rendering a form.

```go
edit := inventory.EditProduct(current, input)
saved, err := edit.Save(ctx, db)
```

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

*Recommendation.* Try an accessor returning a named table value. Keep
typed fields and associations on the value, and keep keyed writes off
scoped relations. Return a detached descriptor so a caller cannot replace
global fields. Measure copy cost and method name collisions before adoption.

```go
users := chat.Users()
user, err := users.Find(ctx, db, id)
others, err := users.Where(users.ID.Ne(id)).All(ctx, db)
```

A named exported variable preserves today's query spelling but remains
assignable. Package functions avoid column and method collisions but expand
the namespace. Compare generated programs, autocomplete, compile costs
and the common case of a column called Name, Update or Delete.

### D4. What can an omitted child mean?

*Recommendation.* Explicit patch by default. Make replacement a separately
named, authorized operation over a complete set. Never infer destruction
from an absent or empty slice. Proposed application code follows.

```go
err := order.EditLines(ctx, tx, edits, removeIDs)
err = order.ReplaceLines(ctx, tx, completeList, expectedVersion)
```

These are alternative requests. A single nested builder with an on-replace
policy is shorter, but hides a destructive decision from callers with only a
page of children. See the [live comparison](PERSISTENCE.md#nested-edits-need-explicit-deletion-semantics).
