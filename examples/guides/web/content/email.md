# Send email

An email is a Go value with an address, a subject and a text. You write the text in templates, look at it in your browser, and let a job send it.

The examples use the [finished blog](/guides/blog-subscribers). There you built one email and the job that sends it. This guide improves that email and covers everything around it.

## What a message needs {#message}

Open `domain/post_mailer.go`. `PostMailer` turns a post and a subscriber into a `mailer.Message`. These are the parts you’ll use most.

| Field | What goes in |
| --- | --- |
| `From`, `ID` | Who writes, and a name for this one message. `sender.Message(id, to, subject)` fills them in. |
| `To`, `Cc`, `Bcc` | Any number of addresses, each with an optional name |
| `ReplyTo` | Where answers go, if not to `From` |
| `Subject` | One line of text |
| `Body` and `HTML` | The text, and the same with markup |
| `Attachments`, `Headers` | Files, and extra lines for mail programs |

`Render` fills `Body` and `HTML` from two templates with the same name, `post.text.grail` and `post.html.grail`. Send both, because some people read mail without HTML. An email that’s only for you, such as a warning, can do without templates. Set `Body` to a string.

Write one message per person, even for a newsletter. Everybody in `To` and `Cc` sees the other addresses, and one bad address would stop the message for all.

A link in an email needs the whole address, since there’s no page it could be relative to. Take the start of it from a setting, as `Origin` does here. Never take it from the request. A visitor chooses what their request says, and could make you send links to their own site.

## Look at it in the browser {#preview}

You don’t have to send an email to see it. The blog has a small program for previews, which so far only knows the password reset. First let `PostMailer` read its templates from your folder. Add a field.

```go
Files fs.FS // For previews. Without it, the templates built into the program.
```

Import `io/fs`, and replace the line in `Message` that loads the views.

```go
var files fs.FS = postFiles
if m.Files != nil {
	files = m.Files
}
views, err := mailer.LoadViews[struct{}, postMail](files, "post_mailer/post")
```

Then add an example to the `Catalog` in `cmd/mailers/main.go`.

```go
"New post": func() (mailer.Message, error) {
	m := domain.PostMailer{Origin: "https://blog.example.org", From: "Blog <blog@example.org>", Files: files}
	return m.Message("preview", domain.Post{ID: 7, Title: "Herons"}, domain.Subscriber{Email: "cy@example.org", Token: "preview"})
},
```

```bash
go run ./cmd/mailers
```

Open the address it prints. You can read both versions and the headers. Change a template and reload the page to see it. Only changes to Go code need a restart.

Use made-up people and links in previews, never a real reset link.

## Give all emails the same frame {#layout}

Two optional files go around every email, `layouts/mailer.html.grail` and `layouts/mailer.text.grail`. In the blog they belong in the `domain` folder, beside the mailers. Create `domain/layouts/mailer.html.grail`.

```html
<div style="max-width: 32rem; margin: auto; font-family: sans-serif">
	{{ data }}
	<hr>
	<p style="color: #555">Sent by the blog, blog.example.org</p>
</div>
```

`data` is the finished email. Styles go in `style` attributes, because many mail programs ignore a `<style>` element and none loads your stylesheet.

The templates are built into your program, so name the new folder too. In `domain/post_mailer.go`, change the line above `postFiles`.

```go
//go:embed post_mailer/*.grail layouts/*.grail
```

Do the same in `domain/password_mailer.go`. Without it, your previews have the frame and the real email doesn’t.

## Add pictures and files {#attachments}

A picture can travel inside the email. Put a small PNG at `domain/post_mailer/logo.png`, and add it to the program.

```go
//go:embed post_mailer/logo.png
var logo []byte
```

Add `Logo mailer.Attachment` to `postMail`. In `Message`, replace everything from `page :=` on.

```go
picture := mailer.Inline("logo.png", "image/png", logo)
page := postMail{
	Post:        post,
	Link:        fmt.Sprintf("%s/posts/%d", origin, post.ID),
	Unsubscribe: origin + "/subscribers/" + to.Token,
	Logo:        picture,
}
message := sender.Message(id, to.Email, post.Title)
message.Attachments = []mailer.Attachment{picture}
return views.Render(struct{}{}, page, message)
```

Show the picture at the top of `post.html.grail`.

```grail
<img src="{{ data.Logo.URL() }}" alt="Blog" width="48">
```

For a file to download, such as an invoice, add another `mailer.Attachment` with a `Name`, a `Type` such as `application/pdf`, and its `Data`. Keep files small. Each one is sent to every reader, and many mail servers refuse messages above 20 MB or so. For anything big, send a link.

## Let people leave with one click {#unsubscribe}

The link in the text leads to a page that asks again. Two headers ask the mail program for a button of its own. In `Message`, add them above the last line.

```go
message.Headers = []mailer.Header{
	{Name: "List-Unsubscribe", Value: "<" + origin + "/unsubscribe/" + to.Token + ">"},
	{Name: "List-Unsubscribe-Post", Value: "List-Unsubscribe=One-Click"},
}
```

Large mail providers expect them from anyone who writes to many people, and a reader who finds no such button may mark you as spam.

When the reader presses the button, their mail provider sends a `POST` to the address in the header. It has no session and no form, so the route goes among the public ones in `web/routes.go`. Import `example.com/blog/domain` and `github.com/mbriggs/grail/report`.

```go
public.HandleFunc("POST /unsubscribe/{token}", func(w http.ResponseWriter, r *http.Request) {
	s := domain.Subscribers
	if _, err := s.Where(s.Token.Eq(r.PathValue("token"))).DeleteAll(r.Context(), db); err != nil {
		_ = report.Record(r.Context(), err)
		http.Error(w, "Try again later.", http.StatusServiceUnavailable)
	}
})
```

Anyone with the token can use this address, and only to do this one thing. Since it answers only to `POST`, a scanner that opens every link in a message can’t unsubscribe anyone.

## Send it {#send}

Send from a job, never while a visitor waits. The blog’s [`SendPostJob`](/guides/blog-subscribers#jobs) shows the whole shape: look up the records, write the message, and call `Deliver` inside `job.Once`.

`Once` keeps a job that runs again from sending twice. If the connection breaks at the worst moment, nobody can say whether the message went out, and the job waits for you to [decide](/guides/blog-subscribers#failure). Mistakes before that point, such as a server that’s down, are tried again without your help.

The `id` you give to `sender.Message` has to be the same when the job runs again, so make it from the records, as the blog does, or store a random one with the job.

Where the mail goes depends on the worker’s settings.

| Setting | What it does |
| --- | --- |
| `MAIL_OUTBOX` | Writes each message to this folder as an `.eml` file, which mail programs can open. The folder has to exist. |
| `SMTP_ADDRESS` | The mail server that sends for you. Set this or `MAIL_OUTBOX`, not both. |
| `SMTP_USERNAME`, `SMTP_PASSWORD` | Your account there |
| `SMTP_PORT`, `SMTP_TLS` | Port 587, unless you say otherwise. `SMTP_TLS=true` is for servers that want encryption from the start, on port 465. The connection is encrypted either way. |
| `MAIL_ONLY_TO` | The only people who get mail, such as `dana@example.org, @staff.example.org` |

Your staging system probably has a copy of real people’s addresses. `MAIL_ONLY_TO` removes everyone who isn’t on the list. Outside production, the worker refuses to start with a mail server and no list. If staging runs with `GRAIL_ENV=production`, nothing refuses for you, so don’t forget the list there.

Most mail servers belong to a service that you sign up for. It will ask you to add a few DNS records for your domain, called SPF, DKIM and DMARC. They prove that the mail is really from you. Without them, much of it ends up as spam, and mail programs don’t show the unsubscribe button. Its two headers must be among those that the service signs with DKIM, so send yourself a real email and look at its `DKIM-Signature`. The service also tells you which addresses don’t exist. If it refuses one right away, the job fails like any other, unless you [add a rule](https://github.com/mbriggs/grail/blob/main/job/README.md#retry-and-discard-rules) that drops it. Delete those subscribers, because writing to them again makes you look like a spammer.

## Send through a service’s own API {#service}

Most services take mail from a mail server’s settings, as above, and that’s the least work. If you’d rather call the service’s API, replace `openMail` in `cmd/worker/main.go`. This example posts a form to a made-up service.

```go
func openMail() (*mailer.Delivery, error) {
	return mailer.OpenDeliveryThrough(os.Getenv, "MAIL_OUTBOX", openService)
}

func openService() (func(context.Context, mailer.Message) error, error) {
	address, key := os.Getenv("MAIL_SERVICE_URL"), os.Getenv("MAIL_SERVICE_KEY")
	if address == "" || key == "" {
		return nil, errors.New("set MAIL_SERVICE_URL and MAIL_SERVICE_KEY")
	}
	client := &http.Client{Timeout: 30 * time.Second}
	return func(ctx context.Context, m mailer.Message) error {
		raw, err := m.Encode(time.Now())
		if err != nil {
			return job.NotApplied(err)
		}
		to, err := m.Destinations()
		if err != nil {
			return job.NotApplied(err)
		}
		form := url.Values{"to": to, "message": {string(raw)}}
		r, err := http.NewRequestWithContext(ctx, "POST", address, strings.NewReader(form.Encode()))
		if err != nil {
			return job.NotApplied(err)
		}
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.Header.Set("Authorization", "Bearer "+key)
		resp, err := client.Do(r)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		switch {
		case resp.StatusCode < 300:
			return nil
		case resp.StatusCode >= 400 && resp.StatusCode < 500:
			return job.NotApplied(fmt.Errorf("the mail service refused with %d", resp.StatusCode))
		}
		return fmt.Errorf("the mail service answered %d", resp.StatusCode)
	}, nil
}
```

`openService` runs only if neither `MAIL_OUTBOX` nor `SMTP_ADDRESS` is set, so on your own computer nobody needs the key. `MAIL_ONLY_TO` works as before.

The errors matter here. `job.NotApplied` says that nobody got the message, and the job may try again. After a timeout or a 500, the service may have sent it anyway. Return that error as it is, and the job waits for you instead of sending twice. If you use the service’s own Go package, turn off its retries for the same reason.

## Test it {#test}

The blog already tests [that the right people get an email](/guides/blog-subscribers#test), with a `Deliver` that keeps the messages. Test what’s in the message on its own. Save this as `domain/post_mailer_test.go`.

```go
package domain_test

import (
	"strings"
	"testing"
	"time"

	"example.com/blog/domain"
)

func TestPostMailer(t *testing.T) {
	m := domain.PostMailer{Origin: "https://blog.example.org", From: "Blog <blog@example.org>"}
	post := domain.Post{ID: 7, Title: "Herons & egrets"}
	message, err := m.Message("post-7", post, domain.Subscriber{Email: "cy@example.org", Token: "secret"})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Herons & egrets", "https://blog.example.org/posts/7", "https://blog.example.org/subscribers/secret"} {
		if !strings.Contains(message.Body, want) {
			t.Errorf("no %q in the text:\n%s", want, message.Body)
		}
	}
	if html := string(message.HTML); !strings.Contains(html, "Herons &amp; egrets") || !strings.Contains(html, "Sent by the blog") {
		t.Errorf("unexpected HTML:\n%s", html)
	}
	if _, err := message.Encode(time.Now()); err != nil {
		t.Error(err)
	}
}
```

`Encode` makes the exact text that goes to the mail server, and refuses mistakes in its form, such as a broken address or a header with a line break. Whether the server takes it, and how it looks in each mail program, only a real email to yourself can show.

And this, in `web/unsubscribe_test.go`, presses the button.

```go
package web_test

import (
	"net/url"
	"testing"

	"example.com/blog/domain"
	"example.com/blog/web"
	"github.com/mbriggs/grail/web/webtest"
)

func TestUnsubscribe(t *testing.T) {
	ctx, db := t.Context(), requestDB(t)
	handler, err := web.Routes(db)
	if err != nil {
		t.Fatal(err)
	}
	s := domain.Subscribers
	for email, token := range map[string]string{"cy@example.org": "secret", "di@example.org": "other"} {
		if _, err := s.Create(ctx, db, s.Email.Set(email), s.Token.Set(token)); err != nil {
			t.Fatal(err)
		}
	}
	provider := webtest.New(t, handler, "https://blog.example")
	for range 2 { // Pressing it again does no harm.
		provider.Post("/unsubscribe/secret", url.Values{"List-Unsubscribe": {"One-Click"}}, 200)
	}
	left, err := s.All(ctx, db)
	if err != nil || len(left) != 1 || left[0].Email != "di@example.org" {
		t.Fatal(left, err)
	}
}
```

```bash
go test ./domain ./web
```

## Receive email {#receive}

Your application can also act on mail it gets, such as an answer to a comment or a receipt somebody forwards. A mail service passes each message on to your application, which stores it and handles it in a job. [Route a delivery notice](/guides/inbound) builds one. To answer in the same conversation, call `WithParent` on your message with the headers of the one you got. Set `AutoReply` on anything that answers by itself, so that two programs don’t write to each other forever.

## Where to go next {#next}

- [Run background jobs](/guides/jobs) has more about retries, limits and sending on a schedule.
- The [mailer README](https://github.com/mbriggs/grail/blob/main/mailer/README.md) covers every field, and sending through a service’s own API instead of SMTP.
