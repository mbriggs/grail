# Errors and logs

Turn errors into answers, find out what went wrong, and choose what to log.

## Return errors {#return}

An action returns its error, and the error decides the answer.

```go
func (c *PostsController) Show(ctx context.Context, id int64) (domain.Post, error) {
	return domain.Posts.Find(ctx, c.DB, id)
}
```

A missing record is a 404, and a request that can’t be read is a 400. Anything Grail doesn’t know is a 500 and an entry in the log. [Controllers](/guides/controllers#errors) has the whole list, and shows how to answer errors of your own.

In production, the visitor never sees the text of an error.

A panic in an action or its page is a 500 and an entry in the log too. Still, return an error for anything you expect could go wrong, because a `Rescue` never sees a panic. If part of a `web.Stream` has gone out already, or the panic is in a handler that isn’t a controller, the connection closes instead.

Add words when you pass an error on, with `%w` so that Grail still recognizes it. Say what you were doing.

```go
if err != nil {
	return fmt.Errorf("load the post's tags: %w", err)
}
```

Use one `%w` and not two. An error with several causes is always a 500, even if one of them is a missing record.

Don’t log an error and return it too. It would be in the log twice.

## Read the error page {#page}

While you develop, an unexpected error opens a page with its message, your code around the line, and what the request sent. Passwords, cookies and other values with a private name are hidden.

- For a **panic**, the trace lists the functions of your application that led to it. Select one to see its code.
- For a **returned error**, Go doesn’t record where it began. The page shows the action that returned it. That’s why words added with `%w` help.
- For an error that wraps others, the **error chain** shows each step, with the Go code that checks for it.
- For an address without a route, the page lists similar ones.

File names open in your editor if `VISUAL`, `EDITOR` or `GRAIL_EDITOR` names one that Grail knows, such as `code` or `zed`. **Copy for AI** copies all of it as text, including your source, so look through it before you share it.

Only a browser on your own computer sees this page. Scripts and other devices get the same answer as in production.

## Read the log {#log}

Grail writes to the log with Go’s `log/slog`. An unexpected error is one line with its type, the route and a request ID. Requests that went well aren’t logged.

The line leaves out the error’s message, because it can hold what somebody typed. It does name the types inside the error, and the database’s own error code. On your own computer, you can ask for it.

```bash
grail server --debug-errors
```

Each answer carries its request ID in the `X-Request-ID` header. If a visitor can tell you that ID, search the log for it. Jobs that were queued by a request keep the ID too.

Write lines of your own for events that you’d look for later. Name the event, and add values by name. The request ID ties it to the other lines.

```go
slog.InfoContext(ctx, "post published", "post_id", post.ID, "request_id", web.RequestID(ctx))
```

Leave out email addresses, tokens and whatever people write. Logs are copied to more places than the database.

The log is plain text. To get JSON, or to see `slog.Debug` lines too, set Go’s default logger at the start of `main`.

```go
slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelDebug})))
```

## Report without failing {#report}

Some errors shouldn’t stop a visitor. If an old number will do while another service is away, report the error and go on.

```go
price, err := c.Rates.Today(ctx)
if err != nil {
	report.Send(ctx, err, report.Options{})
	price = lastKnown
}
```

It’s recorded as a warning, with the same request ID. If you return the error, don’t report it as well.

`Fields` in the options adds what helps you find the cause. Subscribers get them. The log doesn’t show them, in case they’re private.

```go
report.Send(ctx, err, report.Options{Fields: report.Fields{"shop_id": strconv.FormatInt(shop.ID, 10)}})
```

## Send errors to another service {#services}

A subscriber gets each report, beside the log. This one leaves out the warnings.

```go
ctx = report.WithSubscriber(ctx, "tracker", func(ctx context.Context, e report.Event) {
	if e.Handled {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	tracker.Capture(ctx, e.Err, e.Stack, e.Fields)
})
```

The visitor waits for it, so it needs the time limit. It also runs for several requests at once, and it receives the whole error, so only send that to a service that may see your users’ data.

For the web server, the context belongs in `BaseContext` of the `http.Server` in `main.go`. For jobs, it’s the one you give the worker. [Production](/guides/production#errors) shows both, with a subscriber that posts to a chat.

## Show your own pages {#pages}

Without a page of yours, a visitor reads one plain sentence. Put two complete HTML files beside `web/routes.go` and give them to `web.App`.

```go
//go:embed not_found.html
var notFound string

//go:embed failed.html
var failed string
```

```go
web.App{NotFound: notFound, InternalServerError: failed}
```

Both are for the pages people open in a browser. While you develop, an address without a route shows Grail’s own page instead. They’re sent as they are, without your layout, because the layout could be what failed. Say what the visitor can do next, and keep styles inside the file.

Inside a [Turbo frame](/guides/updates), such a page only leaves the words “Content missing”, because it doesn’t have that frame. If the visitor was waiting for it, show the whole page instead. The frame sends an event for that. For a frame that only refreshes itself in the background, leave out the second line, so that it keeps what it had.

```js
frame.addEventListener("turbo:frame-missing", event => {
  event.preventDefault()
  event.detail.visit(event.detail.response)
})
```

## Find what’s wrong {#debug}

- **Look at the data.** Open the database with its own program, such as `sqlite3 db/development.sqlite3`.
- **Print a value.** `slog.Info("here", "title", post.Title)` shows up in the terminal. Take it out again before you commit.
- **See which route answered.** `grail routes GET /posts/5` prints the controller and its line.
- **Reproduce it in a test.** A test sends the same request again and again, and stays behind when you’re done. `go test ./web -run TestPosts -v` prints what `t.Log` writes.
- **Stop inside the code.** Go’s debugger, [Delve](https://github.com/go-delve/delve), works on a test: `dlv test ./web -- -test.run TestPosts`.
- **Ask why it’s slow.** Count the queries first. [Queries](/guides/find-records#preload) shows the usual cause.

## When a job fails {#jobs}

A job has no visitor. Its error is saved with the job, and it’s tried again or given up as [its rules](/guides/jobs) say. One that gives up is reported once, with its queue and ID. An attempt that will be tried again isn’t, so a short outage doesn’t flood you.

Next, see [the commands](/guides/commands) that come with Grail.
