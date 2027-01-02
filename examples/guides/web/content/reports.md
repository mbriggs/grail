# Totals and reports

Add up, group and compare rows, and show columns from several tables side by side.

[Find records](/guides/find-records) gets you whole rows. This guide is for questions about many rows at once. The examples use the [finished blog](/guides/blog-subscribers), where posts also count their views.

```bash
grail generate migration AddViewsToPosts views:bigint
```

In the new file, change `"views" INTEGER` to `"views" INTEGER NOT NULL DEFAULT 0`, so the posts you already have get a number too. Then run `grail db:migrate`. As before, `p` is `domain.Posts`.

## Choose between SQL and Go {#choose}

If a report always asks the same question, [write it in SQL](/guides/find-records#sql). It’s easier to read, you can try it in `sqlite3` or `psql`, and Grail still gives it types.

Build it in Go when the question changes. The visitor picks a month or an author, and each choice adds a filter. In Go, that’s one more `Where` on a query you already have.

Rankings, running totals and other things with `OVER` are possible in both, but write them in SQL.

In Go, import `github.com/mbriggs/grail/arel`. To filter and sort, you use a column as it is, such as `p.Views`. To calculate with it, group by it or show it on its own, wrap it: `arel.NumberOf(p.Views)` for a number you add up, and `arel.ColumnOf(p.Title)` for anything else.

## Get one number {#one}

```go
published := p.Where(p.PublishedAt.IsNotNull())
total, err := record.Pick(ctx, db, arel.Sum(published, arel.NumberOf(p.Views)))
```

`arel.Average`, `arel.Minimum` and `arel.Maximum` work the same way, but return a pointer. It’s `nil` if there are no rows, because nothing has no average. A sum is then 0.

To add up only the latest ten posts, `Limit(10)` isn’t enough, because it would limit the answer and not the posts. Make the ten a source of their own.

```go
latest := arel.Derived(published.Order(p.ID.Desc()).Limit(10), "latest")
recent, err := record.Pick(ctx, db, arel.Sum(latest, arel.NumberOf(p.Views)))
```

## Add up each group {#groups}

How many posts and views does each author have? Say what a line of the report looks like, and which values fill it. Save this as `domain/author_totals.go`.

```go
package domain

import (
	"context"

	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/record"
)

// AuthorTotal is one line of the report.
type AuthorTotal struct {
	UserID *int64
	Posts  int64
	Views  int64
}

func AuthorTotals(ctx context.Context, db record.DB, posts record.Collection[Post]) ([]AuthorTotal, error) {
	p := Posts
	author := arel.ColumnOf(p.UserID)
	count, views := arel.Count[*Post](), arel.NumberOf(p.Views).Sum()
	report := arel.Query(posts).
		Project(author, count.As("posts"), views.As("views")).
		GroupBy(author).
		Order(views.Desc(), p.UserID.Asc())
	return record.Scan(ctx, db, report, func(t *AuthorTotal) []any {
		return []any{&t.UserID, &t.Posts, &t.Views}
	})
}
```

The function takes a query, so the page that calls it decides which posts count. `domain.AuthorTotals(ctx, db, domain.PublishedPosts())`, with the [query you named before](/guides/find-records#scopes), is one report. The same with a `Where` for this year is another.

Keep the order of `Project` and of the list in `Scan` the same. Use a pointer for a column that can be empty. Here that’s `UserID`, since a post may have no author.

To keep only some groups, add `Having(count.Gte(2))`. `Where` picks rows before they’re grouped, `Having` picks groups afterwards.

## Find rows by what belongs to them {#having}

Sometimes you want the posts themselves, but choose them by their comments. These are the posts with at least two.

```go
c := domain.Comments
discussed := p.Join(arel.On(p.ID, c, c.PostID)).
	GroupBy(arel.ColumnOf(p.ID)).
	Having(arel.Count[*domain.Post]().Gte(2))
posts, err := discussed.Order(p.ID.Desc()).All(ctx, db)
```

Group by the ID when you load whole rows, and each post comes back once.

And these have none. `Exists` asks whether the inner query finds anything. `arel.Ref` means a column of the outer one, here `posts`.

```go
ofPost := c.Where(arel.ColumnOf(c.PostID).Expr().EqExpr(arel.Ref[*domain.Comment]("posts", p.ID)))
quiet, err := p.Where(arel.Exists[*domain.Post](ofPost).Not()).All(ctx, db)
```

Unlike `InQuery(…).Not()`, this isn’t thrown off by [missing values](/guides/find-records#other-tables).

## Show columns from two tables {#join}

`Preload` loads whole rows. If a list or an export needs only a title and an address, join the tables and take those two columns.

```go
type Byline struct {
	Title string
	Email *string
}
```

```go
authors := domain.Users.As("authors")
email := arel.Ref[*domain.Post]("authors", domain.Users.EmailAddress)
list := arel.Query(p).
	Join(arel.On(p.UserID, authors, domain.Users.ID).Left()).
	Project(arel.ColumnOf(p.Title), email.As("email")).
	Order(p.ID.Asc())
bylines, err := record.Scan(ctx, db, list, func(b *Byline) []any {
	return []any{&b.Title, &b.Email}
})
```

`As` names the joined table, and `arel.Ref` uses that name. `Left` keeps posts without an author, whose `Email` is then `nil`. Without it, they’d be missing from the list.

If a post can match several rows on the other side, such as its comments, it comes back once for each. Adding up views after such a join counts them several times.

## Keep an order of your own {#own-order}

Put two posts first, and leave the others in their usual order behind them.

```go
pinned := arel.Values(arel.ColumnOf(p.ID), 8, 3).KeepOthers()
posts, err := p.InOrderOf(pinned).Order(p.ID.Desc()).All(ctx, db)
```

Without `KeepOthers`, you get only those two.

If a list of IDs comes from somewhere else, such as a search service, `FindMany` loads the rows in that order.

```go
posts, err := p.FindMany(ctx, db, p.Key(8), p.Key(3))
```

If one of them doesn’t exist, it returns `sql.ErrNoRows` and no posts. Use `InOrderOf` if a missing one is fine.

## Keep reports fast {#fast}

A total reads every row it adds up. With many rows, that’s too slow for a page that many people open.

- **Filter first.** With an [index](/guides/database#constraints) on the date, a report about this month may only have to read this month. [Ask the database](/guides/find-records#sql) whether it does.
- **Keep the result** for a few minutes [in the cache](/guides/caching), if it may be a little old.
- **Count along.** Add to a column each time something happens, as [`UpdateCounters`](/guides/save-records#conflicts) does for the views here.
- **Let a job do it** every night, and [write the numbers](/guides/jobs#schedule) to a table of their own.

## Where to go next {#next}

Next, [show the numbers](/guides/pages#format) on a page. The [arel package](https://pkg.go.dev/github.com/mbriggs/grail/arel) describes everything a query can hold.
