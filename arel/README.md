# Compile SQL

The `github.com/mbriggs/grail/arel` package works without a database driver. Its row type can be an empty marker. The builder has no model registration or connection state.

```go
type post struct{}
title := arel.TextColumn[post]("title")
sql, args, err := arel.From[post]("public", "posts").
    As("p").
    Where(title.ILike("%rails%")).
    Limit(5).
    Build()
if err != nil {
    return err
}
// SELECT * FROM "public"."posts" AS "p" WHERE "p"."title" ILIKE $1 LIMIT $2
// args contains "%rails%" and 5
```

A single compiler visits each SELECT, including its function sources, joins and nested projections. It qualifies columns against their local source, quotes identifiers and assigns placeholders as values appear in SQL. `record.Relation` adds database execution and row decoding. On a [generated collection](../record/README.md#composing-queries) called `recent`, call `arel.Query(recent)` to retrieve the underlying `arel.Select[*Post]`.

For SQLite, use `arel.From[post]("", "posts")`, replace `ILike` with
`Like` and call `BuildFor(arel.SQLite)`. Check the error before passing
`sql, args...` to the database. SQLite rejects PostgreSQL-only expressions.
For window functions, recursive queries and set operations, put the SQL in
`queries.sql`. The [review report](../examples/guides/web/content/review-report.md)
shows how to generate a typed result for a ranking query.
