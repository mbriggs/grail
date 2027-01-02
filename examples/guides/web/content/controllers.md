# Controllers

Read a request, do the work, and choose what to send back.

## Read a controller {#basics}

A controller is a struct with a method for each action. `Actions` says which method answers which request.

```go
type PostsController struct {
	controllers.ApplicationController
}

func Actions(app controllers.ApplicationController) web.Actions {
	c := PostsController{ApplicationController: app}
	c.Paths = web.Paths("/posts")
	index := web.Page("posts/index", (*PostsController).Index)
	c.LoadViews(index)
	return web.BindActions(c, web.Methods[*PostsController]{
		Index:   index.Run,
		Destroy: web.WithID((*PostsController).Destroy),
	}, web.HTMLOnly)
}

func (c *PostsController) Index(ctx context.Context) (record.RowPage[domain.Post], error) {
	return domain.Posts.Order(domain.Posts.ID.Desc()).ReadPage(ctx, c.DB, c.PageNumber(), 50)
}

func (c *PostsController) Destroy(ctx context.Context, id int64) (web.Response, error) {
	if _, err := domain.Posts.Destroy(ctx, c.DB, id); err != nil {
		return nil, err
	}
	return c.RedirectWithNotice(string(c.Paths), "Post deleted."), nil
}
```

There are two kinds of action. `Index` returns data, and `web.Page` puts it into `web/views/posts/index.html.grail`. `Destroy` returns a response, because it has no page.

Each request gets its own copy of the controller, so an action or filter can set its fields. The copy is shallow. A map or pointer that you set in `Actions` is shared by all requests, and must be safe to use from several at once.

This controller lets its visitor delete any post. If people may only change their own, [say so in the query](/guides/sign-in#own).

Keep controllers short. Rules about your data belong in `domain`, or in the [module](/guides/modules) that has the table. Jobs and commands can use them there too.

## Create one {#create}

| To get | Run |
| --- | --- |
| A table with its pages and forms | `grail generate scaffold Post title:string` |
| Pages for a table that exists | `grail generate controller Posts --from posts title` |
| Pages without a table | `grail generate controller Reports Overview` |
| Actions that answer a script with JSON | `grail generate controller Devices --json Create` |

Each adds its [routes](/guides/routes) and a test.

## Read the request {#request}

Each part of a request has its own place, and values from the address never mix with values from a form.

| You need | Read it with |
| --- | --- |
| The ID in the address | `web.WithID`, or `web.PathID(c.Request, "post_id")` |
| A value after the `?` | `c.Query.Get("order")` |
| One value from a form | `web.ParamText(c.Request, "code")`, `web.ParamInt64(c.Request, "count")` |
| A whole form | [A form](/guides/forms), or `web.Permitted` |
| JSON from a script | `web.ReadJSON` |
| An uploaded file | `web.OpenFile`, as in [Files](/guides/files) |
| A header | `c.Request.Header.Get("Accept-Language")` |
| The visitor’s IP address | `web.RemoteIP(c.Request)` |

`ParamText` and `ParamInt64` return an error if the value is missing, repeated or the wrong kind. Return that error, and the visitor gets a 400. `c.Query.Get` has no such check, so treat what it gives you as something a stranger typed.

Never copy a whole form into a record. Somebody could add a field named `admin`. Forms and `web.Permitted` only read the fields you list.

## Choose the answer {#answer}

An action returns one of these.

| Return | The visitor gets |
| --- | --- |
| Data, from an action bound with `web.Page` | That page |
| `web.Render(c, entry, data, 422)` | A page, with the status you choose |
| `c.Redirect(path)` | Another page |
| `c.RedirectWithNotice(path, "Saved.")` | Another page, with a message |
| `web.RenderJSON(value, 200)` | JSON |
| `web.RenderText("Done.", 200)` | Plain text |
| `web.Head(204)` | Only a status |
| `web.Stream(func(w http.ResponseWriter) { … })` | Whatever you write, such as a large file |
| An error | An error page |

Nothing is sent until the action and its filters have finished. If one of them fails, the visitor gets the error and not half a page. `Stream` also waits for them, but then its bytes leave as you write them, so a failure halfway can’t be taken back. Open what it needs inside its function, since a transaction around the action is over by then.

Use `web.Render` when one action can show different pages. Declare each page with the type of its data, and add it to `c.LoadViews`.

```go
const lookup web.View[*PostsController, string] = "posts/lookup"

func (c *PostsController) Find(ctx context.Context) (web.Response, error) {
	title, err := web.ParamText(c.Request, "title")
	if err != nil {
		return nil, err
	}
	post, err := domain.Posts.Where(domain.Posts.Title.Eq(title)).Take(ctx, c.DB)
	if errors.Is(err, sql.ErrNoRows) {
		return web.Render(c, lookup, title, http.StatusUnprocessableEntity), nil
	}
	if err != nil {
		return nil, err
	}
	return c.Redirect(c.Paths.Show(post.ID)), nil
}
```

After a change, redirect. The browser then loads the next page with a GET. Otherwise, reloading the page sends the form again. When you show a form again with errors, answer 422, or Turbo won’t display the page.

`c.Redirect` only accepts addresses on your own site. To send people elsewhere, use `http.Redirect` inside `web.Stream`, and only to an address that you chose yourself.

To set a header, use `c.Header().Set("X-Robots-Tag", "noindex")` before you return. If the action fails, its headers and cookies are dropped.

## Leave a message for the next page {#messages}

`RedirectWithNotice` shows its text once, on the page it leads to. `RedirectWithAlert` does the same for something that went wrong, and screen readers announce it at once. New layouts print both, from `view.Notice` and `view.Alert`.

The text travels in a cookie that the visitor can change. Use it for words, never for a decision.

## Let errors become answers {#errors}

Return an error as it is. Grail chooses the answer and logs what you need to see.

| Error | Answer |
| --- | --- |
| No such row (`sql.ErrNoRows`) | 404 |
| A missing or malformed value, from the helpers above | 400 |
| JSON expected, something else sent | 415 |
| A body that’s too large | 413 |
| Too many requests | 429 |
| Anything else | 500, and an entry in the log |

Your own errors need an answer too. If several actions can return one, give it in a single place with `Rescue`.

```go
func (*PostsController) Filters() web.Filters[*PostsController] {
	return web.Filters[*PostsController]{
		{Rescue: (*PostsController).locked},
	}
}

func (c *PostsController) locked(_ context.Context, err error) (web.Response, error) {
	if errors.Is(err, domain.ErrLocked) {
		return c.RedirectWithAlert(string(c.Paths), "Somebody else is editing this post."), nil
	}
	return nil, err
}
```

Return any error you don’t handle, as the last line does. A `Rescue` runs after everything else, so a transaction around the action has been rolled back. It doesn’t see a panic, or a failure in the page itself. Mistakes in a form aren’t errors in this sense. [Forms](/guides/forms) shows how to put them beside their fields.

## Run code around actions {#filters}

A filter runs for many actions, so that you can’t forget it in one. List them in `Filters`.

```go
func (*PostsController) Filters() web.Filters[*PostsController] {
	return web.Filters[*PostsController]{
		{Skip: "sign_in", Only: []string{"Index", "Show"}},
		{Name: "editor", Before: (*PostsController).requireEditor, Except: []string{"Index", "Show"}},
	}
}

func (c *PostsController) requireEditor(ctx context.Context) (web.Response, error) {
	user, err := domain.Users.Find(ctx, c.DB, c.UserID)
	if err != nil {
		return nil, err
	}
	if !user.Editor {
		return web.Head(http.StatusForbidden), nil
	}
	return nil, nil
}
```

| Kind | Runs | Typical use |
| --- | --- | --- |
| `Before` | Before the action. A response or error ends the request | Sign-in, permissions, loading a record |
| `After` | After the action succeeded, before anything is sent | A header for every page |
| `Around` | Around the action, which it starts itself | Timing, a transaction |
| `Rescue` | When the action or a filter before it returned an error | Answering your own errors |
| `Skip` | Turns off a named filter of the controller you embed | Public pages |

An `Around` filter calls `next` exactly once.

```go
func (c *PostsController) timed(ctx context.Context, next func() error) error {
	start := time.Now()
	err := next()
	slog.InfoContext(ctx, "post", "took", time.Since(start))
	return err
}
```

`Before` filters of the embedded controller run first, then yours, in the order you list them. `After` and `Rescue` go the other way, so yours come first. `Only` and `Except` name actions. An action of your own goes by its route, such as `"POST publish"`. A name that doesn’t exist stops the application at startup.

For permissions, prefer `Except` or no list at all. Then an action you add later is protected until you decide otherwise. For `Skip`, prefer `Only`, for the same reason.

`web.Limit` is a ready-made filter against too many requests. [Sign-in](/guides/sign-in#limits) shows it at work.

## Share code between controllers {#share}

Every controller embeds `ApplicationController`, in `web/controllers/application_controller.go`. What you add there, all of them have. Its fields hold the database and the current user, and its methods can be called from any template.

If only some controllers share something, put a second one in between.

```go
type AdminController struct {
	controllers.ApplicationController
	Admin domain.User
}

func (*AdminController) Filters() web.Filters[*AdminController] {
	return web.Filters[*AdminController]{{Name: "admin", Before: (*AdminController).loadAdmin}}
}
```

Controllers that embed `AdminController` now run its filter after the sign-in check, and find the user in `c.Admin`.

Embed controllers by value, as here, not as pointers. To pass in a service, add a field and set it in the function `application`, which builds the first controller. In a test you can then pass something else.

## Remember something about a visitor {#cookies}

Sign-in already has [its own cookie](/guides/sign-in). For a small private value, use an encrypted cookie. The visitor can’t read or change it.

```go
lastRead, err := web.NewEncryptedCookie[int64]("last_read", key)
```

Create it once, when the application starts, with a key of 32 bytes from your secrets. Then use it in actions.

```go
if err := c.LastRead.Set(c, c.Request, post.ID, time.Now().AddDate(0, 1, 0)); err != nil {
	return nil, err
}
```

`Get` returns `http.ErrNoCookie` if it’s missing, has expired or was tampered with. A cookie holds about 4 KB and goes with every request, so store an ID and keep the rest in the database. Somebody who copied an old cookie can send it again, so don’t let one decide something that may only happen once.

## Answer in more than one format {#formats}

`web.HTMLOnly`, at the end of `BindActions`, refuses clients that don’t accept HTML. Leave it out for an action that can also send JSON, and ask which one is wanted.

```go
func (c *PostsController) Latest(ctx context.Context) (web.Response, error) {
	post, err := domain.Posts.Order(domain.Posts.ID.Desc()).First(ctx, c.DB)
	if err != nil {
		return nil, err
	}
	switch c.Negotiate(web.HTML, web.JSON) {
	case web.HTML:
		return c.Redirect(c.Paths.Show(post.ID)), nil
	case web.JSON:
		return web.RenderJSON(map[string]string{"title": post.Title}, http.StatusOK), nil
	}
	return web.Head(http.StatusNotAcceptable), nil
}
```

List the fields of JSON yourself, as here. If you send the whole record, a column you add next year is public too.

## Test a controller {#test}

Send requests through the whole application, so that routes and filters take part.

```go
client := webtest.New(t, handler, "https://blog.example")
client.Get("/posts", 200)
client.Get("/posts/new", 302) // A guest has to sign in.
```

[Testing](/guides/testing) shows how to sign in, send forms and look at the page.

Next, see how [pages](/guides/pages) turn an action’s data into HTML, or how [forms](/guides/forms) bring data back.
