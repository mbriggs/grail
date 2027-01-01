# Routes

Connect addresses to the code that answers them, and build links that always match.

The examples use posts and comments, but you can read any section on its own.

## Declare the routes of a table {#resources}

Routes live in `web/resources.go`. Most come from `Resources`, which connects a controller to one address and everything below it.

```go
web.NewRoutes(mux).Resources("posts", "id", posts.Actions(app, "posts"))
```

The first value is the address, without a slash in front. The second names the part that holds the ID, and the third is what [the controller](/guides/controllers) can do. There are seven standard actions.

| Request | Action | Meant for | Path helper |
| --- | --- | --- | --- |
| GET `/posts` | Index | A list | `view.Paths` |
| GET `/posts/new` | New | An empty form | `view.Paths.New()` |
| POST `/posts` | Create | Saving that form | `view.Paths` |
| GET `/posts/7` | Show | One record | `view.Paths.Show(7)` |
| GET `/posts/7/edit` | Edit | A filled form | `view.Paths.Edit(7)` |
| PATCH or PUT `/posts/7` | Update | Saving that form | `view.Paths.Show(7)` |
| DELETE `/posts/7` | Destroy | Deleting it | `view.Paths.Show(7)` |

Only actions that the controller has get a route. For a list that nobody can edit, give the controller Index and Show. Hiding a button doesn’t close its route, but leaving out the action does.

`grail generate scaffold` adds this line for you.

## Link with path helpers {#paths}

The last column of the table builds addresses. Use `view.Paths` in a template and `c.Paths` in a controller.

```grail
{{ LinkTo("Edit", view.Paths.Edit(data.ID)) }}
{{ ButtonTo("Delete", view.Paths.Show(data.ID), method: "delete") }}
```

`LinkTo` always sends a GET. Anything that changes data needs a form or `ButtonTo`. HTML forms can only send GET and POST, so Grail puts the other methods in a hidden field and reads it on the server.

`Paths` belongs to the controller that shows the page, and is set where its actions are bound. It only builds text. It doesn’t check that the controller has the action you link to.

```go
c.Paths = web.Paths("/posts")
```

## Link to other controllers {#elsewhere}

Grail has no list of route names, such as `posts_path` in Rails. To link to another controller, name its address once, on the controller that all others embed.

```go
func (*ApplicationController) PostPaths() web.Paths { return "/posts" }
func (*ApplicationController) SessionPath() string  { return "/session" }
```

Templates can call the exported methods of their controller, so every page now has both, including the layout.

```grail
{{ LinkTo("Write a post", view.PostPaths().New()) }}
{{ LinkToUnlessCurrent("Account", view.SessionPath()) }}
```

If you misspell a method, the application doesn’t start. If you misspell an address in quotes, you find out when somebody clicks it. `LinkToUnlessCurrent` prints only the words on the page it would link to, and `CurrentPage(path)` lets you mark that link yourself.

## Add actions of your own {#custom}

A controller can have more actions than the seven. Add them to the `web.Methods` that bind the others, and `Resources` gives them routes too.

```go
Member: web.Custom[*PostsController]{
	"POST publish": web.WithID((*PostsController).Publish),
},
Collection: web.Custom[*PostsController]{
	"POST import": (*PostsController).Import,
},
```

`Member` is for one record and gives `POST /posts/7/publish`. `Collection` is for all of them and gives `POST /posts/import`. Build the first address with `Nested`.

```grail
{{ ButtonTo("Publish", view.Paths.Nested(data.ID, "publish")) }}
```

A page that belongs to no table can have any address. Name its action in `Custom` instead, and register it yourself.

```go
web.NewRoutes(mux).Collection("GET", "reports/overview", reports.Actions(app).Custom("Overview"))
```

`grail generate controller Reports Overview` writes this line and the page.

## Put routes inside others {#nested}

When something belongs to a record, put its address below that record. This gives addresses such as `/posts/7/comments/3`.

```go
web.NewRoutes(mux).Scope("posts/{post_id}").Resources("comments", "id", comments.Actions(app))
```

`post_id` and `id` are the names your actions read the two IDs by, so they have to differ. In a template, chain the helpers.

```grail
{{ LinkTo("Comment", view.Paths.Nested(post.ID, "comments").Show(comment.ID)) }}
```

An address isn’t proof. Anybody can type `/posts/8/comments/3`, so look for comment 3 among the comments of post 8.

```go
r := domain.Comments
comment, err := r.Where(r.PostID.Eq(post), r.ID.Eq(id)).Take(ctx, c.DB)
```

`grail generate scaffold Comment body:text --under post` writes such a controller. It checks that the comment belongs to the post. Whether the visitor may see that post is for you to check.

Two levels are enough. A comment’s own replies can start again at `/comments/3/replies`.

## Address one thing without an ID {#singular}

Some things exist once for each visitor, such as their account or their cart. `Resource`, without the s, gives them routes without an ID.

```go
web.NewRoutes(mux).Resource("session", sessions)
```

This gives `GET /session`, `GET /session/new` and so on. There’s no Index, and the action finds the record from who is signed in.

## Group routes {#scope}

`Scope` puts several controllers below one address.

```go
admin := web.NewRoutes(mux).Scope("admin")
admin.Resources("posts", "id", posts.Actions(app, "admin/posts"))
admin.Resources("users", "id", users.Actions(app, "admin/users"))
```

The last value tells each controller its own address, from which a generated one sets `Paths`. The address protects nothing by itself. Give these controllers a shared base with [a filter](/guides/controllers#filters) that checks who is asking.

## Read values from the address {#values}

`web.WithID` reads `{id}` and passes it to your action as a number.

```go
Show: web.WithID((*CommentsController).Show), // Show(ctx, id int64)
```

For another name use `web.WithPathID`, and inside an action `web.PathID`.

```go
post, err := web.PathID(c.Request, "post_id")
if err != nil {
	return nil, err
}
```

Each name has to appear in the route. All three answer 404 for text, zero and negative numbers. Filters run first, so a guest may be asked to sign in before that.

An ID can also be text, such as a short name or a secret token. Read it as it is, and use it only to look something up.

```go
s := domain.Subscribers
row, err := s.Where(s.Token.Eq(c.Request.PathValue("token"))).Take(ctx, c.DB)
```

The `Paths` helpers only take numbers. `Resources` returns its routes, and their `Path` builds an address from text. It encodes the text and refuses what can’t be part of an address, such as `..`.

```go
subscribers := web.NewRoutes(mux).Resources("subscribers", "token", actions)
address, err := subscribers.Path(token)
```

## Use the query {#query}

What follows the `?` isn’t part of the route. Use it for how to show a page, such as its order or filter, and the path for what the page is about. An action reads it from `c.Query`, and a missing name gives empty text.

```go
if c.Query.Get("order") == "oldest" {
	posts = posts.Order(domain.Posts.ID.Asc())
}
```

`PathWith` builds such an address and encodes its values. It keeps the query of the address you give it, and a value of `nil` removes that name. Since `view.Paths` has no query, this link drops any other filter. To keep them, pass the page’s own address, which a controller reads from `c.Request.URL.RequestURI()`.

```grail
{{ LinkTo("Oldest first", PathWith(view.Paths, {order: "oldest"})) }}
```

## Add a route by hand {#plain}

Routes end up in an ordinary Go [ServeMux](https://pkg.go.dev/net/http#ServeMux), in `web/routes.go`, where you can add any handler. This one sends visitors from the front page to the posts.

```go
mux.Handle("GET /{$}", http.RedirectHandler("/posts", http.StatusFound))
```

`{$}` is the end of the address. Without it, this would answer every address that has no route of its own.

When two routes fit, the more exact one wins, in whatever order you write them. So `/posts/new` and `/posts/{id}` can stand side by side. If neither is more exact, the application doesn’t start.

There are three places for a handler. Only the first checks that a form came from your own site.

| Place | Use it for | Checks forms |
| --- | --- | --- |
| `mux` | Pages and their forms | Yes |
| `App.Public` | Assets, and requests from other services | No |
| `App.API` | Programs that send a token | No |

`App.Public` comes first. A route there hides the same one on `mux`, along with its form check. None of them asks for sign-in, because that belongs to controllers. A handler added by hand needs its own check.

## Move an address {#move}

Other sites and bookmarks keep the old address. Leave a redirect there, on the mux that is your `App.Public`.

```go
public.HandleFunc("GET /articles/{id}", func(w http.ResponseWriter, r *http.Request) {
	id, err := web.PathID(r, "id")
	if err != nil {
		web.Failure(w, r, err)
		return
	}
	http.Redirect(w, r, web.Paths("/posts").Show(id), http.StatusMovedPermanently)
})
```

Browsers remember a permanent redirect for a long time. Use `http.StatusFound` until you’re sure.

## Include the host {#absolute}

Path helpers leave out the host. For a link that people copy, `c.AbsoluteURL(c.Paths.Show(post.ID))` adds the host of the request. Set `GRAIL_ALLOWED_HOSTS` [in production](/guides/production), so that nobody can make your site print a link to theirs. [Emails](/guides/email) take the host from a setting, even if a request sends them.

## See every route {#list}

```bash
grail routes
grail routes /posts/7
```

The first lists all routes with the code behind each. The second lists only those that fit an address, which helps when the wrong page answers. While you develop, `/_grail/routes` shows the same list in the browser.

## Test routes {#test}

Write addresses out in tests. A test that builds them with the page’s own helper can’t notice that an address has changed.

```go
client.Get("/posts/7", 200)
client.Get("/posts/zero", 404)
```

Two checks from [webtest](https://github.com/mbriggs/grail/blob/main/web/webtest/README.md) cover more. `webtest.Routes(t, handler)` lists every route, so that a test can ask of each one who may use it. `client.AssertRoutes(page)` fails if a link or a form on the page leads nowhere. The tests of a scaffold call it for each page.

Next, see what happens once a route has found [its controller](/guides/controllers).
