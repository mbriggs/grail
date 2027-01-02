# Find records

Find, sort, count and page through rows, and load what belongs to them without asking the database again and again.

The examples use the [finished blog](/guides/blog-subscribers). To try one, put it in the small test from [Save records](/guides/save-records#names).

## Build a query, then run it {#build}

```go
p := domain.Posts
published := p.Where(p.PublishedAt.IsNotNull())
posts, err := published.Order(p.PublishedAt.Desc(), p.ID.Desc()).Limit(10).All(ctx, db)
```

The examples below keep using `p` for `domain.Posts`. `Where`, `Order` and `Limit` only describe what you want. Nothing goes to the database until a method that takes `db`, such as `All`. So you can keep `published`, and use it again for something else.

Each method returns a new query and leaves the old one as it was. `published.Limit(10)` on a line of its own does nothing. `grail lint` points that out.

Go checks the names and types. If you rename a column or compare a date with a number, the blog doesn’t compile.

## Choose what comes back {#one}

| You want | Call | If there’s none |
| --- | --- | --- |
| The row with this ID | `domain.Posts.Find(ctx, db, id)` | `sql.ErrNoRows` |
| The first one in order | `query.First(ctx, db)` | `sql.ErrNoRows` |
| Any one | `query.Take(ctx, db)` | `sql.ErrNoRows` |
| The only one | `query.Sole(ctx, db)` | `sql.ErrNoRows`, or `record.ErrTooManyRows` if there are more |
| All of them | `query.All(ctx, db)` | An empty list and no error |
| How many | `query.Count(ctx, db)` | 0 |
| Whether there are any | `query.Exists(ctx, db)` | `false` |

`First`, `Take` and `Sole` return a pointer, so check the error before you use it. Without an order of its own, `First` goes by ID.

All of these look only at the rows the query allows. `query.Limit(1).Sole(ctx, db)` never notices a second row, and `Count` after `Limit(10)` never says more than 10. Ask first, then cut the list into pages.

## Filter {#where}

| Condition | Rows |
| --- | --- |
| `p.UserID.Eq(ada)`, `p.UserID.Ne(ada)` | Equal, or not |
| `p.CreatedAt.Gte(monday)`, also `Gt`, `Lt`, `Lte` | From Monday on |
| `p.ID.In(3, 5, 8)` | One of these |
| `p.PublishedAt.IsNull()`, `p.PublishedAt.IsNotNull()` | Without a value, or with one |
| `p.Title.ContainsFold("heron")` | The text is somewhere in it, in upper or lower case. `%` and `_` are ordinary characters |

Several conditions in one `Where`, or several calls to it, must all be true. For anything else, use `Or` and `Not`.

```go
visible := p.Where(p.PublishedAt.IsNotNull().Or(p.UserID.Eq(ada)))
```

On SQLite, `ContainsFold` ignores case only for the letters A to Z, so `É` and `é` differ. PostgreSQL knows other letters too.

Values never become part of the SQL text, so a search for `'; DROP TABLE posts` finds nothing and harms nothing.

A missing value is neither equal nor different. A post without an author isn’t in `p.UserID.Eq(ada)`, and it isn’t in `p.UserID.Ne(ada)` either. Add `.Or(p.UserID.IsNull())` if you want it. The same goes for `Not` and `NotIn`.

## Name what you use twice {#scopes}

The rule for who may read a post belongs in one place. Write a function that returns the query.

```go
func PublishedPosts() record.Collection[Post] {
	return Posts.Where(Posts.PublishedAt.IsNotNull())
}
```

Save it in `domain/posts.go`. Every page, feed and job can start from `domain.PublishedPosts()` and add its own order. If you know Rails, this is a scope. There are no default scopes that apply without you seeing them.

## Sort, and stay sorted {#order}

`Order` takes the most important column first. End with the ID. If two posts share a date, the database may otherwise return them in a different order each time, and a post can show up on two pages or none.

Where do posts without a date go? With `Desc()`, PostgreSQL puts them first and SQLite last. Say it if they can be in the list: `p.PublishedAt.Desc().NullsLast()`.

A second `Order` adds to the first. `Reorder` replaces it.

## Search and turn pages {#pages}

A scaffold shows 50 records at a time. `ReadPage` reads them, and one more to see whether there’s a next page.

```go
posts, err := domain.PublishedPosts().Order(p.ID.Desc()).ReadPage(ctx, db, number, 50)
```

In a controller, `number` is `c.PageNumber()`, which reads `page` from the address. The posts are in `posts.Rows`. Return `posts` from the action and write `{{ PageLinks(data) }}` under the list. The links keep the rest of the address, such as a search.

To say how many pages there are, count first. This also finds posts by a word in the title, which a controller reads with `c.Query.Get("q")`.

```go
found := domain.PublishedPosts()
if search != "" {
	found = found.Where(p.Title.ContainsFold(search))
}
matching, err := found.Count(ctx, db)
if err != nil {
	return nil, err
}
page := record.PageOf(number, 20, matching)
posts, err := found.Order(p.ID.Desc()).Limit(20).Offset(int(page.Offset)).All(ctx, db)
```

`PageOf` takes care of a page that’s missing, zero or too high. Show `page.Number` and `page.Pages`, and pass `page` to `PageLinks`.

Two limits to know. A search inside the text reads every title, which is fine for thousands of posts and slow for millions. And a high page number is slower than a low one, because the database reads the rows it skips. If strangers can open a very long list, don’t offer pages beyond a few hundred.

## Load what belongs to them {#preload}

A list that shows each post’s author could ask for one author per post. With 20 posts that’s 21 queries, and `grail lint` warns about a query in a loop. Load them together instead.

```go
posts, err := domain.PublishedPosts().Order(p.ID.Desc()).Limit(20).Preload(p.User).All(ctx, db)
```

That’s two queries for the page instead of 21. Each post now has its author in `post.User`. It’s `nil` for a post without one.

Put `Preload` last, after the filters and the limit. It works the other way too: `Preload(p.Comments)` fills `post.Comments`. Reading either one never asks the database. If you forget `Preload`, they’re empty, so test a page with data in it. [Relations](/guides/relations#scope) shows how to filter and sort what you load.

## Filter by another table {#other-tables}

Which posts have comments by Cy? Ask for the posts whose ID is among those comments.

```go
c := domain.Comments
byCy := c.PostID.SelectFrom(c.Where(c.Author.Eq("Cy")))
posts, err := p.Where(p.ID.InQuery(byCy)).All(ctx, db)
```

It’s one query, and each post comes back once even if Cy commented twice. A `Join` would return it twice.

Be careful with the opposite, `InQuery(…).Not()`. If the inner query contains a single missing value, you get no rows at all. Leave those out with `IsNotNull()`. Here `PostID` is required, so it can’t happen.

## Count several things at once {#counts}

Tabs often show how many rows are behind each. `record.Counts` gets all the numbers in one query. Call it before you add a limit.

```go
counts, err := record.Counts(ctx, db, p.Where(p.UserID.Eq(ada)), map[string]arel.Predicate[*domain.Post]{
	"drafts":    p.PublishedAt.IsNull(),
	"published": p.PublishedAt.IsNotNull(),
})
```

If you need one column and not the whole rows, `record.Pluck` returns a plain list.

```go
titles, err := record.Pluck(ctx, db, p.Title.SelectFrom(p.Order(p.Title.Asc())))
```

For a column that may be empty, use `record.PluckNull`. `Pluck` stops with an error at the first missing value.

## Walk through very many {#batches}

`All` keeps every row in memory. `FindEach` fetches some at a time. This writes all subscribers to a file.

```go
err = domain.Subscribers.FindEach(ctx, db, record.BatchOptions[domain.Subscriber]{Size: 500}, func(s *domain.Subscriber) error {
	_, err := fmt.Fprintln(file, s.Email)
	return err
})
```

It goes by ID, so the query can’t have an order of its own. It stops at the first error and doesn’t remember how far it got. Starting again starts at the beginning. Don’t send emails from it, or some people get two. Queue a job for each person, as [the blog does](/guides/blog-subscribers).

To change many rows without locking them all at once, use `InBatches`. You get a query for each batch.

```go
options := record.BatchOptions[domain.Post]{Size: 500}
err = p.Where(p.PublishedAt.IsNull()).InBatches(ctx, db, options, func(batch record.Collection[domain.Post]) error {
	_, err := batch.UpdateAll(ctx, db, p.UserID.Set(ada))
	return err
})
```

## Write SQL when that’s clearer {#sql}

Totals, groups, rankings and lists with columns from several tables are easier to read in SQL. If the filters change with each visitor, [build the report in Go](/guides/reports). Put the query in `domain/queries.sql`, with a few lines for Grail above it.

```sql
-- name: TopCommenters :many
-- params: least int64
-- result: author string, comments int64, posts int64
SELECT author, count(*) AS comments, count(DISTINCT post_id) AS posts
FROM comments
GROUP BY author
HAVING count(*) >= :least
ORDER BY comments DESC, author
LIMIT 10;
```

`params` names the values, in order. In the query, SQLite takes them by name, as here. On PostgreSQL, write `$1` and `$2`. `result` gives each column its type in Go. Use a pointer, such as `*string`, for a column that may be empty. Then run `grail db:generate`, and call the query like any function.

```go
top, err := domain.TopCommenters(ctx, db, 2)
```

Each row is a `TopCommentersRow` with the fields `Author`, `Comments` and `Posts`. `:many` gives you a list. With `:one` you get one row, or `sql.ErrNoRows`. `:exec` is for a statement without an answer.

A group leaves out what has no rows. To list every post with its number of comments, start from the posts and use a `LEFT JOIN`. Then count a column of the comments, such as `count(c.id)`. `count(*)` would say 1 for a post without any.

When the tables change so that a query no longer fits, `db:generate` tells you.

A view gets a type and finders like a table. If only your SQL reads it, list it in `grail.json`, as in `"sql_only": ["comment_totals"]`, and no Go code is written for it.

To see what a query you built sends, print it.

```go
text, args, err := published.SQL()
```

If a page is slow, ask the database how it finds the rows. Put `EXPLAIN QUERY PLAN` before that text in `sqlite3`, or `EXPLAIN ANALYZE` in `psql`. A `SCAN` or `Seq Scan` of a large table reads all of it. An [index](/guides/database#constraints) on the columns you filter and sort by often helps. Ask again afterwards, to see whether it does. Searching inside a text needs a different kind of index.

## Where to go next {#next}

Next, [add up and group](/guides/reports) what you found, or [build a form](/guides/forms) for what you save. The [record package](https://pkg.go.dev/github.com/mbriggs/grail/record) lists every method.
