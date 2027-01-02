# Relations

Connect tables, load what belongs together, and save it.

A comment belongs to a post, and a post has many comments. The database keeps that as a foreign key, and Grail generates the Go code to follow it in both directions.

## Connect two tables {#connect}

A column that refers to another table is declared as `references`.

```bash
grail generate model Comment post:references user:references body:text
```

The migration gets a `post_id` with a foreign key and an index. The database then refuses a comment on a post that doesn’t exist.

Before you run it, decide what happens to the comments when their post is deleted. Write that after `REFERENCES` and the table’s name.

| Write | When a post is deleted |
| --- | --- |
| Nothing | The database refuses while it has comments |
| `ON DELETE CASCADE` | Its comments are deleted too |
| `ON DELETE SET NULL` | Its comments stay, without a post. The column has to allow NULL |

These work for every delete, also for one from a script or a console.

## Know the kinds {#kinds}

Grail reads the kind of a relation from the foreign key.

| You have | The table with the key | Go gives you |
| --- | --- | --- |
| A post with many comments | `comments.post_id` | `post.Comments`, a list, and `comment.Post` |
| A user with one profile | `profiles.user_id`, with a unique index | `user.Profile`, one or `nil`, and `profile.User` |
| A post with many tags, and a tag with many posts | A third table, `posts_tags` | [A list through that table](#through) |
| A comment that answers another | `comments.parent_id`, which refers to `comments` | Both directions within one table |

The names come from the tables, or from the column if it’s called something else. `author_id` gives you `comment.Author`. They’re written to `domain/records.gen.go` if `grail.json` has `"associations": true`, as in a new application. Both tables have to be in the same package, or [module](/guides/modules).

A column that can point to several tables, which Rails calls polymorphic, has no foreign key, so the database can’t protect it. Use one column for each table instead, and a `CHECK` that exactly one is filled.

## Load related records {#preload}

`Preload` fills the field for all records at once.

```go
posts, err := domain.Posts.Order(domain.Posts.ID.Desc()).Limit(20).
	Preload(domain.Posts.Comments, domain.Posts.User).
	All(ctx, db)
```

That’s three queries for the page, one for the posts and one for each relation. Without `Preload` you’d ask once for each post, and `grail lint` warns about a query in a loop.

Reading `post.Comments` never asks the database. If you forgot to load it, it’s `nil`. A single record such as `post.User` is also `nil` when there is none. So test a page with records in it, or the mistake looks like an empty list.

To go further, preload on what you preload. This loads each comment’s author too.

```go
domain.Posts.Comments.Preload(domain.Comments.User)
```

## Choose and sort what you load {#scope}

A relation takes the same filters as [a query](/guides/find-records). Keep the result and pass it to `Preload`.

```go
recent := domain.Posts.Comments.
	Where(domain.Comments.CreatedAt.Gt(time.Now().AddDate(0, 0, -7))).
	Order(domain.Comments.ID.Desc())

posts, err := domain.Posts.Preload(recent).All(ctx, db)
```

Every post still appears, also one without recent comments. If you already have records, load the rest with `record.Preload`.

```go
err := record.Preload(ctx, db, posts, domain.Posts.User)
```

## Ask about one record {#for}

`For` starts a query from a record you have. It takes a pointer, so write `&post` for a plain value.

```go
latest, err := domain.Posts.Comments.For(&post).Order(domain.Comments.ID.Desc()).First(ctx, db)
count, err := domain.Posts.Comments.For(&post).Count(ctx, db)
```

Use it when you need one thing. For a whole list of posts, use `Preload`.

## Save through the parent {#save}

`For` also creates records that belong to the parent, so you can’t get the key wrong.

```go
c := domain.Comments
comment, err := domain.Posts.Comments.For(&post).Create(ctx, db, c.UserID.Set(user.ID), c.Body.Set("Saw two."))
```

`Update` and `Save` work the same way, and refuse a comment that belongs to another post. That helps whenever an ID comes from [an address](/guides/routes#nested). Call them directly on `For(&post)`, because a `Where` in between leaves only reading. Whether the visitor may use the post is still for you to check.

To save a parent and its children together, as with an order and its lines, use one [transaction](/guides/save-records#transactions). Then [a form with several rows](/guides/forms#rows) is saved whole or not at all.

## Connect many to many {#through}

A post has many tags, and a tag has many posts. A third table holds the pairs.

```bash
grail generate model Tag name:string:uniq
grail generate migration CreateJoinTablePostsTags posts tags
```

Each row is one pair, and the same pair can’t exist twice. As generated, the database refuses to delete a post that has tags. Add `ON DELETE CASCADE` to both columns if the pair should go too, and migrate.

To read the tags of a post, tell Grail to follow the pairs. Add this to the package in `grail.json`, and run `grail db:generate`.

```json
"through": [{"owner": "posts", "via": "PostsTags", "source": "Tag", "writable": true}]
```

That’s one direction. Add a second entry to read the posts of a tag. Leave out `writable` if the same pair may exist more than once.

`TagsThroughPostsTags` now works like any other relation.

```go
posts, err := domain.Posts.Preload(domain.Posts.TagsThroughPostsTags).All(ctx, db)
```

Add and remove a pair with the records on both sides. The records themselves stay.

```go
tags := domain.Posts.TagsThroughPostsTags
_, err := tags.CreateLink(ctx, db, post, tag)
removed, err := tags.DeleteLinks(ctx, db, post, tag)
```

If the pair has something to say, such as who added the tag or when, generate a model for it and give it those columns. `CreateLink` takes their values at the end, and `WhereThrough` filters by them.

## Find records by their relations {#filter}

To find posts with a comment by somebody, ask for the posts whose ID is among those comments.

```go
c := domain.Comments
by := c.PostID.SelectFrom(c.Where(c.UserID.Eq(user.ID)))
posts, err := domain.Posts.Where(domain.Posts.ID.InQuery(by)).All(ctx, db)
```

Each post comes back once. A `Join` would return it once for every matching comment. [Queries](/guides/find-records#other-tables) has more on this.

## Keep a count {#counts}

A list that shows “12 comments” beside each post shouldn’t load the comments. [Count them in one grouped query](/guides/find-records#counts). To sort by the number, a relation can count itself.

```go
popular := domain.Posts.Order(domain.Posts.Comments.CountExpr().Desc())
```

Grail doesn’t keep a counter column up to date for you. If counting gets too slow, add the column and change it in the same transaction as the comment.

## Relations you won’t find {#absent}

Rails can change related records behind a save, through callbacks and `dependent: :destroy`. Grail doesn’t. The foreign key says what the database does, and anything more, such as deleting files, is a function you write and call. You can then read in one place what deleting a post does.

Next, [decide what may be saved](/guides/validation).
