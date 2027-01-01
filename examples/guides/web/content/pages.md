# Build a page

A page is a template and the value you give it. The template can only use what that value has, and Grail checks this when the application starts. A misspelled field never waits for a visitor to find it.

The examples use the [finished blog](/guides/blog-subscribers).

## Give a page its data {#data}

Open `web/controllers/posts/posts_controller.go`. One line connects a template to a method.

```go
index := web.Page("posts/index", (*PostsController).Index)
```

`"posts/index"` is the file `web/views/posts/index.html.grail`. `Index` returns a list of posts, and the template calls that list `data`. When a page needs more than one thing, return a struct of your own, as the blog does with `PostPage`.

```go
type PostPage struct {
	domain.Post
	Comments []domain.Comment
	Form     web.Form[domain.Comment]
}
```

Load everything here, before the template runs. Then you can see in one place what a page asks of the database. When you show records that belong to each other, [load them together](/guides/find-records#preload).

## Write the template {#template}

A template is HTML with two additions. `{{ }}` prints a value, and `{% %}` decides or repeats.

```grail
<ul>
	{% for post in data %}
		<li>
			{{ LinkTo(post.Title, view.Paths.Show(post.ID)) }}
			{% if post.PublishedAt == nil %}
				(draft)
			{% else %}
				{{ TimeAgoInWords(post.PublishedAt) }} ago
			{% end %}
		</li>
	{% else %}
		<li>No posts yet.</li>
	{% end %}
</ul>
```

- `for` takes a list. Its `else` is for an empty one. Write `for i, post in data` when you need the position, which counts from zero.
- `if` takes a condition as in Go, also with `&&`, `||`, `!` and `len(data)`. There’s `else if` too.
- A NULL from the database is nil in Go, and prints nothing. Compare it with `nil` before you use it for anything else. Zero prints as 0.
- Two times or two pointers can’t be compared, because equal ones can differ in Go. Do that in Go.

Anything harder belongs in Go, even a sum, because there you can test it. Add a method to the type, and call it as `{{ data.Summary() }}`.

`{{ }}` escapes what it prints. A title such as `<script>` shows up as those eight characters and never runs. To keep the line breaks of a text, use `{{ SimpleFormat(data.Body) }}`. For HTML that somebody else wrote, use `{{ Sanitize(data.Body) }}`, which keeps harmless tags and drops the rest.

## Fix a mistake {#mistakes}

Change `post.Title` to `post.Titel` and reload the page. The browser shows the file, the line and the name. Correct it and reload again. While you develop, `grail server` picks up every change by itself, also in Go.

All templates of a controller load together. So a mistake in one shows on all its pages, and `go test ./web` finds it before you commit, whether or not a test opens that page. `grail lint` looks for other things, such as a comparison that can never be true. `grail fmt -w .` tidies the templates.

## Use a helper {#helpers}

Helpers write the HTML that’s easy to get wrong.

| Need | Helper |
| --- | --- |
| A link | `LinkTo("Edit", view.Paths.Edit(data.ID), class: "quiet")` |
| A button that changes something | `ButtonTo("Delete", view.Paths.Show(data.ID), method: "delete")` |
| A picture from `web/assets` | `ImageTag("heron.jpg", alt: "A grey heron")` |
| “1 comment”, “2 comments” | `Pluralize(3, "comment")` |
| Words for a missing value | `TextOr(data.Summary, "No summary")` |
| A form | [`FormWith`](/guides/forms) |

Named options come last. Any HTML attribute works, with an underscore for a dash inside `data:` and `aria:`, as in `data: {turbo_confirm: "Sure?"}`. The [full list](https://github.com/mbriggs/grail/blob/main/helper/README.md) has many more helpers.

Build an address with `view.Paths` or `PathWith`, not by joining text. They encode what needs encoding.

Your own helper is a method on `ApplicationHelper`, in `web/controllers/application_controller.go`.

```go
// ReadingTime guesses how long a text takes, at 200 words a minute.
func (ApplicationHelper) ReadingTime(text string) string {
	minutes := max(1, len(strings.Fields(text))/200)
	return fmt.Sprintf("%d min read", minutes)
}
```

Import `fmt` and `strings`, and every template can write `{{ ReadingTime(data.Body) }}`. Give it the wrong type, and the page says so.

What depends on the visitor, such as who may edit a post, goes on the controller. The blog has `Owns` there, and the template asks `{% if view.Owns(data.Post) %}`. Hiding a button isn’t protection, though. The action has to check too, as in [the blog’s authors](/guides/blog-authors#check).

## Share a part {#partials}

When two pages need the same HTML, put it in a file of its own. Its name starts with an underscore. Save this as `web/views/posts/_byline.html.grail`.

```grail
<p>{{ ReadingTime(data.Body) }}{% if data.PublishedAt == nil %}, draft{% end %}</p>
```

Then use it, without the underscore, and say what it gets.

```grail
{% render "posts/byline", data.Post %}
```

Inside, that value is called `data`, and variables from a loop outside aren’t there. `view` is still the controller. If a partial calls `view.Owns`, only the pages of that controller can use it.

A partial can also go around something. `{% yield %}` marks the place. Save this as `web/views/shared/_box.html.grail`.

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

What’s between `do` and `end` still belongs to your page, so `data` in there is the page’s own. Some helpers take such a block too, and hand you something to work with. In `{% FormWith(data) do |f| %}`, that’s the form.

## Change what surrounds every page {#layout}

`web/views/layouts/application.html.grail` holds what all pages share. `{{ data }}` marks where the page goes. This is the place for navigation, the stylesheet and the footer. `view.Heading` comes from the controller, and `view.Notice` is the message you gave to `RedirectWithNotice`.

A browser tab shows the name of the page and then the heading, such as **Two herons · Posts**. To show only the name of the page, change the title in the layout.

```grail
<title>{{ TextOr(view.PageTitle(), view.Heading) }}</title>
```

The name comes from the page itself. The generator wrote this at the top of `web/views/posts/show.html.grail`. A page that doesn’t name itself shows the heading.

```grail
{{ view.Title(data.Title) }}
```

A section with its own look gets its own layout. If there’s a `web/views/layouts/posts.html.grail`, the posts controller uses it. For one page, choose where you register it, with `.WithLayout("layouts/print")` or `.WithoutLayout()` after `web.Page(…)`. Keep the lines for the stylesheet, the scripts and `CSRFMetaTags()` when you copy a layout, or parts of the page stop working.

Styles go in `web/assets/app.css`, and pictures beside it. [Assets](/guides/assets) explains how a browser can keep them for a year and still see your next change.

## Change one part without a reload {#frames}

Clicking **Edit post** loads a new page. It could open the form right where the post is. Turbo does that without any JavaScript of yours. The blog has it since it got [live comments](/guides/blog-live). Otherwise run `grail generate javascript`.

In `web/views/posts/show.html.grail`, put a frame around the post and its buttons, and leave the comments outside.

```grail
{% TurboFrameTag("post") do %}
	<article>
		<h2>{{ data.Title }}</h2>
		<p style="white-space: pre-wrap">{{ data.Body }}</p>
	</article>
	{% if view.Owns(data.Post) %}
		{% if data.PublishedAt == nil %}{{ ButtonTo("Publish", view.Paths.Nested(data.ID, "publish")) }}{% end %}
		{{ LinkTo("Edit post", view.Paths.Edit(data.ID)) }}
		{{ ButtonTo("Delete post", view.Paths.Show(data.ID), method: "delete", form: {data: {turbo: false}}) }}
	{% end %}
{% end %}
```

Wrap the form in `web/views/posts/edit.html.grail` in a frame with the same name.

```grail
{% TurboFrameTag("post") do %}
	{% FormWith(data) do |f| %}
		{{ f.Rows() }}
		{{ f.Submit("Save post") }}
	{% end %}
{% end %}
```

Now a link or form inside the frame only replaces the frame. Turbo loads the edit page as before, takes the part called `post` and leaves the rest of the page alone, including a comment somebody is typing. Saving redirects to the post, which has that frame too. With a mistake in it, the form comes back in place.

The delete button leads to the list, which has no such frame. `turbo: false` makes it an ordinary button. Forget that, and the frame says “Content missing”.

“Post saved.” is in the layout, outside the frame, so it doesn’t show after an edit in place. The changed post says enough. If you need the message, put it in the frame.

The server still builds whole pages, and Turbo throws most of each away. If that gets slow, `InFrame` leaves out the layout when a frame asks. Shared caches keep both versions apart. Add it to the page, as in `web.Page(…).InFrame(func(PostPage) string { return "post" })`.

A frame can also bring in a part of another page. `{{ TurboFrameTag("post", src: view.Paths.Show(1)) }}` loads that post and shows only its frame. That one does need JavaScript.

Without JavaScript, everything else here still works, as whole pages. That’s why it’s a good first choice. When one click has to change several places, answer with [Turbo Streams](https://github.com/mbriggs/grail/blob/main/web/README.md#change-part-of-a-page). To change pages that other people have open, [send live updates](/guides/blog-live).

## Add a little JavaScript {#javascript}

Some things only a script can do, such as counting letters while you type. Generate a Stimulus controller.

```bash
grail generate stimulus counter
```

Replace `web/assets/controllers/counter_controller.js`.

```js
import { Controller } from "@hotwired/stimulus"

export default class extends Controller {
  static targets = ["text", "count"]

  connect() {
    this.update()
  }

  update() {
    this.countTarget.textContent = `${this.textTarget.value.length} characters`
  }
}
```

HTML says where it applies. In the edit form, replace `{{ f.Rows() }}`.

```grail
{{ f.Errors() }}
{{ f.Row("title") }}
<div data-controller="counter">
	{{ f.Row("body", data: {counter_target: "text", action: "input->counter#update"}) }}
	<p data-counter-target="count"></p>
</div>
```

`connect` runs whenever this HTML appears, also when a frame brings it. A plain script that runs once on load would miss that.

How did the browser find your file? `ImportmapTags()` in the layout loads `web/assets/application.js`, which loads every file in `controllers`. There’s no bundling. To use a library, save its module in `web/assets` and give it a name in `web/importmap.go`. Then import it by that name. `application.js` also has the line that keeps Turbo to frames, `Turbo.session.drive = false`. Other links load whole pages until you remove it.

Scripts must be files in `web/assets`. The browser refuses code written in the page itself, in a `<script>` or an `onclick`, because that’s how an attacker’s text would run.

## Where to go next {#next}

Next, [build a form](/guides/forms). [Testing](/guides/testing) shows how to check a page, with a request or in a real browser. To see which address leads to which method, read [routing](/guides/routing). When a page gets slow, first look at [its queries](/guides/find-records#sql), then keep [finished parts](/guides/cards).
