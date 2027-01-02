# Validation

Decide what may be saved, and tell people how to put a mistake right.

## Choose where a rule goes {#where}

| Put it in | It checks | Good for |
| --- | --- | --- |
| `Validate` on an input | What one person typed | Anything that needs a helpful message |
| The database | Every write, from anywhere | Rules that must never be broken |
| The function that saves | What’s true at that moment | Rules about other records |

Use more than one when it matters. A form can say “Enter a name” kindly, and `NOT NULL CHECK (name <> '')` makes sure that a job can’t forget it.

Saving a record doesn’t check anything by itself. `domain.Posts.Save` writes what you give it. The rules are on [the input](/guides/forms#input), whose own `Save` checks first. Use that one from jobs and commands too.

## Write rules {#rules}

`Validate` collects mistakes, in the order you write the rules.

```go
func (in Input) Validate() model.Errors[domain.Post] {
	var errs model.Errors[domain.Post]
	p := domain.Posts
	errs.Require(p.Title, in.Title, "Enter a title.")
	errs.MaxLength(p.Title, in.Title, 80, "Use at most 80 characters.")
	errs.Require(p.Body, in.Body, "Write something first.")
	return errs
}
```

| Rule | Refuses |
| --- | --- |
| `Require` | Text that’s empty or only spaces |
| `RequireValue` | A `nil` pointer, such as a choice nobody made |
| `MinLength`, `MaxLength` | Too few or too many characters |
| `Match` | Text that doesn’t fit a regular expression. Start it with `\A` and end it with `\z`, or extra text around a match gets through |
| `OneOf` | A value that isn’t in your list |
| `Between` | A number outside a range |
| `Check` | Whatever you work out yourself |

Call `Require` first. Every rule except `Require` and `RequireValue` adds nothing to a field that already has a message, so nobody reads that an empty title is also too short.

`Check` covers everything else. Its third value is a short name for the mistake, which [tests and scripts](#codes) can use.

```go
errs.Check(e.EndsAt, in.EndsAt.After(in.StartsAt), "too_early", "Choose an end after the start.")
```

For an email address, ask the mailer whether it can send there.

```go
errs.Check(domain.Users.EmailAddress, mailer.ValidAddress(in.Email), "invalid", "Enter an address such as ada@example.com.")
```

A rule about the whole record has no field. Its message appears at the top of the form.

```go
errs.AddBase("closed", "This blog is closed.")
```

Say what to do. “Use at most 80 characters” helps more than “Title is invalid”.

## Leave optional fields alone {#optional}

Empty text breaks most rules. For a field that may be empty, put its rules in an `if`. `model.Value` reads a pointer, and gives empty text for `nil`.

```go
if summary := model.Value(in.Summary); summary != "" {
	errs.MinLength(p.Summary, summary, 20, "Use at least 20 characters, or leave it empty.")
}
```

The same goes for a rule that only counts sometimes. It’s plain Go, so write the condition.

## Clean up what was typed {#normalize}

Grail saves text as it was typed, spaces included. If you want it tidied, give the input a method for it.

```go
func (in Input) tidy() Input {
	in.Title = strings.TrimSpace(in.Title)
	in.Email = strings.ToLower(strings.TrimSpace(in.Email))
	return in
}
```

Start both `Validate` and `Save` with `in = in.tidy()`. Then you check what you save, and a job or a command can’t forget it.

## Let the database have the last word {#database}

Two requests can arrive at the same moment, and both find a name free. Only the database can settle that. Write such rules in [the migration](/guides/database#constraints).

```sql
CREATE UNIQUE INDEX "index_categories_on_name" ON "categories" ("name");
```

Then save, and turn the refusal into a message.

```go
row, err := domain.Categories.Create(ctx, db, domain.Categories.Name.Set(name))
if domain.Categories.IsUniqueConflict(err, domain.Categories.Name) {
	var errs model.Errors[domain.Category]
	errs.AddCode(domain.Categories.Name, "taken", "That name is taken.")
	return domain.Category{}, errs.Err()
}
```

`grail generate scaffold` writes this for a column with `:uniq`. On PostgreSQL, a refused write ends the transaction around it, so return the error and start again. For a rule about [two columns together](/guides/database#constraints), the error doesn’t match a single column. Other refusals, such as from a `CHECK`, arrive as ordinary errors. Check those rules in `Validate` as well, so that people see a message and not an error page.

Return `errs.Err()`, not `errs`. In Go, an empty list of errors would still count as an error.

## Check other records {#references}

Anyone can send the ID of a category that isn’t theirs, whatever your menu offered. Look it up where you save, in the same transaction. Otherwise it could change in between.

```go
refs := model.References[domain.Post, record.DB]{
	{Field: domain.Posts.CategoryID, Message: "Choose a category from the list.",
		Exists: domain.Categories.Where(
			domain.Categories.ID.Eq(category), domain.Categories.UserID.Eq(user.ID)).Exists},
}
if err := refs.Validate(ctx, tx); err != nil {
	return domain.Post{}, err
}
```

The query only finds what this person may use. On PostgreSQL, write `.ForKeyShare().Exists`, so that nobody deletes the category before you’re done.

Don’t do this in `Validate`. It runs before the transaction, so what it finds may no longer be true.

## Show the messages {#show}

In a form, `f.AddErrors(in.Validate())` puts each message beside its field. Errors that your `Save` returns find their place through `AfterSave`. [Forms](/guides/forms#save) shows both.

Elsewhere, `model.Issues` tells you whether an error holds messages for a person.

```go
if issues, ok := model.Issues(err); ok {
	for issue := range issues {
		fmt.Println(issue.Field, issue.Code, issue.Message)
	}
	return nil
}
return err
```

An `Errors` value also turns into JSON, grouped by field and without the codes. Mistakes about the whole record are under `base`. Send it yourself, with status 422.

```json
{"title": ["Enter a title."], "base": ["This blog is closed."]}
```

## Tell mistakes apart {#codes}

Every rule gives its mistake a code: `blank`, `too_short`, `too_long`, `invalid`, `not_allowed` or `out_of_range`. Yours can be anything, such as `taken`. A message can be reworded at any time, so use the code when a program has to decide something.

```go
if errs.HasCode(domain.Posts.Title, "blank") {
	t.Log("asked for a title")
}
```

## Test rules {#test}

`Validate` needs no database and no page, so its tests are fast. Try a right answer, each wrong one, and the edges.

```go
func TestTitleLength(t *testing.T) {
	for length, want := range map[int]bool{1: true, 80: true, 81: false} {
		errs := post.Input{Title: strings.Repeat("a", length), Body: "Two."}.Validate()
		if errs.Has(domain.Posts.Title) == want {
			t.Errorf("a title of %d characters: %v", length, errs.Err())
		}
	}
}
```

One [form test](/guides/forms#test) is enough to show that the messages reach the page.

Next, see how [saving](/guides/save-records) works, with transactions and with two people at once.
