# Email people about a new post

Let readers leave an email address, then write to them when a post goes public. Sending mail is slow and sometimes fails, so do it in the background.

Start with the [blog and its live comments](/guides/blog-live). Stop the server.

## Keep a list of readers {#subscribers}

```bash
grail generate model Subscriber email:string:uniq token:string:uniq
```

`uniq` adds an index that refuses a second row with the same value. The token goes into the link that stops the emails. It’s random, so nobody can unsubscribe other people by counting through IDs.

In the new migration, make both columns required.

```sql
    "email" TEXT NOT NULL,
    "token" TEXT NOT NULL,
```

```bash
grail db:migrate
```

Save this as `domain/subscribers.go`.

```go
package domain

import (
	"context"
	"crypto/rand"

	"github.com/mbriggs/grail/mailer"
	"github.com/mbriggs/grail/model"
	"github.com/mbriggs/grail/record"
)

type Subscription struct {
	Email string `form:"email" label:"Email address"`
}

func (in Subscription) Validate() model.Errors[Subscriber] {
	var errs model.Errors[Subscriber]
	if address, err := NormalizeEmail(in.Email); err != nil || !mailer.ValidAddress(address) {
		errs.Add(Subscribers.Email, "Enter an email address, such as you@example.org.")
	}
	return errs
}

// Save does nothing if the address is already on the list.
func (in Subscription) Save(ctx context.Context, db record.DB) error {
	address, err := NormalizeEmail(in.Email)
	if err != nil {
		return err
	}
	row := record.Row[Subscriber]{Subscribers.Email.Set(address), Subscribers.Token.Set(rand.Text())}
	_, err = Subscribers.InsertAll(ctx, db, []record.Row[Subscriber]{row}, record.InsertOptions[Subscriber]{})
	return err
}
```

`InsertAll` skips a row that would break a unique index. Signing up twice leaves one row, and the page gives the same answer both times. That way it doesn’t tell a stranger who reads your blog.

## Write a controller by hand {#controller}

Generators have written your controllers so far. This one is small enough to write yourself, and it has the same parts. Save it as `web/controllers/subscribers/subscribers_controller.go`.

```go
package subscribers

import (
	"context"

	"example.com/blog/domain"
	"example.com/blog/web/controllers"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/web"
)

type SubscribersController struct {
	controllers.ApplicationController
}

var fields = web.RecordForm[domain.Subscriber, domain.Subscription]("subscriber")
var newPage = web.Page("subscribers/new", (*SubscribersController).New)

func Actions(app controllers.ApplicationController) web.Actions {
	c := SubscribersController{ApplicationController: app}
	c.Paths = web.Paths("/subscribers")
	c.Heading = "New posts by email"
	show := web.Page("subscribers/show", (*SubscribersController).Show)
	c.LoadViews(newPage, show)
	return web.BindActions(c, web.Methods[*SubscribersController]{
		New:     newPage.Run,
		Create:  (*SubscribersController).Create,
		Show:    show.Run,
		Destroy: (*SubscribersController).Destroy,
	}, web.HTMLOnly)
}

func (*SubscribersController) Filters() web.Filters[*SubscribersController] {
	return web.Filters[*SubscribersController]{{Skip: "sign_in"}}
}

func (c *SubscribersController) New(ctx context.Context) (web.Form[domain.Subscriber], error) {
	f, _ := fields(c.Form(0), domain.Subscriber{}, nil)
	return f, nil
}

func (c *SubscribersController) Create(ctx context.Context) (web.Response, error) {
	f, in := fields(c.Form(0), domain.Subscriber{}, c.Request)
	saved, err := f.Save(in.Validate(), func() error { return in.Save(ctx, c.DB) })
	if err != nil {
		return nil, err
	}
	if !saved {
		return newPage.Render(c, f, 422), nil
	}
	return c.RedirectWithNotice("/posts", "You’re on the list."), nil
}

// row finds the subscriber by the token in the address.
func (c *SubscribersController) row() record.Collection[domain.Subscriber] {
	return domain.Subscribers.Where(domain.Subscribers.Token.Eq(c.Request.PathValue("token")))
}

func (c *SubscribersController) Show(ctx context.Context) (domain.Subscriber, error) {
	row, err := c.row().Take(ctx, c.DB)
	if err != nil {
		return domain.Subscriber{}, err
	}
	return *row, nil
}

func (c *SubscribersController) Destroy(ctx context.Context) (web.Response, error) {
	if _, err := c.row().DeleteAll(ctx, c.DB); err != nil {
		return nil, err
	}
	return c.RedirectWithNotice("/posts", "You won’t get any more emails."), nil
}
```

Reading it from the top: the type embeds `ApplicationController`, `Actions` lists what the pages are and which method answers each request, and `Filters` lets everyone in. The methods do the work.

Connect it in `web/resources.go`. Import `example.com/blog/web/controllers/subscribers` and add this above `// grail:resources`.

```go
web.NewRoutes(mux).Resources("subscribers", "token", subscribers.Actions(app))
```

Create `web/views/subscribers/new.html.grail`.

```grail
{% FormWith(data) do |f| %}
	{{ f.Rows() }}
	{{ f.Submit("Email me new posts") }}
{% end %}
```

Create `web/views/subscribers/show.html.grail`. The link in each email leads here.

```grail
<p>Stop sending new posts to {{ data.Email }}?</p>
{{ ButtonTo("Unsubscribe", "/subscribers/"+data.Token, method: "delete") }}
```

Why ask again, when the reader has already clicked **Unsubscribe** in the email? Many mail systems open every link in a message to check it for malware. If opening the link were enough, those checks would empty your list.

At the end of `web/views/posts/index.html.grail`, tell readers about it.

```grail
<p>{{ LinkTo("Get new posts by email", "/subscribers/new") }}</p>
```

## Do the sending in the background {#jobs}

`Publish` could send the emails itself. With 500 subscribers, the author would wait for 500 messages. If one failed halfway, who got the email and who didn’t?

A job is work you write down now and do later. A second program, the worker, takes jobs from the database and runs them. If one fails, it tries again. You already have a worker, because sign-in uses it for password resets.

You need two jobs. The first runs once for a post and makes a list of who to write to. The second sends one email, so a problem with one address doesn’t hold up the others.

```bash
grail generate job domain SendPost post_id:bigint subscriber_id:bigint
grail generate job domain AnnouncePost post_id:bigint
```

In `domain/announce_post_job.go`, replace `Run` and its comment.

```go
// Run queues one email for each subscriber. If it runs twice, SendPostJob still
// writes to each of them once.
func (j AnnouncePostJob) Run(ctx context.Context, id int64, args AnnouncePostArgs) error {
	return Subscribers.FindEach(ctx, j.DB, record.BatchOptions[Subscriber]{}, func(s *Subscriber) error {
		return SendPostQueue.Submit(ctx, j.DB, SendPostArgs{PostID: args.PostID, SubscriberID: s.ID})
	})
}
```

`FindEach` reads the list a thousand rows at a time, so a long list doesn’t have to fit in memory.

The text of the email goes in two templates, because some people read mail without HTML. Create `domain/post_mailer/post.html.grail`.

```grail
<h1>{{ data.Post.Title }}</h1>
<p><a href="{{ data.Link }}">Read it on the blog</a></p>
<p><a href="{{ data.Unsubscribe }}">Stop these emails</a></p>
```

Create `domain/post_mailer/post.text.grail`.

```grail
{{ data.Post.Title }}

Read it on the blog: {{ data.Link }}

Stop these emails: {{ data.Unsubscribe }}
```

Save this as `domain/post_mailer.go`. It turns a post and a subscriber into a message.

```go
package domain

import (
	"embed"
	"fmt"

	"github.com/mbriggs/grail/mailer"
)

//go:embed post_mailer/*.grail
var postFiles embed.FS

// PostMailer writes the email about a new post.
type PostMailer struct {
	Origin string // Where the blog is, such as https://blog.example.org.
	From   string
}

type postMail struct {
	Post              Post
	Link, Unsubscribe string
}

func (m PostMailer) Message(id string, post Post, to Subscriber) (mailer.Message, error) {
	origin, err := mailer.HTTPSOrigin(m.Origin)
	if err != nil {
		return mailer.Message{}, err
	}
	sender, err := mailer.ParseSender(m.From)
	if err != nil {
		return mailer.Message{}, err
	}
	views, err := mailer.LoadViews[struct{}, postMail](postFiles, "post_mailer/post")
	if err != nil {
		return mailer.Message{}, err
	}
	page := postMail{
		Post:        post,
		Link:        fmt.Sprintf("%s/posts/%d", origin, post.ID),
		Unsubscribe: origin + "/subscribers/" + to.Token,
	}
	return views.Render(struct{}{}, page, sender.Message(id, to.Email, post.Title))
}
```

A web page can use an address like `/posts/7`, because the browser knows which site it’s on. An email doesn’t, so `Origin` supplies the rest.

Now the job that sends it. In `domain/send_post_job.go`, import `database/sql`, `errors`, `fmt` and `github.com/mbriggs/grail/mailer`. Replace everything from the comment above `SendPostJob` to the end of `Run`.

```go
// SendPostJob emails one subscriber about one post.
type SendPostJob struct {
	DB      record.DB
	Mailer  PostMailer
	Deliver func(context.Context, mailer.Message) error
}

func (j SendPostJob) Run(ctx context.Context, id int64, args SendPostArgs) error {
	post, err := Posts.Find(ctx, j.DB, args.PostID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil // The author deleted it.
	}
	if err != nil {
		return err
	}
	to, err := Subscribers.Find(ctx, j.DB, args.SubscriberID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil // They unsubscribed.
	}
	if err != nil {
		return err
	}
	key := fmt.Sprintf("post-%d-subscriber-%d", post.ID, to.ID)
	message, err := j.Mailer.Message(key, post, to)
	if err != nil {
		return err
	}
	return job.Once(ctx, j.DB, key, func(ctx context.Context) error {
		return j.Deliver(ctx, message)
	})
}
```

The job holds two IDs, not the post and the address. Hours can pass before it runs. By then the author may have fixed the title, and the reader may have unsubscribed. The job looks both up and uses what’s true now.

`job.Once` is there because a job can run more than once. Suppose the worker stops right after the mail server accepts a message, before it notes that the job is done. The job runs again, and without `Once` the reader gets a second copy. `Once` writes down the key before it sends. If it finds the key again, it doesn’t send.

The worker has to give the job its new fields. In `cmd/worker/queues.go`, import `cmp` and `os`, and replace the line that registers `SendPostJob`.

```go
mailer := domain.PostMailer{
	Origin: cmp.Or(os.Getenv("BLOG_ORIGIN"), "https://blog.example.org"),
	From:   cmp.Or(os.Getenv("BLOG_FROM"), "Blog <blog@example.org>"),
}
runtime.Handlers = append(runtime.Handlers, domain.SendPostJob{DB: db, Mailer: mailer, Deliver: mail.Send}.Handler())
```

## Queue the job when a post goes public {#publish}

In `web/controllers/posts/posts_controller.go`, replace the two statements in `Publish` that start at `p := domain.Posts` and end before the `return` with the notice.

```go
err = c.DB.Transaction(ctx, func(tx record.Tx) error {
	p := domain.Posts
	changed, err := p.Where(p.ID.Eq(post.ID), p.PublishedAt.IsNull()).UpdateAll(ctx, tx, p.PublishedAt.Set(time.Now()))
	if err != nil || changed == 0 {
		return err
	}
	return domain.AnnouncePostQueue.Enqueue(ctx, tx, domain.AnnouncePostArgs{PostID: post.ID})
})
if err != nil {
	return nil, err
}
```

You’ve seen this shape in the live comments. The post and its job are saved together. There’s never a public post that nobody was told about, and never an email about a post that stayed a draft. `changed` is 0 when the post was already public, so a double click doesn’t queue a second round.

## Watch it work {#try}

In development, mail goes to a folder. The messages have real addresses in them, so add `/tmp/` to `.gitignore` first.

```bash
mkdir -p tmp/mail && chmod 700 tmp/mail
MAIL_OUTBOX="$PWD/tmp/mail" grail server --worker ./cmd/worker
```

Subscribe with an address, then publish a new post. Within a few seconds a file ending in `.eml` appears in `tmp/mail`. Open it in a mail program or a text editor.

## Test it {#test}

Save this as `web/subscribers_test.go`. It goes the whole way, from signing up to a second attempt that must not send again.

```go
package web_test

import (
	"context"
	"net/url"
	"strings"
	"testing"
	"time"

	"example.com/blog/domain"
	"example.com/blog/web"
	"github.com/mbriggs/grail/job/jobtest"
	"github.com/mbriggs/grail/mailer"
	"github.com/mbriggs/grail/web/webtest"
)

func TestSubscribers(t *testing.T) {
	ctx, db := t.Context(), requestDB(t)
	handler, err := web.Routes(db)
	if err != nil {
		t.Fatal(err)
	}
	reader := webtest.New(t, handler, "https://blog.example")
	ada := signedIn(t, db, reader, "ada@example.org")

	address := func(email string) url.Values { return url.Values{"subscriber[email]": {email}} }
	webtest.AssertText(t, reader.Submit("/subscribers/new", "/subscribers", address("cy"), 422), "Enter an email address, such as you@example.org.")
	for _, email := range []string{"cy@example.org", "Cy@example.org", "dee@example.org"} {
		reader.Submit("/subscribers/new", "/subscribers", address(email), 303)
	}
	post := url.Values{"post[title]": {"Herons"}, "post[body]": {"They are back."}}
	path := ada.Submit("/posts/new", "/posts", post, 303).Header().Get("Location")
	ada.Press(path, "Publish", nil, 303)

	var sent []mailer.Message
	mail := domain.SendPostJob{
		DB:      db,
		Mailer:  domain.PostMailer{Origin: "https://blog.example", From: "Blog <blog@example.org>"},
		Deliver: func(_ context.Context, m mailer.Message) error {
			sent = append(sent, m)
			_, err := m.Encode(time.Now()) // Refuses a message that no server would accept.
			return err
		},
	}
	announce, err := domain.AnnouncePostJob{DB: db}.Handler().Poll(db)
	if err != nil {
		t.Fatal(err)
	}
	send, err := mail.Handler().Poll(db)
	if err != nil {
		t.Fatal(err)
	}
	jobtest.Work(t, announce)
	jobtest.Idle(t, announce)
	jobtest.Work(t, send)
	jobtest.Work(t, send)
	jobtest.Idle(t, send)
	if len(sent) != 2 || sent[0].Subject != "Herons" || !strings.Contains(sent[0].Body, "https://blog.example"+path) {
		t.Fatalf("sent %+v", sent)
	}

	cy, err := domain.Subscribers.Order(domain.Subscribers.ID.Asc()).First(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	// A job can run again after its email went out.
	again := domain.SendPostArgs{PostID: 1, SubscriberID: cy.ID}
	if err := mail.Run(ctx, 0, again); err != nil || len(sent) != 2 {
		t.Fatal("sent it again", len(sent), err)
	}
	reader.Press("/subscribers/"+cy.Token, "Unsubscribe", nil, 303)
	reader.Get("/subscribers/"+cy.Token, 404)
}
```

```bash
go test ./...
```

In `SendPostJob`, replace the call to `job.Once` with `return j.Deliver(ctx, message)` and run the tests. You get `sent it again 3`. Put `job.Once` back.

## When mail stops working {#failure}

Mail servers go down. See what your blog does about it. Stop the server and start it without a place to send mail.

```bash
grail server --worker ./cmd/worker
```

Publish another post. The worker’s log shows `event=retry_scheduled` for `domain-send-post`. It tries again after three seconds, then 18, then about a minute and a half, and once more after four minutes. Most outages are over by then. If the fifth attempt fails too, it sets the job aside, so a job that can’t succeed doesn’t run forever.

Give it those six minutes. Then stop the server and ask what’s waiting for you.

```bash
export GRAIL_SQLITE_PATH="$PWD/db/development.sqlite3"
grail jobs:failures domain-send-post
```

Each line is one failed job. `LastError` says what went wrong, here `mailer: no delivery is configured`. The log leaves that text out, because an error can contain a reader’s address. While you develop, `grail server --debug-errors` shows it.

The `ID` at the end names the failure. Once the mail server is back, tell the job to try again with that ID. Yours may differ.

```bash
grail jobs:retry domain-send-post failure-4-1
```

Start the server with `MAIL_OUTBOX` again, and the missing email arrives.

One case needs you. If the connection drops just after a mail server got the message, nobody can say whether it was accepted. `Once` doesn’t guess. The job fails, and `grail jobs:effects` lists it. Check with your mail provider, then settle it with `jobs:effect-done` if the message went out, or `jobs:effect-release` to allow another try.

Your blog does everything it needs to. The last page [puts it on the internet](/guides/blog-deploy).
