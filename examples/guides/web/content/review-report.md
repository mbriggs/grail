# Rank products by review count

Which products get the most reviews? Give each product a place in the rankings, even if nobody has reviewed it. When two products share first place, the next product takes second.

## Count rows without loading them {#join}

Start with the [reviews test](/guides/reviews#scope) after adding the third review with a missing comment. The mug has three reviews and two comments. The plate has neither. The product page needs the comments themselves. The report needs one row per product.

| Product | Reviews | Comments | Rank |
| --- | ---: | ---: | ---: |
| Mug | 3 | 2 | 1 |
| Plate | 0 | 0 | 2 |

Create `domain/queries.sql` beside `domain/records.gen.go`. Both SQLite and PostgreSQL can run this query.

```sql
-- name: RankProducts :many
-- result: name string, reviews int64, ranking int64
SELECT p.name, count(r.id) AS reviews,
       dense_rank() OVER (ORDER BY count(r.id) DESC) AS ranking
FROM products AS p
LEFT JOIN reviews AS r ON r.product_id = p.id
GROUP BY p.id, p.name
ORDER BY reviews DESC, p.name, p.id;
```

The left join keeps the plate. Its joined review ID is NULL, so `count(r.id)` returns zero. Try predicting what two other counts would show. `count(*)` would give the plate one review. `count(r.body)` would give the mug only two.

The window orders the groups by review count alone. The final `ORDER BY` puts tied products in name order and uses the ID to settle a shared name. Moving the name into the window would give equally popular products different ranks.

## Generate a checked SQL query {#generate}

Grail reads the two comments above the query. `:many` asks it to generate a function that returns a slice and an error. The `-- result:` line gives each column a Go type. SQLite often leaves the type of a computed column unspecified, so give each expression a name and a type.

The shop requires a product name. Both `count` and `dense_rank` return a number even for an unreviewed product. If a column can be NULL, use a pointer such as `*string`. A successful generation alone can’t prove the query will always return a value. That’s one reason to include the plate in the test.

Run these commands from the shop directory with the reviews migration applied.

```bash
bin/grail db:generate
bin/grail db:generate --check
```

Open `domain/records.gen.go` and find `RankProducts`. Grail generated a `RankProductsRow` with fields `Name`, `Reviews` and `Ranking`. Commit the SQL and generated file together. As with [other reads](/guides/queries#transaction), you can pass the database pool or an open transaction.

## Read the result {#counts}

In `domain/reviews_test.go`, keep the existing assertions and add this code at the end of `TestProductReviews`, before the final brace.

```go
table, err := RankProducts(ctx, db)
if err != nil {
	t.Fatal(err)
}
if len(table) != 2 || table[0] != (RankProductsRow{"Mug", 3, 1}) ||
	table[1] != (RankProductsRow{"Plate", 0, 2}) {
	t.Fatal(table)
}
```

```bash
go test -count=1 -v ./domain -run '^TestProductReviews$'
```

The earlier preload only fetched reviews with comments. Its filter belongs to that read. The report counts all three reviews because it reads the table directly.

## Prove a tie {#tie}

Give the bowl three reviews and leave the cup unreviewed. Insert this code immediately before `table, err := RankProducts(ctx, db)` so the earlier preload assertions still run against two products.

```go
bowl, err := Products.Create(ctx, db, Products.Name.Set("Bowl"), Products.InventoryCount.Set(1))
if err != nil {
	t.Fatal(err)
}
if _, err := Products.Create(ctx, db, Products.Name.Set("Cup"), Products.InventoryCount.Set(1)); err != nil {
	t.Fatal(err)
}
review := core.Row[Review]{r.ProductID.Set(bowl.ID)}
if _, err := r.InsertAll(ctx, db, []core.Row[Review]{review, review, review},
	core.InsertOptions[Review]{Strict: true}); err != nil {
	t.Fatal(err)
}
```

Replace the final assertion and run the same command again. The bowl and mug share first place. The cup and plate share second.

```go
if len(table) != 4 || table[0] != (RankProductsRow{"Bowl", 3, 1}) ||
	table[1] != (RankProductsRow{"Mug", 3, 1}) || table[2] != (RankProductsRow{"Cup", 0, 2}) ||
	table[3] != (RankProductsRow{"Plate", 0, 2}) {
	t.Fatal(table)
}
```

Change `dense_rank()` to `rank()` in the SQL file. Run `bin/grail db:generate --check` first. It should flag `domain/records.gen.go` as stale even though the Go fields have the same types. Run `bin/grail db:generate` and repeat the test. The cup and plate now share third place because two products finished ahead of them. Restore `dense_rank()` and regenerate to count distinct scores instead.

## When you need a reusable filter {#relation}

For this report, the SQL file and one call to `RankProducts` are enough. Suppose a caller needs to rank just the products in a [low-stock relation](/guides/queries#low-stock). If the query starts with a relation, you can apply its filters before the database counts reviews.

Try the equivalent Arel query on all four products first. Add these imports on both SQLite and PostgreSQL. On PostgreSQL, use `record.RelationOf` and `record.Pluck` below.

```go
"slices"
"github.com/mbriggs/grail/arel"
```

`ColumnOf` exposes the column expression used for grouping and projection. Append this comparison to `TestProductReviews` and run the same test.

```go
count := arel.Ref[*Product]("r", r.ID).Count()
window := arel.PartitionBy[*Product]().Order(count.Desc())
rank := arel.DenseRank[*Product]().Over(window)
report := sqlite.RelationOf(p.Join(p.Reviews.Join("r").Left())).
	GroupBy(arel.ColumnOf(p.ID), arel.ColumnOf(p.Name)).
	Order(count.Desc(), p.Name.Asc(), p.ID.Asc())
other, err := sqlite.Pluck(ctx, db, arel.SelectInto(report,
	arel.Into(arel.ColumnOf(p.Name), func(s *RankProductsRow) *string { return &s.Name }),
	arel.Into(count, func(s *RankProductsRow) *int64 { return &s.Reviews }),
	arel.Into(rank, func(s *RankProductsRow) *int64 { return &s.Ranking }),
))
if err != nil {
	t.Fatal(err)
}
if !slices.Equal(other, table) {
	t.Fatalf("relation %v, SQL %v", other, table)
}
```

The alias `"r"` identifies the joined reviews table. In `arel.Ref[*Product]("r", r.ID)`, `r.ID` picks the column and `*Product` identifies the query that can use it. Each `Into` pairs an expression with a field of the same Go type.

If you completed the SQLite [low-stock exercise](/guides/queries#low-stock), change `p.Join` to `lowStock().Join`. Otherwise, use `p.Where(p.InventoryCount.Lt(5)).Join`. The mug drops out before ranking, so the comparison with the whole catalog should fail. Undo the filter after the experiment.

## Choose products for a review request {#inputs}

The shop has room for four products in a review request. Choose products with zero to two reviews, starting with the fewest. In a call like `ReviewCandidates(ctx, db, 0, 2, 4)`, which numbers describe a product and which one limits the list?

Keep the bounds together. Create `domain/review_range.go`.

```go
package domain

type ReviewRange struct {
	MinReviews int64
	MaxReviews int64
}
```

Append this query to `domain/queries.sql`. On PostgreSQL, replace `:min_reviews`, `:max_reviews` and `:take` with `@min_reviews`, `@max_reviews` and `@take`. Keep `:many` as written on both databases.

```sql
-- name: ReviewCandidates :many
-- params: band ReviewRange, take int64
-- result: name string
SELECT p.name
FROM products AS p
LEFT JOIN reviews AS r ON r.product_id = p.id
GROUP BY p.id, p.name
HAVING count(r.id) BETWEEN :min_reviews AND :max_reviews
ORDER BY count(r.id), p.name, p.id
LIMIT :take;
```

Run [the generation commands](#generate) again. Grail matches `MinReviews` to `min_reviews` by name. The order of fields in Go doesn’t matter. Each exported field needs a matching parameter. Use a `db` tag to change the name or `db:"-"` to leave a field out.

The query selects one column, so `ReviewCandidates` returns a slice of strings. Append these checks to `TestProductReviews` and [run the test](#counts).

```go
band := ReviewRange{MinReviews: 0, MaxReviews: 2}
names, err := ReviewCandidates(ctx, db, band, 4)
if err != nil || len(names) != 2 || names[0] != "Cup" || names[1] != "Plate" {
	t.Fatalf("got %v with error %v, want [Cup Plate]", names, err)
}
band = ReviewRange{MinReviews: 2, MaxReviews: 3}
names, err = ReviewCandidates(ctx, db, band, 1)
if err != nil || len(names) != 1 || names[0] != "Bowl" {
	t.Fatalf("got %v with error %v, want [Bowl]", names, err)
}
```

The first request has four slots, but only the cup and plate qualify. The second has one slot for two qualifying products. The bowl wins the tie with the mug because its name comes first.

Try counting the joined rows. Replace both uses of `count(r.id)` in this query with `count(*)` and change the first `MaxReviews` to `0`. Regenerate and rerun the test. The first list is empty because the left join gives even the cup and plate one row each. Restore `count(r.id)` and check that both products return.

[Campfire’s account settings](https://github.com/mbriggs/grail/blob/main/examples/campfire/accounts/account.go) use the same pattern. The controller supplies the permitted edits. The signed-in user’s ID travels separately, so the form can’t choose who is making the change.
