# Rank products by review count

Show every product, including those with no reviews. Give products with the same count the same rank and sort ties by name.

## Count rows without loading them {#join}

Start with the [reviews test](/guides/reviews#scope) after adding the third review with a missing comment. The mug has three reviews and two comments. The plate has neither. The report needs a count, so skip the preload.

In `domain/reviews_test.go`, add these imports.

```go
"github.com/mbriggs/grail/arel"
"github.com/mbriggs/grail/record/sqlite"
```

Keep the existing assertions. Insert this code at the end of `TestProductReviews`, before the final brace.

```go
type standing struct {
	Name string
	Reviews, Rank int64
}
count := arel.Ref[*Product]("r", r.ID).Count()
window := arel.PartitionBy[*Product]().Order(count.Desc())
rank := arel.DenseRank[*Product]().Over(window)
report := p.Join(p.Reviews.Join("r").Left()).
	GroupBy(p.ID, p.Name).
	Order(count.Desc(), p.Name.Asc(), p.ID.Asc())
table, err := sqlite.Pluck(ctx, db, arel.SelectInto(report,
	arel.Into(p.Name, func(s *standing) *string { return &s.Name }),
	arel.Into(count, func(s *standing) *int64 { return &s.Reviews }),
	arel.Into(rank, func(s *standing) *int64 { return &s.Rank }),
))
if err != nil {
	t.Fatal(err)
}
if len(table) != 2 || table[0] != (standing{"Mug", 3, 1}) ||
	table[1] != (standing{"Plate", 0, 2}) {
	t.Fatal(table)
}
```

Run the same test again.

```bash
go test -count=1 -v ./domain -run '^TestProductReviews$'
```

On PostgreSQL keep the existing `record` import, omit the `record/sqlite` import and change `sqlite.Pluck` to `record.Pluck`.

## Read the result {#counts}

The left join preserves the plate. Its joined review ID is NULL. Counting that ID gives zero, whereas counting every joined row would give one. Counting the comment body would miss the third review. The alias `r` identifies the joined table and `*Product` identifies the query that can use the expression.

The window sees the grouped rows. It orders only by count, so a tie gets one rank. The report’s outer order also uses the name and ID so a tie still has a predictable display order. Each `Into` connects an expression to a destination of the same Go type.

## Prove a tie {#tie}

Insert this line immediately before the report’s `type standing` declaration. The preload assertions will still run against two products.

```go
if _, err := (ProductInput{Name: "Bowl", InventoryCount: 1}).Save(ctx, db, 0); err != nil {
	t.Fatal(err)
}
```

Replace the final assertion and run the test again. Both unreviewed products should rank second.

```go
if len(table) != 3 || table[0] != (standing{"Mug", 3, 1}) ||
	table[1] != (standing{"Bowl", 0, 2}) || table[2] != (standing{"Plate", 0, 2}) {
	t.Fatal(table)
}
```
