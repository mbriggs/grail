# Give each post an author

So far anyone who opens the blog can edit it. Add sign-in, then let each author change only the posts they wrote.

Start with the [blog](/guides/getting-started) and at least one saved post. Stop the server with Ctrl+C.

## Add sign-in {#sign-in}

```bash
bin/grail generate authentication
bin/grail db:prepare
go test ./...
```

The generator adds two tables. `users` holds an email address and a password digest. `sessions` records who is signed in, so signing out ends a session on the server too. The controllers and pages it writes belong to your blog, and you can edit them. The tests still pass because the generated tests now sign in first.

Create an author. Use 12 characters or more. The terminal doesn’t show the password as you type.

```bash
go run ./cmd/create-user ada@example.org
```

Run `bin/grail server` and open your post. You get the sign-in page.

Why does the post need sign-in when you didn’t touch its controller? Every controller in the blog embeds `ApplicationController`. Open `web/controllers/application_controller.go` and find its `Filters` method at the end. A filter runs before an action and can answer in its place. `session` finds out who is visiting and sets `UserID`. `sign_in` sends a guest to the sign-in page.

A new page is therefore private until you say otherwise. If you forget, a reader sees a sign-in page. They don’t get an edit form.

## Let readers in {#readers}

Readers need the list and the posts. Add this method at the end of `web/controllers/posts/posts_controller.go`.

```go
func (*PostsController) Filters() web.Filters[*PostsController] {
	return web.Filters[*PostsController]{
		{Skip: "sign_in", Only: []string{"Index", "Show"}},
	}
}
```

The posts controller skips one filter for two actions. `session` still runs for them, so these pages know who is signed in.

Open the post in a private browser window. You can read it. Choose **Edit post** and sign in as Ada. Grail takes you back to the form you asked for.

Sign-in answers one question, who is this? It doesn’t decide what they may do. Create a second account with `go run ./cmd/create-user ben@example.org` and sign in as Ben in another browser. Ben can rewrite Ada’s post.

## Record who wrote a post {#owner}

A post has to say whose it is before the blog can check. Stop the server and generate a migration.

```bash
bin/grail generate migration AddUserToPosts user:references
```

Open the new file in `db/migrate`. `NOT NULL` would fail here, because the posts you already have get no author. Replace the `ALTER TABLE` line above the divider with these two.

```sql
ALTER TABLE "posts" ADD COLUMN "user_id" INTEGER REFERENCES "users" (id);
UPDATE "posts" SET "user_id" = (SELECT min(id) FROM "users");
```

The first statement adds a column that may be empty. The second gives your existing posts to the first account you created. The foreign key makes sure every author exists.

```bash
bin/grail db:migrate
```

Look at `Post` in `domain/records.gen.go`. It now has `UserID *int64`. A pointer is how Go says that the column can be empty.

Next, save the author with the post. Make three changes in `domain/post/input.go`. Add this field at the top of `Input`.

```go
UserID int64 // From the session. Without a form tag, no form can change it.
```

Set the column at the top of `apply`.

```go
row.UserID = &in.UserID
```

In `Save`, replace the line that loads the post.

```go
row, err := domain.Posts.Where(domain.Posts.ID.Eq(id), domain.Posts.UserID.Eq(in.UserID)).First(ctx, tx)
```

Why not put the author in the form as a hidden field? Anyone can change a hidden field before sending it. The other fields carry a `form` tag, which allows the browser to fill them in. `UserID` has none, so only your code can.

## Check it on every change {#check}

In `web/controllers/posts/posts_controller.go`, import `github.com/mbriggs/grail/record`. Replace `find` with these two methods.

```go
// own holds the posts of the signed-in author. Start every change here, so one
// author cannot reach another's post.
func (c *PostsController) own() record.Collection[domain.Post] {
	return domain.Posts.Where(domain.Posts.UserID.Eq(c.UserID))
}

func (c *PostsController) find(ctx context.Context, id int64) (domain.Post, error) {
	row, err := c.own().Where(domain.Posts.ID.Eq(id)).Take(ctx, c.DB)
	if err != nil {
		return domain.Post{}, err
	}
	return *row, nil
}
```

The edit form loads its post with `find`, so it now opens only for the author. Reading is still for everyone. In `Show`, replace the `return` line.

```go
return domain.Posts.Find(ctx, c.DB, id)
```

In `save`, set the author right after the line that calls `postFields`.

```go
in.UserID = c.UserID
```

In `Destroy`, replace the first line.

```go
_, err := domain.Posts.DestroyWhere(ctx, c.DB, c.own(), id)
```

Each query asks for a post with this ID **and** this author. Ben’s request for Ada’s post finds no row, and Grail answers 404, just as it does for a post that never existed.

The buttons should follow the same rule. Add this method to the controller.

```go
// Owns reports whether the signed-in author wrote the post.
func (c *PostsController) Owns(post domain.Post) bool {
	return post.UserID != nil && *post.UserID == c.UserID
}
```

In `web/views/posts/show.html.grail`, replace the edit link and the delete button. A template reaches the controller’s methods through `view`.

```grail
{% if view.Owns(data) %}
	{{ LinkTo("Edit post", view.Paths.Edit(data.ID)) }}
	{{ ButtonTo("Delete post", view.Paths.Show(data.ID), method: "delete") }}
{% end %}
```

Hiding a button only keeps the page tidy. The queries keep Ben out, because he can send the same request without the button.

## Try to break in {#test}

You could check this by hand with two browsers. A test does it every time you change the blog. Save this as `web/authors_test.go`.

```go
package web_test

import (
	"net/url"
	"testing"

	"example.com/blog/domain"
	"example.com/blog/web"
	"example.com/blog/web/controllers"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/web/webtest"
)

// signedIn creates an author and returns a browser that has their session.
func signedIn(t *testing.T, db record.DB, reader *webtest.Session, email string) *webtest.Session {
	t.Helper()
	const password = "a long password"
	if _, err := domain.CreateUser(t.Context(), db, email, password); err != nil {
		t.Fatal(err)
	}
	token, err := domain.SignIn(t.Context(), db, email, password, "")
	if err != nil {
		t.Fatal(err)
	}
	client := reader.NewSession()
	client.SetSession(controllers.SessionCookie, token)
	return client
}

func TestAuthors(t *testing.T) {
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
	ada.Get(path+"/edit", 200)
	webtest.AssertText(t, ben.Get(path, 200), "Herons")

	ben.Get(path+"/edit", 404)
	token := ben.GetToken("/posts/new")
	ben.Post(path, url.Values{
		"authenticity_token": {token}, "_method": {"PATCH"},
		"post[title]": {"Ducks"}, "post[body]": {"Mine now."},
	}, 404)
	ben.Post(path, url.Values{"authenticity_token": {token}, "_method": {"DELETE"}}, 404)
	webtest.AssertText(t, reader.Get(path, 200), "Herons")
}
```

`reader`, `ada` and `ben` are three browsers with their own cookies. `Submit` opens a page, fills in its form and sends it, as Ada would. Ben gets no form for Ada’s post, so the test sends his requests directly with `Post`. It takes a token from a page he can open, because without one the form protection would refuse him first and the test wouldn’t reach your check.

```bash
go test -count=1 -v ./web -run '^TestAuthors$'
```

Now see what the check is worth. In `Destroy`, change the first line back to `_, err := domain.Posts.Destroy(ctx, c.DB, id)` and guess what the test will say before you run it. It reports `returned 303, want 404`. Ben deleted the post. Restore the line with `c.own()` and run every test.

```bash
go test ./...
```

You have a blog with several authors that anyone can read. The next page lets an author [work on a post before readers see it](/guides/blog-drafts).
