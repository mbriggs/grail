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

## Generate the query {#generate}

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
bowl, err := (ProductInput{Name: "Bowl", InventoryCount: 1}).Save(ctx, db, 0)
if err != nil {
	t.Fatal(err)
}
if _, err := (ProductInput{Name: "Cup", InventoryCount: 1}).Save(ctx, db, 0); err != nil {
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

Try the equivalent Arel query on all four products first. Add these imports on SQLite. On PostgreSQL, replace the last import with `"github.com/mbriggs/grail/record"` and use `record.Pluck` below.

```go
"slices"
"github.com/mbriggs/grail/arel"
"github.com/mbriggs/grail/record/sqlite"
```

Append this comparison to `TestProductReviews` and run the same test.

```go
count := arel.Ref[*Product]("r", r.ID).Count()
window := arel.PartitionBy[*Product]().Order(count.Desc())
rank := arel.DenseRank[*Product]().Over(window)
report := p.Join(p.Reviews.Join("r").Left()).
	GroupBy(p.ID, p.Name).
	Order(count.Desc(), p.Name.Asc(), p.ID.Asc())
other, err := sqlite.Pluck(ctx, db, arel.SelectInto(report,
	arel.Into(p.Name, func(s *RankProductsRow) *string { return &s.Name }),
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
