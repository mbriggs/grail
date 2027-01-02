# Forms

Ask, check the answer, and say what’s wrong without losing what the visitor typed.

## Describe a form {#input}

An input struct lists what a visitor may send. `grail generate scaffold` writes one in `domain/post/input.go`.

```go
type Input struct {
	UserID int64  // Without a form tag, no form can set it.
	Title  string `form:"title" label:"Title"`
	Body   string `form:"body" label:"Body" control:"textarea"`
}
```

Each field with a `form` tag appears on the page, in this order. Whatever else somebody sends is ignored. So the list is also your protection, and a table can have columns that no form reaches.

Names and types have to match the record in `domain/records.gen.go`, or the application doesn’t start. The type picks the control.

| Go type | Control |
| --- | --- |
| `string` | One line of text |
| `string` with `control:"textarea"` | A box for longer text |
| `string` with `control:"email"` | One line, with the right keyboard on a phone |
| `int64`, `float64` | One line that only accepts a number |
| `bool` | A check box |
| `time.Time` | A date |
| `time.Time` with `control:"timestamp"` | A date and a time, in UTC or [a zone you name](/guides/dates#ask) |
| A pointer, such as `*string` | The same, and left empty it saves as NULL |

If somebody types “soon” into a number, the form says so beside the field and keeps the word. You don’t have to check for that.

## Show it {#page}

```grail
{% FormWith(data) do |f| %}
	{{ f.Rows() }}
	{{ f.Submit("Save post") }}
{% end %}
```

`FormWith` sets the address and the method, and adds a token that proves the form came from your site. `f.Rows()` writes every field with its label and its message.

To choose the order, or put something between fields, write the rows yourself.

```grail
{% FormWith(data) do |f| %}
	{{ f.Errors() }}
	{{ f.Row("title", hint: "Shown in the list of posts.") }}
	{{ f.Row("body", rows: 20) }}
	{{ f.Submit("Save post") }}
{% end %}
```

To pick the control yourself, give the row a block, as in `{% f.Row("code") do %}{{ f.TextField("code", autocomplete: "off") }}{% end %}`.

Begin with `f.Errors()`. It lists messages that belong to no field, and mistakes in a field you forgot to show. Without it, a form can come back and not say why. Show every field of the input. A text field that’s missing from the page is saved as empty, so an edit would wipe out what was there.

A row links label, hint and message to the control, so that a screen reader reads them together. You can also [change the HTML of all forms at once](#style).

## Save it {#save}

Connect the input to its record once, and declare the New and Edit pages.

```go
var postFields = web.RecordForm[domain.Post, post.Input]("post")
var postForms = web.FormPages("posts", (*PostsController).find, postFields)
```

`find` loads the record to edit, and only one that this visitor may edit. Load both pages with `c.LoadViews(postForms.New, postForms.Edit)`, and bind them with the two writes.

```go
New:    postForms.New.Run,
Edit:   postForms.Edit.Run,
Create: (*PostsController).Create,
Update: web.WithID((*PostsController).save),
```

`Create` only calls `c.save(ctx, 0)`, so both writes share one method. An `id` of 0 means a new record.

```go
func (c *PostsController) save(ctx context.Context, id int64) (web.Response, error) {
	f, in := postFields(c.Form(id), domain.Post{}, c.Request)
	in.UserID = c.UserID
	f.AddErrors(in.Validate())
	if !f.OK() {
		return postForms.Invalid(c, ctx, f)
	}
	row, err := in.Save(ctx, c.DB, id)
	return postForms.AfterSave(c, ctx, f, c.RedirectWithNotice(c.Paths.Show(row.ID), "Post saved."), err)
}
```

`f` is the form, to show again. `in` has the values in their Go types, to save. `Invalid` shows the same page with every message and everything that was typed. `AfterSave` redirects, or shows the form again if `Save` came back with messages of its own.

`in.UserID` comes from the session, not from the form. `in.Save` has to use it to find the post, or anybody could save over somebody else’s by changing the address. [Sign-in](/guides/sign-in#own) shows that query.

## Say what’s wrong {#errors}

Rules go in `Validate`, on the input.

```go
func (in Input) Validate() model.Errors[domain.Post] {
	var errs model.Errors[domain.Post]
	p := domain.Posts
	errs.Require(p.Title, in.Title, "Enter a title.")
	errs.MaxLength(p.Title, in.Title, 80, "Use at most 80 characters.")
	errs.Check(p.Body, !strings.Contains(in.Body, "TODO"), "unfinished", "Finish the text first.")
	return errs
}
```

Tell people what to do. “Use at most 80 characters” helps more than “Title is invalid”.

Some mistakes only show when you save, such as a name that’s taken. Ask about that after the save failed, since two people can pick it at the same moment, and return a message in the same form.

```go
if domain.Categories.IsUniqueConflict(err, domain.Categories.Name) {
	var errs model.Errors[domain.Category]
	errs.Add(domain.Categories.Name, "That name is taken.")
	return domain.Category{}, errs.Err()
}
```

Return `errs.Err()`, not `errs`. In Go, an empty list of errors would still count as an error.

## Offer choices {#choices}

Give a field of the input its list, and it becomes a menu. Here that’s `CategoryID *int64` with the tag `form:"category_id"`. Do that in a method that runs each time the form is shown, so the list is there after a mistake too.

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

The empty option is for no choice. `grail generate scaffold` writes all of this for a field such as `category:references`.

For a few choices, `f.RadioButtons` shows them all at once, with a heading of its own. Don’t put it in a `Row`. Write fixed ones in Go.

```go
[]web.Option{{Value: "draft", Label: "Draft"}, {Value: "public", Label: "Public"}}
```

A list isn’t a check, because anybody can send a value that isn’t in it. Use `OneOf` for fixed choices. For records, look up the chosen one in the transaction that saves, among those that this visitor may use.

## Ask something the record doesn’t have {#extra}

A choice such as “Tell subscribers” belongs to one save and has no column. Add `Notify bool` to the input, without a tag, and fill it in a function around the form’s columns.

```go
var postColumns = web.RecordForm[domain.Post, post.Input]("post")

func postFields(target web.FormTarget, row domain.Post, r *http.Request) (web.Form[domain.Post], post.Input) {
	f, in := postColumns(target, row, r)
	in.Notify = f.Checkbox("notify", "Tell subscribers about this change", false)
	return f, in
}
```

`f.Rows()` and `f.Row("notify")` then work as for any other field. A file works the same way, with `f.File("photo", "Photo", 5<<20)`. [Files](/guides/files) covers the limits and where to keep it.

## Make a form without a table {#standalone}

A contact form or a sign-up has no record. Use one struct as both, and name its fields in `Validate` yourself.

```go
type Message struct {
	Email string `form:"email" label:"Your email address" control:"email"`
	Text  string `form:"text" label:"Message" control:"textarea"`
}

var messageFields = web.RecordForm[Message, Message]("message")

func (in Message) Validate() model.Errors[Message] {
	var errs model.Errors[Message]
	errs.Require(model.Field[Message, string]("text"), in.Text, "Enter a message.")
	return errs
}
```

`f.Save` runs your function only if nothing is wrong.

```go
f, in := messageFields(c.Form(0), Message{}, c.Request)
sent, err := f.Save(in.Validate(), func() error { return send(ctx, in) })
```

If `sent` is false and `err` is nil, show the page again with status 422.

## Put a form on another page {#embedded}

A form can sit below a list, or beside others on a settings page. To reject it, show that page again with the form as it was sent. Keep the sent form in a field of the controller, and let the page’s own action show it.

```go
type CategoriesController struct {
	controllers.ApplicationController
	sent *web.Form[domain.Category] // The form that the page shows.
}

type CategoryPage struct {
	Form web.Form[domain.Category]
	Rows []domain.Category
}

var categoriesPage = web.Page("categories/index", (*CategoriesController).Index)

func (c *CategoriesController) Index(ctx context.Context) (CategoryPage, error) {
	if c.sent == nil {
		blank, _ := categoryFields(c.Form(0), domain.Category{}, nil)
		c.sent = &blank
	}
	rows, err := domain.Categories.Order(domain.Categories.Name.Asc()).All(ctx, c.DB)
	return CategoryPage{*c.sent, rows}, err
}

func (c *CategoriesController) Create(ctx context.Context) (web.Response, error) {
	form, in := categoryFields(c.Form(0), domain.Category{}, c.Request)
	saved, err := form.Save(in.Validate(), func() error { return domain.AddCategory(ctx, c.DB, in.Name) })
	if err != nil {
		return nil, err
	}
	if saved {
		return c.RedirectWithNotice(string(c.Paths), "Category added."), nil
	}
	c.sent = &form
	return categoriesPage.Again(c, ctx, http.StatusUnprocessableEntity)
}
```

`Again` runs the page’s action once more and answers with the status you give it. So the list is up to date, and the page has its title. Each request has its own copy of the controller, so nobody else sees the field. Leave it empty in `Actions`, which sets up what all requests share.

- **Several forms on a page.** Give each its own field, and its own name in `RecordForm`. Otherwise a mistake in one shows up in both.
- **A button without fields.** If it can be refused, keep the message in a field instead of a form.
- **A search or page number.** They’re in the address of the list, but not in the address that the form is sent to. Add them to the form as hidden fields, and keep the ones you need in a field of the controller too.
- **Who may see it.** Filters don’t run again for `Again`. If somebody can lose access while the form is being saved, check it in the page’s action, as part of its queries.

Sometimes the page has no place for the form anymore, for example when a product is back in stock and nobody needs the alert. Then redirect instead.

## Edit several rows at once {#rows}

To edit many records in one table, describe a row. It needs an `ID`, and only fields with a tag can be changed.

```go
type priceRow struct {
	ID    int64
	Name  string
	Price int64 `form:"price" label:"Price"`
}

var priceRows = web.ChildRecordForm[priceRow, priceRow](web.ChildOptions{Name: "prices", Limit: 200, EditOnly: true})
```

`Parse` matches what was sent with the rows you loaded. It saves nothing. Pass `nil` for the request to show the form.

```go
var issues model.Errors[priceRow]
rows, err := priceRows.Parse("prices", saved, r, &issues)
if err != nil {
	return nil, err // Such as a row that isn't among the saved ones.
}
if issues.Err() != nil {
	return pricesPage.Render(c, Prices{rows}, 422), nil // A value that can't be read.
}
```

In the template, `FieldsFor` writes the fields of one row.

```grail
{% FormTag(view.Paths, method: "patch") do |form| %}
	<table>
		{% for row in data.Rows %}
			<tr>
				<td>{{ row.Original.Name }}</td>
				<td>{% FieldsFor(row) do |f| %}{{ f.TextField("price") }}{{ f.Error("price") }}{% end %}</td>
			</tr>
		{% end %}
	</table>
	{{ form.Submit("Save prices") }}
{% end %}
```

Load the rows again when you save, in the same transaction, and only those this visitor may change. `Parse` refuses an ID that isn’t among them. Check your own rules on each `row.Input`, and save those where `row.Changed` is true. Without `EditOnly`, rows can also be added, and `Remove` in the options adds a check box to delete them. That suits the lines of an order, which are saved with it.

## Notice that somebody else saved {#conflicts}

Two people can open the same record, and the one who saves last wins without knowing. Add a column named `lock_version` to the table, and generated forms carry it along. If the record has changed since, the form comes back with a message and keeps what was typed.

```bash
grail generate scaffold Order number:string lock_version:integer
```

[Saving records](/guides/save-records#conflicts) explains how this works and how to add it later.

## Search with a form {#filters}

A search changes nothing. Send it with `get`, and people can share the address of what they found.

```grail
{% FormTag(view.Paths, method: "get") do |f| %}
	{{ HiddenFields(data.Path(), except: ["q", "page"]) }}
	{{ f.SearchField("q", value: data.Search, aria: {label: "Search posts"}) }}
	{{ f.Submit("Search") }}
{% end %}
```

Use `FormTag` for a form like this, with no record behind it. Read it in the controller with `c.Query.Get("q")`. `HiddenFields` keeps the other filters of the list. `data.Path()` is a method of your own that returns the address of the current list.

## Make a button that changes something {#buttons}

`ButtonTo` writes a small form around a button, with its token.

```grail
{{ ButtonTo("Publish", view.Paths.Nested(data.ID, "publish")) }}
{{ ButtonTo("Feature", view.Paths.Show(data.ID), method: "patch", params: {featured: "1"}) }}
```

Don’t use a link for a change. Browsers and search engines follow links by themselves. Visitors can edit what’s in `params`, so check it like any other input.

## Change how every form looks {#style}

Often CSS is enough, because each row is a `<div class="field">`. If your design needs other classes or more HTML, write a renderer. Everything in a form that people can see goes through it: controls, labels, messages and rows. In `web/controllers/application_controller.go`, import `html/template` and replace `Helpers`.

```go
func (c *ApplicationController) Helpers() PageHelper {
	return PageHelper{RequestHelpers: c.RequestHelpers().WithRenderer(controls)}
}

func controls(c web.Control) (template.HTML, error) {
	switch {
	case c.IsInput():
		c.Class = []any{"input", c.Class}
	case c.Kind == "row":
		box, err := helper.Element("div", c.Parts.Control+c.Parts.Hint+c.Parts.Error, helper.Attrs{Class: "control"})
		if err != nil {
			return "", err
		}
		c.Body = c.Parts.Label + box
	}
	return c.HTML()
}
```

Change what you need and return `c.HTML()`, which writes the rest. Here every text field, text area and menu gets a class, and the parts beside a label get a box of their own. Keep `c.Class` in the list, so that a page can still add a class. `c.Kind` is the type of an input, such as `checkbox`, or `textarea`, `select`, `label`, `error`, `row`, `submit` and [a few more](https://pkg.go.dev/github.com/mbriggs/grail/web#Control).

The names, values, messages and links for screen readers stay as they were. If one form should look different, pass it a renderer of its own, as in `FormWith(data, renderer: view.Compact())`. `Compact` is then a method on your controller that returns a `web.ControlRenderer`.

## Test a form {#test}

`Submit` opens the page, fills in what you name, and sends the form as a browser would. It fails if the page has no such field, so it also tests the template.

```go
page := ada.Submit("/posts/new", "/posts", url.Values{"post[title]": {""}, "post[body]": {"Two today."}}, 422)
webtest.AssertText(t, page, "Enter a title.")
webtest.AssertValue(t, page, "post[body]", "Two today.")

ada.SubmitFrom(page, "/posts", url.Values{"post[title]": {"Herons"}}, 303)
```

Test a wrong answer as well as a right one. It’s the part you don’t see while you build the page.

Next, [save what you were given](/guides/save-records), or open forms [inside the page](/guides/updates#frames) with a frame.
