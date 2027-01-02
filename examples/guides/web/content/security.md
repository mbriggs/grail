# Security

See which attacks Grail stops, and what’s left for you to do.

Grail stops many common attacks without your help. This page goes through them one at a time, and shows what’s left for you to do.

The examples use the [finished blog](/guides/blog-subscribers). Who may see and change what is the largest part of it, and has [a guide of its own](/guides/sign-in).

## A visitor puts code on your page {#scripts}

Somebody leaves a comment that says `<script>…</script>`. If your page repeated it as it is, every reader’s browser would run it, signed in as that reader.

Templates turn such text into harmless characters, wherever it ends up. In a link’s `href`, an address starting with `javascript:` is replaced too. You only lose this if you say that a text is already safe, with `template.HTML`. `grail lint` reports that when the text isn’t a constant.

To let people format what they write, don’t trust their HTML. Let `richtext` rebuild it from the tags it knows. Add this to `web/controllers/posts/posts_controller.go`, with `html/template` and `github.com/mbriggs/grail/richtext`.

```go
// Formatted is the post with the HTML we allow, and nothing else.
func (*PostsController) Formatted(post domain.Post) (template.HTML, error) {
	content, err := richtext.Parse(post.Body)
	return content.HTML, err
}
```

In `show.html.grail`, `{{ view.Formatted(data.Post) }}` then shows bold text in bold, and leaves out scripts. `Parse` returns an error for tags nested more than a hundred deep, and then the page fails. Call it in `Validate` too, so that the author hears about it and your readers don’t.

There’s a second line of defence. Grail tells the browser to run only the scripts in `web/assets`, so one that gets through doesn’t run. Code inside a page, such as `onclick="…"` or a pasted snippet, doesn’t run either. Put it in a [Stimulus controller](/guides/assets#policy). If you need a script from another company, name its folder in `web/routes.go`.

```go
Scripts: []string{"/assets/", "https://stats.example.org/js/"},
```

Whoever controls that address can then do anything on your pages that your visitors can.

## Another site sends your form {#forms}

Ada is signed in to the blog and visits a page elsewhere. That page quietly sends a form to `/posts/1`, and Ada’s browser could add the cookie.

Each form that `FormWith` or `ButtonTo` writes carries a hidden token that other sites can’t read. Without the right one, Grail answers 403 before your action runs. Two things are up to you.

- **Never change anything in a GET.** Those aren’t checked, and browsers and mail programs open links ahead of time. Use a [button](/guides/forms#buttons).
- **Look after the routes you add to `public`.** They skip the token and the sign-in. That’s right for a webhook or an API, which have to prove in another way who’s calling. Limit the size of what they send too, with `http.MaxBytesReader`, because the limits on forms don’t apply there.

## A visitor writes part of your query {#sql}

The methods on `domain.Posts` send values separately from the SQL, so a value can’t become part of the query. That only goes wrong if you put a query together yourself.

```go
rows, err := db.Query(ctx, "SELECT id FROM posts WHERE title = '"+title+"'")
```

Somebody who searches for `' OR '1'='1` gets every post, drafts included. `grail lint` reports it here, but not if you put the text together a few lines earlier. Pass the value on its own.

```go
rows, err := db.Query(ctx, "SELECT id FROM posts WHERE title = ?", title)
```

PostgreSQL writes `$1` instead of `?`. Or put the query in [`queries.sql`](/guides/find-records#sql), and you get a function that can’t be called wrongly.

Names of columns can’t be passed this way. If visitors choose how to sort, compare their choice with the ones you offer.

```go
order := p.PublishedAt.Desc()
if sort == "title" {
	order = p.Title.Asc()
}
```

The same goes for other programs you start. Use `exec.Command("convert", name)` with each argument on its own, never `sh -c` with a text you put together. Check that a name from a visitor doesn’t start with `-`, or the program takes it for an option.

## Somebody gets into another account {#accounts}

| How | What stops it |
| --- | --- |
| Guessing the password | At least 12 characters, and [a limit on tries](/guides/sign-in#limits) |
| Reading it from a stolen database | The database has only digests. Passwords get a slow one, bcrypt, so that guessing them takes long. |
| Reading the cookie with a script | The cookie is `HttpOnly`, so scripts don’t see it |
| Listening in on the network | In production, Grail refuses plain HTTP and tells browsers to use HTTPS for a year |
| Planting a session before sign-in | Every sign-in starts a new one |
| Keeping a stolen session | It ends after 24 hours, and a password reset ends them all |

Passwords that people also use elsewhere are the gap that remains. Grail has no second step at sign-in. If your application guards something valuable, add one.

Ask for the password again before the most serious actions, such as changing the email address. Otherwise an unlocked laptop is enough.

## A link sends people somewhere else {#redirects}

Links such as `/session/new?return_to=https://evil.example` look like yours, but would end on a copy of your sign-in page. `c.Redirect` refuses an address on another site, and `c.ReturnTo` falls back to one you choose.

```go
return c.Redirect(c.ReturnTo("/posts")), nil
```

Use these instead of `http.Redirect`. If you have to send people to another site, such as a payment page, take the address from your settings.

The opposite is your page inside a frame on another site, where visitors click on something they can’t see. Grail forbids all framing.

Links in emails should start with a setting, as with `BLOG_ORIGIN`, and never with the host from the request. The visitor writes that, and a reset link must not lead to them.

## Somebody uploads something nasty {#uploads}

A file’s name and type are whatever the sender says. A picture can be a web page with a script in it, and a small one can unpack to gigabytes.

- Limit the size.
- Look at the contents to find out what it is, not at the name.
- Store it under a key of your own, outside `web/assets`.
- Send it back with `storage.ServeDownload`, so that the browser saves it instead of opening it.
- Check on every download who may have it.

[Files and uploads](/guides/files) does all five.

## Your server fetches the wrong address {#fetch}

Say the blog shows a preview of links in comments. Somebody posts `http://127.0.0.1:5432/`, or the address where your cloud provider hands out passwords. Your server can reach those, even though the visitor can’t. For an address from outside, use a client that only connects to public ones.

```go
var previews = publichttp.Options{Timeout: 5 * time.Second, MaxBytes: 1 << 20}.Client()
```

It checks the address it really connects to, also after a redirect. For a service whose address you chose yourself, an `http.Client` with a `Timeout` is fine. `grail lint` reports one without.

## Somebody keeps your server busy {#load}

Grail accepts forms up to 64 KB and eight uploads at a time, and cuts off visitors who take forever to send a request. Add a limit where one request costs you a lot.

- Never load a whole table for a visitor. [Show pages](/guides/find-records#pages).
- [Count the tries](/guides/sign-in#limits) on forms that send an email or call a paid service.
- Move slow work to [a job](/guides/jobs).

## Secrets end up in the wrong place {#secrets}

- **Keep them out of the code.** Read them from the environment. If one was ever committed, deleting it isn’t enough, because the history keeps it. Replace it.
- **Give each place its own.** A laptop shouldn’t have production’s keys.
- **Keep them out of pages.** If a page shows one, such as an API key, set `c.Compress = false` in its action. The size of a compressed page can give it away. A proxy in front can compress it again, as Caddy does with `encode`, so turn that off there too. For a page whose address is itself a secret, such as a reset link, use `web.SensitiveHTML` instead of `web.HTMLOnly`. It also keeps the page out of caches and its address away from other sites.

If `SECRET_KEY_BASE` leaks, put a new one on every server, and don’t keep the old one in `SECRET_KEY_BASE_PREVIOUS`. Nobody is signed out, but open pages reconnect and sign-in forgets which browsers it knew. A new `RESET_KEY` makes the reset links that are on their way useless.

Logs and error reports are easy to forget. In production, Grail logs the kind of an error and not its text, and no addresses, forms or emails. The text still goes to an error service if you [connect one](/guides/production#errors), and the database keeps it for a failed job. So write `fmt.Errorf("post %d: %w", id, err)`, and leave out what people typed. Fields of a report whose name contains `password`, `token`, `secret` or similar are left out. Other personal fields you remove yourself before you send a report on.

The best protection for personal data is not having it. Ask only for what you use, and delete it when you’re done.

## Somebody reads your database {#encrypt}

A copy of the database can get lost, or end up on somebody’s laptop. Encrypt the few values that would hurt then, such as the keys your users gave you for other services. Passwords aren’t among them. Grail only stores [a hash](/guides/accounts) of those.

Make a key with `openssl rand -hex 32` and keep it with your other secrets, away from the database and its backups.

```go
// Vault encrypts what users trust us with.
type Vault struct{ box *signed.Encryptor[string] }

func NewVault(secrets ...string) (Vault, error) {
	var keys [][]byte
	for _, secret := range secrets {
		key, err := hex.DecodeString(secret)
		if err != nil {
			return Vault{}, errors.New("a vault key isn’t hexadecimal")
		}
		keys = append(keys, key)
	}
	box, err := signed.NewEncryptor[string]("user keys", keys...)
	return Vault{box}, err
}

func (v Vault) Lock(text string) (string, error)   { return v.box.Encrypt(text, time.Time{}) }
func (v Vault) Unlock(text string) (string, error) { return v.box.Decrypt(text) }
```

Save what `Lock` returns in an ordinary text column. To change the key, pass the old one first and the new one last. The last one encrypts, and all of them can decrypt. Lock the old values again before you drop the old key.

- **You can’t search for it.** The same text looks different each time.
- **Without the key it’s gone.** A backup of the database alone won’t bring it back.
- **Whoever takes over the running server can read it**, since the key is there too.

## A link has to work without signing in {#links}

An invitation or a download link goes to people without an account. The number of a record in such a link lets anyone try the next number. Sign it instead.

```go
invitations, err := signed.New[int64]("invitation", key)
if err != nil {
	return err
}
token, err := invitations.SignURL(invitation.ID, time.Now().Add(7*24*time.Hour))
```

Put the token in the address. `invitations.Verify(token)` gives you the ID back, or an error if somebody changed it or a week has passed. The first argument says what the link is for, so a token for something else doesn’t work here.

Everyone can read what’s inside a signed token, and use it as often as they like until it expires. For a link that works only once, keep a random value in a column and clear it on use. Two keys work here as they do above.

## Something you depend on has a hole {#updates}

Go can tell you which known problems affect code you actually call, in Go itself and in every module.

```bash
go run golang.org/x/vuln/cmd/govulncheck@latest ./...
```

Run it every week, not just when you change something, because the code stays the same while new holes are found. It doesn’t look at the scripts in `web/assets`. For those you added yourself, follow their releases.

## Test the attacks {#test}

Save this as `web/security_test.go`. It tries four of them. `signedIn` comes from [the blog’s tests](/guides/blog-authors#test).

```go
package web_test

import (
	"net/url"
	"strings"
	"testing"

	"example.com/blog/web"
	"github.com/mbriggs/grail/web/webtest"
)

func TestAttacks(t *testing.T) {
	db := requestDB(t)
	handler, err := web.Routes(db)
	if err != nil {
		t.Fatal(err)
	}
	stranger := webtest.New(t, handler, "https://blog.example")
	ada := signedIn(t, db, stranger, "ada@example.org")

	post := url.Values{"post[title]": {"Herons"}, "post[body]": {"<b>Two</b><script>steal()</script>"}}
	path := ada.Submit("/posts/new", "/posts", post, 303).Header().Get("Location")
	ada.Press(path, "Publish", nil, 303)
	comment := url.Values{"comment[author]": {"Eve"}, "comment[body]": {"<script>steal()</script>"}}
	stranger.Submit(path, path+"/comments", comment, 303)
	page := stranger.Get(path, 200)
	if strings.Contains(page.Body.String(), "<script>steal()") {
		t.Fatal("the page runs a visitor's script")
	}
	if policy := page.Header().Get("Content-Security-Policy"); !strings.Contains(policy, "script-src") || strings.Contains(policy, "unsafe-inline") {
		t.Fatalf("policy: %s", policy)
	}

	ada.Post(path, url.Values{"_method": {"DELETE"}}, 403) // There's no token.
	stranger.Get(path, 200)

	account := url.Values{"email_address": {"ada@example.org"}, "password": {"a long password"}}
	after := stranger.Submit("/session/new?return_to=https%3A%2F%2Fevil.example", "/session", account, 303)
	webtest.AssertRedirect(t, after, "/session")
}
```

Add a test for every rule of your own. The defaults are tested in Grail. Yours are what somebody will break by accident.

## Before you go live {#checklist}

- `grail lint` is clean, and you’ve read every `//grail:ignore`.
- `grail check --deploy` passes with production’s settings. It makes sure that Grail knows your host names and your proxy. Without those, visitors could pretend to be somebody else’s address, or be counted as one.
- `grail check --deploy` doesn’t warn about `SECRET_KEY_BASE`, and every secret differs from the ones on your laptop.
- Every route on `public` checks for itself who’s calling.
- There’s a test for each role, for both what it may do and what it may not.
- The database isn’t reachable from the internet, and [a backup has been restored](/guides/backup) at least once.
- Somebody reads the error reports.

[Put the blog online](/guides/blog-deploy) goes through the server itself.

## Where to go next {#next}

[Sign-in and permissions](/guides/sign-in#own) has the mistakes that matter most.
