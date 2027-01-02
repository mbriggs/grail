# Read and write records

A [generated shop](../README.md#scaffold-a-web-app) already has a domain package.
Both databases use `record.DB` for queries and `record.Tx` inside a transaction.
At startup, use [pg.Wrap](pg/) with a PostgreSQL pool or [sqlite.Open](sqlite/)
with an existing SQLite file. Register the SQLite driver in the application.
Close the original PostgreSQL pool or the returned SQLite pool at shutdown.
To borrow an existing native connection or transaction, use `pg.Wrap` or
`sqlite.Wrap`. A generated model checks its dialect before execution.

```go
func publish(ctx context.Context, db record.DB, id int64) (Post, error) {
    return record.Transaction(ctx, db, func(tx record.Tx) (Post, error) {
        return Posts.Update(ctx, tx, id, Posts.Published.Set(true))
    })
}
```

If the work returns only an error, call `db.Transaction` with a
`func(tx record.Tx) error`.

The transaction callback runs on a savepoint when the caller already has a
managed transaction. Use `pg.Unwrap(tx)` or `sqlite.Unwrap(tx)` only for
driver-specific operations inside the callback. Let Grail commit or roll back.
Callbacks on a borrowed native transaction return `record.ErrUnmanagedTransaction`
because Grail cannot observe its final outcome.

The walkthrough below
creates a separate PostgreSQL project. See [generation](../recordgen/README.md)
for choosing domain packages and [migrations](../migrate/README.md) for rollback.

## Try the persistence layer

Use Go 1.27.5 or newer, a PostgreSQL server, and matching PostgreSQL client tools on PATH. Run the first command from this checkout. Choose a new development database.

```sh
GRAIL_ROOT="$PWD"
go install ./cmd/grail
mkdir store && cd store
go mod init example.com/store
go mod edit -replace="github.com/mbriggs/grail=$GRAIL_ROOT" -require=github.com/mbriggs/grail@v0.0.0
export DATABASE_URL=postgres:///store_development

grail generate model Person email:string:uniq
grail generate model Post person:references title:string body:text
grail db:prepare
grail generate migration AddPublishedToPosts published:boolean
grail db:migrate
grail db:migrate:status
go mod tidy
go test ./...
grail db:rollback
grail db:forward
```

The model generator writes a migration. After migrating, inspect `db/schema.sql` and `domain/records.gen.go`. The latter contains Person and Post. Write application behavior in separate Go files. Nullable columns in this example produce pointers. The generated file imports `github.com/mbriggs/grail/record` and `github.com/mbriggs/grail/arel`. The replace directive points Go at this checkout until Grail is published. Run `go mod tidy` after the first generation.

## Typed queries

The store example generates a collection called Posts and a row type called Post. These examples live in the domain package. From another package, qualify the generated names with `domain.`. Pass a `record.DB` when executing a query.

```go
published := Posts.Where(Posts.Published.Eq(true))
recent := published.Order(Posts.CreatedAt.Desc(), Posts.ID.Desc()).Limit(10)
posts, err := recent.All(ctx, db) // []Post
```

Where combines predicates with AND. The compiler checks the row type and value type of each comparison. Use Eq, Ne, IsNull or IsNotNull on a column. Ordered columns also support Lt, Lte, Gt and Gte. A column whose name collides with a relation method gets a Column suffix, e.g. `Posts.OrderColumn`.

Queries can branch and run repeatedly. First defaults to ascending primary key order on generated relations with key metadata. Take omits that implicit order. Sole returns ErrTooManyRows if the current page has a second row. So with `Limit(1)`, Sole can't notice a duplicate. See [Choose what comes back](../examples/guides/web/content/find-records.md#one).

Last and Count respect the current page. Use `recent.Nth(ctx, db, 2)` to read the third row, or FirstN and LastN for several rows. Use `sql, args, err := recent.SQL()` to inspect a query without executing it. Treat the generated relation variables and any mutable argument values as read-only.

For a composite primary key, pass each key column to Find, Update and Destroy in primary key order. Use the table’s Key method to group each row’s values for FindMany. An unordered relation returns the rows in the order you requested.

### Reading in batches

Regenerate records with `grail db:generate` to include cursor metadata. Use FindEach for one record at a time or FindInBatches when a downstream operation can process a page. The [Stockroom restock handler](../examples/store/inventory/restock.go) sends one COPY per page in a single transaction.

```go
opts := record.BatchOptions[Post]{Size: 250}
err := Posts.Where(Posts.Published.Eq(true)).FindEach(ctx, db, opts, func(post *Post) error {
    return indexPost(ctx, post)
})
```

Use InBatches for a filtered relation per page on PostgreSQL or SQLite. It selects exact keys by default and supports explicit range scans for bulk updates and deletes. The default order is ascending primary key. For composite cursors, inclusive bounds and database-specific rules see [cursor batching](https://github.com/mbriggs/grail/blob/1e16ea5d/docs/archive/AREL.md#cursor-batching).

## Associations and eager loading

Set `"associations": true` on the records package in `grail.json`, then run `grail db:generate` after adding a foreign key. Call `Preload` on the collection to load related rows. For the store above, `posts.person_id REFERENCES people(id)` generates `Posts.Person` and `People.Posts`. Load a page of people and their published posts in two queries.

```go
published := People.Posts.
    Where(Posts.Published.Eq(true)).
    Order(Posts.CreatedAt.Desc(), Posts.ID.Desc())

people, err := People.Order(People.ID.Asc()).Limit(25).
    Preload(published).All(ctx, db)
if err != nil {
    return err
}
for _, person := range people {
    fmt.Println(person.ID, len(person.Posts))
}
```

The limit applies to people. The filter and order apply to each person's posts. People without matching posts get an empty slice. Reading a field never runs a query.

A forgotten preload leaves a list nil. It leaves a single record nil too, and there nil
can also mean that there is none. A post here always has a person, so a nil
`post.Person` means that nothing loaded it. With an optional key, compare both:

```go
if post.ReviewerID != nil && post.Reviewer == nil {
    return errors.New("load Posts.Reviewer first")
}
```

```go
// Query one association as a normal relation.
latest, err := People.Posts.For(person).Order(Posts.ID.Desc()).First(ctx, db)

// Attach authors to records already in memory.
err = record.Preload(ctx, db, posts, Posts.Person)

// Load both directions explicitly, one query per level for this page.
people, err := People.Limit(25).Preload(People.Posts.Preload(Posts.Person)).All(ctx, db)
```

For a direct collection, Grail also fills each child's singular back-reference. With the page above, `people[i].Posts[j].Person == &people[i]` for a unique owner. First, Take, Last, Nth and Sole return pointers to preserve that identity. Check the error before dereferencing a result.

```go
person, err := People.Where(People.ID.Eq(id)).Preload(People.Posts).First(ctx, db)
if err != nil {
    return err
}
for i := range person.Posts {
    fmt.Println(person.Posts[i].Person == person) // true
}
```

Use `People.Posts.For(person)` for a direct query that retains the supplied pointer. An explicit unfiltered preload of the same singular inverse reuses the parent. A filtered inverse runs its own query. Loading a post's author leaves the author's Posts slice unloaded until requested.

Use Preload with All, First. Count, Query, SQL, Pick and Pluck only use the base query. Pass a transaction to use the same transaction for every load. Use repeatable read when the whole graph needs a single snapshot. See [association behavior](https://github.com/mbriggs/grail/blob/1e16ea5d/docs/archive/AREL.md#association-behavior) for naming, batch sizes and Rails references.

### Write through a parent

When the child has a primary key and a writable foreign key, use the
direct association to supply the owner. Stockroom can create a subscriber this way.

```go
subscribers := inventory.Products.Subscribers.For(&product)
draft := inventory.Subscribers.New()
draft.Email = email
subscriber, err := subscribers.Save(ctx, db, draft)
```

The owner overrides any draft foreign key. For explicit assignments,
use `subscribers.Create(ctx, db, field)` or
`subscribers.Update(ctx, db, subscriber, field)`. Supplying the owner
column in either assignment list fails. A persisted Save checks the
original key, owner and any managed version together, even on a refresh.
Authorize the operation separately. See [TestOwnedMessage](pg/owner_test.go) for the same owner checks on PostgreSQL and SQLite.

For each changed row in a nested form, `Sync` creates a child when the
original is nil, updates a loaded child or removes it when requested.
An update or removal that no longer matches the owner, key and version
returns `ErrStale`. Always check the parent and child validation errors
first. Load and save the complete collection in one transaction.

```go
if row.Changed {
    _, err := subscribers.Sync(ctx, tx, row.Existing(), row.Remove,
        inventory.Subscribers.Email.Set(row.Input.Email))
    if err != nil {
        return err
    }
}
```

Only the immediate For result exposes these single-record writes.
Where, Order and other query methods return ordinary relations. Pass
`subscribers.Relation` when a helper expects a concrete relation.

### Collections through another table

With `memberships.person_id` and `memberships.team_id` referencing people and teams, add `"through": [{"owner":"people","via":"Memberships","source":"Team"}]` to the corresponding record package in grail.json. Run `grail db:generate` to add the read-only collection `TeamsThroughMemberships` to People and Person. Each direction needs its own entry. Assuming a boolean active column on memberships, load each person's active teams once in descending ID order.

```go
active := People.TeamsThroughMemberships.
    WhereThrough(Memberships.Active.Eq(true)).
    Distinct().Order(Teams.ID.Desc())

people, err := People.Order(People.ID.Asc()).Limit(25).
    Preload(active).All(ctx, db)
```

Read `person.TeamsThroughMemberships` on each result. Use `active.For(person)` for a single person's query or `People.Join(active.Join("active_teams")).Distinct()` to select only people with an active team. See [through associations](https://github.com/mbriggs/grail/blob/1e16ea5d/docs/archive/AREL.md#through-associations) for link writes, scope rules and the Rails comparison.

### Number the pages of a list

`ReadPage` reads one page and knows whether another follows, without counting. Generated lists
use it.

```go
page, err := People.Order(People.ID.Desc()).ReadPage(ctx, db, number, 25)
```

`page.Rows` has the people, and `page.Previous()` and `page.Next()` the numbers for the links, or 0.
A later page takes longer, because the database reads the rows it skips. If somebody is added or
removed between two requests, the others move, so a reader can meet one twice or miss one.

To show how many pages there are, count the matching rows first. `PageOf` then finds the page, and
shows the last one if a link asks for a page beyond it.

```go
matching, err := People.Count(ctx, db)
if err != nil {
    return nil, err
}
page := record.PageOf(number, 25, matching)
people, err := People.Order(People.ID.Asc()).Limit(25).Offset(int(page.Offset)).All(ctx, db)
```

`page.Number` and `page.Pages` are for the links. In checked SQL, pass
`page.Offset` as a parameter. If a query returns IDs in an order of its own,
[InOrderOf](https://github.com/mbriggs/grail/blob/1e16ea5d/docs/archive/AREL.md#ordering-by-a-list-of-values) loads the records in it.

### Count several conditions at once

Tabs, filters and dashboards often need several numbers from the same rows. `Counts`
takes named conditions, which the program can build while it runs, and sends one query.

```go
counts, err := record.Counts(ctx, db, Posts.Where(Posts.PersonID.Eq(author.ID)),
    map[string]arel.Predicate[*Post]{
        "all":       arel.True[*Post](),
        "published": Posts.Published.Eq(true),
        "discussed": arel.Exists[*Post](Comments.Where(
            arel.ColumnOf(Comments.PostID).Expr().EqExpr(arel.Ref[*Comment]("posts", Posts.ID)))),
    })
```

Every name is in the result, also at zero. The counts cover the whole scope, so count
before you add a page. A limit, offset, group, `Distinct` or row lock is an error. A join
counts joined rows, as `Count` does.

Use `Matches` when you also need to know which rows. It reads each key once, with a yes
or no for every condition.

```go
people, err := record.Matches(ctx, db, People, People.ID, conditions)
if err != nil {
    return err
}
both, err := people.Count("active", "invited") // rows that meet both
ids, err := people.All("active")               // in query order
yes, err := people.Has(person.ID, "invited")
```

Here a limit and offset are allowed, and the answers cover only the rows they choose.
A group, `Distinct` or row lock is an error. Test a child table with `arel.Exists`. A
join would repeat the key.

Without names, these three cover every row that was read. A name that isn't in the
conditions is an error, even when no row matched. So is a key that is NULL or comes
back twice. `Matches` keeps every key in memory, so use `Counts` when the numbers are enough.

SQL's rules for NULL still hold. A person without an age meets neither `Age.Lt(18)` nor
`Age.Lt(18).Not()`. A condition on an aggregate, such as `arel.Count`, belongs in a
subquery that reads its own table. The numbers from one call agree with each other. Another query can see newer data.

## Composing queries

Run `grail db:generate` to get specialized numeric, text, array, JSONB, range and text search columns. Generated tsvector fields use pgtype.TSVector from pgx v5.13.0. The following examples use the store tables above. Import `github.com/mbriggs/grail/arel` for joins and `github.com/mbriggs/grail/record` for reusable model scopes.

```go
authors := People.Where(People.Email.ILike("%@example.org"))
visible := Posts.Published.Eq(true).Or(Posts.PersonID.Eq(viewerID))

recent := Posts.
    Where(visible, Posts.PersonID.InQuery(People.ID.SelectFrom(authors))).
    Order(Posts.CreatedAt.Desc()).
    Limit(10)

posts, err := recent.All(ctx, db)
```

The projection carries the type of People.ID through the subquery. Go checks that it matches Posts.PersonID. Changing the selected column to People.Email produces a compile error.

- Group predicates with `And`, `Or` and `Not`. A separate `Where` adds another AND condition. SQL NULL semantics apply, including under negation.
- Use `Posts.ID.In(1, 2)` or `Posts.ID.NotIn(ids...)`. Empty IN is false and empty NOT IN is true. Ordered columns support inclusive `Between`.
- Use `arel.ColumnOf(Posts.UpdatedAt).Expr().GtExpr(arel.ColumnOf(Posts.CreatedAt))` for a comparison between fields of the same record. Use `Gt` to compare a field to a Go value.
- Use `Posts.Title.ContainsFold(text)` for a search box. It ignores case and treats `%` and `_` as ordinary characters. SQLite folds only ASCII letters. `Like` takes a pattern, as do `ILike` on PostgreSQL and `Glob` on SQLite. An array column's `Contains(value)` tests one element using `value = ANY(column)`.
- On PostgreSQL, `Posts.Title.Search("english", text)` finds words instead of letters, and takes what a person typed. Give it an index on `to_tsvector('english', title)`, or it reads every row. `Matches` and `MatchesFold` take a regular expression. Don't pass them what a visitor typed, since a wrong pattern is an error and a clever one is slow.

### Joins and scopes

Return a typed predicate for a reusable filter. Pass arguments directly,
as in `Posts.Where(Published(), ByAuthor(id))`. A helper that also orders
or limits results can take a relation and return the modified relation.

```go
func Published() record.Predicate[Post] {
    return Posts.Published.Eq(true)
}

func ByAuthor(id int64) record.Predicate[Post] {
    return Posts.PersonID.Eq(id)
}
```

```go
authors := People.Where(People.Email.IsNotNull()).As("authors")
posts, err := Posts.Where(Published()).
    Join(arel.On(Posts.PersonID, authors, People.ID)).
    All(ctx, db)
```

On builds an inner equality join by default. Append `.Left()` to keep unmatched rows on the left. Filters and pagination on the right stay inside that query. All scans the left record and may return duplicates. Give repeated sources distinct aliases with As. Use Project and record.Scan for mixed results and nullable outer joins.

### Reports and writes

```go
type AuthorTotal struct {
    PersonID int64 `db:"person_id"`
    Total    int64
}
total := arel.ColumnOf(Posts.ID).Count()
person := arel.ColumnOf(Posts.PersonID)
report := arel.Query(Posts.Where(Posts.Published.Eq(true))).
    Project(person, total.As("total")).
    GroupBy(person).
    Having(total.Gt(1)).
    Order(total.Desc(), Posts.PersonID.Asc())
totals, err := record.Scan(ctx, db, report, func(row *AuthorTotal) []any {
    return []any{&row.PersonID, &row.Total}
})
```

Use `record.Pluck(ctx, db, Posts.ID.SelectFrom(recent))` for a slice of IDs. [Pick and Pluck](https://github.com/mbriggs/grail/blob/1e16ea5d/docs/archive/AREL.md#picking-and-plucking-values) also accept typed multi-column projections on both databases. Use `record.PluckNull` for nullable results, including empty aggregates. Use [generated SQL](../examples/guides/web/content/find-records.md#sql) for CTEs and window functions.

## PostgreSQL functions as scopes

Run `grail g migration PublishScope`, edit its SQL, then run `grail db:migrate`.

```sql
CREATE FUNCTION public.published_posts(author_id bigint)
RETURNS SETOF public.posts
LANGUAGE sql STABLE AS $$
    SELECT * FROM public.posts WHERE person_id = $1 AND published
$$;

CREATE VIEW public.post_titles AS SELECT id, title FROM public.posts;

---- create above / drop below ----

DROP VIEW public.post_titles;
DROP FUNCTION public.published_posts(bigint);
```

The generated function returns a relation on posts. A view has its own row type and columns.

```go
posts, err := PublishedPosts(author.ID).
    Where(Posts.Title.IsNotNull()).
    Order(Posts.CreatedAt.Desc()).
    Limit(10).
    All(ctx, db)

titles, err := PostTitles.Order(PostTitles.ID.Asc()).All(ctx, db)
```

The catalog reader attaches functions in the inspected namespace returning SETOF a discovered table or view to that row type. Arguments are positional and always supplied, including those with defaults. Overloads get a By suffix with their PostgreSQL input types. Grail casts bound arguments to the declared types. Qualify objects inside function bodies or set the function search path explicitly. Each execution can invoke the function again, so use side-effect-free functions for scopes.

Grail skips table-specific write generation for views and materialized views. Generated relations still expose bulk methods. Enforce read-only access in the database. PostgreSQL may report view fields as nullable even when base columns are required. Scalar functions, anonymous RETURNS TABLE outputs, variadic and OUT parameters, extension functions and CALL procedures have no generated bindings yet.

## New records

```go
user := chat.Users.New() // Role "member", Status "active"
user.Name = "Bea"
```

`New()` builds an independent draft without a database call. Regenerate after
changing defaults. The generator recognizes simple text, signed integer,
boolean, date and timestamp literals, plus PostgreSQL enums and finite
`numeric` literals. Decimal defaults retain precision through `pgtype.Numeric`.
Sequences, clocks, computed defaults and unsupported types
keep their Go zero values until the database supplies a value. Nullable
literal defaults get a fresh pointer on every call. A plain struct literal
uses Go zero values for omitted fields.

For a keyed table, start with `New` or load a full record. Keep the row
returned by `Save` for the next edit. [Save records](../examples/guides/web/content/save-records.md#conflicts)
shows what happens when two people edit the same row.

```go
draft := inventory.Products.New()
draft.Name = "Tea"
product, err := inventory.Products.Save(ctx, db, draft)
if err != nil {
    return err
}
product.InventoryCount = 10
product, err = inventory.Products.Save(ctx, db, product)
```

`Products.IsNew(draft)` stays true after the insert. Saving it again
requests another insert. `Products.IsPersisted(product)` recognizes a row
from a full read or write. Neither method checks the database. Both
return false for a struct literal, which `Save` rejects.

For a loaded row, `Products.Changes(product).Changed(Products.Name)`
compares the name with its value when loaded. `Save` writes changed
fields using the original key and any managed lock version. Use typed
`Create` assignments for precise insert intent, including an explicit
zero over a computed default.

## Writes

Use the table handle to specify exactly which columns to write.

```go
post, err := Posts.Create(ctx, tx,
    Posts.PersonID.Set(author.ID),
    Posts.Title.Set("An example"),
    Posts.Published.Set(false),
)
if err != nil {
    return err
}
post, err = Posts.Update(ctx, tx, post.ID, Posts.Published.Set(true))
if err != nil {
    return err
}
```

Create, Update and Destroy return the row from PostgreSQL's RETURNING clause. Find, Update and Destroy accept the declared primary key in key order and return `sql.ErrNoRows` when missing. Keyless tables support Create, queries and bulk writes. Supply an explicit unique target to upsert into a keyless table. Omitted fields take database defaults on insert or stay unchanged on update. Set sends the exact value, including false or zero. Null requests SQL NULL. PostgreSQL enforces nullability and constraints. Grail rejects duplicate assignments, generated columns, always-generated identities and updates to primary keys.

Use `Posts.Title.SetPtr(title)` with a `*string` to write its value or SQL NULL. Omit the assignment to preserve the database default or the current value.

When a record must belong to a parent, delete it with `DestroyWhere`. The check and the delete are one statement, so a record that moved to another parent stays.

```go
row, err := Reviews.DestroyWhere(ctx, tx, Reviews.Where(Reviews.ProductID.Eq(product.ID)), id)
```

The scope needs a `Where` filter and takes nothing else. A record outside it looks like a missing one: `sql.ErrNoRows`, or `record.ErrStale` on a table with `lock_version`. `DeleteAll` takes any number of rows and reports a count instead.

See the [Active Record comparison](https://github.com/mbriggs/grail/blob/1e16ea5d/docs/archive/ACTIVE_RECORD.md) for the persistence contract and remaining gaps. An empty update reads the row without modifying it. Use [Products.Touch and Products.TouchWhere](https://github.com/mbriggs/grail/blob/1e16ea5d/docs/archive/AREL.md#touching-timestamps) to refresh one row or a filtered set. On a keyed table with a regular non-null integer or bigint `lock_version` outside the primary key, pass the expected version after the key to Update, Destroy, DestroyWhere and Touch. Check `report.IsOnly(err, record.ErrStale)` before handling other failures. `errors.Is` would also match a stale write whose rollback failed. [Stockroom](../examples/store/inventory/product.go) exercises this convention.

Grail fills creation and update timestamps named created_at, created_on, updated_at and updated_on on insert when no default or explicit assignment exists. Ordinary updates refresh updated_at and updated_on unless supplied explicitly. [Atomic counters](https://github.com/mbriggs/grail/blob/1e16ea5d/docs/archive/AREL.md#atomic-counters) advance the lock version and only touch requested timestamps. These functions run on the caller's connection or transaction. They do not run model callbacks, infer changes from a mutated struct or automatically open a transaction around multiple calls.

When rollback succeeds, match domain errors with `errors.Is` or `errors.As`.
When rollback fails, `errors.AsType[*record.RollbackError](err)` exposes both `OpErr` and `RollbackErr`. The error
unwraps only to `RollbackErr` so a handler propagates a failed cleanup.

Use [transaction callbacks](https://github.com/mbriggs/grail/blob/1e16ea5d/docs/archive/ACTIVE_RECORD.md#transaction-callbacks) for in-process work that depends on the final commit or rollback. A nested savepoint passes its callbacks to its parent on success. The caller retains control of the database handle.

Use [FindOrCreate and CreateOrFind](https://github.com/mbriggs/grail/blob/1e16ea5d/docs/archive/AREL.md#find-or-create) for a record identified by a unique database key. Stockroom uses the product and email together to return an existing subscription without replacing its token.

### Bulk inserts and upserts

Writable tables expose `InsertAll` and `UpsertAll`. Each call issues one statement and returns the full rows the database inserted or updated. For [custom RETURNING projections or a count alone](https://github.com/mbriggs/grail/blob/1e16ea5d/docs/archive/AREL.md#choosing-bulk-results), use the generated BuildInsert and BuildUpsert methods. The [SQLite aisle import](../examples/sqlite/aisles.go) uses Placements.BuildUpsert to write batches in one transaction without fetching rows.

```go
s := inventory.Subscribers
rows := []record.Row[inventory.Subscriber]{
    {s.ProductID.Set(product.ID), s.Email.Set("a@example.org")},
    {s.Email.Set("b@example.org"), s.ProductID.Set(product.ID)},
}
added, err := inventory.Subscribers.InsertAll(ctx, tx, rows, record.InsertOptions[inventory.Subscriber]{
    UniqueBy: record.Targets[inventory.Subscriber]{s.ProductID, s.Email},
})
```

For `Lookup.Match` and `CreateFrom`, pass the generated relation, collection or Arel select
directly. The options accept an `arel.Scope`.

Here existing subscriptions keep their tokens and only new subscriptions appear in added. To supply the product ID once for the batch, use [CreateFrom with the product’s subscriber association](https://github.com/mbriggs/grail/blob/1e16ea5d/docs/archive/AREL.md#creation-attributes-from-a-scope). To select the same key by its catalog name, replace the UniqueBy field with `UniqueIndex: "subscribers_product_id_email_key"`. Named indexes also carry expressions, collations and partial predicates from the generated schema. By default InsertAll skips conflicts on any unique key. Set Strict to true with no conflict target to surface every constraint violation. Use [UpdateSet and UpdateWhere](https://github.com/mbriggs/grail/blob/1e16ea5d/docs/archive/AREL.md#conditional-conflict-updates) for computed assignments and conditional updates. See the [bulk write rules](https://github.com/mbriggs/grail/blob/1e16ea5d/docs/archive/AREL.md#generated-bulk-writes) for upsert column selection, timestamps, versioning and native database behavior.
