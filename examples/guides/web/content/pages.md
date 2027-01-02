# Pages

Write templates, format what they show, and share parts between them.

## Give a page its data {#data}

An action returns a value, and `web.Page` connects it to a template.

```go
index := web.Page("posts/index", (*PostsController).Index)
c.LoadViews(index)
```

`LoadViews` takes every page of the controller and checks its template. Bind the page’s `Run` [as the action](/guides/controllers#basics).

The file is `web/views/posts/index.html.grail`. Inside it, `data` is what `Index` returned, and `view` is [the controller](/guides/controllers). When a page needs several things, return a struct of your own.

```go
type PostPage struct {
	domain.Post
	Comments []domain.Comment
}
```

Load everything in the action, and keep queries out of helpers. Then you see in one place what a page asks of the database.

## Write a template {#template}

A template is HTML with two additions. `{{ }}` prints a value, and `{% %}` decides or repeats.

```grail
<ul>
	{% for post in data.Rows %}
		<li>
			{{ LinkTo(post.Title, view.Paths.Show(post.ID)) }}
			{% if post.PublishedAt == nil %}(draft){% end %}
		</li>
	{% else %}
		<li>No posts yet.</li>
	{% end %}
</ul>
```

| Write | To |
| --- | --- |
| `{% for post in data.Rows %}` | Repeat. `{% else %}` is for an empty list |
| `{% for i, post in data.Rows %}` | Repeat with the position, which counts from 0 |
| `{% if a && !b %}`, `{% else if c %}` | Choose, with `&&`, `\|\|`, `!`, `==`, `!=`, `<` and `>` |
| `len(data)` | Count a list |
| `"Edit " + data.Title` | Join text |

A NULL from the database is `nil`, and prints nothing. Check it with `!= nil` before you pass it to a helper as its first value. Two times or two pointers can’t be compared in a template, because equal ones can differ in Go.

Anything harder belongs in Go, where you can test it. Add a method to the type and call it, as in `{{ data.Summary() }}`.

## Print text safely {#escape}

`{{ }}` escapes what it prints. A title such as `<script>` appears as those characters and never runs.

| The text is | Print it with |
| --- | --- |
| Plain | `{{ data.Title }}` |
| Plain, with line breaks to keep | `{{ SimpleFormat(data.Body) }}` |
| HTML that somebody else wrote | `{{ Sanitize(data.Body) }}`, which keeps basic formatting and removes images, classes and anything unknown |
| HTML that should lose its tags | `{{ StripTags(data.Body) }}` |

In Go, a value of type `template.HTML` is printed as it is. Only use that type for HTML you built yourself.

## Write links, buttons and attributes {#links}

```grail
{{ LinkTo("Edit", view.Paths.Edit(data.ID), class: ["button", {quiet: data.PublishedAt == nil}]) }}
{{ ButtonTo("Delete", view.Paths.Show(data.ID), method: "delete", data: {turbo_confirm: "Delete this post?"}) }}
```

Options have names and come last. Most helpers take any HTML attribute. Names inside `data:` and `aria:` use an underscore for a dash. A class can be a list, and a name in braces is added only if its value is true. Rare attributes go in `attrs:`.

`LinkTo` can hold more than words.

```grail
{% LinkTo(view.Paths.Show(data.ID)) do %}
	<strong>{{ data.Title }}</strong>
{% end %}
```

Build addresses with [path helpers](/guides/routes#paths) or `PathWith`. They encode what needs it.

## Format numbers, dates and words {#format}

| Write | Result |
| --- | --- |
| `NumberToCurrency(1234.5)` | $1,234.50 |
| `NumberToCurrency(20, unit: "€", precision: 0)` | €20 |
| `NumberWithDelimiter(1234567)` | 1,234,567 |
| `NumberToPercentage(12.5, precision: 1)` | 12.5% |
| `NumberToHumanSize(1536)` | 1.5 KB |
| `Pluralize(2, "comment")` | 2 comments |
| `Truncate(data.Title, length: 40)` | At most 40 characters |
| `ToSentence(data.Names)` | Ada, Ben, and Cy |
| `TextOr(data.Nickname, "No nickname")` | Words for a missing value |
| `TimeAgoInWords(data.CreatedAt)` | 5 minutes |
| `TimeTag(data.CreatedAt)` | The date in a `<time>` element |

The names and results follow Rails. The [helper reference](https://pkg.go.dev/github.com/mbriggs/grail/helper) lists them all, with their options.

## Add your own helper {#helpers}

A helper is a method on `ApplicationHelper`, in `web/controllers/application_controller.go`.

```go
// ReadingTime guesses how long a text takes, at 200 words a minute.
func (ApplicationHelper) ReadingTime(text string) string {
	return fmt.Sprintf("%d min read", max(1, len(strings.Fields(text))/200))
}
```

Every template can now call `{{ ReadingTime(data.Body) }}`. Give `ApplicationHelper` no fields, because live updates use it without a request. A call with the wrong type stops the application at startup, like any other mistake.

Something that depends on the visitor belongs on the controller, which knows who they are. Templates call it through `view`, as in `{% if view.Owns(data.Post) %}`. Hiding a button protects nothing by itself, so [check in the action too](/guides/sign-in#own).

## Share a part between pages {#partials}

A partial is a template whose file name starts with an underscore. This is `web/views/posts/_byline.html.grail`.

```grail
<p>{{ TimeTag(data.CreatedAt) }}{% if data.PublishedAt == nil %}, draft{% end %}</p>
```

Write its path from `web/views`, without the underscore, and pass it a value.

```grail
{% render "posts/byline", data.Post %}
```

Inside the partial, `data` is that value. It can’t see variables of the page around it. `view` is still the controller, so a partial that calls `view.Owns` only works on controllers that have `Owns`.

A partial can go around other content, which appears at `{% yield %}`. This is `web/views/shared/_box.html.grail`.

```grail
<section class="box">
	<h2>{{ data }}</h2>
	{% yield %}
</section>
```

```grail
{% render "shared/box", "About this blog" do %}
	<p>Notes on the birds at the lake.</p>
{% end %}
```

Between `do` and `end`, `data` is the page’s own.

If a part needs options, or has several places to fill, write a component.

## Write a component {#component}

A component is a helper that takes blocks. This one is a box with a title and room for buttons beside it. Each place to fill is a `helper.Slot`. Put it in `web/controllers/application_controller.go`, and import `html/template`.

```go
// Panel is a box with a title, buttons beside it and something inside.
type Panel struct{ Title, Actions, Content helper.Slot }

type PanelOptions struct{ helper.Attrs }

func (ApplicationHelper) PanelBlock(o PanelOptions, block func(*Panel) (template.HTML, error)) (template.HTML, error) {
	p := &Panel{}
	if _, err := block(p); err != nil {
		return "", err
	}
	title, err := p.Title.Element("h2", helper.Attrs{})
	if err != nil {
		return "", err
	}
	actions, err := p.Actions.Element("div", helper.Attrs{Class: "actions"})
	if err != nil {
		return "", err
	}
	content, err := p.Content.Body()
	if err != nil {
		return "", err
	}
	return helper.Element("section", title+actions+content, o.WithDefaults(helper.Attrs{Class: "panel"}))
}
```

The method is called `PanelBlock`, and a template calls it `Panel`.

```grail
{% Panel(id: "about", class: "wide") do |p| %}
	{% p.Title do %}About this blog{% end %}
	{% p.Actions do %}{{ LinkTo("All posts", view.Paths) }}{% end %}
	{% p.Content do %}<p>Notes on the birds at the lake.</p>{% end %}
{% end %}
```

`Element` writes a slot with an element around it, or nothing if the page left it empty. `Body` is only what’s inside, so give attributes to the box, not to `Content`. `WithDefaults` adds your classes to those of the page, and any HTML attribute the page gives ends up on the box. Write everything between `do` and `end` into a slot. Text outside of them is a mistake, and so is a slot that doesn’t exist.

Options of your own are fields of `PanelOptions`. The name of that type has to end in `Options`. With `Narrow bool` there, a page can write `Panel(narrow: true)`, and the method reads `o.Narrow`.

Use a partial as long as it does the job. It’s shorter, and it’s HTML.

## Change what surrounds pages {#layout}

The layout holds what all pages share, such as the head, the navigation and the footer. It’s `web/views/layouts/application.html.grail`, and the page goes where it says `{{ data }}`.

Grail picks the layout by name. It looks for one named after the controller, then after the controllers it embeds, and then takes `application`.

| To use | Do this |
| --- | --- |
| One layout for a controller | Add `layouts/posts.html.grail` for `PostsController` |
| Another layout for one page | `web.Page(…).WithLayout("layouts/print")` |
| No layout | `web.Page(…).WithoutLayout()` |

Keep `StylesheetLinkTag`, `ImportmapTags` and `CSRFMetaTags` when you copy a layout. Scripts and some buttons need them.

A page can hand things up to its layout. `view.Title` names the page, and the layout prints it with `view.PageTitle()`.

```grail
{{ view.Title(data.Title) }}
```

For larger parts, a page fills a section with `Append`, and the layout prints it with `view.Section`.

```grail
{% view.Append("sidebar") do %}
	<p>Written in May.</p>
{% end %}
```

```grail
{% if view.Section("sidebar") != "" %}
	<aside>{{ view.Section("sidebar") }}</aside>
{% end %}
```

## Find mistakes {#mistakes}

While you develop, `grail server` checks each template as you save it. A mistake shows in the browser with its file, line and name, and disappears when you’ve fixed it.

A controller’s templates load together, so a test of one page finds a mistake in the others too. A page that you forget to pass to `LoadViews` isn’t checked, and answers 500. `grail lint` finds things that are allowed but wrong, such as an `onclick`, which the browser would refuse to run. `grail fmt -w .` tidies templates.

## Keep finished HTML {#cache}

If a part is slow to build and the same for everybody, [keep it](/guides/caching#fragments) between requests. First check whether the time goes into [the queries](/guides/find-records#sql), because it usually does.

Next, [take input with a form](/guides/forms), or [change part of a page](/guides/updates) without loading it again.
