# Build a blog with Grail

Write and publish a post on your own machine, and follow a request from the browser to your Go code and back.

## What you need {#requirements}

You need Git, Go 1.27.5 or later and a terminal on macOS or Linux. You’ll download Go modules during setup. SQLite runs inside the blog.

If you can read a Go function, you know enough to start. You’ll see how a browser request becomes a call to a Go method, and how the value that method returns ends up on the page.

## Create the blog {#create}

Grail is in development. You’ll work in two neighboring directories. One holds Grail itself. The other holds your blog.

If you already have a Grail checkout, open a terminal there. Otherwise, start in a directory where you can create both folders and run these commands.

```bash
git clone https://github.com/mbriggs/grail.git
cd grail
```

Install the `grail` command.

```bash
go install ./cmd/grail
```

If your terminal can’t find `grail` afterwards, add Go’s folder for programs to your `PATH`. It’s what `go env GOBIN` prints, or the `bin` folder in `go env GOPATH` if that’s empty.

Create the blog next to Grail. Choose a location where `../blog` doesn’t exist yet.

```bash
grail new --sqlite --module example.com/blog ../blog
cd ../blog
```

The blog is a Go module. Its packages have import paths such as `example.com/blog/web`. Its `go.mod` says where your copy of Grail is, so keep both directories in place.

Run the remaining commands from the blog directory. Inside an application, `grail` runs that application’s own `bin/grail`, which uses the version of Grail in its `go.mod`. So you can work on two applications with different versions. In a script, or where `grail` isn’t installed, call `bin/grail` yourself.

## Give each post a title and a body {#scaffold}

A reader needs a list of posts and a page for each one. As the author, you also need forms to write and revise them. Grail calls this starting set of pages and the code behind them a scaffold.

```bash
grail generate scaffold Post title:string body:text
```

Open the file ending in `_create_posts.sql` in `db/migrate`. This file is a migration, a change you can apply to the database and undo later. Look for `CREATE TABLE posts`. Each row has an ID so you can change a title without breaking a link to the post.

Both fields store text. The difference shows up in the form. Grail uses a single line for `title:string` and a text area for `body:text`.

```bash
grail db:prepare
go test ./...
```

Preparation creates `db/development.sqlite3`, runs the migration and reads the table back to generate `domain/records.gen.go`. Find the `Post` struct there. The fields come from the database, so if you need another column later, write a migration. Grail replaces this Go file when you regenerate records.

`domain` is a place to start, and it’s enough for this blog. A larger app gets [a package for each of its modules](/guides/modules), such as billing.

Look for `ok` next to `example.com/blog/web`. The generated test writes to a temporary database. Your blog is still empty.

## Publish your first post {#publish}

Start the development server. Leave it running while you work on the page.

```bash
grail server
```

Open [the list of posts](http://127.0.0.1:3000/posts). If you see the welcome page, check that the address ends in `/posts`. Keep the server on your own machine for now. Anyone who can reach it can edit the blog.

If port 3000 is busy, run `grail server --port 3001` and use `http://127.0.0.1:3001/posts`. Keep using the same port when you restart the server.

Choose **New post**. Leave the title blank, type **The herons are back.** in the body and choose **Save post**. The form should keep your sentence and ask for a title. In `domain/post/input.go`, find the line in `Input.Validate` that supplies the message.

Enter **Notes from the marsh** as the title and save again. This blog publishes every post as soon as you save it. Copy the address of the new page.

## Follow the request {#request}

Why does refreshing the page show the same post instead of publishing a second copy? Choose **Edit post** and change the body. Open your browser’s Network panel and clear the list just before you save. Look for two requests.

1. The browser submits a form to `/posts/1` if this is your first post. The form sends a POST with a hidden `_method` field set to PATCH. Grail uses that field to select the update action. After the write, the controller responds with **303 See Other** and the address of the post.
2. The browser sends a GET to that address. Refreshing repeats this read.

In `web/resources.go`, find the call to `Resources` that registers the posts controller. Then open `web/controllers/posts/posts_controller.go` and look for the method that handles the GET.

```go
func (c *PostsController) Show(ctx context.Context, id int64) (domain.Post, error) {
	return c.find(ctx, id)
}

func (c *PostsController) find(ctx context.Context, id int64) (domain.Post, error) {
	return domain.Posts.Find(ctx, c.DB, id)
}
```

The controller receives the ID from the URL. Show and Edit share the `find` method, which looks up the row by its primary key. When the lookup succeeds, the page passes that `domain.Post` to the template as `data`. Try replacing the number in the URL with an unused ID. You should get a 404. Return to the saved address.

## Make the post look like an article {#article}

Open `web/views/posts/show.html.grail`. Replace the list from `<dl>` through `</dl>` with the following markup. Keep the edit link and delete button below it.

```grail
<article>
	<h2>{{ data.Title }}</h2>
	<p style="white-space: pre-wrap">{{ data.Body }}</p>
</article>
```

Reload the page. The layout already supplies the **Posts** heading. Your title now appears as the heading of the article. The paragraph preserves the line breaks you type in the editor.

Try typing `<em>quiet</em>` in the body and saving. You should see the angle brackets on the page. Grail escapes the text you insert into HTML. To put real emphasis in a template, write the element around the expression.

The development server reads the template again when you refresh the page. When you save a Go file, it builds a new copy of the blog. If the build fails, the page shows the compiler error. Fix it, save and refresh.

## Where to go next {#next}

Stop the server with Ctrl+C. Your posts stay in the SQLite file. Run `grail server` from the blog directory whenever you want to write again.

Anyone who can open the blog can still edit it. On the next page, [add sign-in and give each post an author](/guides/blog-authors). From there you’ll add drafts, comments that appear as they’re written and new posts by email, then put the blog online.
