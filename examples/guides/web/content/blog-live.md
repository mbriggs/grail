# Show new comments as they arrive

Two people reading the same post should see each other’s comments without refreshing. Add live updates, then test them with two browser windows.

Start with the [blog and its comments](/guides/blog-comments). Stop the server.

## Install live updates {#install}

```bash
bin/grail generate live
bin/grail db:prepare
go mod tidy
```

Until now the browser has asked and the server has answered. A live page also keeps a connection open, so the server can tell it that something changed. The generator adds the route for that connection, a small script, and a table that holds each message until it’s delivered.

## Declare a stream {#stream}

A stream says who hears about what. Here, everyone reading a post should hear about its comments. In `web/streams/streams.go`, add a field to `Streams`.

```go
Comments turbo.Stream[int64]
```

The `int64` is the ID of the post. At the end of `New`, replace `return s, nil`.

```go
s.Comments, err = live.Public[int64]("comments")
return s, err
```

`Public` means anyone who could open the page may listen. That fits here, because published comments are public. Use `live.Private` for pages that only some people may see. It takes a rule and checks it again before every delivery.

## Send a message with the change {#send}

In `web/controllers/posts/posts_controller.go`, add a method that makes a change and announces it.

```go
// changeComments runs a write and tells everyone reading the post.
func (c *PostsController) changeComments(ctx context.Context, post int64, write func(record.Tx) error) error {
	return c.DB.Transaction(ctx, func(tx record.Tx) error {
		if err := write(tx); err != nil {
			return err
		}
		return c.Streams.Comments.For(post).Reload(ctx, tx, "comments")
	})
}
```

A transaction makes several changes count as one. Either the comment and its message are both saved, or neither is. Nobody is told about a comment that wasn’t saved, and a saved comment can’t go unannounced because the server stopped in between.

Use it in `Comment`. Replace the call to `f.Save`.

```go
saved, err := f.Save(in.Validate(), func() error {
	return c.changeComments(ctx, id, func(tx record.Tx) error {
		r := domain.Comments
		_, err := r.Create(ctx, tx, r.PostID.Set(id), r.Author.Set(in.Author), r.Body.Set(in.Body))
		return err
	})
})
```

The write now goes through `tx`, not `c.DB`. Anything you send to `c.DB` in there would happen outside the transaction. `bin/grail lint` points it out if you forget.

Removing a comment is a change too. In `RemoveComment`, replace the line that calls `Destroy` and the two lines after it.

```go
err = c.changeComments(ctx, post.ID, func(tx record.Tx) error {
	_, err := domain.Comments.Destroy(ctx, tx, row.ID)
	return err
})
if err != nil {
	return nil, err
}
```

## Listen on the page {#listen}

In `web/views/posts/show.html.grail`, wrap the list of comments and leave the form outside. Replace everything from `{% for comment in data.Comments %}` to its `{% end %}`.

```grail
{{ TurboStreamFrom(view.Streams.Comments.For(data.ID), refresh: "comments", refresh_path: view.Paths.Show(data.ID)) }}
{% TurboFrameTag("comments", refresh: "morph") do %}
	<div data-turbo="false">
		{% for comment in data.Comments %}
			<article>
				<h3>{{ comment.Author }}</h3>
				<p style="white-space: pre-wrap">{{ comment.Body }}</p>
				{% if view.Owns(data.Post) %}
					{{ ButtonTo("Remove", view.Paths.Nested(data.ID, "comments").Show(comment.ID), method: "delete") }}
				{% end %}
			</article>
		{% else %}
			<p>No comments yet.</p>
		{% end %}
	</div>
{% end %}
```

- `TurboStreamFrom` opens the connection and listens to this post.
- `TurboFrameTag` marks the part of the page to fetch again. The message carries no HTML, only the news that something changed. Each browser then fetches the list for itself, so the author gets the **Remove** buttons and readers don’t.
- The form stays outside. A new comment never wipes out what someone else is typing.
- `data-turbo="false"` keeps **Remove** an ordinary button that loads the whole page.

Start the server. Open a published post in two windows and comment in one. The comment appears in the other.

## Test it in two browsers {#test}

The tests so far read HTML. They don’t run a script or hold a connection open, so they can’t tell you whether this works. For that you need a real browser. This part needs [Node.js](https://nodejs.org).

```bash
bin/grail generate browser
npm --prefix browser install
npm --prefix browser exec playwright install chromium
```

Save this as `browser/comments.spec.ts`.

```javascript
import { expect, test } from "./app"

test("a reader sees a new comment without refreshing", async ({ page, browser }) => {
  await page.goto("/posts/new")
  await page.getByLabel("Title").fill("Herons")
  await page.getByLabel("Body").fill("They are back.")
  await page.getByRole("button", { name: "Save post" }).click()
  await page.getByRole("button", { name: "Publish" }).click()
  await expect(page.getByText("No comments yet.")).toBeVisible()

  const guest = await browser.newPage()
  await guest.goto(page.url())
  await expect(guest.getByRole("button", { name: "Publish" })).toHaveCount(0)
  await guest.getByLabel("Your name").fill("Cy")
  await guest.getByLabel("Comment").fill("Saw two today.")
  await guest.getByRole("button", { name: "Post comment" }).click()

  await expect(page.getByText("Saw two today.")).toBeVisible()
  await page.getByRole("button", { name: "Remove" }).click()
  await expect(guest.getByText("No comments yet.")).toBeVisible()
  await guest.close()
})
```

```bash
bin/browser
```

`page` is the author, already signed in. `guest` is a second browser without a session. The author never reloads, so the test passes only if the message arrives. Each test starts your real server with a database of its own, and it also fails if a script throws an error.

In `changeComments`, replace the last line with `return nil` and run it again. The comment is saved, but the author’s page keeps saying **No comments yet.** Restore the line, then run everything.

```bash
go test ./...
bin/grail lint
```

Next, tell people about a post when they aren’t on the page at all, [by email](/guides/blog-subscribers).
