# Accounts

Let people sign up, and change their password or email address.

`grail generate authentication` only creates accounts in the terminal. The examples add the pages for everything else to the [finished blog](/guides/blog-subscribers). [Sign-in and permissions](/guides/sign-in) explains the code they build on.

## Decide how it works {#plan}

An email address is how people get back into an account after they forget the password. So don’t believe an address until its owner has opened a link you sent there.

| To | They need |
| --- | --- |
| Sign up | The link from the email, then a password |
| Change the password | The current password |
| Change the address | The current password, then the link from the new address, while signed in |

Nobody gets an account before the link is opened. That keeps accounts that nobody confirmed out of your database, and nobody can take an address that isn’t theirs.

Before you open sign-up, think about what a new account may do. On the blog every author can publish, and publishing emails every subscriber. You wouldn’t want a stranger to do that on their first day, so let only [editors](/guides/sign-in#roles) publish, or keep creating the authors yourself.

## Write the rules {#rules}

Create `domain/accounts.go`. It builds on `domain/passwords.go`, where `resetFor` makes a fingerprint of a user’s address and password. A link that carries it stops working as soon as either changes.

```go
package domain

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"time"

	"github.com/mbriggs/grail/mailer"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/signed"
	"golang.org/x/crypto/bcrypt"
)

var ErrAddress = errors.New("enter a valid email address")

// accountLink is what the link in an email says. UserID is zero for a new account.
type accountLink struct {
	resetRequest
	Email string // Where the email went.
}

// A new lifetime ends the links that were sent under the old one.
const accountLinkLifetime = 15 * time.Minute

// Accounts reads and writes the links.
type Accounts struct {
	links *signed.Encryptor[accountLink]
}

func NewAccounts(secret string) (Accounts, error) {
	key, err := hex.DecodeString(secret)
	if err != nil {
		return Accounts{}, signed.ErrEncryptionKey
	}
	links, err := signed.NewEncryptor[accountLink]("account/"+accountLinkLifetime.String(), key)
	return Accounts{links}, err
}

// AccountAddress returns the form in which we store an address.
func AccountAddress(email string) (string, error) {
	address, err := NormalizeEmail(email)
	if err != nil || !mailer.ValidAddress(address) {
		return "", ErrAddress
	}
	return address, nil
}

func askByMail(ctx context.Context, db record.DB, owner resetRequest, email string) error {
	address, err := AccountAddress(email)
	if err != nil {
		return err
	}
	return AccountMailQueue.Submit(ctx, db, AccountMailArgs{accountLink: accountLink{owner, address}, Key: rand.Text()})
}

// AskToJoin gives the same answer whether or not the address has an account.
func AskToJoin(ctx context.Context, db record.DB, email string) error {
	return askByMail(ctx, db, resetRequest{}, email)
}

// Join creates the account once the link has proved the address, and signs it in.
func (a Accounts) Join(ctx context.Context, db record.DB, token, password, previous string) (NewSession, error) {
	link, err := a.links.Decrypt(token)
	if err != nil || link.UserID != 0 {
		return NewSession{}, signed.ErrInvalid
	}
	if !validPassword(password) {
		return NewSession{}, ErrPassword
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), passwordCost)
	if err != nil {
		return NewSession{}, err
	}
	return record.Transaction(ctx, db, func(tx record.Tx) (NewSession, error) {
		user, err := Users.Create(ctx, tx, Users.EmailAddress.Set(link.Email), Users.PasswordDigest.Set(string(hash)))
		if Users.IsUniqueConflict(err, Users.EmailAddress) {
			return NewSession{}, signed.ErrInvalid // The address has an account by now.
		}
		if err != nil {
			return NewSession{}, err
		}
		session, err := startSession(ctx, tx, user, previous)
		if err != nil {
			return NewSession{}, err
		}
		// The writes can wait for a lock. A link that ended meanwhile undoes them.
		_, err = a.links.Decrypt(token)
		return session, err
	})
}

// replaceSessions signs the user out everywhere and returns a new session for this browser.
// It fails if the browser was signed out in the meantime.
func replaceSessions(ctx context.Context, tx record.Tx, user User, current string) (NewSession, error) {
	n, err := Sessions.Where(Sessions.UserID.Eq(user.ID), Sessions.TokenDigest.Eq(tokenDigest(current)), Sessions.ExpiresAt.Gt(time.Now().Unix())).DeleteAll(ctx, tx)
	if err != nil {
		return NewSession{}, err
	}
	if n != 1 {
		return NewSession{}, ErrUnauthorized
	}
	if _, err := Sessions.Where(Sessions.UserID.Eq(user.ID)).DeleteAll(ctx, tx); err != nil {
		return NewSession{}, err
	}
	return startSession(ctx, tx, user, "")
}

// CheckPassword finds the user and checks that the password is theirs.
func CheckPassword(ctx context.Context, db record.DB, userID int64, password string) (User, error) {
	user, err := Users.Find(ctx, db, userID)
	if err != nil {
		return User{}, err
	}
	if password == "" || len(password) > 72 || bcrypt.CompareHashAndPassword([]byte(user.PasswordDigest), []byte(password)) != nil {
		return User{}, ErrUnauthorized
	}
	return user, nil
}

// ChangePassword ends every session of the user and returns a new one for this browser.
func ChangePassword(ctx context.Context, db record.DB, userID int64, session, current, next string) (NewSession, error) {
	user, err := CheckPassword(ctx, db, userID, current)
	if err != nil {
		return NewSession{}, err
	}
	if !validPassword(next) {
		return NewSession{}, ErrPassword
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(next), passwordCost)
	if err != nil {
		return NewSession{}, err
	}
	return record.Transaction(ctx, db, func(tx record.Tx) (NewSession, error) {
		n, err := Users.Where(Users.ID.Eq(user.ID), Users.EmailAddress.Eq(user.EmailAddress), Users.PasswordDigest.Eq(user.PasswordDigest)).
			UpdateAll(ctx, tx, Users.PasswordDigest.Set(string(hash)))
		if err != nil {
			return NewSession{}, err
		}
		if n != 1 {
			return NewSession{}, ErrUnauthorized // The account changed while we were hashing.
		}
		user.PasswordDigest = string(hash)
		return replaceSessions(ctx, tx, user, session)
	})
}

// AskToMove sends a link to the new address. Nothing changes yet. Check the password first.
func AskToMove(ctx context.Context, db record.DB, user User, email string) error {
	return askByMail(ctx, db, resetFor(user), email)
}

// Link returns the address in a link, and whether it’s for a new account. A link for an
// existing account only works for its owner, and a guest gets ErrUnauthorized to sign in first.
func (a Accounts) Link(ctx context.Context, db record.DB, token string, userID int64) (email string, join bool, err error) {
	link, err := a.links.Decrypt(token)
	if err != nil || link.UserID == 0 {
		return link.Email, true, err
	}
	if userID == 0 {
		return "", false, ErrUnauthorized
	}
	if link.UserID != userID {
		return "", false, signed.ErrInvalid
	}
	_, err = link.owner(ctx, db)
	return link.Email, false, err
}

// Move changes the address and tells the old one. It ends the other sessions, as a new password does.
func (a Accounts) Move(ctx context.Context, db record.DB, token string, userID int64, session string) (NewSession, error) {
	link, err := a.links.Decrypt(token)
	if err != nil || link.UserID != userID {
		return NewSession{}, signed.ErrInvalid
	}
	return record.Transaction(ctx, db, func(tx record.Tx) (NewSession, error) {
		user, err := link.owner(ctx, tx)
		if err != nil {
			return NewSession{}, err
		}
		// A new password or another address can still win until this line.
		n, err := Users.Where(Users.ID.Eq(userID), Users.EmailAddress.Eq(user.EmailAddress), Users.PasswordDigest.Eq(user.PasswordDigest)).
			UpdateAll(ctx, tx, Users.EmailAddress.Set(link.Email))
		if Users.IsUniqueConflict(err, Users.EmailAddress) || err == nil && n != 1 {
			return NewSession{}, signed.ErrInvalid
		}
		if err != nil {
			return NewSession{}, err
		}
		notice := AccountMailArgs{accountLink: accountLink{Email: user.EmailAddress}, Moved: true, Key: rand.Text()}
		if err := AccountMailQueue.Enqueue(ctx, tx, notice); err != nil {
			return NewSession{}, err
		}
		user.EmailAddress = link.Email
		next, err := replaceSessions(ctx, tx, user, session)
		if err != nil {
			return NewSession{}, err
		}
		_, err = a.links.Decrypt(token) // As in Join.
		return next, err
	})
}
```

A new password or address signs the user out everywhere else. If somebody had stolen a session, that ends it.

Each change checks the browser’s session once more while it writes. A link is read again too, so a request that waited past the 15 minutes changes nothing.

A link for a new address only works for the person who asked for it. Say Ada mistypes her new address and the email reaches a stranger. Without that check, the stranger’s click would move Ada’s account to the stranger’s address, and a password reset would do the rest.

## Send the links {#mail}

Create `domain/account_mail_job.go`. The link is made when the job runs, so neither the database nor its backups hold one that works.

```go
package domain

import (
	"context"
	"errors"
	"time"

	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/mailer"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/signed"
)

const AccountMailQueue job.Queue[AccountMailArgs] = "domain-account-mail"

type AccountMailArgs struct {
	accountLink
	Moved bool   // Tells the old address about the change.
	Key   string // Names this email, so that it’s sent once.
}

// AccountMailJob sends the emails about accounts.
type AccountMailJob struct {
	DB           record.DB
	Links        Accounts
	Origin, From string
	Deliver      func(context.Context, mailer.Message) error
}

func (j AccountMailJob) Run(ctx context.Context, _ int64, args AccountMailArgs) error {
	if args.UserID != 0 {
		_, err := args.owner(ctx, j.DB)
		if errors.Is(err, signed.ErrInvalid) {
			return nil // The account has changed since.
		}
		if err != nil {
			return err
		}
	}
	subject, body, err := j.write(ctx, args)
	if err != nil {
		return err
	}
	sender, err := mailer.ParseSender(j.From)
	if err != nil {
		return err
	}
	message := sender.Message(args.Key, args.Email, subject)
	message.Body = body
	return job.Once(ctx, j.DB, "account-"+args.Key, func(ctx context.Context) error {
		return j.Deliver(ctx, message)
	})
}

func (j AccountMailJob) write(ctx context.Context, args AccountMailArgs) (subject, body string, err error) {
	origin, err := mailer.HTTPSOrigin(j.Origin)
	if err != nil {
		return "", "", err
	}
	if args.Moved {
		return "Your email address was changed", "Your account now uses another address. If that wasn’t you, reply to this email.\n", nil
	}
	taken, err := Users.Where(Users.EmailAddress.Eq(args.Email)).Exists(ctx, j.DB)
	if err != nil {
		return "", "", err
	}
	if taken {
		return "You already have an account", "Sign in at " + origin + "/session/new. You can reset your password there too.\n", nil
	}
	token, err := j.Links.links.EncryptURL(args.accountLink, time.Now().Add(accountLinkLifetime))
	if err != nil {
		return "", "", err
	}
	return "Confirm your email address", "Open this link within 15 minutes:\n\n" + origin + "/account/confirm/" + token +
		"\n\nIf you didn’t ask for it, ignore this email.\n", nil
}

func (j AccountMailJob) Handler() job.Handler {
	return job.Runner[AccountMailArgs]{Queue: AccountMailQueue}.Handle(j.Run)
}
```

The form never says that an address is taken, since that would tell a stranger who has an account. Only the email does, and only its owner reads that.

Add the job to `cmd/worker/queues.go`, above the `grail:jobs` comment.

```go
if key := os.Getenv("RESET_KEY"); key != "" {
	links, err := domain.NewAccounts(key)
	if err != nil {
		return runtime, err
	}
	runtime.Handlers = append(runtime.Handlers, domain.AccountMailJob{
		DB: db, Links: links, Origin: mailer.Origin, From: mailer.From, Deliver: mail.Send,
	}.Handler())
}
```

`RESET_KEY` is the key of your password resets. The links are made for different purposes, so one is never accepted in place of the other.

## Add the pages {#pages}

Create `web/controllers/accounts_controller.go`.

```go
package controllers

import (
	"context"
	"errors"
	"strconv"
	"time"

	"example.com/blog/domain"
	"github.com/mbriggs/grail/signed"
	"github.com/mbriggs/grail/web"
)

type AccountsController struct {
	ApplicationController
	Links domain.Accounts
	Known KnownBrowser
}

// accountMailsEach is for one address, so nobody can fill a stranger’s inbox.
var accountMailsEach = web.RateLimit{Scope: "account-mail", Max: 3, Within: 15 * time.Minute}

// changesEach is for one account, so nobody can guess the password in a session they stole.
var changesEach = web.RateLimit{Scope: "account-change", Max: 10, Within: 15 * time.Minute}

var joinPage = web.Page("accounts/new", (*AccountsController).New)
var accountPage = web.Page("accounts/show", (*AccountsController).Show)
var confirmPage = web.Page("accounts/confirm", (*AccountsController).Confirm)

func Accounts(app ApplicationController, links domain.Accounts) (web.Actions, error) {
	known, err := newKnownBrowser()
	if err != nil {
		return web.Actions{}, err
	}
	c := AccountsController{ApplicationController: app, Links: links, Known: known}
	c.Heading = "Your account"
	c.LoadViews(joinPage, accountPage, confirmPage)
	return web.BindActions(c, web.Methods[*AccountsController]{
		New:    joinPage.Run,
		Create: (*AccountsController).Create,
		Show:   accountPage.Run,
		Update: (*AccountsController).Update,
		Member: web.Custom[*AccountsController]{
			"POST email":          (*AccountsController).Email,
			"GET confirm/{token}": confirmPage.Run,
			"POST confirm":        (*AccountsController).Confirmed,
		},
	}, web.SensitiveHTML), nil
}

func (*AccountsController) Filters() web.Filters[*AccountsController] {
	return web.Filters[*AccountsController]{
		{Skip: "sign_in", Only: []string{"New", "Create", "GET confirm/{token}", "POST confirm"}},
		{Rescue: (*AccountsController).badLink},
		{Rescue: (*AccountsController).signInFirst},
		{Before: web.Limit(web.RateLimit{Scope: "account", Max: 10, Within: 3 * time.Minute}, (*AccountsController).tooMany),
			Only: []string{"Create", "POST confirm"}},
		{Before: web.LimitBy(changesEach, (*AccountsController).user, (*AccountsController).tooManyChanges), Only: []string{"Update", "POST email"}},
	}
}

func (c *AccountsController) user(context.Context) (string, error) {
	return strconv.FormatInt(c.UserID, 10), nil
}

func (c *AccountsController) tooMany(context.Context) (web.Response, error) {
	return joinPage.Render(c, "Try again in a few minutes.", 429), nil
}

func (c *AccountsController) tooManyChanges(ctx context.Context) (web.Response, error) {
	page, err := c.Show(ctx)
	page.Error = "Too many attempts. Try again in 15 minutes."
	return accountPage.Render(c, page, 429), err
}

func (c *AccountsController) badLink(_ context.Context, err error) (web.Response, error) {
	if errors.Is(err, signed.ErrInvalid) {
		page := "/account/new"
		if c.UserID != 0 {
			page = "/account"
		}
		return c.RedirectWithAlert(page, "That link has expired or isn’t for this account."), nil
	}
	return nil, err
}

func (c *AccountsController) New(context.Context) (string, error) { return "", nil }

func (c *AccountsController) Create(ctx context.Context) (web.Response, error) {
	email, err := web.ParamText(c.Request, "email_address")
	if err != nil {
		return nil, err
	}
	allowed, err := c.mayMail(ctx, email)
	if err == nil && allowed {
		err = domain.AskToJoin(ctx, c.DB, email)
	}
	if errors.Is(err, domain.ErrAddress) {
		return joinPage.Render(c, err.Error(), 422), nil
	}
	if err != nil {
		return nil, err
	}
	return c.RedirectWithNotice("/posts", "Check your email for a link."), nil
}

// mayMail stays quiet past the limit. The page then says the same as always.
func (c *AccountsController) mayMail(ctx context.Context, email string) (bool, error) {
	address, err := domain.AccountAddress(email)
	if err != nil {
		return false, err
	}
	return accountMailsEach.Allow(ctx, c.Limits, addressKey(address))
}

type account struct{ Email, Error string }

func (c *AccountsController) Show(ctx context.Context) (account, error) {
	user, err := domain.Users.Find(ctx, c.DB, c.UserID)
	return account{Email: user.EmailAddress}, err
}

// answer shows the page again for a mistake that the user can correct.
func (c *AccountsController) answer(ctx context.Context, mistake error, notice string) (web.Response, error) {
	message := ""
	switch {
	case mistake == nil:
		return c.RedirectWithNotice("/account", notice), nil
	case errors.Is(mistake, domain.ErrUnauthorized):
		message = "Your current password is wrong."
	case errors.Is(mistake, domain.ErrPassword), errors.Is(mistake, domain.ErrAddress):
		message = mistake.Error()
	default:
		return nil, mistake
	}
	page, err := c.Show(ctx)
	page.Error = message
	return accountPage.Render(c, page, 422), err
}

func (c *AccountsController) Update(ctx context.Context) (web.Response, error) {
	r := c.Request
	current, currentErr := web.ParamText(r, "current_password")
	next, nextErr := web.ParamText(r, "password")
	if err := errors.Join(currentErr, nextErr); err != nil {
		return nil, err
	}
	session, err := domain.ChangePassword(ctx, c.DB, c.UserID, SessionCookie.Token(r), current, next)
	if err == nil {
		err = SessionCookie.SetUntil(c, r, session.Token, session.ExpiresAt)
	}
	return c.answer(ctx, err, "Your password is changed. Other browsers are signed out.")
}

func (c *AccountsController) Email(ctx context.Context) (web.Response, error) {
	r := c.Request
	password, passwordErr := web.ParamText(r, "current_password")
	email, emailErr := web.ParamText(r, "email_address")
	if err := errors.Join(passwordErr, emailErr); err != nil {
		return nil, err
	}
	allowed := false
	user, err := domain.CheckPassword(ctx, c.DB, c.UserID, password)
	if err == nil {
		allowed, err = c.mayMail(ctx, email)
	}
	if err == nil && allowed {
		err = domain.AskToMove(ctx, c.DB, user, email)
	}
	return c.answer(ctx, err, "Check your new address for a link.")
}

type confirmation struct {
	Token, Email, Error string
	Join                bool
}

func (c *AccountsController) confirmation(ctx context.Context, token string) (confirmation, error) {
	email, join, err := c.Links.Link(ctx, c.DB, token, c.UserID)
	return confirmation{Token: token, Email: email, Join: join}, err
}

func (c *AccountsController) Confirm(ctx context.Context) (confirmation, error) {
	return c.confirmation(ctx, c.Request.PathValue("token"))
}

// signInFirst is for an owner who opens the link in a browser where they’re signed out.
func (c *AccountsController) signInFirst(_ context.Context, err error) (web.Response, error) {
	if errors.Is(err, domain.ErrUnauthorized) {
		return c.RedirectWithAlert("/session/new", "Sign in, then open the link again."), nil
	}
	return nil, err
}

func (c *AccountsController) Confirmed(ctx context.Context) (web.Response, error) {
	r := c.Request
	token, err := web.ParamText(r, "token")
	if err != nil {
		return nil, err
	}
	page, err := c.confirmation(ctx, token)
	if err != nil {
		return nil, err
	}
	if !page.Join {
		session, err := c.Links.Move(ctx, c.DB, token, c.UserID, SessionCookie.Token(r))
		if err != nil {
			return nil, err
		}
		return c.signedIn(page.Email, session, "Your address is changed.")
	}
	password, err := web.ParamText(r, "password")
	if err != nil {
		return nil, err
	}
	session, err := c.Links.Join(ctx, c.DB, token, password, SessionCookie.Token(r))
	if errors.Is(err, domain.ErrPassword) {
		page.Error = err.Error()
		return confirmPage.Render(c, page, 422), nil
	}
	if err != nil {
		return nil, err
	}
	return c.signedIn(page.Email, session, "Welcome!")
}

func (c *AccountsController) signedIn(email string, session domain.NewSession, notice string) (web.Response, error) {
	return c.RedirectWithNotice("/account", notice),
		errors.Join(c.Known.Remember(c, c.Request, email), SessionCookie.SetUntil(c, c.Request, session.Token, session.ExpiresAt))
}
```

Opening a link only shows a page, and the button on it does the work. Mail programs open links by themselves to check them, and that mustn’t change anything.

`c.Known` belongs to the generated sign-in. It remembers this browser, so that somebody who guesses passwords for the address elsewhere can’t lock its owner out.

`web.SensitiveHTML` keeps these pages out of every cache, and their addresses out of the `Referer` header that other sites see.

Now the three pages. This is `web/views/accounts/new.html.grail`.

```grail
{{ view.Title("Sign up") }}
<h2>Sign up</h2>
{% if data != "" %}<p class="error" role="alert">{{ data }}</p>{% end %}
{% FormTag("/account") do |f| %}
	{% f.Row("email_address") do %}{{ f.EmailField("email_address", autocomplete: "username", required: true) }}{% end %}
	{{ f.Submit("Send me a link") }}
{% end %}
```

`web/views/accounts/confirm.html.grail` asks for a password only if the account is new.

```grail
{{ view.Title("Confirm your address") }}
<h2>Confirm {{ data.Email }}</h2>
{% if data.Error != "" %}<p class="error" role="alert">{{ data.Error }}</p>{% end %}
{% FormTag("/account/confirm") do |f| %}
	{{ HiddenFieldTag("token", data.Token) }}
	{% if data.Join %}
		{% f.Row("password") do %}{{ f.PasswordField("password", autocomplete: "new-password", minlength: 12, required: true) }}{% end %}
		{{ f.Submit("Create my account") }}
	{% else %}
		{{ f.Submit("Use this address") }}
	{% end %}
{% end %}
```

And `web/views/accounts/show.html.grail` has a form for each change. The IDs differ because both forms ask for the current password.

```grail
{{ view.Title("Settings") }}
<p>Signed in as {{ data.Email }}</p>
{% if data.Error != "" %}<p class="error" role="alert">{{ data.Error }}</p>{% end %}
<h2>Change your password</h2>
{% FormTag("/account", method: "patch") do |f| %}
	{% f.Row("current_password") do %}{{ f.PasswordField("current_password", autocomplete: "current-password", required: true) }}{% end %}
	{% f.Row("password", text: "New password") do %}{{ f.PasswordField("password", autocomplete: "new-password", minlength: 12, required: true) }}{% end %}
	{{ f.Submit("Change password") }}
{% end %}
<h2>Change your email address</h2>
{% FormTag("/account/email") do |f| %}
	{% f.Row("current_password", for: "email_password") do %}{{ f.PasswordField("current_password", id: "email_password", autocomplete: "current-password", required: true) }}{% end %}
	{% f.Row("email_address", text: "New email address") do %}{{ f.EmailField("email_address", autocomplete: "email", required: true) }}{% end %}
	{{ f.Submit("Send me a link") }}
{% end %}
{{ ButtonTo("Sign out", "/session", method: "delete") }}
```

In `web/resources.go`, add the routes above the `grail:resources` comment.

```go
if key := os.Getenv("RESET_KEY"); key != "" {
	links, err := domain.NewAccounts(key)
	if err != nil {
		return web.FormProtection{}, err
	}
	accounts, err := controllers.Accounts(app, links)
	if err != nil {
		return web.FormProtection{}, err
	}
	web.NewRoutes(mux).Resource("account", accounts)
}
```

The limits count with the `app.Limits` that [the tutorial](/guides/blog-deploy) put in `web/routes.go`. Each server counts on its own. If you run several, [count in the database](/guides/production#scale).

Finally, give guests a link to `/account/new` beside your sign-in link, and point signed-in people to `/account`.

## Try it {#try}

The server and the worker need the same key. This puts emails in a directory instead of sending them.

```bash
export RESET_KEY="$(openssl rand -hex 32)"
export BLOG_ORIGIN=https://blog.example.org BLOG_FROM=blog@example.org
export RESET_ORIGIN="$BLOG_ORIGIN" RESET_FROM="$BLOG_FROM"
export MAIL_OUTBOX="$PWD/tmp/mail"
mkdir -p "$MAIL_OUTBOX"
grail server --worker ./cmd/worker
```

Open `/account/new` and enter an address. Then open the newest file in `tmp/mail` and copy the part of the link from `/account` on to your own server.

## Test it {#test}

The test goes through it all as a reader would, and reads the emails instead of sending them. Save it as `web/accounts_test.go`.

```go
package web_test

import (
	"context"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"example.com/blog/domain"
	"example.com/blog/internal/testapp"
	"example.com/blog/web"
	"github.com/mbriggs/grail/job/jobtest"
	"github.com/mbriggs/grail/mailer"
	"github.com/mbriggs/grail/web/webtest"
)

func TestAccounts(t *testing.T) {
	key := strings.Repeat("ab", 32)
	t.Setenv("RESET_KEY", key)
	db := testapp.Records(t)
	handler, err := web.Routes(db)
	if err != nil {
		t.Fatal(err)
	}
	links, err := domain.NewAccounts(key)
	if err != nil {
		t.Fatal(err)
	}
	var mail mailer.Message
	poll, err := domain.AccountMailJob{DB: db, Links: links, Origin: "https://blog.example", From: "blog@example.org",
		Deliver: func(_ context.Context, m mailer.Message) error { mail = m; return nil },
	}.Handler().Poll(db)
	if err != nil {
		t.Fatal(err)
	}
	// next sends one email and returns the link in it.
	next := func(to string) string {
		t.Helper()
		jobtest.Work(t, poll)
		if mail.To[0].Address != to {
			t.Fatalf("sent to %v, want %s", mail.To, to)
		}
		return regexp.MustCompile(`/account/confirm/\S+`).FindString(mail.Body)
	}
	const first, second = "a long password", "another password"

	ada := webtest.New(t, handler, "https://blog.example")
	ada.Submit("/account/new", "/account", url.Values{"email_address": {"Ada@example.org"}}, 303)
	join := next("ada@example.org")
	ada.Submit(join, "/account/confirm", url.Values{"password": {"short"}}, 422)
	ada.Submit(join, "/account/confirm", url.Values{"password": {first}}, 303)
	webtest.AssertText(t, ada.Get("/account", 200), "Signed in as ada@example.org")

	// Somebody else tries the same address. Only the email says that it’s taken.
	ben := webtest.New(t, handler, "https://blog.example")
	ben.Submit("/account/new", "/account", url.Values{"email_address": {"ada@example.org"}}, 303)
	if link := next("ada@example.org"); link != "" {
		t.Fatalf("got %s for an address that has an account", link)
	}

	other := webtest.New(t, handler, "https://blog.example")
	other.Submit("/session/new", "/session", url.Values{"email_address": {"ada@example.org"}, "password": {first}}, 303)
	ada.Submit("/account", "PATCH /account", url.Values{"current_password": {"wrong password"}, "password": {second}}, 422)
	ada.Submit("/account", "PATCH /account", url.Values{"current_password": {first}, "password": {second}}, 303)
	ada.Get("/account", 200)
	other.Get("/account", 302)

	ada.Submit("/account", "/account/email", url.Values{"current_password": {second}, "email_address": {"new@example.org"}}, 303)
	move := next("new@example.org")
	ben.Get(move, 302) // The link is no use to anyone else.
	ada.Submit(move, "/account/confirm", nil, 303)
	webtest.AssertText(t, ada.Get("/account", 200), "Signed in as new@example.org")
	next("ada@example.org")
	ada.Get(move, 302) // The address has changed, which ends the link.
}
```

## Delete an account {#delete}

Decide first what happens to what the person wrote. The database protects you here. `posts.user_id` refers to the user, so deleting Ada fails as long as she has posts. Delete those in the same transaction, or give them to somebody else. Her sessions disappear along with the user.

Ask for the current password, as for the other changes. Remember that backups keep the account until they expire.

## Where to go next {#next}

[Sign-in and permissions](/guides/sign-in) covers limits and what each person may do. [Background jobs](/guides/jobs) explains what happens when an email can’t be sent. To change how the emails look, give them templates, as the [subscribers’ email](/guides/blog-subscribers#jobs) has.
