# Build an API

Let other programs use your application, with JSON and access tokens.

An API answers in JSON, and it identifies people by a token and not by a cookie.

## Choose where it goes {#where}

| Who calls | Where it goes | How it knows who’s calling |
| --- | --- | --- |
| A script on your own pages | An ordinary controller | The visitor’s session |
| Another program, for one of your users | `/api/`, as below | An access token |
| Another company’s server, to tell you something | A public route | A signature that you check |

For a script on your own pages you often need no API. [Turbo](/guides/updates) updates a page with HTML that you already have.

## Answer with JSON {#answer}

Describe what you send as a struct of its own.

```go
type postJSON struct {
	ID    int64  `json:"id"`
	Title string `json:"title"`
}

func (c *PostsController) Show(ctx context.Context, id int64) (web.Response, error) {
	p := domain.Posts
	post, err := p.Where(p.ID.Eq(id), p.UserID.Eq(c.Access.UserID)).Take(ctx, c.DB)
	if err != nil {
		return nil, err
	}
	return web.RenderJSON(postJSON{post.ID, post.Title}, http.StatusOK), nil
}
```

`c.Access` is the person the token belongs to, so nobody reads somebody else’s post by trying IDs.

Don’t send `domain.Post` itself. Every column you add later would be published too, and renaming one would break the programs that use it.

For an answer without a body, return `web.Head(http.StatusNoContent)`.

## Read JSON {#read}

`web.ReadJSON` fills a struct. Its second value is the most bytes you accept.

```go
type newPost struct {
	Title string `json:"title"`
	Body  string `json:"body"`
}

func (c *PostsController) Create(ctx context.Context) (web.Response, error) {
	sent, err := web.ReadJSON[newPost](c.Request, 64<<10)
	if err != nil {
		return nil, err
	}
	in := post.Input{UserID: c.Access.UserID, Title: sent.Title, Body: sent.Body}
	saved, err := in.Save(ctx, c.DB, 0)
	if errs, ok := errors.AsType[model.Errors[domain.Post]](err); ok {
		return web.RenderJSON(map[string]any{"errors": errs}, http.StatusUnprocessableEntity), nil
	}
	if err != nil {
		return nil, err
	}
	return web.RenderJSON(postJSON{saved.ID, saved.Title}, http.StatusCreated), nil
}
```

`Save` checks [the same rules](/guides/validation) as your forms do, and the caller gets the messages for each field. A name that’s missing leaves an empty value, and names that the struct doesn’t have are ignored. If you need to know whether a name was sent, make its field a pointer.

## Answer errors {#errors}

With `web.JSONErrors`, a request that Grail refuses gets a reason as JSON. A failure of your own is reported as usual, and the caller gets a 500 in JSON that doesn’t say what broke. A panic isn’t, so a caller should look at the status first.

```go
return web.Filters[*Controller]{{Rescue: web.JSONErrors[*Controller]}}
```

| Status | What it means to the caller |
| --- | --- |
| 400, 413, 415 | The request can’t be read |
| 401 | No valid token |
| 403 | The token doesn’t allow this |
| 404 | No such record, or not one of theirs |
| 422 | Read, but it breaks a rule |
| 429 | Too often. `Retry-After` says when to try again |
| 500 | Your mistake. It’s in the log |

Use 404 for a record that belongs to somebody else. A 403 would confirm that it exists.

## Give out tokens {#tokens}

A program shouldn’t ask people for their password. With OAuth, they approve it on your site, and it gets a token of its own. In an application with [sign-in](/guides/sign-in), run this.

```bash
grail generate oauth
grail db:prepare
```

It adds a page where people approve an app and one where they disconnect it, and the API under `/api/`. Everything stays off until you set `OAUTH_ISSUER` to your site’s own address, such as `http://127.0.0.1:3000`.

Say what an app can ask for in `web/controllers/oauth_controller.go`. People read the labels before they agree.

```go
{Name: "posts.read", Label: "See your posts"},
{Name: "posts.write", Label: "Write posts for you"},
```

Then name the scopes that a controller needs.

```go
type PostsController struct{ Controller }

func (*PostsController) Filters() web.Filters[*PostsController] {
	return web.Filters[*PostsController]{
		{Before: oauth.Require[*PostsController]("posts.read"), Except: []string{"Create"}},
		{Before: oauth.Require[*PostsController]("posts.write"), Only: []string{"Create"}},
	}
}
```

Put it in `web/controllers/api`, whose `Controller` already answers errors as JSON. Register it in `registerAPI` in `web/oauth.go`, and it can’t be reached without a token.

```go
routes.Resources("api/posts", "id", api.Posts(app.DB))
```

`api.Posts` [binds the actions](/guides/controllers#basics), as for any controller. These routes have no session and no form token. Hosts, request IDs and error reports work as on your pages.

A scope says what the app may do, and not whose posts it may see. That’s still your query.

```go
p := domain.Posts
posts, err := p.Where(p.UserID.Eq(c.Access.UserID)).Order(p.ID.Desc()).Limit(50).All(ctx, c.DB)
```

Always set a limit. A caller can ask for the next ones with `p.ID.Lt(before)`.

## Add an app {#apps}

Each program that connects needs an ID. Give its name and the address that people return to.

```bash
go run ./cmd/create-oauth-client "Calendar" https://calendar.example/callback
```

The other program uses an OAuth library. It needs your site’s address, this ID, the scopes and the address of the API, `https://blog.example/api`. Choose the authorization code flow with PKCE, which Grail always requires. An access token lasts an hour. A refresh token gets the next one, until the app goes unused for 30 days.

A program that acts for nobody in particular, such as a nightly export, gets a secret instead. The [oauth package](https://pkg.go.dev/github.com/mbriggs/grail/oauth) covers that. It also explains secrets, ending access and checking tokens in another service.

Run `cmd/worker` too. It deletes the tokens that have ended.

## Let other websites call it {#cors}

A browser doesn’t let a script read answers from another site. If you want that, list the sites in `web.App`.

```go
CORS: []web.CORS{{Paths: []string{"/api/"}, Origins: []string{"https://calendar.example"}, Headers: []string{"Authorization"}}},
```

Programs that aren’t browsers don’t need this, and it doesn’t protect anything from them. The token does.

## Offer two formats at one address {#formats}

If a page should also be available as JSON, [choose by what the caller accepts](/guides/controllers#formats). It works for a few pages that only read. Keep an API that others build on apart, so that you can change your pages freely.

## Change it without breaking anyone {#change}

You can’t update the programs that other people wrote. Adding a name is safe. Renaming or removing one isn’t, and neither is a new required value. If you have to, serve the new form at a new address, such as `/api/v2/posts`, until nobody uses the old one.

## Test it {#test}

`oauthtest.Token` gets a token the way a real app does. Set `OAUTH_ISSUER` with `t.Setenv` before you call `web.Routes`, and pass the same address to `controllers.NewOAuth` for `server`. The generated `web/oauth_test.go` starts that way.

```go
token := oauthtest.Token(t, server, db, "/api", ada.ID, "posts.read")
r := httptest.NewRequest("GET", "https://blog.example/api/posts", nil)
r.Header.Set("Authorization", "Bearer "+token)
w := httptest.NewRecorder()
handler.ServeHTTP(w, r)
if w.Code != http.StatusOK {
	t.Fatal(w.Code, w.Body)
}
```

Test three refusals as well: no token, a token without the scope, and somebody else’s record.

Next, [let AI agents in](/guides/agents) through the same approval page.
