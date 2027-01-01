# Update pages in place

Change part of a page without loading it again, for one visitor or for everybody who has it open.

With Turbo, the server sends HTML for a part of the page, so you rarely need JavaScript of your own.

| You want | Use |
| --- | --- |
| A link or form that changes only its own part of the page | [A frame](#frames) |
| One click that changes several places | [A stream as the answer](#streams) |
| Changes by other people, or by a job, to appear by themselves | [A live stream](#live) |

Start with the first one that does the job. The [Turbo handbook](https://turbo.hotwired.dev/handbook/introduction) has the details of the HTML. Frames and streams need the scripts from `grail generate javascript`, and live streams need `grail generate live`, which includes them.

## Change one part with a frame {#frames}

Put a frame around a part of the page. Links and forms inside it then change only that part.

```grail
{% TurboFrameTag("post") do %}
	<h2>{{ data.Title }}</h2>
	{{ LinkTo("Edit", view.Paths.Edit(data.ID)) }}
{% end %}
```

The page it leads to needs a frame with the same name. Here that’s the edit page.

```grail
{% TurboFrameTag("post") do %}
	{% FormWith(data) do |f| %}
		{{ f.Rows() }}
		{{ f.Submit("Save post") }}
	{% end %}
{% end %}
```

Turbo loads the edit page, takes out the frame named `post` and leaves the rest of your page alone. The form works the same way. After saving, the redirect leads to a page with that frame, and with a mistake in it, the form comes back in place. Your controller doesn’t change, and without JavaScript everything still works as whole pages.

- **A link that should leave the frame** needs `data: {turbo: false}`. Otherwise the frame says “Content missing”, because the next page has no frame of that name. Delete buttons that lead back to a list are the usual case. On `ButtonTo`, write `form: {data: {turbo: false}}`.
- **A list** needs a name for each frame. `DomID("post", post.ID)` gives `post_7`.
- **A message** from `RedirectWithNotice` shows only if it’s inside the frame.

## Load a part later {#lazy}

A frame can fetch its content from another page. Use this for something slow, or for a part that several pages show.

```grail
{{ TurboFrameTag("comments", src: view.Paths.Nested(data.ID, "comments"), loading: "lazy") }}
```

With `loading: "lazy"`, it loads once the visitor scrolls to it. Without JavaScript, nothing loads, so add a link if the content matters.

The server builds a whole page even for a frame. To leave out the layout when Turbo asks for the frame, name it where you declare the page.

```go
web.Page("posts/show", web.WithID((*PostsController).Show)).InFrame(func(PostPage) string { return "post" })
```

## Change several places at once {#streams}

Sometimes one click changes a row, a total and a button. Answer with a stream, which is a list of changes. Declare its template, here `comments/added.html.grail`, and load it with the controller’s other views.

```go
const added web.TurboStreamView[*CommentsController, CommentAdded] = "comments/added"
```

```grail
{% TurboStream("append", "comments") do %}
	{% render "comments/comment", data.Comment %}
{% end %}
{% TurboStream("update", "comment_count") do %}{{ Pluralize(data.Count, "comment") }}{% end %}
```

`append`, `prepend`, `before`, `after`, `replace`, `update` and `remove` act on the element with that ID. Send a refused change with status 422.

Turbo asks for a stream when it sends a form. Everybody else should still get a page.

```go
if c.WantsTurboStream() {
	return added.Render(c, CommentAdded{comment, count}, http.StatusOK), nil
}
return c.Redirect(postPath), nil
```

This only works for forms that Turbo sends. In a new application those are the ones inside a frame, and buttons from `TurboButtonTo`. Turbo’s [other mode](/guides/assets#turbo) covers the whole page.

## Show changes as they happen {#live}

With a live stream, the server tells every open page that something changed. This command adds the connection, the scripts and a table for the messages.

```bash
grail generate live
grail db:prepare
```

Streams are declared in `web/streams/streams.go`. Each is a field of `Streams`, and `New` says who may listen.

```go
Comments turbo.Stream[int64]
```

```go
s.Comments, err = live.Public[int64]("comments")
```

The `int64` is what the stream is about, here the ID of a post. So each post has listeners of its own.

A page listens with `TurboStreamFrom`, and names the frame to fetch again.

```grail
{{ TurboStreamFrom(view.Streams.Comments.For(data.ID), refresh: "comments") }}
{% TurboFrameTag("comments", refresh: "morph") do %}
	{% for comment in data.Comments %}<p>{{ comment.Body }}</p>{% end %}
{% end %}
```

The news is sent in the transaction that makes the change.

```go
err := c.DB.Transaction(ctx, func(tx record.Tx) error {
	r := domain.Comments
	if _, err := r.Create(ctx, tx, r.PostID.Set(post), r.Author.Set(author), r.Body.Set(body)); err != nil {
		return err
	}
	return c.Streams.Comments.For(post).Reload(ctx, tx, "comments")
})
```

The change and its message are saved together, or neither is. A job can do the same, with streams of its own from `streams.New(db, nil)`.

`Reload` sends no HTML. Each browser fetches the frame for itself, so everybody sees what they’re allowed to see, such as a delete button for the author alone. `refresh: "morph"` changes only what’s different, which keeps the focus and the scroll position. Keep forms outside this frame, or an update could wipe out what somebody is typing.

## Send the HTML itself {#rows}

`Reload` costs a request from every open page. When everybody sees the same and changes are frequent, send the finished HTML.

```go
const commentRow web.View[helper.Base, domain.Comment] = "comments/_comment"

err = c.Streams.Comments.For(post).Append(ctx, tx, c, "comment_list", commentRow, *comment)
```

Load the row with `c.LoadViews(commentRow)`, or sending fails and undoes the change. `comment_list` is the ID of the element around the rows.

There are also `Prepend`, `Before`, `After`, `Replace`, `Update` and `Remove`. Three rules come with this.

- Give each row an ID, so that a message that arrives twice replaces the row and doesn’t repeat it.
- The HTML must suit every listener. It can’t know who is reading, so leave out anything private.
- Use `TurboButtonTo` for a button in such a row. It sends each reader’s own form token, which `ButtonTo` and `FormWith` would fix to one person.

## Decide who may listen {#access}

`live.Public` lets anyone who opened the page listen, even after they sign out. Use `live.Private` for everything else, and give it a rule. It needs [sign-in](/guides/sign-in), to know who is asking.

```go
s.Orders, err = live.Private("orders", func(ctx context.Context, user, order int64) (bool, error) {
	o := domain.Orders
	return o.Where(o.ID.Eq(order), o.UserID.Eq(user)).Exists(ctx, db)
})
```

The rule runs when a page starts to listen and again before each delivery. Somebody who loses access stops receiving at the next change. That takes about two queries for each open page, so keep the rule simple. Return an error only when the check itself failed. It guards the stream only. The page and its buttons need their own checks.

## Know the limits {#limits}

- A page that was asleep or offline misses messages, and so does one that’s still loading. `refresh:` fetches the frame each time the page connects, so use it unless a missed change does no harm.
- A change by a worker, or by another server, arrives after a short delay, because each server looks for news at intervals.
- One server keeps 1,024 pages connected, and one address gets an eighth of those. Later pages load but don’t update.
- Each message is at most 64 KiB and lengthens the transaction it’s in. After a bulk change, send one summary.

The [turbo reference](https://github.com/mbriggs/grail/blob/main/turbo/README.md) has the settings behind these. To send data and not HTML, or to hear from the browser, write [a channel](https://github.com/mbriggs/grail/blob/main/actioncable/README.md).

## Test it {#test}

A request test sees the HTML but runs no scripts. Check there that a frame exists on both pages, and that other people’s streams are refused. For the rest, open two windows in [a browser test](/guides/testing#browser), change something in one and wait for it in the other.

Next, [add JavaScript](/guides/assets#stimulus) for what the server can’t do.
