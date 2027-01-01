# Build a form

A form has three jobs. It asks, it checks the answer, and when something is wrong it says so without losing what the visitor typed. In Grail one small Go struct describes all three.

The examples use the [finished blog](/guides/blog-subscribers).

## Follow a post through its form {#parts}

Open `domain/post/input.go`. The scaffold wrote it for you.

```go
type Input struct {
	UserID int64  // From the session. Without a form tag, no form can change it.
	Title  string `form:"title" label:"Title"`
	Body   string `form:"body" label:"Body" control:"textarea"`
}
```

Each field with a `form` tag becomes a field on the page, in this order. `label` is the text beside it. A field without the tag never comes from the visitor, whatever they send. So a table can have columns that no form reaches, and this list is the only place you have to look.

The page is short, because `f.Rows()` writes each field with its label and its error.

```grail
{% FormWith(data) do |f| %}
	{{ f.Rows() }}
	{{ f.Submit("Save post") }}
{% end %}
```

`FormWith` also adds the address, the method and a token that proves the form came from your site. The controller reads the answer and decides.

```go
f, in := postFields(c.Form(id), domain.Post{}, c.Request)
in.UserID = c.UserID
f.AddErrors(in.Validate())
if !f.OK() {
	return postForms.Invalid(c, ctx, f)
}
row, err := in.Save(ctx, c.DB, id)
return postForms.AfterSave(c, ctx, f, c.RedirectWithNotice(c.Paths.Show(row.ID), "Post saved."), err)
```

`f` is the form, to show again. `in` holds the values in their Go types, to save. `Invalid` shows the same page with status 422, the messages and everything the visitor typed. `AfterSave` redirects. If `Save` returned messages of its own, it shows the form again too. Any other error, such as a lost database, gets the error page.

## Add a field {#add}

Give posts an optional summary. Start with the column.

```bash
grail generate migration AddSummaryToPosts summary:string
grail db:migrate
```

Add the field to `Input`.

```go
	Summary *string `form:"summary" label:"Summary"`
```

Copy it to the row in `apply`.

```go
	row.Summary = in.Summary
```

That’s all. New and Edit both show the field. The type has to match the one in `domain/records.gen.go`. This column may be empty, so it’s a pointer, and a box left empty saves as NULL. If the types differ, the application tells you when it starts.

The type also picks the control.

| Go type | What the visitor gets |
| --- | --- |
| `string` | One line of text |
| `string` with `control:"textarea"` | A box for longer text |
| `string` with `control:"email"` | A box with the right keyboard on a phone |
| `int64`, `float64` | One line, with the number keyboard on a phone |
| `bool` | A check box |
| `*bool` | A text box for true, false or nothing. A [list](#choices) is kinder |
| `time.Time` | A date |
| `time.Time` with `control:"timestamp"` | A date and a time, in UTC |

If someone types “soon” in a number, you don’t have to check for it. The form says so beside the field and keeps the word.

## Check the answer {#rules}

Rules go in `Validate`. Add one for the summary.

```go
	errs.MaxLength(domain.Posts.Summary, model.Value(in.Summary), 200, "Use at most 200 characters.")
```

`model.Value` reads a pointer, and gives empty text for nil. These are the rules you’ll use most.

| Rule | Refuses |
| --- | --- |
| `Require` | Empty text, or only spaces |
| `RequireValue` | A nil pointer, such as a choice nobody made |
| `MinLength`, `MaxLength` | Too few or too many characters |
| `Match` | Text that doesn’t fit a pattern |
| `OneOf` | A value that isn’t in your list |
| `Between` | A number outside a range |
| `Check` | Whatever you work out yourself, such as a date in the past |

Call `Require` first. The rules below `RequireValue` add nothing to a field that already has a message, so nobody reads that an empty title is also too short.

Empty text is still text. A field that may be empty, with any rule but `MaxLength`, needs an `if` around it. It’s plain Go, so the same goes for a rule that only counts sometimes.

```go
	if summary := model.Value(in.Summary); summary != "" {
		errs.MinLength(domain.Posts.Summary, summary, 20, "Use at least 20 characters, or leave it empty.")
	}
```

Grail saves text as it was typed, spaces included. If you want them gone, call `strings.TrimSpace` in the controller before `Validate`, so that you check what you save.

A rule about the whole post belongs to no field. `errs.AddBase("closed", "This blog is closed.")` puts its message above the form.

Say what to do. “Use at most 200 characters” helps more than “Summary is invalid”.

`Save` calls `Validate` too, so a job or a script can’t skip the rules. Don’t read the database in `Validate`. It runs before the transaction, so what it finds may no longer be true.

## Offer a choice {#choices}

A post belongs to a category, and the visitor picks it from a list.

```bash
grail generate model Category name:string:uniq
grail generate migration AddCategoryToPosts category:references
```

In the first file, add `NOT NULL` after `"name" TEXT`, because a list needs names. In the second, remove it, because old posts have no category. Then run `grail db:migrate`, and add the field and its line in `apply`.

```go
	CategoryID *int64 `form:"category_id" label:"Category"`
```

```go
	row.CategoryID = in.CategoryID
```

The page would now ask for a number. Give the form its list in the posts controller, and use it for New and Edit by changing the line that declares `postForms`.

```go
var postForms = web.FormPagesWith("posts", (*PostsController).find, postFields, (*PostsController).editor)

func (c *PostsController) editor(ctx context.Context, _ domain.Post, f web.Form[domain.Post]) (web.Form[domain.Post], error) {
	categories, err := domain.Categories.Order(domain.Categories.Name.Asc()).All(ctx, c.DB)
	if err != nil {
		return f, err
	}
	none := []web.Option{{}}
	choices := web.Options(categories, func(row domain.Category) (any, string) { return row.ID, row.Name })
	return f, f.Select(domain.Posts.CategoryID, append(none, choices...))
}
```

`editor` runs each time the form is shown, also after a mistake. The empty option lets a post have no category. When you scaffold a new model with `category:references`, Grail writes all of this.

For a few choices, `{{ f.RadioButtons("category_id", choices) }}` shows them all at once. When the choices are fixed, write the options yourself, as `web.Option{Value: "draft", Label: "Draft"}`, and check the answer with `OneOf`.

The list isn’t a check. Someone can send an ID that you never offered. The foreign key stops one that doesn’t exist, but with an error page. To answer with a message, look it up when you save. A new post needs this too, so both now go through one transaction. Replace `Save`.

```go
func (in Input) Save(ctx context.Context, db record.DB, id int64) (domain.Post, error) {
	if err := in.Validate().Err(); err != nil {
		return domain.Post{}, err
	}
	return record.Transaction(ctx, db, func(tx record.Tx) (domain.Post, error) {
		if in.CategoryID != nil {
			found, err := domain.Categories.Where(domain.Categories.ID.Eq(*in.CategoryID)).Exists(ctx, tx)
			if err != nil {
				return domain.Post{}, err
			}
			if !found {
				var errs model.Errors[domain.Post]
				errs.AddCode(domain.Posts.CategoryID, "missing", "Choose a category from the list.")
				return domain.Post{}, errs.Err()
			}
		}
		if id == 0 {
			return domain.Posts.Save(ctx, tx, in.apply(domain.Posts.New()))
		}
		row, err := domain.Posts.Where(domain.Posts.ID.Eq(id), domain.Posts.UserID.Eq(in.UserID)).First(ctx, tx)
		if err != nil {
			return domain.Post{}, err
		}
		return domain.Posts.Save(ctx, tx, in.apply(*row))
	})
}
```

On PostgreSQL, write `.ForKeyShare().Exists(ctx, tx)`, so nobody can delete the category between the check and the save. If some categories are private, narrow this query and the one in `editor` in the same way.

A name that must be [unique](/guides/database#constraints) works the other way round. Two people can pick it at the same moment, so save first. Then ask `domain.Categories.IsUniqueConflict(err, domain.Categories.Name)`, and return a message in the same way. A scaffold with `name:string:uniq` includes that.

Always return `errs.Err()`, not `errs`. An empty list of errors is still an error to Go.

## Ask something you don’t store {#extra}

“Tell subscribers about this change” belongs to one save. The post has no column for it. Add it after the form is read, in a function that takes the place of `postFields`.

```go
var postColumns = web.RecordForm[domain.Post, post.Input]("post")

func postFields(target web.FormTarget, row domain.Post, r *http.Request) (web.Form[domain.Post], post.Input) {
	f, in := postColumns(target, row, r)
	if target.ID != 0 {
		in.Notify = f.Checkbox("notify", "Tell subscribers about this change", false)
	}
	return f, in
}
```

Import `net/http`, and add `Notify bool` to `Input`, without a tag. The box is on Edit only, because a new post has no ID yet. `f.Rows()` includes it, and it stays ticked when the form comes back with a mistake.

The controller now has the answer in `in.Notify`. If it queues emails, do that in the [same transaction](/guides/save-records#transactions) as the save. The blog’s announcement job runs once for each post, so this one needs a job of its own.

A file works the same way, with `f.File("photo", "Photo", 5<<20)`. The number is the largest size in bytes. Grail also limits the whole request, to 64 KiB, so add `MaxMultipartBytes: 6 << 20` to the `web.FormProtection` at the end of `web/resources.go`. A browser never fills in a file again, so after a mistake the visitor has to choose it once more. [Private portraits](/guides/portrait) stores one safely.

## Make a form without a table {#standalone}

A contact form saves no row. Give the struct to `RecordForm` twice, once as the record and once as the input.

```go
type Message struct {
	Email string `form:"email" label:"Your email address" control:"email"`
	Text  string `form:"text" label:"Message" control:"textarea"`
}

var messageFields = web.RecordForm[Message, Message]("message")

func (in Message) Validate() model.Errors[Message] {
	var errs model.Errors[Message]
	errs.Require(model.Field[Message, string]("email"), in.Email, "Enter your email address.")
	errs.Require(model.Field[Message, string]("text"), in.Text, "Enter a message.")
	return errs
}
```

`f.Save` checks the form and runs your function if it’s right.

```go
f, in := messageFields(c.Form(0), Message{}, c.Request)
sent, err := f.Save(in.Validate(), func() error { return send(ctx, in) })
```

If `sent` is false and `err` is nil, show the page again with status 422. The blog’s [subscribe page](/guides/blog-subscribers) is built like this, and so is its [comment form](/guides/blog-comments), which sits on another page.

## Change how it looks {#layout}

To choose the order or put something between two fields, write the rows yourself. Keep every field of `Input` on the page. A missing one is a mistake, not “no change”.

```grail
{% FormWith(data) do |f| %}
	{{ f.Errors() }}
	{{ f.Row("title") }}
	{{ f.Row("summary", hint: "One or two sentences for the list of posts.") }}
	{{ f.Row("body", rows: 20) }}
	{{ f.Row("category_id") }}
	{{ f.Submit("Save post") }}
{% end %}
```

Start with `f.Errors()`. It shows messages that belong to no field, and mistakes in a field you left out. Without it, a visitor could see the form come back and not learn why. New and Edit each have a template, so change both. The checkbox exists on Edit only, so `{{ f.Row("notify") }}` goes there and nowhere else. A name the form doesn’t have stops the page.

A row links the label, hint and message to the control, so a screen reader announces them together. Keep that when you write your own controls. To give every form in the application your own HTML or classes, [style them in one place](https://github.com/mbriggs/grail/blob/main/helper/README.md#style-your-forms).

## Search with a form {#search-form}

A search changes nothing, so it needs no `Input` and no token. Send it with `get`, and the address of the results can be shared.

```grail
{% FormTag(view.Paths, method: "get") do |f| %}
	{{ f.SearchField("q", value: data.Search, aria: {label: "Search posts"}) }}
	{{ f.Submit("Search") }}
{% end %}
```

The controller reads it with `c.Query.Get("q")`. Its page needs a struct with the posts and the `Search` text, instead of the plain list of posts. [Search and turn pages](/guides/find-records#pages) has the query.

## Make a button that does something {#buttons}

**Publish** and **Delete** have nothing to fill in. `ButtonTo` writes a small form with a token around the button.

```grail
{{ ButtonTo("Delete post", view.Paths.Show(data.ID), method: "delete", data: {turbo_confirm: "Delete this post?"}) }}
```

Never use a link for that. Browsers and search engines follow links on their own.

## Test it {#test}

`Submit` opens a page, fills in the form as a browser would, and sends it. Name only the fields you change. It fails if the page has no such field, so the test also covers the template. Save this as `web/post_form_test.go`.

```go
package web_test

import (
	"net/url"
	"strings"
	"testing"

	"example.com/blog/web"
	"github.com/mbriggs/grail/web/webtest"
)

func TestPostForm(t *testing.T) {
	db := requestDB(t)
	handler, err := web.Routes(db)
	if err != nil {
		t.Fatal(err)
	}
	ada := signedIn(t, db, webtest.New(t, handler, "https://blog.example"), "ada@example.org")

	long := strings.Repeat("a", 201)
	page := ada.Submit("/posts/new", "/posts", url.Values{"post[title]": {"Herons"}, "post[summary]": {long}}, 422)
	webtest.AssertText(t, page, "Body is required.")
	webtest.AssertText(t, page, "Use at most 200 characters.")
	webtest.AssertControlValue(t, page, "post[title]", "Herons")

	saved := ada.SubmitFrom(page, "/posts", url.Values{"post[summary]": {""}, "post[body]": {"Two today."}}, 303)
	webtest.AssertText(t, ada.Get(saved.Header().Get("Location"), 200), "Two today.")
}
```

Always test a wrong answer as well as a right one. It’s the part you don’t see while you build the page. [Testing](/guides/testing) has more.

## Where to go next {#next}

Two people can edit the same post, and the one who saves last wins. [Expect somebody else](/guides/save-records#conflicts) shows what to do about it. Forms with [several rows](/guides/product-forms#children) or [a whole table](/guides/product-forms#table) of them build on what you’ve seen here. The [web package](https://github.com/mbriggs/grail/blob/main/web/README.md#scaffolded-forms) describes every kind of field.
