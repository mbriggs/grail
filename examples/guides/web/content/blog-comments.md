# Let readers answer

Put comments under each post. Readers can leave one without an account, and the author of the post can remove it.

Start with the [blog and its drafts](/guides/blog-drafts). Stop the server.

## Store the comments {#table}

A comment has a name, some text and the post it belongs to.

```bash
bin/grail generate model Comment post:references author:string body:text
```

You used `generate scaffold` for posts because they needed a page for each action. Comments live on the post’s page, so this time you only want the table.

Open the new migration. It leaves two decisions to you. A model’s columns may be empty unless you say otherwise, and a comment without a name or text is no use to anyone. The foreign key also refuses to delete a post while it has comments. Here the comments should go with it. Replace the lines for `post_id`, `author` and `body`.

```sql
    "post_id" INTEGER NOT NULL REFERENCES "posts" (id) ON DELETE CASCADE,
    "author" TEXT NOT NULL,
    "body" TEXT NOT NULL,
```

```bash
bin/grail db:migrate
```

`domain/records.gen.go` now has a `Comment` type and a `Comments` table to go with it.

## Decide what a comment needs {#input}

The scaffold wrote an `Input` type for posts. Write a smaller one for comments. Save it as `domain/comment/input.go`.

```go
package comment

import (
	"example.com/blog/domain"
	"github.com/mbriggs/grail/model"
)

type Input struct {
	Author string `form:"author" label:"Your name"`
	Body   string `form:"body" label:"Comment" control:"textarea"`
}

func (in Input) Validate() model.Errors[domain.Comment] {
	var errs model.Errors[domain.Comment]
	errs.Require(domain.Comments.Author, in.Author, "Tell us your name.")
	errs.Require(domain.Comments.Body, in.Body, "Write a comment first.")
	if len(in.Body) > 5000 {
		errs.Add(domain.Comments.Body, "Keep it under 5,000 characters.")
	}
	return errs
}
```

The tags name each field and its label. `Validate` collects every mistake, so the reader sees them all at once, each beside its own field.

## Give the page more to show {#page}

The post page has only shown a post until now. It also needs the comments and an empty form. In `web/controllers/posts/posts_controller.go`, import `example.com/blog/domain/comment` and add this type below `PostsController`.

```go
// PostPage is the data for web/views/posts/show.html.grail.
type PostPage struct {
	domain.Post
	Comments []domain.Comment
	Form     web.Form[domain.Comment]
}
```

Two actions will show this page. `Show` does, and so does a comment that needs correcting. Delete the `show :=` line inside `Actions` and put these below `postForms`.

```go
var commentFields = web.RecordForm[domain.Comment, comment.Input]("comment")
var show = web.Page("posts/show", web.WithID((*PostsController).Show))
```

Replace `Show` with these three methods. The first is your old `Show` under a new name.

```go
func (c *PostsController) read(ctx context.Context, id int64) (domain.Post, error) {
	row, err := c.visible().Where(domain.Posts.ID.Eq(id)).Take(ctx, c.DB)
	if err != nil {
		return domain.Post{}, err
	}
	return *row, nil
}

func (c *PostsController) page(ctx context.Context, post domain.Post, form web.Form[domain.Comment]) (PostPage, error) {
	r := domain.Comments
	comments, err := r.Where(r.PostID.Eq(post.ID)).Order(r.ID.Asc()).All(ctx, c.DB)
	return PostPage{post, comments, form}, err
}

func (c *PostsController) Show(ctx context.Context, id int64) (PostPage, error) {
	post, err := c.read(ctx, id)
	if err != nil {
		return PostPage{}, err
	}
	form, _ := commentFields(c.Paths.Nested(id, "comments").Form(0), domain.Comment{}, nil)
	return c.page(ctx, post, form)
}
```

## Save a comment {#save}

Add the action that receives the form.

```go
func (c *PostsController) Comment(ctx context.Context, id int64) (web.Response, error) {
	post, err := c.read(ctx, id)
	if err != nil {
		return nil, err
	}
	f, in := commentFields(c.Paths.Nested(id, "comments").Form(0), domain.Comment{}, c.Request)
	saved, err := f.Save(in.Validate(), func() error {
		r := domain.Comments
		_, err := r.Create(ctx, c.DB, r.PostID.Set(id), r.Author.Set(in.Author), r.Body.Set(in.Body))
		return err
	})
	if err != nil {
		return nil, err
	}
	if saved {
		return c.RedirectWithNotice(c.Paths.Show(id), "Thanks for your comment."), nil
	}
	page, err := c.page(ctx, post, f)
	if err != nil {
		return nil, err
	}
	return show.Render(c, page, 422), nil
}
```

It starts with `read`, which uses the `visible` rule from the last page. Nobody can comment on a draft they can’t open.

After that there are two ways out. If the comment is fine, `f.Save` stores it and the browser goes back to the post. The redirect matters. Without it, refreshing the page would send the comment again. If something is missing, the reader gets the same page with status 422, their text still in the form and a message beside the field.

Removing a comment is up to the author of the post.

```go
func (c *PostsController) RemoveComment(ctx context.Context, id int64) (web.Response, error) {
	row, err := domain.Comments.Find(ctx, c.DB, id)
	if err != nil {
		return nil, err
	}
	post, err := c.find(ctx, row.PostID)
	if err != nil {
		return nil, err
	}
	if _, err := domain.Comments.Destroy(ctx, c.DB, row.ID); err != nil {
		return nil, err
	}
	return c.RedirectWithNotice(c.Paths.Show(post.ID), "Comment removed."), nil
}
```

`find` only finds the author’s own posts, so it answers the question “may you do this?” as well as “which post is it?”

Connect both actions. Replace the `Member` line.

```go
Member: web.Custom[*PostsController]{
	"POST publish":                  web.WithID((*PostsController).Publish),
	"POST comments":                 web.WithID((*PostsController).Comment),
	"DELETE comments/{comment_id}": web.WithPathID("comment_id", (*PostsController).RemoveComment),
},
```

Readers have no account, so `Comment` must skip sign-in as well. In `Filters`, replace the `Skip` line.

```go
{Skip: "sign_in", Only: []string{"Index", "Show", "POST comments"}},
```

You didn’t add `RemoveComment`, so it asks for sign-in like every other action.

## Show them under the post {#view}

In `web/views/posts/show.html.grail`, `data` is now a `PostPage`. It embeds the post, so `data.Title` still works. `Owns` wants the post itself, so change `view.Owns(data)` to `view.Owns(data.Post)`. Then add this at the end of the file.

```grail
<section>
	<h2>Comments</h2>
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
	{% FormWith(data.Form) do |f| %}
		{{ f.Rows() }}
		{{ f.Submit("Post comment") }}
	{% end %}
</section>
```

Start the server and open a published post in a private window. Post a comment with no text. The page comes back with **Write a comment first.** and the name you typed. Fill it in and post again. Then sign in as the post’s author and remove it.

Try a comment containing `<script>alert(1)</script>`. You see the text on the page, and nothing runs. Grail escapes everything a template prints unless you say otherwise, so a stranger’s comment can’t run code in your readers’ browsers.

## Test it {#test}

Save this as `web/blog_comments_test.go`.

```go
package web_test

import (
	"net/url"
	"testing"

	"example.com/blog/domain"
	"example.com/blog/web"
	"github.com/mbriggs/grail/web/webtest"
)

func TestReaderComments(t *testing.T) {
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
	comments := path + "/comments"

	// A guest can't comment on a draft.
	words := url.Values{"comment[author]": {"Cy"}, "comment[body]": {"Saw two <b>today</b>."}}
	words.Set("authenticity_token", reader.GetToken("/session/new"))
	reader.Post(comments, words, 404)
	ada.Press(path, "Publish", nil, 303)

	rejected := reader.Submit(path, comments, url.Values{"comment[author]": {"Cy"}}, 422)
	webtest.AssertText(t, rejected, "Write a comment first.")
	webtest.AssertText(t, rejected, "Herons")
	webtest.AssertControlValue(t, rejected, "comment[author]", "Cy")

	reader.Submit(path, comments, words, 303)
	webtest.AssertText(t, reader.Get(path, 200), "Saw two <b>today</b>.")

	row, err := domain.Comments.First(t.Context(), db)
	if err != nil {
		t.Fatal(err)
	}
	remove := url.Values{"_method": {"DELETE"}, "authenticity_token": {ben.GetToken("/posts/new")}}
	ben.Post(comments+"/1", remove, 404)
	ada.Press(path, "Remove", nil, 303)
	if left, err := domain.Comments.Where(domain.Comments.ID.Eq(row.ID)).Exists(t.Context(), db); err != nil || left {
		t.Fatal("the comment is still there", err)
	}
}
```

`AssertText` compares what a reader sees. If the page had treated `<b>` as HTML, the words would be there but the angle brackets wouldn’t, and the test would fail.

```bash
go test ./...
```

In `Comment`, change `c.read(ctx, id)` to `domain.Posts.Find(ctx, c.DB, id)` and run the tests. A guest’s comment on a draft now goes through, with `returned 303, want 404`. Put `c.read` back.

A blog that anyone can comment on also attracts spam. You’ll limit how often one visitor can post when you [put the blog online](/guides/blog-deploy). First, make new comments [appear without a refresh](/guides/blog-live).
