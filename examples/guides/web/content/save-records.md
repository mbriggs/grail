# Save records

Create, change and delete rows from Go, and keep two people from undoing each other’s work.

The examples use the [finished blog](/guides/blog-subscribers). The Go code is the same on SQLite and PostgreSQL, and the guide says where the two behave differently.

## Know the two names {#names}

For each table, Grail writes two things to `domain/records.gen.go`.

- `domain.Post` is one row, as a plain Go struct.
- `domain.Posts` is the table. It finds, saves and deletes rows.

They come from the database, so you never edit that file. Add a column with a [migration](/guides/database), and the field appears.

To try the examples, save this as `domain/try_test.go` and put them where the comment is.

```go
package domain_test

import (
	"testing"

	"example.com/blog/domain"
	"example.com/blog/internal/testapp"
)

func TestTry(t *testing.T) {
	ctx, db := t.Context(), testapp.Records(t)
	post, err := domain.Posts.Create(ctx, db, domain.Posts.Title.Set("Herons"), domain.Posts.Body.Set("Two today."))
	if err != nil {
		t.Fatal(err)
	}
	// Try things here.
	t.Log(post.ID, post.Title, err)
}
```

```bash
go test -count=1 -v ./domain -run TestTry
```

Each run gets a new, empty database, so nothing you try can hurt your blog. On PostgreSQL, set `GRAIL_APP_TEST_URL` first, as for your other tests. In a controller, use `c.DB` where the test has `db`. Each example leaves out `if err != nil`, to keep it short. Your own code needs it after every call.

## Create a row {#create}

`Create` takes the columns you want to set and returns the new row, with its ID and the time it was made.

```go
post, err := domain.Posts.Create(ctx, db,
	domain.Posts.Title.Set("Herons"),
	domain.Posts.Body.Set("Two today."),
)
```

The columns you leave out get their default from the database. The ones you set keep your value, also if it’s zero or `false`. If one is required and has no default, you get an error.

If you’d rather fill in a struct, start with `New` and use `Save`.

```go
draft := domain.Posts.New()
draft.Title = "Kingfishers"
draft.Body = "None yet."
saved, err := domain.Posts.Save(ctx, db, draft)
```

If that worked, go on with `saved`. The draft doesn’t change, so saving it again makes a second post. `Save` can’t tell that you forgot a field. It writes an empty title where `Create` gives you an error, so check the values first.

Always begin with `New` and not with `domain.Post{}`, which `Save` refuses. It can’t tell whether that’s a new row or an old one.

## Find a row {#find}

```go
post, err := domain.Posts.Find(ctx, db, id)
if errors.Is(err, sql.ErrNoRows) {
	// There's no such post.
}
```

In a controller you can return the error as it is. The visitor then gets a page that says 404. To find rows by anything else than their ID, see [queries](/guides/find-records).

## Change a row {#update}

There are two ways.

**You know what to write.** `Update` takes the ID and the columns.

```go
post, err = domain.Posts.Update(ctx, db, post.ID, domain.Posts.Title.Set("Three herons"))
```

**You have a row and changed its fields.** `Save` finds out what’s different and writes only that.

```go
post.Title = "Four herons"
saved, err := domain.Posts.Save(ctx, db, post)
```

If saving fails, `saved` is empty and `post` still has what you typed into it. That’s why the example doesn’t write the result over `post`.

`domain.Posts.Changes(post)` tells you beforehand. `Any()` says whether something changed, and `Changed(domain.Posts.Title)` asks about one column.

Both set `updated_at` when they write something. If nothing changed, they leave the row alone. To empty a column that may be empty, write `domain.Posts.PublishedAt.Null()`, or set the field to `nil` and save.

## Delete a row {#delete}

```go
_, err = domain.Posts.Destroy(ctx, db, post.ID)
```

The comments on the post go too, because the [migration says so](/guides/database#references). If the row was gone already, you get `sql.ErrNoRows`.

Delete a row only for somebody who may. This does both in one step, and says `sql.ErrNoRows` when the post isn’t theirs.

```go
mine := domain.Posts.Where(domain.Posts.UserID.Eq(userID))
_, err = domain.Posts.DestroyWhere(ctx, db, mine, post.ID)
```

## Check before you save {#rules}

`Posts.Save` writes what you give it. It doesn’t know that a title can’t be blank. That rule is in `domain/post/input.go`, whose own `Save` checks first. Use that one for anything a person typed.

```go
in := post.Input{UserID: userID, Title: "", Body: "Two today."}
_, err := in.Save(ctx, db, 0) // Title is required.
```

A rule that must hold for every write, including those from jobs and scripts, belongs [in the database](/guides/database#constraints) too. The [validation guide](/guides/validation) has more about rules and messages.

If you know Rails, you may look for callbacks such as `after_save`. There are none. Write a function that does both things and call it, as the blog’s `Publish` does. You can then see in one place what publishing a post does. A transaction does have [AfterCommit](/guides/transactions#boundary), for small things in memory.

## Save several things, or none {#transactions}

Publishing sets the date and queues the emails. If the second fails, the first shouldn’t have happened. Put both in a transaction.

```go
err = db.Transaction(ctx, func(tx record.Tx) error {
	if _, err := domain.Posts.Update(ctx, tx, post.ID, domain.Posts.PublishedAt.Set(time.Now())); err != nil {
		return err
	}
	return domain.AnnouncePostQueue.Enqueue(ctx, tx, domain.AnnouncePostArgs{PostID: post.ID})
})
```

If the function returns an error, the database forgets everything in it. If it returns nil, the database saves all of it at once. That last step can fail too, so check the error from `db.Transaction` before you tell anyone that it worked.

Pass `tx` to each call inside, not `db`. With `db`, a call runs outside the transaction and stays even if the rest fails. On SQLite it can also get stuck, waiting for the transaction around it.

A failed statement ends a transaction on PostgreSQL, even if you ignore the error. If you expect one to fail, put it in a `tx.Transaction` of its own. Then only that part is undone.

Don’t send emails or call other services inside. They can’t be undone, and the database waits for them. Queue a [job](/guides/restocks) instead, with `Enqueue`. It only exists if the transaction succeeds.

## Expect somebody else {#conflicts}

Two people can change one row at the same moment. What happens depends on what you write.

**Different columns.** Ada fixes the title while Ben fixes the body. `Save` writes only what each of them changed, so both changes stay.

**A number that goes up.** If two requests read 5 and both write 6, one is lost. Let the database add. Suppose that posts have a `views` column.

```go
post, err = domain.Posts.UpdateCounters(ctx, db, post.ID, record.Add(domain.Posts.Views, 1))
```

This leaves `updated_at` alone. It does count as a new version if the row has one, so keep such a number out of a table whose forms check the version.

**A form that stays open.** Ada opens a post, and goes to lunch. Ben edits it. Then Ada saves the old text over his. A form sends every field, so Grail can’t see which one Ada meant to change. Give the row a version number, and the second save is refused. Ada sees her text again, with a link to Ben’s. [Add a version to a form](/guides/transactions#add-version) shows how, with a shop’s products.

**The same new row.** Two people subscribe with the same address. Checking first doesn’t help, because both checks find nothing. Only a [unique index](/guides/database#constraints) stops the second one. If you only want the row to exist, `FindOrCreate` handles that. It finds the row or makes it, and reads the other one if somebody was faster. This uses the `tags` table from the same guide.

```go
birds := domain.Tags.Where(domain.Tags.Name.Eq("birds"))
tag, created, err := domain.Tags.FindOrCreate(ctx, db, record.Lookup[domain.Tag]{Match: birds})
```

If the visitor should pick another name, save as usual and ask `domain.Tags.IsUniqueConflict(err, domain.Tags.Name)`.

## Save many rows {#bulk}

Saving a thousand rows one at a time sends a thousand statements. Send them together.

```go
var rows []record.Row[domain.Subscriber]
for _, email := range emails {
	rows = append(rows, record.Row[domain.Subscriber]{
		domain.Subscribers.Email.Set(email),
		domain.Subscribers.Token.Set(rand.Text()),
	})
}
added, err := domain.Subscribers.InsertAll(ctx, db, rows, record.InsertOptions[domain.Subscriber]{})
```

`InsertAll` skips a row that a unique index refuses and returns the ones it added. Set `Strict: true` if a duplicate should be an error.

To update the rows that exist, use `UpsertAll`. Name the column that tells them apart, and the columns to change. This gives known tags a new color and adds the others.

```go
tags := []record.Row[domain.Tag]{
	{domain.Tags.Name.Set("birds"), domain.Tags.Color.Set("green")},
	{domain.Tags.Name.Set("ponds"), domain.Tags.Color.Set("blue")},
}
_, err := domain.Tags.UpsertAll(ctx, db, tags, record.UpsertOptions[domain.Tag]{
	UniqueBy:   record.Targets[domain.Tag]{domain.Tags.Name},
	UpdateOnly: record.Targets[domain.Tag]{domain.Tags.Color},
})
```

Without `UpdateOnly`, every column you pass is written over the old one. For subscribers that would replace the token, and the unsubscribe links in old emails would stop working. Don’t name the same tag twice in one call. PostgreSQL refuses that.

To change or delete every row that matches, say which ones and call `UpdateAll` or `DeleteAll`. They return how many there were.

```go
old := domain.Posts.Where(domain.Posts.PublishedAt.IsNull(), domain.Posts.UpdatedAt.Lt(time.Now().AddDate(-1, 0, 0)))
count, err := old.DeleteAll(ctx, db)
```

These go straight to the database. Rules in your Go code don’t run, so check the values first. `UpdateAll` writes only the columns you name, so add `updated_at` if it should change.

## Where to go next {#next}

You can now write rows. [Queries](/guides/find-records) finds, sorts and counts them, and [associations](/guides/reviews) loads a post together with its comments. The [record package](https://github.com/mbriggs/grail/blob/main/record/README.md) lists every method.
