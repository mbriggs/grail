# Sign-in and permissions

Find out who is visiting, and decide what they may see and change.

Sign-in tells you who is visiting. Permissions decide what that person may see and change. Grail writes the first for you, and the second is up to your application.

The examples use the [finished blog](/guides/blog-subscribers). [Give each post an author](/guides/blog-authors) shows how it got its sign-in, step by step.

## What you get {#parts}

`grail generate authentication` and `grail db:prepare` add accounts and a login page to an application. All of it is code in your project that you can read and change.

| Where | What it does |
| --- | --- |
| `domain/authentication.go` | Creates users, checks passwords, starts and ends sessions |
| `web/controllers/sessions_controller.go` | The pages for signing in and out |
| `web/controllers/password_resets_controller.go` | Password resets by email |
| `web/controllers/application_controller.go` | The filters that run before every action |
| `cmd/create-user` | Adds an account from the terminal |

When somebody signs in, the browser gets a random token in a cookie. The database keeps only a digest of it, so a stolen copy of the database doesn’t let anyone in. A session lasts 24 hours. Every sign-in starts a new one with a new token, and signing out deletes it on the server too.

## Choose which pages are public {#public}

Every controller that embeds `ApplicationController` asks for sign-in. A page you forget about is therefore private. Open the ones you want by skipping the filter. The blog’s posts controller has this line in `Filters`.

```go
{Skip: "sign_in", Only: []string{"Index", "Show", "POST comments"}},
```

List the public actions, as here. `Except` would list the private ones, and then every action you add later is public.

Filters only protect controllers. A route you add with `mux.HandleFunc` needs a check of its own. So does a live update that only some people may see, which is what [private streams](https://github.com/mbriggs/grail/blob/main/turbo/README.md) are for.

A guest who opens a private page lands on the sign-in form and then returns to that page.

## Know who is visiting {#user}

`c.UserID` is the ID of the signed-in user, also on public pages. For a guest it’s zero. Templates read it from `view`. This line in `web/views/layouts/application.html.grail` gives every page the right link.

```grail
<nav>
	{% if view.UserID != 0 %}{{ LinkTo("Account", "/session") }}{% else %}{{ LinkTo("Sign in", "/session/new") }}{% end %}
</nav>
```

To show more than that, load the user in the action with `domain.Users.Find(ctx, c.DB, c.UserID)`. On a public page, first check that `c.UserID` isn’t zero. There’s no user with that ID, so a guest would get a 404.

## Let people change only what is theirs {#own}

Put the rule in the query. The blog starts every change from the posts of the signed-in author.

```go
func (c *PostsController) own() record.Collection[domain.Post] {
	return domain.Posts.Where(domain.Posts.UserID.Eq(c.UserID))
}
```

Somebody else’s post isn’t in there, so they get a 404, the same answer as for a post that never existed. Reading works the same way. The blog’s `visible` holds the published posts and your own drafts.

Three things go wrong most often.

- **Only the button is hidden.** Anyone can send the request without it. Check in the action, and hide the button as a courtesy.
- **The owner comes from the form.** A browser can send any value. Set `in.UserID = c.UserID` in Go, and leave the `form` tag off that field.
- **A nested record is looked up by its own ID.** Before the blog removes a comment, it finds the comment’s post among the author’s own.

## Give some people a role {#roles}

Say editors may see who subscribed. Generate a migration.

```bash
grail generate migration AddEditorToUsers editor:boolean
```

Existing users need a value, so make the line in the upper part read like this, then run `grail db:migrate`.

```sql
ALTER TABLE users ADD COLUMN editor boolean NOT NULL DEFAULT false;
```

Add the check to `web/controllers/application_controller.go`, and import `context` and your `domain` package there.

```go
// RequireEditor turns away everyone who isn’t an editor. Run it after sign_in.
func (c *ApplicationController) RequireEditor(ctx context.Context) (web.Response, error) {
	user, err := domain.Users.Find(ctx, c.DB, c.UserID)
	if err != nil {
		return nil, err
	}
	if !user.Editor {
		return c.RedirectWithAlert("/posts", "Only editors can see that page."), nil
	}
	return nil, nil
}
```

Now the list itself. In `web/controllers/subscribers/subscribers_controller.go`, the tutorial skips sign-in for every page. Name the public ones instead. In `Filters`, put these lines in place of `{Skip: "sign_in"},`.

```go
{Skip: "sign_in", Only: []string{"New", "Create", "Show", "Destroy"}},
{Before: (*SubscribersController).RequireEditor, Only: []string{"Index"}},
```

Then add the action.

```go
func (c *SubscribersController) Index(ctx context.Context) ([]domain.Subscriber, error) {
	r := domain.Subscribers
	return r.Order(r.ID.Desc()).Limit(100).All(ctx, c.DB)
}
```

In `Actions`, replace the line with `c.LoadViews`.

```go
index := web.Page("subscribers/index", (*SubscribersController).Index)
c.LoadViews(newPage, show, index)
```

Add `Index: index.Run,` to the methods below it. The page goes in `web/views/subscribers/index.html.grail`.

```grail
{{ view.Title("Subscribers") }}
<ul>
	{% for subscriber in data %}
		<li>{{ subscriber.Email }}</li>
	{% else %}
		<li>Nobody has subscribed yet.</li>
	{% end %}
</ul>
```

The parent’s filters run first, so `RequireEditor` always has a user. It asks the database each time. Take the role away, and the next request is refused. If a whole section is for editors, give its controllers a parent that has this filter, so that nobody can forget it.

Make the first editor by hand, with `UPDATE users SET editor = true WHERE email_address = 'ada@example.org'` in `sqlite3 db/development.sqlite3`, or in `psql` for PostgreSQL. Never give `editor` a `form` tag on a page that users fill in about themselves.

## Decide who gets an account {#accounts}

There’s no sign-up page, because only you know who should be let in. `go run ./cmd/create-user ada@example.org` adds one person. Your own page can call the same function, `domain.CreateUser`. The account works at once.

That’s fine when you add people you know. To let anyone sign up, confirm their address first. [Accounts](/guides/accounts) builds those pages, and the ones for changing a password or an address.

## Password resets {#password}

They’re already there, and appear once `RESET_KEY`, `RESET_ORIGIN` and `RESET_FROM` [are set](/guides/commands#settings) and a [worker](/guides/jobs#worker) runs to send the mail. The link works for 15 minutes, and a reset ends all sessions of that user. The page says and does the same for an address without an account, so nobody can find out who has one.

## Slow down guessing {#limits}

Sign-in allows ten attempts every three minutes from one network, and ten every 15 minutes for one email address. A browser where the owner signed in during the last 30 days has ten of its own, so a stranger’s guesses don’t lock the owner out.

Your own forms need a limit when each try costs you something or could be a guess. It’s one more entry in `Filters`. This is how the blog limits comments.

```go
{
	Before: web.Limit[*PostsController](web.RateLimit{Scope: "public-forms", Max: 10, Within: 10 * time.Minute}, nil),
	Only:   []string{"POST comments"},
},
```

A visitor who sends more gets a plain page with status 429. To answer with your own page, pass a method instead of `nil`, as `tooMany` in the sessions controller. `web.Limit` counts by network. For signed-in users, `web.LimitBy` can count by user.

Forms with the same `Scope` share one count. Something has to do the counting. [The tutorial](/guides/blog-deploy) put this in `web/routes.go`.

```go
app.Limits = memory.NewCounters(16 << 20)
```

That counts in the memory of one process, 16 MB at most. With several servers, each would count for itself, so [count in the database](/guides/production#scale) there.

## Test the locked doors {#test}

Test both answers. If a test only checks that people are turned away, it also passes when nobody gets in. Save this as `web/editors_test.go`. `signedIn` comes from [the blog’s tests](/guides/blog-authors#test).

```go
package web_test

import (
	"testing"

	"example.com/blog/domain"
	"example.com/blog/web"
	"github.com/mbriggs/grail/web/webtest"
)

func TestEditors(t *testing.T) {
	db := requestDB(t)
	handler, err := web.Routes(db)
	if err != nil {
		t.Fatal(err)
	}
	reader := webtest.New(t, handler, "https://blog.example")
	ben := signedIn(t, db, reader, "ben@example.org")
	setEditor := func(editor bool) {
		u := domain.Users
		if _, err := u.Where(u.EmailAddress.Eq("ben@example.org")).UpdateAll(t.Context(), db, u.Editor.Set(editor)); err != nil {
			t.Fatal(err)
		}
	}
	refused := func(visitor *webtest.Session, want string) {
		t.Helper()
		if got := visitor.Get("/subscribers", 302).Header().Get("Location"); got != want {
			t.Fatalf("sent to %s, want %s", got, want)
		}
	}

	refused(reader, "/session/new?return_to=%2Fsubscribers")
	refused(ben, "/posts")
	setEditor(true)
	webtest.AssertText(t, ben.Get("/subscribers", 200), "Nobody has subscribed yet.")
	setEditor(false)
	refused(ben, "/posts")
}
```

Write one like it for every role. For records that belong to somebody, also send the change itself and check that nothing happened, as [the authors’ test](/guides/blog-authors#test) does. A page that shows too much still looks fine, so nobody will notice without a test.

## Before you go live {#production}

- Set `SECRET_KEY_BASE` to at least 32 random bytes, the same on every server. Staging and production don’t start without it.
- Use HTTPS. The cookies then refuse to travel without it.
- Behind a proxy, set `GRAIL_TRUSTED_PROXIES` to its address range, such as `127.0.0.1/32` for one on the same machine. Otherwise Grail can’t tell that visitors use HTTPS, and it counts them all as one for the limits. In production it’s required.
- Run `cmd/worker`. It sends the reset emails and deletes expired sessions.

[Put the blog online](/guides/blog-deploy) covers the rest.

## Where to go next {#next}

[Build a form](/guides/forms) shows which fields a browser may fill in. [Find records](/guides/find-records) has more on queries like `own`. To let another app or an AI agent act for a user without their password, see [APIs](/guides/api) and [agents](/guides/agents).
