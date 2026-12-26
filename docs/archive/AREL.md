> **Historical record.** This document describes an earlier checkout. For current contracts see the [package map](../../DESIGN.md#system-map) and [Guides](../../examples/guides).

# PostgreSQL and SQLite queries with Arel

Run `grail db:generate` after migrating. The examples use the generated names from the [store example](../../record/README.md#typed-queries) inside the domain package. Import `github.com/mbriggs/grail/arel` for SQL and `github.com/mbriggs/grail/record` for pgx execution. The [SQLite example](../../examples/sqlite/README.md) uses `github.com/mbriggs/grail/record/sqlite` with `database/sql`. Pass a connection, pool or transaction as db.

Generated queries use a pointer as a type tag. For example, a filter on
`Posts` has type `record.Predicate[Post]`, an alias for
`arel.Predicate[*Post]`. Use `*Post` when supplying an explicit row tag
such as `arel.Count[*Post]()`. The pointer lets Go share compiled code
across models while keeping fields from different tables distinct.
`Posts.All` still returns `[]Post`. Projection result types stay unchanged.

When upgrading, regenerate records and update explicit arel tags used
with generated tables. Standalone arel queries can keep value tags.

## Choose the result shape

- Keep a relation for full records. Use All, First or Count.
- Use `record.Pluck(ctx, db, Posts.ID.SelectFrom(Posts))` for a slice of IDs.
- Start with `Posts.Query()` to change the select list. Use `record.Scan[R]` and match column names to fields or db tags. Use pointers for nullable results, including unmatched outer joins and aggregates over empty input. Pluck needs a value it can decode into the expression type. Use PluckNull for a slice of pointers when a result can be NULL. This includes CASE without ELSE, Lag and Lead at partition boundaries and most aggregates over empty input.
- Use `record.Exec` for writes without returned rows. It returns a pgx command tag with RowsAffected.

Use `text, args, err := relation.SQL()` to inspect the main select without touching a database. The relation chooses the dialect. Separate preload queries depend on the rows returned and are omitted. On an Arel statement use `Build()` for PostgreSQL or `BuildFor(arel.SQLite)` for SQLite. A compilation error returns empty SQL and nil arguments.

Builders can branch safely. Treat slices, maps and pointers passed as values as read-only until execution completes.

### Editing rows selected by native SQL

Keep the generated relation in charge of the projection. For example,
[Stockroom](../../examples/store/finder_test.go) selects products with PostgreSQL's
JSON functions. Pass trusted SQL text as fragments and bind the data.

```go
names := `["Sam's tea","Sam's tea"]`
match := arel.Raw[*Product, bool](
    []string{"name IN (SELECT jsonb_array_elements_text(", "::jsonb))"}, names,
)
row, err := Products.Where(match.Eq(true)).Sole(ctx, db)
if err != nil {
    return err
}
row.InventoryCount++
_, err = Products.Save(ctx, db, row)
return err
```

[SQLite inventory](../../examples/sqlite/finder_test.go) uses `json_each` for
the same kind of filter. On PostgreSQL a generated function returning
`SETOF products` also carries the product revision. The function must
return the actual keys and values of the rows you want to edit.

A custom scan into a fresh struct has no revision, even when the SQL
selects every column. Use a report type for computed or partial results.
For a later edit, load the authorized record through its relation and
check the submitted version, or issue an explicit update with the original
key and lock version.

## Picking and plucking values

Use `Pick` for one result and `Pluck` for all results. The PostgreSQL functions live in `github.com/mbriggs/grail/record` and the SQLite functions in `github.com/mbriggs/grail/record/sqlite`. Both replace the select list, skip preloads and preserve filters, ordering, distinctness, locks where supported, and pagination. Specify the order when it matters. Pick caps the query at one row and preserves an existing zero limit.

```go
recent := Posts.Order(Posts.CreatedAt.Desc(), Posts.ID.Desc())
title, err := record.Pick(ctx, db, Posts.Title.SelectFrom(recent))
ids, err := record.Pluck(ctx, db, Posts.ID.SelectFrom(recent.Limit(10)))
```

Use `PickNull` for a nullable column or an aggregate like `Max` that can return SQL NULL. A matching row with a NULL value returns a nil pointer and no error. An empty result returns `pgx.ErrNoRows` or `sql.ErrNoRows`. `PluckNull` keeps a nil entry for each NULL in the result.

For several expressions, give each one a destination field. This also works for a composite key. The compiler checks the source table, result struct and field types. The database determines whether an expression can be NULL. Use `IntoNull` with a pointer field in that case.

```go
type Byline struct {
    Title string
    PersonID *int64
}
bylines := arel.SelectInto(recent,
    arel.Into(Posts.Title, func(b *Byline) *string { return &b.Title }),
    arel.IntoNull(Posts.PersonID, func(b *Byline) **int64 { return &b.PersonID }),
)
latest, err := record.Pick(ctx, db, bylines)
all, err := record.Pluck(ctx, db, bylines)
```

The [SQLite inventory tests](../../examples/sqlite/projection_test.go) combine expressions and nullable foreign keys. Use `Pick` for one result. For a nullable category ID, `PickNull` distinguishes a missing product from a product without a category.

## Finding records

PostgreSQL and SQLite relations support the same positional methods. Use an explicit order with a unique final key when ties matter.

```go
page := Posts.Order(Posts.CreatedAt.Asc(), Posts.ID.Asc()).Offset(10).Limit(5)
first, err := page.First(ctx, db)
second, err := page.Nth(ctx, db, 1)
penultimate, err := page.Nth(ctx, db, -2)
lastTwo, err := page.LastN(ctx, db, 2)
```

- Take keeps the query's existing order. First, FirstN and Nth default to ascending primary key order when generated key metadata is available. Last, LastN and negative Nth require an order or such a key. Explicit ordering replaces the fallback entirely. For PostgreSQL DISTINCT ON, supply the order yourself so it starts with the grouping expressions.
- Nth counts from zero. Negative indexes count from the end, so -1 selects the last row. FirstN and LastN return up to the requested count in the original order. A zero count returns an empty slice without querying. Negative counts are errors.
- Use `Posts.Where(...).Sole(ctx, db)` to require exactly one matching row. It reads up to two rows and returns `record.ErrTooManyRows` for multiple matches. The check respects existing Limit and Offset. Leave pagination off to check the entire match set. Use a database constraint for a uniqueness invariant across concurrent writes.
- An empty single-row result returns `pgx.ErrNoRows` or `sql.ErrNoRows`. Use TakePtr, FirstPtr, LastPtr, NthPtr or SolePtr to keep [inverse associations](#association-behavior) attached to the same address.
- Unpaginated tail queries reverse each sort direction and explicit NULL placement in SQL. With Limit, Offset or DISTINCT ON, Grail preserves the original page in a subquery when it can repeat the full primary key order outside it. The database may still sort the page, but only the requested suffix crosses the connection. Row locks, function sources, computed or joined orders and orders without a complete key keep the original scan. This fallback can read many rows, including for an offset without a limit. Locks apply to rows selected by the database. Preloads run only for the final rows.

See the [Stockroom query tests](../../examples/store/finder_test.go) and [SQLite warehouse tests](../../examples/sqlite/finder_test.go).

### Empty scopes

Use `None()` when a branch has no matching rows and the caller still needs a typed relation. [Stockroom](../../examples/store/none_test.go) chains a stock filter and a subscriber preload onto an empty product scope without querying the database.

```go
matches := Messages.None()
if term != "" {
    matches = u.reachableMessages().Where(Messages.SearchDocument.PlainSearch("simple", term))
}
rows, err := matches.Order(Messages.ID.Desc()).Limit(100).Preload(Messages.Creator).All(ctx, db)
```

With `Limit(0)`, model reads, finders, `Pick`, `Pluck` and scalar calculations compile the query and skip the database. Compiler errors still surface. A projection has no rows, while scalar calculations return one result. Counts and sums yield zero. Averages, minima and maxima yield nil. A nested projection still renders SQL for the database to evaluate.

An explicit [write inside WITH](#writes-inside-with) still runs on
PostgreSQL even when the outer projection has no rows.

Applying another limit can replace `Limit(0)`. A `None()` scope stays empty across later limits and filters. Its SQL includes a false predicate so joins and subqueries work even when the outer statement executes.

When an association has a `None()` scope or all owners lack a complete key, preloading clears that association without a database call. Grail first compiles the association scope, including any filters on the intermediate table. If compilation fails, the existing values on that edge stay intact. Earlier successful preloads still take effect.

Relation finders, `UpdateAll` and `DeleteAll` still compile the empty select in the adapter's dialect. Negative bounds and unsupported predicates return errors without a database call. `UpdateAll` also checks the assignments. An empty list, duplicate columns or a per-column `DEFAULT` on SQLite returns an error. An explicit `None()` stays empty even with pagination. Without `None()`, ungrouped writes reject any limit, including zero, before compiling predicates. A valid grouped write with `Limit(0)` compiles the full mutation and skips execution. This also avoids firing PostgreSQL statement triggers.

Store-level `TouchWhere` and `UpdateCountersWhere` require a matching table and a valid filtered or [grouped write](#grouped-writes) scope even when empty. They compile the update in the adapter's dialect before returning. These checks cannot catch errors that require database execution.

On PostgreSQL and SQLite, relation reads, typed projections, batch iteration, `UpdateAll` and `DeleteAll` on this scope require no database calls. `All` returns an empty slice. Single-row finders return the driver's no-row error. `Pluck` returns no rows for ordinary fields and grouped results. Use the [calculation helpers](#calculations) for scalar results. Count and sum yield zero, while average and extrema yield nil. Low-level `Scan` and direct SQL still execute the supplied statement. Creation APIs can insert records even when a scope has no matches.

### Finding several records by key

Use `FindMany` when a missing record should fail the lookup. Regenerate records to get a typed key constructor for each keyed table. The SQLite inventory example uses two key columns in primary key order.

```go
rows, err := inventory.Warehouses.Preload(inventory.Warehouses.Placements).FindMany(ctx, db,
    inventory.Warehouses.Key("US", "B"),
    inventory.Warehouses.Key("CA", "A"),
)
```

- With no explicit ordering, Grail keeps the first occurrence of each input key and applies offset and limit to that list. Only keys on the page must exist. Results follow request order.
- With an explicit order, the database sorts all matching rows and pages the sorted results. Grail checks that the page has the expected length. A missing key outside a full page can go unnoticed. Omit pagination to require every key.
- Empty input returns an empty slice. If the page is short, the result is nil with `pgx.ErrNoRows` or `sql.ErrNoRows`. If a join returns multiple rows for one input position, the lookup returns `record.ErrTooManyRows`. Preloads run only after every batch succeeds.
- Deduplication compares the supplied key components. Different spellings such as `CA` and `ca` remain separate requests even when a database collation matches both to the same row. To print multiple copies of an identical key, keep the original list as the [SQLite label sheet](../../examples/sqlite/sheet.go) does.

For example, a join can return IDs `[1, 1]` for a request for `[1, 2]`. Rails accepts this result in the [reference test](../../record/pg/membership_rails_test.go). Grail rejects it with `record.ErrTooManyRows` even with explicit ordering. Using `Distinct()` to collapse the duplicate exposes the missing key on an unpaginated lookup.

For grouped lookups, group by every primary key column. Each distinct request then gets its own group before `Having` and pagination. For example, `w.Join(w.Placements.Join("stock")).GroupBy(w.Region, w.Code).Having(arel.Count[*inventory.Warehouse]().Eq(2))` finds warehouses with exactly two placements. Requesting both `w.Key("CA", "A")` and `w.Key("ca", "A")` returns the matching warehouse twice. Each group counts two placements. Preloading the two results shares a collection and its inverse points to the first owner. SQLite also allows grouping across keys, where one group can represent several records and cannot reliably supply one row per requested key.

Generated PostgreSQL key constructors, exclusion predicates, association scopes and deferred touches copy mutable key data, including numeric coefficients and array elements such as `bytea` buffers. Two independently allocated numerics with the same coefficient, exponent and flags share one key. Different scales remain separate inputs.

For PostgreSQL `real` and `double precision` keys, all NaN representations compare equal, including array elements. Positive and negative zero also compare equal. `FindMany` removes duplicates before applying the page, and preloads send one key per group. `arel.Argument.Equal` includes the declared SQL type in that comparison and leaves the bound value unchanged.

Generated PostgreSQL keys follow pgx encoding for dates and timestamps, including array elements. Dates compare by local day, timestamps without a zone by local date and clock, and timestamps with a zone by instant. Timestamp keys use microsecond precision. Two representations of the same encoded key share a lookup and one deferred touch. This preserves the original time values on the record. Regenerate models after upgrading to get this behavior. If you construct raw arguments or call a store directly, keep mutable inputs unchanged until execution.

Unordered lookups use the same [parameter budget as association preloads](#association-behavior). Grouping, explicit order and PostgreSQL `DISTINCT ON` require one statement under the database's parameter limit. Use a suitable transaction for a consistent snapshot across batches and preloads. A keyed relation can return an empty result without querying when its page has zero length, including a single key with `Limit(0)`.

SQLite rowid tables can declare nullable primary keys. Regenerate models to use `Contains` and `Excluding` with complete values of those keys. Grail rejects an input record with any NULL key component. A nullable column cannot serve as a batch cursor. As in Rails, excluding a single text key uses SQL comparison rules, so rows with NULL in that column do not match the exclusion filter.

### Excluding records

Use `Excluding` to remove records by primary key. [Inventory](../../examples/sqlite/excluding_test.go) skips one warehouse when loading products with `Products.WarehousesThroughPlacements.Excluding(warehouse)`. Changes to non-key fields do not affect matching. Calling `Excluding()` leaves the scope unchanged.

Use `ExcludingQuery` to exclude the keys of a typed relation. For example, to keep the ten latest searches per user, lock the user inside a transaction before trimming their history.

```go
history := Users.Searches.For(user)
recent := history.Order(Searches.UpdatedAt.Desc(), Searches.ID.Desc()).Limit(10)
_, err := history.ExcludingQuery(recent).DeleteAll(ctx, tx)
```

Rails reads the IDs when constructing the exclusion. Grail evaluates the subquery with the outer statement, preserving ordering, limits and offsets before selecting the key columns. An empty subquery excludes nothing. Keep the ownership filter on the outer write even when the inner query already filters by owner. Both forms support composite keys and require primary key metadata for nonempty exclusions.

### Checking membership

`Contains` asks whether a record's primary key occurs in the current result. It runs a single `EXISTS` query and skips preloads. A zero limit needs no database call. The compiler checks the record type.

```go
page := inventory.Products.Order(inventory.Products.ID.Asc()).Offset(10).Limit(5)
onPage, err := page.Contains(ctx, db, product)
```

Grail compares every primary key component using the database's equality rules, including the SQLite index collation. Only the key fields matter. A zero ID is a real candidate. Grail has no implicit saved state and checks the supplied key against the rows visible to this database handle.

On an ordinary scope, the predicate joins the existing filters. With pagination, grouping, `HAVING` or PostgreSQL `DISTINCT ON`, Grail checks the key outside the selected result. This keeps the candidate from changing which rows qualify. Give pages a deterministic order. Use a transaction with the appropriate isolation level when a subsequent read must see the same snapshot.

The relation needs generated primary key metadata. PostgreSQL functions returning `SETOF` a keyed table inherit the result model’s key readers. Membership checks rows returned by the function. Cursor batching still requires a base table.

Keyless views, unique indexes without a primary key, and incomplete key readers return an error. SQLite date, time and boolean fields can lose their original database representation when decoded. For keys containing these fields, query by the stored representation explicitly. PostgreSQL equality supports additional key types such as arrays independently of cursor ordering.

### Loading records from a grouped join

Use `GroupBy` and `Having` on a relation to filter complete models by the number of matching rows. For example, Stockroom can load products with at least two subscribers.

```go
p, s := inventory.Products, inventory.Subscribers
popular := p.Join(arel.On(p.ID, s, s.ProductID)).
    GroupBy(p.ID).
    Having(arel.Count[*inventory.Product]().Gte(2))
products, err := popular.Order(p.ID.Asc()).Preload(p.Subscribers).All(ctx, db)
```

The join determines which products qualify. The preload then loads subscribers for those products. `popular.Count(ctx, db)` counts qualifying groups. To return totals alongside group keys, use [aggregate projections](#calculations) on `p.Query()`.

To count groups without loading records, use any grouping key. For example, `p.GroupBy(p.Name).Having(arel.Count[*inventory.Product]().Gt(1)).Count(ctx, db)` counts names shared by at least two products. `One` and `Many` check the number of groups on the page, matching Rails. `Distinct` on the grouped relation still counts groups of equal size separately. With an explicit `Project`, `LimitedCount` counts the projected results, so selecting distinct group sizes can give a smaller count.

Without `GroupBy`, `Having` evaluates the whole input as one group. For example, `p.Having(arel.Count[*inventory.Product]().Gte(3)).Count(ctx, db)` returns 1 if there are at least three products and 0 otherwise. Use `p.Count(ctx, db)` for the number of products. A filter matching no products still supplies one group to `Having`, so `COUNT(*) = 0` can pass. An explicit `None()` stays empty, including inside `arel.Exists`.

Group by the full primary key when loading model rows. PostgreSQL requires the projected columns to be grouped or functionally dependent on the grouping key. SQLite allows other columns and can choose their values from an arbitrary row in the group. See [grouped writes](#grouped-writes) for updates and deletes. Cursor batching still requires ungrouped rows.

### Checking how many rows match

Use `found, err := q.Exists(ctx, db)` and check the error before testing `!found` for an empty page. `One` checks for exactly one row and `Many` checks for at least two. Each returns `(bool, error)` and respects the current page. With `Limit(0)` all three skip the database. These checks never preload associations. They and `Count` discard ordinary sorting, even on a page. For example, a product with three subscribers still counts once in a distinct product query ordered by subscriber ID. Grail keeps the order for row locks and PostgreSQL `DISTINCT ON`. It also keeps the order when `CountOf` pages the input because the page can contain NULLs. Use `Sole` when you also need the matching record.

```go
more, err := Posts.Order(Posts.ID.Asc()).Offset(20).Many(ctx, db)
```

Here `more` means at least two rows remain after skipping twenty. For a single check that distinguishes zero, one and many, use `record.Pick(ctx, db, arel.LimitedCount(scope, 2))` or its SQLite equivalent. The count wraps the original select and caps its limit. It counts groups for a grouped projection and includes a distinct NULL in the result of `SELECT DISTINCT`. Sorting or grouping can still require the database to examine the full input.

To count several conditions over the same rows, use [Counts and Matches](../../record/README.md#count-several-conditions-at-once).

## Ordering by a list of values

`InOrderOf` filters to the listed values and appends a sort key after any existing order. Missing values are ignored. Repeated values take their earliest rank. An empty list produces an [empty scope](#empty-scopes). Use [FindMany](#finding-several-records-by-key) when every requested key on the page must exist.

```go
p := inventory.Products
priority := arel.Values(p.Name, "Green").ThenGroup("Black", "Mug")
rows, err := p.InOrderOf(priority).Order(p.ID.Asc()).All(ctx, db)
```

Here Green comes first. Black and Mug share the next rank, so ID breaks their tie. Use `Then(a, b)` for two separate ranks. Use `ThenNull()` to place SQL NULL at a particular rank, or `ThenNull(a, b)` to give NULL, a and b the same rank. For example, `arel.Values(p.CategoryID).ThenNull().Then(2)` selects uncategorized items first and items in category 2 second.

Append `KeepOthers()` to place unlisted rows last. With an empty list this leaves the query unchanged. [Inventory](../../examples/sqlite/value_order_test.go) puts US warehouses first, then sorts by warehouse code within each group.

```go
preferred := arel.Values(Rooms.ID, last).KeepOthers()
room, err := user.AccessibleRooms().InOrderOf(preferred).
    Order(Rooms.CreatedAt.Asc(), Rooms.ID.Asc()).First(ctx, db)
```

The list accepts a typed column or expression, including `arel.Ref` for a join. It binds each supplied value once and shares the parameter between the filter and the SQL CASE. Supply values in the column's Go type, including generated enum constants. The database handles comparison and collation. A PostgreSQL array is one value. Use `ThenGroup` to give several arrays the same priority. PostgreSQL can reject a value outside the enum domain during execution. For PostgreSQL `SELECT DISTINCT`, apply the ordering outside an `arel.Derived` query if the CASE is absent from the select list.

Use `InOrderOf` on a direct or through association for target values. `InOrderOfThrough` ranks by the middle table. [SQLite inventory tests](../../examples/sqlite/value_order_test.go) exercise both paths and show how a filtered inverse affects preloading.

## Calculations

Pass a scalar calculation to `record.Pick` on PostgreSQL or `sqlite.Pick` on SQLite. These examples use Stockroom's generated products.

```go
p := inventory.Products
inStock := p.Where(p.InventoryCount.Gt(0))
total, err := record.Pick(ctx, db, arel.Sum(inStock, p.InventoryCount))
mean, err := record.Pick(ctx, db, arel.Average(inStock, p.InventoryCount))
lowest, err := record.Pick(ctx, db, arel.Minimum(inStock, p.InventoryCount))
names, err := record.Pick(ctx, db, arel.CountOf(inStock.Distinct(), p.Name))
```

| Calculation | Empty or all-NULL input | Pagination |
| --- | --- | --- |
| `scope.Count(ctx, db)` | Counts every row, including rows with NULLs | Counts the page. An explicit zero limit skips the database call. |
| `arel.CountOf(scope, value)` | Zero | Counts non-NULL values on the page. With `Having`, pagination applies to the aggregate row. |
| `arel.Sum(scope, column)` | Zero | Applies limit and offset to the single aggregate row. |
| `arel.Minimum`, `arel.Maximum`, `arel.Average` | Nil pointer | Applies limit and offset to the single aggregate row. |

PostgreSQL interval columns support the same calculations as numbers. For example, `record.Pick(ctx, db, arel.Average(Subscriptions, Subscriptions.DefaultTerm))` returns a `*pgtype.Interval`. Six years and four months average to 38 months. PostgreSQL converts fractional months to days. An empty sum returns a valid zero interval.

`Distinct()` applies to the input values of a sum, average or column count. For a paginated distinct count, use an order compatible with the selected value. PostgreSQL requires ordered expressions in the distinct select list.

Without `GroupBy`, `Having` treats the entire input as one group. In Stockroom, `arel.CountOf(p.Having(arel.Count[*inventory.Product]().Gte(3)).Distinct().Limit(1), p.InventoryCount)` counts distinct stock levels if at least three products match. It returns zero if the group fails the condition or the page skips it. In a live Rails 8.2 alpha comparison, PostgreSQL rejected the paginated column count because the subquery selected a bare column alongside `HAVING`. Grail follows the same pagination rule as `Sum` here. See the [SQLite inventory cases](../../examples/sqlite/calculation_test.go).

To sum just the latest ten rows, make the page a derived source. This also makes the input explicit for a PostgreSQL row lock or `DISTINCT ON`.

```go
page := arel.Derived(p.Order(p.ID.Desc()).Limit(10), "latest")
total, err := record.Pick(ctx, db, arel.Sum(page, p.InventoryCount))
```

For a grouped report, select the group keys alongside aggregate expressions with `arel.SelectInto`. Use `SumDistinct()` and `AvgDistinct()` to deduplicate inputs within each group. Expression methods retain SQL NULL semantics. Use `IntoNull` or `Coalesce` when a group may contain only NULLs. See the [live Rails comparison](../../record/pg/calculation_rails_test.go) for ordered, paginated groups.

[Stockroom](../../examples/store/calculation_test.go) gets an int64 sum and a *pgtype.Numeric average for a PostgreSQL integer. [SQLite inventory](../../examples/sqlite/calculation_test.go) gets an int64 sum and a *float64 average for INTEGER. SQLite Pick and Pluck decode common date and timestamp text formats when an expression loses the declared column type. Zone-free timestamps use UTC. SQLite itself compares the stored values, so use a consistent storage format and time zone for chronological ordering.

## Expressions and reports

```go
band := arel.Case(Posts.Published.Eq(true), "published").Else("draft")
total := arel.Count[*Post]()
q := Posts.Query().Project(band.As("status"), total.As("total")).
    GroupBy(band).Order(total.Desc())
type Summary struct {
    Status string
    Total  int64
}
rows, err := record.Scan[Summary](ctx, db, q)
```

Reuse the same expression for grouping and ordering. The compiler assigns a scalar parameter a slot on first use and reuses that slot wherever the expression appears in the same statement. This includes typed keys and timestamp fallbacks. PostgreSQL checks that grouping expressions match structurally, so two different slots can cause a [grouping error](../../arel/slots_test.go) even when the values match. Two independently constructed expressions can bind equal values while requiring different PostgreSQL types.

Use `arel.Case(condition, value).End()` to omit ELSE. Bind casts strings to text and time.Time to timestamptz. For types with no unambiguous built-in mapping, supply the SQL type with `arel.BindAs[*Post]("pg_catalog", "uuid", value)`. This also works for numeric and application enums.

For a PostgreSQL range with a custom element type, set `SubtypeSchema`
and `Subtype` separately on `arel.Range`. For example, a range over
`catalog.size` uses `SubtypeSchema: "catalog", Subtype: "size"`. The
default schema is `pg_catalog`. Grail quotes each name independently.
Empty PostgreSQL type names fail during compilation.

Use `Posts.Title.Coalesce(arel.Bind[*Post]("untitled"))` for a fallback. Numeric fields support arithmetic and generated Sum and Avg result types. For example, SUM(integer) yields int64 and AVG(integer) yields pgtype.Numeric. Add Filter before Over to count matching rows within a window.

```go
w := arel.PartitionBy[*Post](Posts.PersonID).
    Order(Posts.CreatedAt.Asc(), Posts.ID.Asc()).Running()
published := total.Filter(Posts.Published.Eq(true)).Over(w)
timeline := Posts.Query().Project(Posts.ID, published.As("published_so_far"))
```

`Running()` includes individual rows through the current row. `Entire()`
includes the whole partition. With an order and no explicit frame,
PostgreSQL and SQLite include all rows tied with the current row in a
running total. Rank, DenseRank, RowNumber, Lag and Lead also support Over.
For subtotals, pass Rollup, Cube or GroupingSets to GroupBy. A Dimension
groups several columns, and an empty Dimension represents the grand total.

### Moving window frames

Suppose each inventory reading has an integer day number. To sum stock
changes for each SKU, choose what “last three” means.

```go
daily := arel.PartitionBy[reading](sku).Order(day.Asc())
each := daily.Order(readingID.Asc())
start, end := arel.Preceding(2), arel.CurrentRow()

lastThreeReadings := units.Sum().Over(each.RowsBetween(start, end))
lastThreeDays := units.Sum().Over(daily.RangeBetween(start, end))
lastThreeObservedDays := units.Sum().Over(daily.GroupsBetween(start, end))
```

On day 8 after readings on days 2 and 4, the calendar window includes
only day 8. The group window includes days 2, 4 and 8. Both include
every reading on day 8. The row window uses the ID to break ties.
Use `IntoNull` for sums when a frame can be empty or contain only NULLs.

Bounds are inclusive. Use `UnboundedPreceding()` or `UnboundedFollowing()`
for a partition edge. Grail binds integer offsets and rejects negative
offsets, missing bounds and invalid endpoint categories at build time.
For example, starting at `Following(1)` and ending at `CurrentRow()`
is invalid. Starting at `Following(2)` and ending at `Following(1)`
gives a legal empty frame. Groups require an order. For range offsets,
Grail checks for exactly one ordering term. Use a numeric term because
the database determines how to measure distance.

### Neighboring readings

Use `units.Lag().Over(each)` and `units.Lead().Over(each)` to look one
row back or ahead. For a different distance or a default, use the typed
functions. An order with a unique tie breaker makes the result repeatable.

```go
earlier := arel.Lag(units, 2).Over(each)
upcoming := arel.Lead(units, 2, 0).Over(each)
```

At the end of a SKU's partition, `upcoming` returns zero if there is no
reading two rows ahead. It still returns NULL if that reading exists
but its units are unknown. Scan with `IntoNull` to keep that distinction.
Without a default, both cases return NULL. Offsets count rows in the
partition regardless of the aggregate frame. Zero selects the current
row. Use a nonnegative offset through 2,147,483,647 and choose the
direction with `Lag` or `Lead`.

## Joining and nesting

To find a user's most recent direct conversation, filter the rooms by
kind, join the user's memberships, then order and limit the result.

```go
directs := Rooms.Where(Rooms.Kind.Eq("direct")).As("directs")
recent := arel.OrderFrom[*Membership]("directs", Rooms.UpdatedAt.Desc())
viewer := Memberships.Where(Memberships.UserID.Eq(userID)).
    Join(arel.On(Memberships.RoomID, directs, Rooms.ID))
latest, err := viewer.Order(recent, Memberships.ID.Asc()).First(ctx, db)
```

Putting `Limit(1)` on the ordered right side instead chooses one room
across all users. The join can then return nothing. Rails
`memberships.joins(:room).merge(Room.directs.order(updated_at: :desc).limit(1))`
applies the limit to the joined result. [Membership comparisons](../../record/pg/scope_rails_test.go)
exercise both placements.

```go
authors := People.As("a")
email := arel.Ref[*Post]("a", People.Email)
joined := Posts.Query().Join(arel.On(Posts.PersonID, authors, People.ID).Left()).
    Project(Posts.ID, email.As("email"))
type Byline struct {
    ID    int64
    Email *string
}
bylines, err := record.Scan[Byline](ctx, db, joined)
```

Ref preserves the field's value type in another row scope. The caller supplies the alias. Append And for composite conditions, use JoinOn for arbitrary predicates or Cross for a Cartesian product. Adding conditions to Cross with And emits `JOIN … ON` on PostgreSQL. SQLite keeps `CROSS JOIN … ON` to preserve the requested join order. JoinOn without predicates emits ON TRUE. Lateral lets the right query reference the left row.

Give each join its own alias. Grail checks the base table and existing joins when naming the key table for `FindMany`, the parent for SQLite preloads and the child for self-referential counts. This follows Rails' `AliasTracker` rule for custom tables. An explicit join inside an association count must leave the outer owner visible. If it shadows the owner, compilation fails. SQLite ignores ASCII case in these comparisons. PostgreSQL preserves the case of quoted aliases.

```go
outer := People.As("author")
posts := Posts.Where(Posts.PersonID.Expr().EqExpr(arel.Ref[*Post]("author", People.ID)))
contributors, err := outer.Where(arel.Exists[*Person](posts)).All(ctx, db)
```

Use Scalar with a single-column projection returning at most one row. Derived gives a query an alias in FROM. With takes Named queries. Use WithRecursive with Recursive for a seed and UNION ALL step. Reference the CTE with `arel.From[*Post]("", "cte_name")`. Union, Intersect, Except and their All variants wrap their operands so subsequent clauses apply to the combined result.

### CTE materialization

Start with the database's default plan. If a report uses a filtered set
of readings twice, compare the plans for sharing the result and letting
each reference apply its own filters.

```go
source := arel.Named("known", observations.Where(day.Expr().Gte(2), units.IsNotNull()))
known := arel.From[reading]("", "known")
later := known.As("later")
pair := arel.On(sku, later, sku).And(
    day.Expr().LtExpr(arel.Ref[reading]("later", day)),
    units.Expr().GtExpr(arel.Ref[reading]("later", units)))
report := known.Join(pair).Project(readingID, arel.Ref[reading]("later", readingID))

automatic := report.With(source)
shared := report.With(source.Materialized())
foldable := report.With(source.NotMaterialized())
```

`Materialized()` asks the engine to evaluate the named query separately.
`NotMaterialized()` allows folding it into its callers. Neither method
changes the original source. Check the actual plan for your data before
choosing a hint. In particular, SQLite can still materialize a query
marked `NOT MATERIALIZED`. Use hints in `With` or `WithRecursive`.
`Mutation.From` takes a derived table and rejects either hint.

## Association behavior

Grail follows the separate-query approach of Active Record's `preload`. A join can multiply parent rows before LIMIT. Preload finishes the parent query first and uses the collected rows for each requested association. Use Join explicitly when matching children should affect which parents qualify.

| Foreign key declaration | Generated fields |
| --- | --- |
| `posts.person_id REFERENCES people(id)` | `Post.Person *Person` and `Person.Posts []Post` |
| `profiles.person_id UNIQUE REFERENCES people(id)` | `Profile.Person *Person` and `Person.Profile *Profile` |
| Additional `posts.editor_id REFERENCES people(id)` | `Post.Editor *Person` and `Person.PostsByEditor []Post` |

The generator pairs the declared foreign key columns in order, including composite references and references to alternate unique keys. Both tables must be in the generated set. A reverse association is singular when the foreign key contains all columns of a primary key or a valid unconditional unique index. The generator uses catalog column names, excluding INCLUDE columns and expression keys. Partial and deferrable unique keys cannot prove singularity. PostgreSQL requires a default operator class and compatible equality. Changing between deterministic collations can change ordering without changing equality. SQLite compares foreign keys using the parent column. Grail requires compatible storage conversions and a child index with the parent key's collation. When the parent indexes disagree, generation conservatively keeps the collection. For example, a BINARY unique child key can store both "room" and "ROOM" for one NOCASE parent. Names that collide with columns or relation methods receive an Association suffix.

- Singular fields are nil when unloaded, missing or excluded by a scope. Collections start nil and become non-nil after loading, even when empty. Generated association fields are excluded from pgx scans, SQLite scan destinations and default JSON output. Records containing slices cannot serve as Go map keys. Use their primary keys instead.
- Repeated keys share a result, including identical composite keys and slices. The database compares each distinct input tuple with the destination columns. Treat loaded associations as shared data. A missing key part skips the row. An entirely empty batch skips the query. With no scope parameters, each batch holds up to 8,192 key values for PostgreSQL or 900 for SQLite. A two-column key allows 4,096 or 450 tuples respectively. Both adapters join VALUES tuples and return their positions with the target rows. PostgreSQL casts each key component to its catalog type. SQLite uses numbered parameters and an explicit projection matching the generated scanner.
- Preloads run sequentially through the supplied connection, pool or transaction. Nested loads start after the current rows close. Preloading an existing slice replaces requested fields in place. An error may leave earlier associations populated.
- Preloads in one read share a branch when they use the same association value. Separate calls to load existing rows run independently. The loader fills singular direct inverses. It has no lazy queries, polymorphic inference or cascading model writes. Nest direct associations when you need the intermediate records too.

For example, two callers can extend a shared relation independently. Both paths below load the same ordered products. Each product receives its placements and warehouses. The original `base` still requests only placements.

```go
c, p := inventory.Categories, inventory.Products
products := c.Products.Order(p.ID.Asc())
base := c.Preload(products.Preload(p.Placements))
rows, err := base.Preload(products.Preload(p.WarehousesThroughPlacements)).All(ctx, db)
```

Reuse the same value for a scoped association. Calling `Where`, `Order` or `Distinct` separately creates independent scopes, even if their SQL looks identical. Different scopes targeting one field still run in order and the last replaces that field.

Filters, joins and ordering expressions consume parameter slots too. Grail counts them after compilation, so reusing one parameter in two places costs one slot. With one filter value, a two-column SQLite key fits 449 times in the first statement. To keep large filters from causing a query per owner, Grail reserves at least half the normal batch budget for keys when the engine allows it. It always keeps key tuples whole. A scope that leaves no room for one tuple fails before the query runs. These calculations assume pgx’s extended protocol limit of 65,535 parameters and the default modernc SQLite limit of 32,766. A connection configured with a lower limit can still reject the query.

The local Rails references are `../rails/activerecord/lib/active_record/associations/preloader/association.rb` for grouping and attachment and `../rails/activerecord/test/cases/associations/eager_test.rb` for missing references, duplicate owners, ordering and large batches. Grail checks these behaviors against PostgreSQL in `recordgen/TestAssociations` using [generated model calls](../../recordgen/testdata/association_test.go). The [SQLite inventory tests](../../examples/sqlite/associations_test.go) exercise batch boundaries, statement counts, collated composite keys and nested inverses. TestThroughTypeErrors checks both generators for cross-model preload errors and forbidden writes.

### Matching owners by association

Regenerate records to make the foreign key available in both directions. For Rails `where.associated`, join the generated association. For `where.missing`, left join it and check a non-nullable target key for NULL. Give each join its own alias.

```go
p, s := inventory.Products, inventory.Subscribers
subscribed := p.Join(p.Subscribers.Join("reader")).Distinct()
missing := p.Join(p.Subscribers.Join("reader").Left()).
    Where(arel.Ref[*inventory.Product]("reader", s.ID).IsNull())
```

Each matching subscriber produces one joined row. Leave off Distinct to preserve that multiplicity. A filter such as `p.Subscribers.Where(s.Email.Eq(email)).Join("reader").Left()` stays inside the joined query, so the NULL test finds products without that particular subscriber. Add Preload separately to populate the records. Joined scopes use all declared key pairs, with the referenced column controlling SQLite collation and affinity.

For example, list categories with stock. Decide separately whether the
page should show every product in each category or only stocked products.

```go
c, p := inventory.Categories, inventory.Products
stocked := c.Products.Where(p.InventoryCount.Gt(0))
page := c.Join(stocked.Join("stocked")).Distinct().Order(c.ID.Asc()).Limit(2)

// Rails joins + distinct + preload
all := page.Preload(c.Products.Order(p.ID.Asc()))

// Rails includes with a condition on the associated table
available := page.Preload(stocked.Order(p.ID.Asc()))
```

`Distinct` keeps two stocked products in one category from consuming
both slots. Call `All(ctx, db)` on either relation to load the page and
its products separately. If the page
and its children must reflect one snapshot, use a transaction with
appropriate isolation, such as repeatable read on PostgreSQL.

### Loading mixed targets

For an existing Rails type/ID pair, declare a typed association for each
permitted target. [The sponsor example](../../record/pg/polymorphic_test.go) loads
a page containing members and teams. Both tables have a row with ID 1.

```go
members := record.NewAssociation("Member", record.From[sponsorMember]("", "members"),
    []string{"id"}, sponsorKey("Member"), setMember)
teams := record.NewAssociation("Team", record.From[sponsorTeam]("", "teams"),
    []string{"id"}, sponsorKey("Team"), setTeam)
rows, err := record.From[sponsorship]("", "sponsors").
    Preload(members, teams).All(ctx, db)
```

Each key function returns nil for another type or an absent key. Each
setter owns one pointer and clears it on an empty match, including when
the whole page skips that type. This keeps a changed type from leaving
a stale target on reload. A repeated reference shares its target within
one load. An unrecognized tag resolves to neither target in this example.
Validate tags separately if the application treats unknown types as errors.

Use these key functions for loading. A SQL join cannot call the Go key
function, so a join on the ID alone would also match the wrong type.
For new tables, consider separate nullable foreign keys and a check on
which one may be present.

### Inverse identity

The generator pairs the two ends of each foreign key after resolving field names. Loading People.Posts fills Post.Person. Loading People.PostsByEditor fills Post.Editor. A one-to-one reference works in both directions. Loading a single author from one post cannot establish that author's complete collection. Through paths have no automatic inverse.

Inverse pointers refer to the first owner for each shared key in that load, including when a join duplicates the owner. Nested loads point into the final slices. Use FirstPtr and ForPtr to retain a specific root address. First returns a value copy and For takes a value copy. Copying, reordering or growing a loaded slice can detach pointers from the elements you see. Keep the original graph in place when identity matters. Retaining one child may keep the parent slice alive. There is no cross-query identity cache.

An explicitly requested unfiltered singular inverse can reuse the parent and continue any deeper preloads. A Where filter on that inverse queries the database. The last scope wins even when a path revisits the same inverse. For example, `People.Posts.Preload(Posts.Person.None(), Posts.Person)` restores the original parent pointer without another query. Reversing those two steps clears it. The [SQLite histories](../../examples/sqlite/associations_test.go) and [Stockroom tests](../../examples/store/none_test.go) check both identity and query counts. Generated JSON tags exclude associations, including cycles.

When a preload immediately retraces an inverse, Grail continues on the original rows. For example, `People.Posts.Preload(Posts.Person.Preload(People.Posts.Preload(Posts.Comments)))` loads posts and comments in two queries for a small batch of existing owners. Prefer `People.Posts.Preload(Posts.Comments)` when writing this path directly. Both preserve the original post order and attach comments to those posts. Specify filters and ordering on the first occurrence of a collection. A plain return through the inverse keeps that selection. You can also reuse the exact association value with additional preloads. When traversal reaches the same field with a separately constructed filter, order or `None()`, the loader returns an error. One field can hold only one version of that collection. A direct `People.Posts.ForPtr(owner)` query can be partial, so a nested request for the owner's posts loads the collection independently.

The Rails reference is `../rails/activerecord/lib/active_record/associations/preloader/association.rb` around set_inverse, `belongs_to_association.rb` around invertible_for?, and `../rails/activerecord/test/cases/associations/inverse_associations_test.rb`. TestInverse checks object identity, scoped loads and bind counts in the generated package.

## Through associations

Direct foreign keys generate associations automatically. Declare each two-step path in its record package in `grail.json` and run `grail db:generate`. For example, a package entry can look like this.

```json
{
  "package": "league",
  "output": "league/records.gen.go",
  "through": [
    {"owner": "people", "via": "Memberships", "source": "Team"}
  ]
}
```

Use the SQL owner table name and the generated Go names of two direct associations. Each step can follow a foreign key in either direction. A plural step makes the result a collection. The example generates TeamsThroughMemberships. The opposite direction needs a separate declaration. The Go API accepts the same declarations as variadic `recordgen.Through` arguments to `recordgen.PostgreSQL.Source` and `recordgen.SQLite.Source`.

```go
teams := People.TeamsThroughMemberships
active := teams.WhereThrough(Memberships.Active.Eq(true)).
    Where(Teams.ID.Gt(10)).Order(Teams.ID.Asc())

// Keep owners with no matches. Their loaded slice is empty.
people, err := People.Preload(active).Order(People.ID.Asc()).All(ctx, db)

// Select owners with a matching team. A join alone leaves the slice unloaded.
members, err := People.Join(active.Join("active_teams")).Distinct().All(ctx, db)

// Query one owner's targets using normal relation methods.
count, err := active.For(person).Count(ctx, db)
```

Preload joins the intermediate table inside the target query, leaving the parent query's ordering and pagination intact. One parent page and one path take two statements within the key batch limit. Preload on the path schedules nested loads on its targets. Every matching intermediate row contributes a result. Distinct removes duplicate targets per owner. A shared team still appears for each of its owners.

OrderThrough orders by intermediate fields. Order and OrderThrough append in call order. SQL DISTINCT requires order expressions in the select list, so use ordinary target columns for ordering with Distinct. Use different aliases when joining multiple paths. Grail uses `_grail_link` internally and projects synthetic owner keys named `_grail_owner_0`, `_grail_owner_1` and so on for explicit joins. Avoid conflicting target column names.

### Singular through reads

When both steps are singular the loaded field is a pointer. For example,
`room_features` has a primary key on `(tenant_id, room_id)` referencing
`rooms` and a foreign key on `(tenant_id, code)` referencing `channels`.
Declare `{"owner":"rooms","via":"RoomFeature","source":"Channel"}` in
the package's `through` list.

```go
feature := Rooms.ChannelThroughRoomFeature.
    WhereThrough(RoomFeatures.Enabled.Eq(1)).
    Where(Channels.Visible.Eq(1))
rooms, err := Rooms.Preload(feature).All(ctx, db)
```

After a successful read, `rooms[i].ChannelThroughRoomFeature` is a
`*Channel`. It is nil if the room lacks a feature, the feature is
disabled or the channel is hidden. To require exactly one match for a
single room, use `feature.For(room).Sole(ctx, db)`. Only a schema key
can establish singularity for a reverse edge. Filtering a collection
does not change its type. Update the intermediate record explicitly
when changing the featured channel.

### Starting from a foreign key

A subscription can list the rooms featuring its channel. Declare
`{"owner":"subscriptions","via":"Channel","source":"RoomFeatures"}`
and keep all three records in the same generated package.

```go
s := Subscriptions
features := s.RoomFeaturesThroughChannel.
    WhereThrough(Channels.Visible.Eq(1)).
    Order(RoomFeatures.RoomID.Asc())
rows, err := s.Order(s.ID.Asc()).Preload(features).All(ctx, db)
```

Two reads load a page within the key batch limit. An incomplete channel
key or an invisible channel leaves an empty slice. For a single owner,
`features.For(subscription)` uses the current foreign key. After changing
that key in memory, reload the field explicitly with
`record.Preload(ctx, db, rows, features)` or its SQLite counterpart.
A direct field read never triggers SQL.

These paths are read-only. The channel may be shared by many subscribers.
Change a subscription's channel or a room's feature explicitly.

### Link writes

For a collection starting with a reverse foreign key, enable CreateLink and DeleteLinks by adding `"writable": true` to the path and regenerate. The middle table needs two disjoint writable foreign keys with a primary key or valid unconditional unique index covering exactly their union under the same comparison rules as reverse associations. An index with extra key columns, a predicate or an expression cannot establish that guarantee. Only the original unscoped path exposes the methods. Pass a transaction to compose them with other changes.

```go
link, err := People.TeamsThroughMemberships.CreateLink(
    ctx, tx, person, team, Memberships.Active.Set(true),
)
```

CreateLink returns the inserted membership. The generated store supplies its usual timestamp and column checks. The database enforces uniqueness. A missing nullable key component or a conflicting assignment fails before insertion.

```go
removed, err := People.TeamsThroughMemberships.DeleteLinks(ctx, tx, person, team)
```

DeleteLinks returns zero or one affected row. If a dropped key allows duplicate matches, PostgreSQL raises a cardinality violation. SQLite returns `record.ErrTooManyRows` for duplicate matches and `0, nil` for a missing pair. Both engines leave duplicate matches intact. SQLite checks ambiguous results under the same writer lock. Pass a transaction, a pool or a connection. Pool and connection wrappers must expose `BeginTx` so the adapter can start a transaction. Use primary-key writes for domain entities such as posts and messages. Reload in-memory slices after a write.

### Rails reference and coverage

The comparison uses the checkout at `../rails`, commit `72fd525d9c`. In `activerecord/lib/active_record/associations`, see `preloader/through_association.rb` for per-owner assembly, `through_association.rb` for mutability and scope rules, and `has_many_through_association.rb` for join-row insertion and deletion.

| Rails cases under `activerecord/test/cases/associations` | Grail coverage |
| --- | --- |
| `has_many_through_associations_test.rb` lines 188, 197, 1448 and 1518 | TestThrough checks repeated owners, target ordering, empty collections and intermediate ordering |
| Lines 1029, 1050, 1239 and 1334 | TestThrough checks alternate composite keys, self joins, separate filters and distinct joins |
| Lines 235 and 531 | TestLinkWrites covers a unique endpoint pair, a composite endpoint and an ambiguous delete after dropping uniqueness. TestCompositeJoinKey verifies uniqueness, savepoint rollback and reverse deletion on a join record with a composite primary key |
| `nested_through_associations_test.rb` and `eager_test.rb` | TestThrough checks nested target preloads, a singular intermediate and duplicate links |
| ThroughAssociation mutability checks | TestThroughTypeErrors rejects collection-source writes, scoped deletes and mismatched predicate or owner types |

Run `go test -count=1 ./recordgen -run 'TestAssociations|TestThroughTypeErrors'` with GRAIL_TEST_URL set. The [generated model tests](../../recordgen/testdata/association_test.go) execute against PostgreSQL. The upstream Ruby suites are reference material.

Grail generates two-step paths. For longer paths use nested Preload. Rails also supports explicitly declared arbitrary chains, polymorphic source types, STI, callback-driven writes, collection replacement, dependent strategies, cached targets and disabling joins. Those behaviors remain outside this implementation.

## Writing rows

Generated store methods enforce writable fields, complete primary keys and timestamp policy. Direct mutations give the caller control of those decisions. In both cases Arel compiles the statement.

```go
publish := arel.Update[*Post]("public", "posts").
    Set(Posts.Published.Set(true)).
    Where(Posts.PersonID.Eq(authorID), Posts.Published.Eq(false))
tag, err := record.Exec(ctx, db, publish)
```

Use `record.Scan[Post](ctx, db, publish.Returning())` instead to collect affected records. Returning accepts a projection. Update and Delete require a predicate or an explicit AllRows. This checks that a predicate exists. A predicate such as an empty NotIn can still match every row.

```go
insert := arel.Insert[*Post]("public", "posts").
    Values(Posts.ID.Set(firstID), Posts.Title.Set("First"), Posts.PersonID.Set(authorID)).
    Values(Posts.ID.Set(nextID), Posts.Title.Set("Next"), Posts.PersonID.Set(authorID)).
    OnConflict(Posts.ID).
    Set(Posts.Title.SetExpr(Posts.Title.Excluded()))
```

This example assumes explicit IDs are allowed and omitted columns have defaults or allow NULL. Supply any required timestamps. Rows accepts a batch of assignment slices in matching column order. FromSelect accepts a select and destination columns. Use `arel.InsertFrom(mutation, relation, columns...)` to pass a generated relation directly. OnConflict alone emits DO NOTHING. Adding Set requires a conflict target and enables an optional update predicate. Use From with a Named query for UPDATE FROM or DELETE USING.

## PostgreSQL features and boundaries

- Use DistinctOn with matching leading order terms and a deterministic tie breaker. Use ForUpdate, ForNoKeyUpdate, ForShare or ForKeyShare with SkipLocked or NoWait. Hold the transaction open while acting on locked rows.
- JSONB supports containment, key checks, Path and TextAt. Arrays support element membership, containment and overlap. Ranges support element and range containment, overlap, adjacency and bounds. Search accepts a text search configuration and web search query on text or tsvector. Text.Search binds its configuration, so generic plans may miss a fixed-configuration expression index. For predictable index use, index a generated tsvector column and call its Search method.
- Call and CallIn quote function identifiers. For syntax the builder lacks, `arel.Raw[*Post, bool]([]string{"length(title) > ", ""}, minLength)` interleaves trusted SQL fragments with bound values. A mismatched fragment count panics. Keep user input in values. Raw SQL owns its own column qualification.
- Go checks row scopes and value types on typed operations. PostgreSQL checks aliases, function signatures, operator support, grouping rules and compatible projection shapes. The caller specifies custom expression results and scan structs. Generating stored function wrappers remains optional.
- Regenerate PostgreSQL models with XML fields to get a plain `arel.Column[*T, string]`. Use `Set`, `Null`, `IsNull` and projections as usual. PostgreSQL XML lacks native text matching, equality and ordering. Direct text helpers such as `ILike` are unavailable. Base column methods such as `Eq` and `Asc` still compile but require a suitable operator in the database. Cast explicitly to text in SQL for a lexical comparison.

### Writes inside WITH

Use `arel.Write` to give a PostgreSQL mutation a name. For example, move
old readings into an archive in one statement. The archive sees the
deleted rows through `RETURNING`. If the insert fails, PostgreSQL rolls
back the deletion.

```go
remove := arel.Delete[reading]("", "readings").
    Where(day.Expr().Lte(through)).Returning(readingID, units)
removed := arel.From[reading]("", "removed")
archive := arel.Insert[reading]("", "archive").
    With(arel.Write("removed", remove)).
    FromSelect(removed.Project(readingID, units), readingID, units)
_, err := record.Exec(ctx, db, archive)
```

**Executing the outer statement executes the write.** This includes
`Pick` and `Pluck` with `None()` or `Limit(0)`. A write without
`Returning` runs but supplies no rows to reference. The operations
share a snapshot. Read the named output to see changes made by the
write. A separate read of the base table within the statement still
sees the old rows.

Keep the write on the outermost statement. A derived table, a nested
query (including a count wrapper), a materialization hint on the write
or SQLite compilation returns a build error. The PostgreSQL tests
read the previous value from the table and the updated value from
`RETURNING` in one statement.

### Large PostgreSQL ID lists

Use `arel.EqAny` to bind one array of values for a scalar column.
To remove memberships outside a validated list, keep the room filter
on the delete and negate the [array comparison](../../arel/any_test.go).

```go
keep := arel.EqAny(Memberships.UserID, userIDs)
removed := Memberships.Where(Memberships.RoomID.Eq(roomID), keep.Not())
count, err := removed.DeleteAll(ctx, tx)
```

**An empty or nil list matches nothing.** Negating that predicate selects
every membership in this room. Reject an empty list before this write
if the room must retain a member. A NULL element has PostgreSQL’s usual
three-valued comparison behavior. A nonmatch can become unknown, which
also fails a negated filter.

The column determines the array type. Use values pgx can encode as its
elements. Grail copies the slice when building the predicate. Keep any
mutable elements unchanged until execution. For a portable list use
`Memberships.UserID.In(userIDs...)` within the driver's bind limit.
For a single value inside an array column use `column.Contains(value)`.

### Locking one side of a join

Use `LockOf` to [lock just one table](../../arel/postgres_test.go) in a join.
This query checks membership and locks the matching room inside a
transaction. Other sessions remain free to edit memberships.

```go
rooms := Rooms.As("r").Join(Rooms.Memberships.Join("m")).
    Where(Rooms.ID.Eq(roomID), arel.Ref[*Room]("m", Memberships.UserID).Eq(userID)).
    ForUpdate().LockOf("r").NoWait()
room, err := rooms.Take(ctx, tx)
```

Choose the strength first. Like `NoWait`, `LockOf` panics without one.
Omit `LockOf` for the normal PostgreSQL lock on all lockable sources.
Use `LockOf("r", "m")` for both aliases. The last list wins. Each name
must be visible in the current SELECT when built. PostgreSQL rejects
locking the nullable side of an outer join. SQLite rejects row locks.

To match an exact set of participants, order the membership IDs
and compare `arel.ArrayFrom[*Room](Memberships.UserID.SelectFrom(members))`
to the sorted, deduplicated input. The PostgreSQL subquery preserves
order and duplicates and yields an empty array for zero rows.

### Range and multirange queries

Regenerate PostgreSQL models to get typed range predicates on built-in
multiranges. For an opening with several available windows stored in a
`tstzmultirange`, use `Contains` to check a single instant.

```go
o := Openings
open, err := o.Where(o.Available.Contains(at)).Exists(ctx, db)
```

`Lower` and `Upper` give the outer bounds. They can be NULL and span gaps.
For example, a store open from 9 to 12 and 13 to 17 has outer bounds of
9 and 17, but `Contains` returns false at 12:30. PostgreSQL considers a
window starting at 17 adjacent to this multirange. The lunch gap itself
is neither adjacent nor overlapping.

`ContainsRange`, `ContainedBy`, `Overlaps` and `Adjacent` take the column's
own Go type. For a multirange, pass a `pgtype.Multirange` even for a single
window. See [generated opening queries](../../recordgen/testdata/association_test.go)
and [compile-time checks](../../recordgen/source_test.go). Arrays of multiranges
keep the array operators and require [type registration](../../README.md).

## Behavior map

The reference cases come from [Rails Arel tests](https://github.com/rails/rails/tree/72fd525d9c/activerecord/test/cases/arel) and Squirrel's [select](https://github.com/Masterminds/squirrel/blob/master/select_test.go), [expression](https://github.com/Masterminds/squirrel/blob/master/expr_test.go), [insert](https://github.com/Masterminds/squirrel/blob/master/insert_test.go), [update](https://github.com/Masterminds/squirrel/blob/master/update_test.go) and [delete](https://github.com/Masterminds/squirrel/blob/master/delete_test.go) tests. These are local behavioral checks. The upstream suites run in their respective projects.

| Reference behavior | Grail checks |
| --- | --- |
| Arel predicates and select manager, Squirrel empty lists and nested dollar placeholders | TestJoin, TestNestedQuery, TestQueryBranches |
| Arel CASE and SQL literals, Squirrel expressions | TestExpressions, TestReusableExpressions |
| Arel joins, EXISTS, set operations, PostgreSQL lateral, Squirrel FromSelect | TestRelationalQueries |
| PostgreSQL visitor DISTINCT ON, CUBE, ROLLUP and GROUPING SETS, Arel windows, Squirrel grouping and having | TestReports, TestGroupingSets |
| Arel locking and PostgreSQL contention | TestLocks, TestLockTargets, TestOuterJoinLock, TestRailsLockTargets, TestDirectRoomLock |
| Arel mutation managers, Squirrel batches, insert-select, update-from and delete | TestMutations, TestExec, TestMutationValidation |
| Grail generated types, write policy and rejected Go programs | TestRecordScan, TestStoreRequiresCompleteKey, TestQueryTypeErrors |

Run `go test -race -count=1 ./...` with GRAIL_TEST_URL pointing to a disposable PostgreSQL database. Database-backed tests skip when the variable is unset.

### Scoped execution

`relation.Exists(ctx, db)` respects pagination and skips preload work. `Reorder` replaces the order list, and `Reorder()` clears it. Choose a row lock before `LockOf`, `SkipLocked` or `NoWait`. Calling any of them without a lock panics at construction.

`relation.Where(...).UpdateAll(ctx, db, assignments...)` and `DeleteAll(ctx, db)` return the affected row count. Ungrouped writes require a plain table with WHERE filters. They reject joins, limits and orderings. The caller owns timestamps, lock versions and validation.

On a direct association, `For(owner).Save` inserts a draft under the
captured owner even if the draft holds a different foreign key. The
returned record carries the stored key. The draft stays unchanged.
`Create` rejects an explicit assignment to an owner column, and `Save`
rejects a change to that key on a persisted row.

A direct association keeps its owner check in the write. To change the
email for a particular product subscription, use the same scope for the
read and the update.

```go
s := inventory.Subscribers
subscription := inventory.Products.Subscribers.For(product).Where(s.ID.Eq(id))
n, err := subscription.UpdateAll(ctx, db, s.Email.Set(email))
```

Check the affected count. A missing subscription and a subscription moved
to another product both affect zero rows. SQLite compares through the
parent key in an `EXISTS` predicate so the parent's collation and type
conversion apply. Both engines execute one statement. Keep owner columns
out of the input allowlist. A filter controls which rows match, while an
assignment can change the owner.

`DeleteAll` on this relation deletes matching children. In Rails this
corresponds to `product.subscribers.where(id: id).delete_all`. Calling
`delete_all` directly on a Rails collection proxy can instead clear the
foreign key according to the association's dependency policy.

### Grouped writes

Stockroom can restock the first 50 products with at least two subscribers in one statement.

```go
p := inventory.Products
popular := p.Join(p.Subscribers.Join("readers")).
    GroupBy(p.ID).
    Having(arel.Count[*inventory.Product]().Gte(2)).
    Order(p.ID.Asc()).Limit(50)
n, err := popular.UpdateAll(ctx, tx, p.InventoryCount.Set(10))
```

`UpdateAll` and `DeleteAll` select the owner keys in a subquery that retains the joins, filters, grouping, order, limit and offset. A WHERE or HAVING predicate is required. Group by every primary key column directly. Expressions alone, partial or unreadable keys, aliased or derived sources, locks, CTEs and distinct scopes are rejected.

Regenerate records to use the same grouped scopes with `TouchWhere` and `UpdateCountersWhere`. For example, `p.UpdateCountersWhere(ctx, tx, popular, record.Add(p.InventoryCount, 2))` adds two units per selected product, regardless of the number of matching subscribers. The statement returns the changed rows and advances each managed lock version once. The page order determines membership. The database chooses the order of returned rows.

On SQLite a group with a NULL key component matches no row for a grouped write. A column can group values together that its primary index treats as different. Such a group occupies its place in the page but matches no owner for the write. For example, a NOCASE column may group both `A` and `a` when a BINARY primary key permits both rows.

The page is a snapshot. On PostgreSQL at Read Committed a row can move
between owners while the outer write waits for a lock. Grail repeats
direct association keys and base column comparisons on the outer write.
For example, a grouped write on `inventory.Products.Subscribers.For(product)`
still checks `product_id` after a transfer. The row drops out of the
write and its page slot stays empty.

Use direct column comparisons such as `Eq`, `IsNull`, `Lt`, `Between`
and `In` for these checks. An `InOrderOf` filter on a direct column also
qualifies. `KeepOthers` only ranks rows. For example, `s.ProductID.In(a.ID, b.ID)`
still permits a transfer from A to B but excludes a transfer to C.
An `And` keeps each independent row check. For `Or` and `Not` the whole
operand must be a row check. Converting a column to an expression keeps
that check. Both `s.ProductID.Expr().Eq(id)` and `s.ProductID.Eq(id)`
qualify. For comparisons between expressions, both sides must be direct
columns or bound parameters. Arithmetic, raw SQL, subqueries, joined
references and aggregates contribute only to page selection. Protect
dependencies on other rows with application checks and locks in the transaction. See the
[two-connection transfer](../../examples/store/lookup_test.go).

### Insert conflicts

On INSERT, use `OnConflict(Users.Email).ConflictWhere(Users.DeletedAt.IsNull())` for a partial unique index. A separate `Where` after Set limits which conflicting rows can be updated. Use `OnConstraint("users_pkey")` for a named constraint. Mutations accept `WithRecursive` for recursive CTEs.

## SQLite timestamp bindings

SQLite compares text timestamps byte by byte. Arel binds `time.Time` and non-nil `*time.Time` as UTC text for both writes and comparisons. Whole seconds use `YYYY-MM-DD HH:MM:SS`, matching SQLite's `CURRENT_TIMESTAMP`. A fractional second adds six digits as in Rails, or nine if the value has sub-microsecond precision. PostgreSQL keeps its native driver values.

Regenerate models for SQLite schemas that declare `DATETIME(n)` or `TIMESTAMP(n)`, including the `datetime(6)` produced by Rails’ `t.timestamps`. These fields now use `time.Time` or `*time.Time` and participate in automatic timestamp writes. [Generated record tests](../../recordgen/testdata/sqlite_test.go) exercise the timestamp strings stored by Rails, including `.123000` for a millisecond column. SQLite does not enforce the declared precision. Rails truncates on assignment. Grail preserves the supplied instant, so truncate explicitly before writing if a Rails reader expects a particular precision.

The SQLite scanner also reads legacy Go timestamps such as `2025-02-10 19:00:00.123456789 -0500 EST m=+0.123456789` from direct modernc driver writes. Only the wall clock and zone identify the persisted instant. The scanner discards the process-local monotonic reading. Integer epochs require explicit conversion with the units used by the writer.

Existing rows are unchanged. Before using equality, ranges or pagination on a column with mixed timestamp formats, normalize its data in a migration using the original writer's timezone and precision. Reading a row into Go and comparing the same instant as text can miss legacy values with zone suffixes, a `T` separator or different fractional widths. For a different storage convention, bind the exact stored string or integer.

Regenerate SQLite models to use `arel.SQLiteDate` for declared `DATE` columns. The model field remains `time.Time`. A direct column assignment or comparison such as `Visits.CreatedOn.Eq(at)` uses the calendar day in the supplied location. At 00:30 on January 1 in UTC+9, the date is January 1 and the UTC timestamp falls on December 31. Generated keyed writes and finds, touches and `arel.Values(Visits.CreatedOn, at)` use the same calendar convention. For a `DATE` primary key, `Contains` and `Excluding` also bind the calendar day. Store these keys as `YYYY-MM-DD`. SQLite permits other representations that can decode to the same day, so a date column cannot serve as a batch cursor.

`Visits.CreatedOn.Expr()`, qualified references and date-preserving operations such as `Min`, `Max`, `Lag`, `Lead` and `Coalesce` keep the date binding for comparison literals. As with `CASE`, both arguments to `Coalesce` must be date expressions for this to hold. A timestamp fallback keeps timestamp comparison semantics. Use `arel.CalendarDate(expr)` to explicitly extract a day in SQL. Arbitrary SQL functions and standalone binds have no inferred date type. In raw SQL bind `at.Format(time.DateOnly)` explicitly.

A `CASE` preserves the date binding when every result is a date expression. For example, `arel.Cases[*Visit, time.Time]{}.WhenExpr(active, Visits.CreatedOn).ElseExpr(Visits.UpdatedOn).Eq(at)` compares calendar days. Omitting `ELSE` keeps this behavior and yields NULL for unmatched rows. A plain `time.Time` branch such as `.Else(at)` binds a timestamp and makes comparison literals timestamps too. A case without a `WHEN` fails at build time.

`arel.Scalar` carries the same comparison rule across a subquery. For example, `arel.Scalar[*Visit](Holidays.Day.SelectFrom(holiday)).Eq(at)` compares the projected holiday with the local calendar day. `arel.Minimum`, `arel.Maximum` and `arel.Nullable` preserve that rule and use a pointer for the nullable result.

## Touching timestamps

Regenerate records to use named timestamps and filtered touches. Keyed calls take the primary key and, on versioned models, the expected lock version. A plain touch writes updated_at and updated_on when available. Pass up to one `record.TouchOptions` value to set a specific time or include additional writable columns. Duplicate names are merged.

```go
p := inventory.Products
saved, err := inventory.Products.Touch(ctx, tx, product.ID, product.LockVersion)
if err != nil {
    return err
}

stamp := time.Date(2025, 3, 2, 9, 0, 0, 0, time.UTC)
rows, err := inventory.Products.TouchWhere(ctx, tx, p.Where(p.ID.In(importedIDs...)),
    record.TouchOptions[inventory.Product]{
        Time: &stamp,
        Columns: record.Timestamps[inventory.Product]{p.CreatedAt},
    },
)
```

The second call writes both created_at and updated_at for the selected products. A table with only custom timestamps or creation dates requires an explicit column. With no supplied time, PostgreSQL uses statement_timestamp() and SQLite uses CURRENT_TIMESTAMP. All matching rows share one statement clock. Explicit DATE values keep the caller’s calendar day. For SQLite, explicit touch instants bind in UTC to avoid unparseable Go zone names.

Each versioned row advances once. A keyed touch with `PreserveLockVersion: true` checks the expected version and leaves it unchanged. A mismatch returns `record.ErrStale` in either mode. Scoped touches always advance managed versions. Use a version predicate to restrict the scope if needed. As with scoped counter writes, supply a filter on the destination table. The call returns the updated rows in database order. An empty result means no matches.

Use [deferred touches](ACTIVE_RECORD.md#deferred-touches) to combine repeated parent updates until the outer transaction commits.

See [Stockroom subscriber imports](../../examples/store/bulk_test.go), [SQLite catalog rollback](../../examples/sqlite/bulk_test.go), and the [live Rails comparison](../../record/pg/touch_test.go).

## Atomic counters

Regenerate records to get keyed and scoped counter methods for writable numeric fields. Send a signed delta when callers should build on each other’s changes. A replacement from a form still uses the normal version-checked update.

```go
p := inventory.Products
saved, err := inventory.Products.UpdateCounters(ctx, db, id,
    record.Add(p.InventoryCount, 5),
    record.Touch(p.UpdatedAt),
)
```

The keyed method accepts the complete primary key in declaration order. PostgreSQL and SQLite execute one UPDATE with RETURNING. A missing row returns the adapter's no-rows error. Each delta uses COALESCE(column, 0) plus the bound amount. Supply a negative amount to decrement. Constraints, arithmetic and overflow follow the database. Provide at least one delta or recount. Duplicate fields, managed lock versions, primary keys, foreign keys and generated columns are excluded from counter adjustments.

Timestamps stay unchanged unless explicitly requested. Use `record.Touch(column)` for the adapter's clock or `record.TouchAt(column, instant)` for a chosen value. A managed lock_version advances once per matching row, including when applying a zero delta. The keyed operation intentionally omits an expected version. Stale replacement edits subsequently fail.

For a conditional change, put the precondition in the same SQL statement. This reservation requires a positive quantity validated by the caller.

```go
available := p.Where(p.ID.Eq(id), p.InventoryCount.Gte(quantity))
rows, err := inventory.Products.UpdateCountersWhere(ctx, db, available,
    record.Add(p.InventoryCount, -quantity),
    record.Touch(p.UpdatedAt),
)
```

The scoped method returns all updated rows in database order. An empty result means nothing matched. Include a lock_version predicate if a previous read matters. The scope must use the destination table and have WHERE filters. Joins, ordering, limits and other unsupported clauses fail before execution. Both functions bypass model validations and callbacks. Put related effects in the caller's transaction. See [PostgreSQL reservations](../../examples/store/counters_test.go), [SQLite stock notifications](../../examples/sqlite/counters_test.go) and [shared generated tests](../../recordgen/testdata/index_test.go).

### Reconstructing counters

Regenerate your models after upgrading. Pass `record.Recount` a writable numeric column and a reverse or through association on the same owner. A correlated subquery counts related rows in the UPDATE. Missing matches produce zero. Use multiple recounts for different columns, with optional touches and deltas, in a single statement.

```go
rooms := chat.Rooms
room, err := chat.Rooms.UpdateCounters(ctx, tx, roomID,
    record.Recount(rooms.MessagesCount, rooms.Messages),
)
```

Use `association.Where(...)` for a filtered count. Through paths also support `WhereThrough` for the middle table and `Distinct` to count each matching target once. Ordering and preloads have no effect on the count. The generated foreign key mapping preserves composite key order and SQLite parent comparison rules. A direct forward reference fails during count compilation. A through path beginning with a forward reference can count its final matches.

For several owners, pass a filtered relation to the generated `UpdateCountersWhere` method. Index the related keys and check the query plan before large repairs. SQLite comparisons apply parent affinity and collation, which can limit use of a child index.

A recount sees the rows visible to the statement. If PostgreSQL writers also update the parent counter, lock the relevant parent rows first in a READ COMMITTED transaction and recount in a second statement. When writers bypass the counter entirely, coordinate writes separately. [Campfire’s SQLite repair](../../examples/campfire/internal/boot/counts_test.go) checks the final counts when two repair attempts race with a message insert.

## Find or create

Use the generated FindOrCreate method when you expect an existing record. CreateOrFind starts with the insert, which saves a read for a new record. Both return the record, a boolean reporting whether the insert succeeded, and an error. The boolean describes work in the supplied transaction. A later rollback can still undo it.

```go
s := inventory.Subscribers
lookup := record.Lookup[inventory.Subscriber]{
    Match: inventory.Products.Subscribers.For(product).Where(s.Email.Eq(email)),
    UniqueIndex: "subscribers_product_id_email_key",
}
subscriber, created, err := inventory.Subscribers.FindOrCreate(ctx, tx, lookup)
```

Use a nonempty set of direct column equalities or IsNull predicates. Combine them with Where or And. A direct association supplies its key. Each match column can appear once. The store rejects ranges, OR, negation, expressions, through associations, grouped queries, pagination and explicit row locks. Use `Match: scope.CreateWith(...)` to supply insert-only defaults. Match values take precedence over defaults for the same field. The store returns its normal record projection without preloading associations. Keep validation in the calling model.

**Back the match with a unique database key.** Without one, concurrent calls can both insert. Nullable keys can permit multiple NULLs. Choose the database constraint and collation to match your lookup. A named UniqueIndex limits conflict handling to the selected [conflict target](#named-conflict-targets). Other violations propagate. Omit the index to use untargeted ON CONFLICT DO NOTHING. PostgreSQL tables with deferrable unique constraints may require an explicit immediate target.

After a skipped insert, Grail issues a separate SELECT using every match attribute. This lets a PostgreSQL READ COMMITTED statement see a competing insert that committed while the first statement waited. When the caller supplies a pgx.Tx, the fallback SELECT uses FOR UPDATE. The initial read in FindOrCreate takes no row lock. SQLite uses the caller's native transaction and writer locking. No helper retries serialization failures or busy errors.

If the conflicting row was deleted or only matches a subset of the lookup, the fallback returns pgx.ErrNoRows or sql.ErrNoRows. A read error other than no rows stops FindOrCreate before insertion. A failed constraint outside the selected target can abort a PostgreSQL transaction. Use a savepoint when the caller needs to recover from that error.

A custom `NewStoreFor` scanner receives a lookup insert with `RETURNING`.
It can execute the statement directly. [Both engines](../../record/pg/lookup_test.go)
return the inserted record, including database defaults, in that statement.
The [Stockroom tests](../../examples/store/lookup_test.go) cover concurrent
subscriptions and recovery from an unrelated token collision using a
savepoint. The [SQLite example](../../examples/sqlite/lookup_test.go) covers
composite keys and concurrent lookups.

## Generated bulk writes

InsertAll and UpsertAll take a slice of typed rows. After applying creation attributes, each row must supply the same columns exactly once. Order can vary. Omitting a column lets the database or generated store supply its default. An empty slice returns immediately. A single row with no fields left after applying the store policy uses DEFAULT VALUES. SQLite requires strict insert in that case because its DEFAULT VALUES syntax cannot take an ON CONFLICT clause.

```go
p := inventory.Placements
rows := []record.Row[inventory.Placement]{
    {p.ProductID.Set(1), p.Region.Set("CA"), p.WarehouseCode.Set("A"), p.Aisle.Set("7")},
    {p.ProductID.Set(2), p.Region.Set("CA"), p.WarehouseCode.Set("A"), p.Aisle.Set("9")},
}
placed, err := inventory.Placements.UpsertAll(ctx, tx, rows, record.UpsertOptions[inventory.Placement]{
    UniqueIndex: "product_at_warehouse",
    UpdateOnly: record.Targets[inventory.Placement]{p.Aisle},
})
```

- Use `UniqueIndex` on InsertAll or UpsertAll to select an index by its exact catalog name. The generated store looks up that name locally. Unknown, invalid, nonunique and deferrable indexes are rejected before execution. A named index supplies the conflict keys and predicate, so omit `UniqueBy` and `IndexWhere`. Strict inserts reject conflict targets.
- UpsertAll defaults to the primary key. Supply UniqueBy for a natural key, especially when the database generates the primary key. The database resolves the unique index. For a partial index, also pass IndexWhere predicates matching its definition. An explicitly empty target list is rejected.
- By default, UpsertAll copies supplied writable columns except the primary key, conflict columns and created_at. UpdateOnly narrows this set to a nonempty subset. If no eligible columns exist, the conflicting row is skipped. InsertAll always skips conflicts unless Strict is set. Restricting InsertAll with UniqueBy leaves other unique violations visible.
- Set `SkipTimestamps: true` on InsertAll or UpsertAll to suppress automatic created_at, created_on, updated_at and updated_on for one call. Database defaults and explicit assignments still apply. Supply values for required columns without defaults.
- Automatic updated_at and updated_on advance only when the copied values differ under the database's null-safe equality rules. Regenerate PostgreSQL models for `json`, `xml`, `point`, `polygon`, `path`, `box`, `circle`, `line`, `lseg` and their arrays. The generated store compares their PostgreSQL binary representations because equality can be unavailable or ignore changes such as moving a circle without changing its radius. Whitespace changes count for `json`. Native `jsonb` equality ignores them. For other types without equality, use UpdateSet with an explicit timestamp. Each executed conflict update increments a managed lock_version even if the values compare equal. UpsertAll has no implicit expected-version check. A generated single-row update returns ErrStale on a version mismatch.
- RETURNING uses the generated projection. Skipped rows are absent and result order is database-dependent. Correlate by key. PostgreSQL rejects a statement that updates the same target row twice. SQLite can apply successive updates to it. Deduplicate input if this distinction matters.
- Each nonempty call uses one SQL statement. For larger imports, choose page sizes within your driver's parameter limit and wrap the calls in a transaction for atomicity. Splitting the input can change duplicate-key behavior even inside a transaction. Use Arel directly for a constraint outside the generated catalog or a write outside the generated column policy.

### Conditional conflict updates

`UpdateSet` supplies the assignments for DO UPDATE. The example below adds incoming inventory to existing stock. New products receive the input quantity. A product already edited since the caller read it is skipped.

```go
p := inventory.Products
opts := record.UpsertOptions[inventory.Product]{
    UpdateSet: record.Row[inventory.Product]{
        p.InventoryCount.SetExpr(p.InventoryCount.AddExpr(p.InventoryCount.Excluded())),
    },
    UpdateWhere: []record.Predicate[inventory.Product]{p.LockVersion.Eq(expected)},
}
changed, err := inventory.Products.UpsertAll(ctx, tx, rows, opts)
```

- The column refers to the stored row. `Excluded()` refers to the proposed insert. An assignment can target a writable field absent from the input. Primary keys, direct conflict keys, created_at, generated fields and managed lock_version are protected.
- Use either UpdateSet or UpdateOnly. UpdateSet replaces automatic copies and automatic update timestamps. Include an explicit updated_at assignment if required. An executed update still increments a managed lock_version once. The insert side keeps its normal timestamp and version rules.
- UpdateWhere works with either option and with default copying. Its predicates are combined with AND. They apply to conflicting rows only. A false or NULL result skips the update entirely, with no version increment, returned row or stale error. IndexWhere separately identifies a partial index.
- Omit unused options. Explicitly empty UpdateSet and UpdateWhere slices are errors. To skip all conflicting rows, use InsertAll with the same unique target.

See the [PostgreSQL partial index and key-only inputs](../../examples/store/bulk_test.go) and [SQLite stock adjustments](../../examples/sqlite/bulk_test.go).

### Creation attributes from a scope

Pass a relation in `CreateFrom` to supply shared values to InsertAll or UpsertAll. The same option works with the statement builders. For example, a Stockroom product can supply the foreign key for all its subscribers.

```go
s := inventory.Subscribers
rows := []record.Row[inventory.Subscriber]{
    {s.Email.Set("a@example.org")},
    {s.Email.Set("b@example.org")},
}
added, err := inventory.Subscribers.InsertAll(ctx, tx, rows, record.InsertOptions[inventory.Subscriber]{
    CreateFrom: inventory.Products.Subscribers.For(product),
    Strict: true,
})
```

The store merges each input row, then direct column equalities from the scope, then explicit `CreateWith` assignments. Later values win, including a scope value that conflicts with an input value. A column supplied by the scope can be omitted from any input row. Duplicate assignments within an input row remain errors. The merged columns participate in upsert updates and UpdateOnly validation. Managed lock versions and generated columns stay protected.

- Each literal supplied by the scope uses one bind slot per column across the entire statement. SQL expressions in `CreateWith` still appear in each row. A warehouse supplying two key columns for 449 placements with two input fields each uses 900 slots.
- A column's `Eq(value)`, `IsNull()` and direct association keys supply values, including inside AND. OR, NOT, ranges, IN, column comparisons and computed expressions supply none. Ordering and pagination do not affect inserts.
- `scope.CreateWith(s.Email.Set(address))` adds an explicit creation value without changing reads. Another call overrides matching fields. Calling `scope.CreateWith()` clears the explicit assignments and keeps the scope's equalities.
- Use the destination table or a direct association. The builder rejects a mismatched schema or table, derived sources, functions, CTEs, through associations, ordinary joins and incomplete association keys. SQLite direct associations use the supplied owner values for the child's foreign key columns.

**Keep the owner scope under application control.** Given `scope := inventory.Products.Subscribers.For(tea)`, either `scope.Where(s.ProductID.Eq(coffee.ID))` or `scope.CreateWith(s.ProductID.Set(coffee.ID))` inserts subscribers for coffee. The first relation reads no rows when the IDs differ. Its last equality still supplies the insert value. For a single child, `scope.Create` rejects a second owner assignment. For a batch, pass the authorized association unchanged and allowlist any extra defaults.

**CreateFrom supplies values only.** It does not execute the relation, check authorization or add a WHERE clause to a conflict update. An upsert targeting a global ID can change the owner of an existing row. For tenant-local uniqueness use a database key that includes the tenant and select that key as the conflict target.

When a trusted import uses a global token, restricting updates to email still lets a former owner edit the transferred subscriber. Check the stored product on conflict. Here the caller has authorized the product, accepts new subscriptions and supplies distinct tokens.

```go
s := inventory.Subscribers
err := record.TransactionFunc(ctx, db, func(tx pgx.Tx) error {
    rows, err := inventory.Subscribers.UpsertAll(ctx, tx, batch, record.UpsertOptions[inventory.Subscriber]{
        CreateFrom: inventory.Products.Subscribers.For(product),
        UniqueIndex: "subscribers_token_key",
        UpdateOnly: record.Targets[inventory.Subscriber]{s.Email},
        UpdateWhere: []record.Predicate[inventory.Subscriber]{s.ProductID.Eq(product.ID)},
    })
    if err != nil {
        return err
    }
    if len(rows) != len(batch) {
        return record.ErrStale
    }
    return nil
})
```

A skipped conflict returns no row. The [caller](../../examples/store/import_test.go) chooses to reject a short result so even fresh inserts roll back. A missing token still inserts a new subscriber. Use a scoped update when prior existence is required.

See [Stockroom subscriber tests](../../examples/store/bulk_test.go) and the [SQLite warehouse import](../../examples/sqlite/aisles.go).

### Choosing bulk results

Use the generated BuildInsert or BuildUpsert method for a custom result. It applies the same input, conflict, timestamp and version rules as the convenience call and returns an Arel mutation. Building issues no SQL. Builders require a nonempty batch because an empty input has no statement. InsertAll and UpsertAll still accept empty slices as a no-op.

For example, Stockroom can request just the subscriber ID and a computed address from PostgreSQL.

```go
s := inventory.Subscribers
stmt, err := inventory.Subscribers.BuildInsert(rows, record.InsertOptions[inventory.Subscriber]{})
if err != nil {
    return err
}
type recipient struct {
    ID int64
    Address string
}
added, err := record.Scan[recipient](ctx, tx, stmt.Returning(s.ID, s.Email.Lower().As("address")))
```

PostgreSQL matches fields by name or db tag. SQLite scans destinations in projection order. For example, the SQLite inventory app can request a single product ID per inserted row.

```go
stmt, err := inventory.Products.BuildInsert(rows, record.InsertOptions[inventory.Product]{})
if err != nil {
    return err
}
ids, err := sqlite.Scan(ctx, tx, stmt.Returning(inventory.Products.ID), func(id *int64) []any {
    return []any{id}
})
```

For a count alone, execute the original statement once with `record.Exec(ctx, tx, stmt)` and read the PostgreSQL command tag's RowsAffected method, or use `sqlite.Exec(ctx, tx, stmt)` for the SQLite count. This omits RETURNING entirely. Calling `stmt.Returning()` with no arguments selects every column. Each execution performs a write, including when the caller later fails to decode its results. Use an explicit transaction and propagate scan errors when decoding must succeed for the write to commit.

The generated policy applies while building the mutation. Further Arel changes to rows or conflict handling are caller-owned. See the [Stockroom](../../examples/store/bulk_test.go) and [SQLite](../../examples/sqlite/bulk_test.go) tests.

### Named conflict targets

Regenerate after index changes. PostgreSQL constraints use `ON CONFLICT ON CONSTRAINT`. For standalone unique indexes, the generated inference clause preserves expressions, collation, nondefault operator classes and partial predicates. Sort order, null placement and INCLUDE columns are outside the conflict key. SQLite uses the catalog key columns and collations, with expressions and partial predicates read from the stored index definition. Prefer explicit SQLite index names because SQLite assigns automatic names to table constraints.

Both engines infer matching indexes from the supplied SQL when there is no constraint clause. The name selects a stored definition and the database can match more than one equivalent index. Keep the generated schema in sync with the deployed one. Use `grail db:generate --check` with the application's database options.

An expression such as `lower(title)` can match a differently capitalized title. The underlying title remains eligible for updates. Direct key columns stay protected. Use `UpdateOnly` to preserve the existing spelling. The [shared test](../../recordgen/testdata/index_test.go) exercises this behavior on both engines.

Generate from trusted schemas. Index expressions and predicates become SQL in generated code. `arel.Mutation.OnConflictSQL` accepts a trusted native clause and checks the dialect. Keep request values in assignments and predicates.

## Cursor batching

The PostgreSQL and SQLite relations support FindEach and FindInBatches. Use generated columns to specify the cursor order. This example processes Stockroom subscribers from one inclusive endpoint to the other, including ties on product ID.

```go
s := inventory.Subscribers
opts := record.BatchOptions[inventory.Subscriber]{
    Size: 500,
    Order: []record.Order[inventory.Subscriber]{s.ProductID.Asc(), s.Email.Desc()},
    Start: &inventory.Subscriber{ProductID: 5, Email: "z@example.org"},
    Finish: &inventory.Subscriber{ProductID: 9, Email: "a@example.org"},
}
err := s.FindInBatches(ctx, db, opts, func(page []inventory.Subscriber) error {
    return process(ctx, page)
})
```

The zero options value selects 1,000 rows per page in ascending primary key order. Start and Finish read only the ordered fields. Give a value for each field, including the tie breaker. Go zero values count as supplied values. Use a nil endpoint to leave that side open. After each full page, the next query advances strictly past the last cursor. Offset applies once, after the start and finish filters. Limit bounds the total number of rows. A final full page can require an extra empty read if the total limit has not been reached.

Each page is scanned and preloaded before the callback runs. FindEach passes a pointer into that page so inverse associations retain identity. Returning an error stops iteration. Use the supplied database transaction for writes that must roll back together. If consistent reads across pages matter, use an appropriate transaction isolation level. Keep cursor columns stable in the database during iteration. Concurrent changes can omit or repeat rows.

A cursor must contain a primary key or every column of a valid unconditional unique index. Use non-nullable base columns. Expressions, nullable columns, explicit NULL ordering, duplicate columns, functions, DISTINCT ON and joins that could multiply rows are rejected. Clear a scoped order explicitly with Reorder() before batching. Direct association scopes and preloads are supported. Through joins are excluded.

`None()` and `Limit(0)` still compile the batch scope for the selected database without reading rows. On a loaded page, Grail checks the last cursor before invoking the visitor, even on a short final page. This check catches a NULL at the boundary if the schema has changed since generation. It cannot detect rows excluded by a comparison with NULL. Keep the database's non-null constraints in place.

Each cursor bound binds each component once. Both engines use a row comparison such as `(region, code) > (?, ?)` when all columns have the same direction. This lets the database seek into a matching composite index. SQLite also gets an inclusive first-column bound because explicit collations can prevent a tuple seek. Mixed directions use the lexicographic comparisons from Rails’ `batch_condition`, reusing parameters across branches.

PostgreSQL uses native scalar comparisons. Array cursors and indexes with non-default operator classes or overridden collations do not establish a usable cursor. SQLite uses the matching unique index’s collations for both ordering and comparisons. Its adapter preserves the last row’s SQL storage classes separately from model values. SQLite date, timestamp and boolean fields are excluded because typed endpoints cannot uniquely describe their stored representations.

### Writing batches

Use InBatches to work with a relation per page. It selects just the cursor columns and closes the result before calling your function. A page keeps the original filters. Reading it runs another query and honors any preloads. You can also add filters and call UpdateAll or DeleteAll directly on a plain table.

```go
s := inventory.Subscribers
opts := record.BatchOptions[inventory.Subscriber]{Size: 500}
err := s.Where(s.ProductID.Eq(productID)).InBatches(ctx, tx, opts,
    func(page record.Relation[inventory.Subscriber]) error {
        _, err := page.DeleteAll(ctx, tx)
        return err
    })
```

SQLite uses the same options and a callback taking `sqlite.Relation[T]` from `github.com/mbriggs/grail/record/sqlite`. Supply the same transaction for the walk and the writes if the whole operation must be atomic. With PostgreSQL row locks, keep that transaction open through each write. The key query acquires the locks. The yielded relation carries no lock, order, offset or limit.

Before the first read, Grail checks that the original scope leaves enough parameters for the cursor, including the initial offset, range endpoints and any continuation allowed by the total limit. This applies to `FindEach`, `FindInBatches` and `InBatches`. An unbounded walk reserves room for a second page even if the table turns out to be empty. The check assumes 65,535 parameters on PostgreSQL and 32,766 on SQLite.

By default a page matches the exact selected cursor tuples. Each component uses one bind parameter. If the requested size plus the original scope would exceed the driver limit, Grail falls back to at most 1,000 rows per page, shrinking further to fit whole keys. Choose a smaller size if the visitor adds filters or assignments that need more parameters. Keep keys stable and avoid reusing them. A later statement can see a replacement row at the same key.

Set `UseRanges: true` for a dense scan where an interval is appropriate. A full page normally fetches only the last key. A short page or initial offset needs a bounded key query. A range includes matching rows inserted into gaps before the write, so the affected row count can exceed the page size or total limit. Grail requires explicit opt-in even on unfiltered tables and rejects ranges with row locks. In particular, a range could include rows skipped by SKIP LOCKED. FindEach and FindInBatches reject UseRanges.
