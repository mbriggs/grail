# Keep a draft until it’s ready

Right now a post goes public the moment you save it. Give authors a private draft and a Publish button.

Start with the [blog and its two authors](/guides/blog-authors). Stop the server.

## Decide what a draft is {#column}

You could add a `published` checkbox. A time tells you more. If it’s empty, the post is a draft. If it’s set, you know when readers first saw the post, and you can sort by it.

```bash
grail generate migration AddPublishedAtToPosts published_at:datetime
```

Your readers have already seen the posts you wrote, so those shouldn’t turn into drafts. Open the migration and add this line below `ALTER TABLE`.

```sql
UPDATE "posts" SET "published_at" = "created_at";
```

```bash
grail db:migrate
```

Below the divider is the `DROP COLUMN` that undoes it. Run `grail db:rollback`, then `grail db:migrate`, to see both directions work before other people depend on this change.

The form doesn’t change. A new column doesn’t appear in `Input` by itself, so nobody can publish a post by adding a field to a request.

## Choose who sees what {#visible}

A post is visible if it’s published or if it’s yours. Write that rule once. Add this below `own` in `web/controllers/posts/posts_controller.go`.

```go
// visible holds the posts that this visitor may read.
func (c *PostsController) visible() record.Collection[domain.Post] {
	p := domain.Posts
	return p.Where(p.PublishedAt.IsNotNull().Or(p.UserID.Eq(c.UserID)))
}
```

A guest has `UserID` 0. No account has that ID, so for a guest only the first half can be true.

`Index` and `Show` both start from it. Replace the two methods.

```go
func (c *PostsController) Index(ctx context.Context) (record.RowPage[domain.Post], error) {
	newest := c.visible().Order(domain.Posts.PublishedAt.Desc(), domain.Posts.ID.Desc())
	return newest.ReadPage(ctx, c.DB, c.PageNumber(), 50)
}

func (c *PostsController) Show(ctx context.Context, id int64) (domain.Post, error) {
	row, err := c.visible().Where(domain.Posts.ID.Eq(id)).Take(ctx, c.DB)
	if err != nil {
		return domain.Post{}, err
	}
	return *row, nil
}
```

`visible` returns a query that hasn’t run yet. `Order` and `Where` add to it, and `ReadPage` or `Take` sends it to the database. The list now starts with the post published last, 50 to a page.

## Add a Publish button {#publish}

A scaffold has seven actions, and publishing isn’t one of them. Import `time` in the controller and add an action of your own.

```go
func (c *PostsController) Publish(ctx context.Context, id int64) (web.Response, error) {
	post, err := c.find(ctx, id)
	if err != nil {
		return nil, err
	}
	p := domain.Posts
	_, err = p.Where(p.ID.Eq(post.ID), p.PublishedAt.IsNull()).UpdateAll(ctx, c.DB, p.PublishedAt.Set(time.Now()))
	if err != nil {
		return nil, err
	}
	return c.RedirectWithNotice(c.Paths.Show(id), "Post published."), nil
}
```

`find` looks only among the author’s own posts, so Ben can’t publish Ada’s draft. The update asks for a post that has no time yet. If Ada double-clicks the button, the second request changes nothing and the first time stays.

Connect the action to a URL. Add this line at the top of the `web.Methods` list.

```go
Member: web.Custom[*PostsController]{"POST publish": web.WithID((*PostsController).Publish)},
```

`Member` means that the action is about one post, so its URL is `POST /posts/{id}/publish`. It’s a POST because it changes something. Browsers and search engines follow links freely, and following a link shouldn’t publish anything. Run `grail routes posts` to see it in the list.

In `web/views/posts/show.html.grail`, add the button just inside `{% if view.Owns(data) %}`.

```grail
{% if data.PublishedAt == nil %}{{ ButtonTo("Publish", view.Paths.Nested(data.ID, "publish")) }}{% end %}
```

In `web/views/posts/index.html.grail`, mark the drafts in the author’s list. Replace the `for` line.

```grail
{% for row in data.Rows %}<li>{{ LinkTo(row.Title, view.Paths.Show(row.ID)) }}{% if row.PublishedAt == nil %} (draft){% end %}</li>
```

Start the server and write a post as Ada. The list says **(draft)**. Open the same address in a private window and you get “404 page not found”. Publish the post and reload the private window.

## Test the rule {#test}

Save this as `web/drafts_test.go`. It uses `signedIn` from the last page.

```go
package web_test

import (
	"net/url"
	"testing"

	"example.com/blog/web"
	"github.com/mbriggs/grail/web/webtest"
)

func TestDrafts(t *testing.T) {
	db := requestDB(t)
	handler, err := web.Routes(db)
	if err != nil {
		t.Fatal(err)
	}
	reader := webtest.New(t, handler, "https://blog.example")
	ada := signedIn(t, db, reader, "ada@example.org")
	ben := signedIn(t, db, reader, "ben@example.org")

	post := url.Values{"post[title]": {"Herons"}, "post[body]": {"They are back."}}
	path := ada.Submit("/posts/new", "/posts", post, 303).Header().Get("Location")
	webtest.AssertText(t, ada.Get("/posts", 200), "(draft)")
	reader.Get(path, 404)
	ben.Get(path, 404)
	token := ben.GetToken("/posts/new")
	ben.Post(path+"/publish", url.Values{"authenticity_token": {token}}, 404)

	ada.Press(path, "Publish", nil, 303)
	webtest.AssertText(t, reader.Get("/posts", 200), "Herons")
	webtest.AssertText(t, ben.Get(path, 200), "They are back.")
}
```

`Press` finds a button by the words on it, so the test fails if the button is missing or goes to the wrong place.

```bash
go test -count=1 -v ./web -run '^TestDrafts$'
```

In `Show`, change `c.visible()` to `domain.Posts` and run it again. The list still hides the draft, but the test reports `returned 200, want 404`. A reader who guesses the address would see it. Put `c.visible()` back.

Now run every test.

```bash
go test ./...
```

`TestAuthors` from the last page fails with `returned 404, want 200`. Ada saves a post there and Ben reads it straight away, which was right until you added drafts. The rule changed, so the test has to change too. In `web/authors_test.go`, publish the post before Ben opens it. Add this line below the one that sets `path`.

```go
ada.Press(path, "Publish", nil, 303)
```

Run the tests again. They pass.

Anyone can now read what you publish. The next page lets them [answer with a comment](/guides/blog-comments).
