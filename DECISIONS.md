# Pending decisions

Review these with Matt at the next check-in. Each entry records a proposal, not an implemented guarantee.

## D1. Which grouped relations may update or delete records?

**Pending.** Grail currently rejects grouped `UpdateAll` and `DeleteAll` calls. Rails supports grouped writes, including joins with `HAVING` and no `WHERE`. See the [update cases](../rails/activerecord/test/cases/relation/update_all_test.rb) and [delete cases](../rails/activerecord/test/cases/relation/delete_all_test.rb) in the local Rails checkout.

**Recommendation.** Allow the existing methods when the group explicitly includes every primary key column and the relation has a `WHERE` or `HAVING` predicate. Keep rejecting keyless tables, partial keys, expression-only grouping, locks, CTEs and distinct scopes. Keep Grail’s existing rule that callers manage timestamps and lock versions.

In Stockroom, the proposed call would update the first 50 qualifying products.

```go
p, s := inventory.Products, inventory.Subscribers
popular := p.Join(arel.On(p.ID, s, s.ProductID)).
    GroupBy(p.ID).
    Having(arel.Count[inventory.Product]().Gte(2)).
    Order(p.ID.Asc()).Limit(50)
n, err := popular.UpdateAll(ctx, tx, p.InventoryCount.Set(10))
```

Select the qualifying keys inside one write statement. Preserve the join, grouping, filters and ordered page inside the subquery. This avoids transferring IDs through Go and prevents a second statement from seeing a different page. SQLite can pick a bare column from any row in a group, so check that the grouping identifies a unique owner before generating a write.

**Alternative.** Keep direct bulk writes restricted to plain filtered tables and require an explicit key subquery for grouped writes. This retains today’s rejection behavior and adds ceremony for callers. The decision also affects whether a `HAVING` predicate alone should authorize a destructive operation.
