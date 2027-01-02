# Accounts

Let people sign up, and change their password or email address.

`grail generate authentication` only creates accounts in the terminal. Run this after it, and the pages for everything else are yours. It adds no tables of its own.

```bash
grail generate accounts
grail db:prepare
```

People who are signed in now find a link on `/session`, their account page. It leads to `/account`, with a form for the password and one for the address. Sign-up is there too, but off until you [open it](#sign-up).

The code is part of your app. The rules are in `domain/accounts.go` and the pages in `web/controllers/accounts_controller.go`, each with tests.

## How it works {#rules}

An email address is how people get back into an account after they forget the password. So an address counts only once its owner has opened a link that was sent there.

| To | They need |
| --- | --- |
| Sign up | The link from the email, then a password |
| Change the password | The current password |
| Change the address | The current password, then the link from the new address, while signed in |

- A link works for 15 minutes. Opening it changes nothing, since mail programs open links by themselves to check them. The button on the page does the work.
- A link to change an address works only for the person who asked. If they mistype it and a stranger gets the email, the stranger can do nothing with it.
- A new password or address signs the person out everywhere else, and a new address is reported to the old one. A new password also disconnects [other apps](https://pkg.go.dev/github.com/mbriggs/grail/oauth).
- The sign-up page answers the same for an address that has an account. Only the email tells, and only its owner reads that.
- People can ask for three emails to an address in 15 minutes, whoever asks, and try the current password of an account ten times. Each server counts on its own, unless you [count in the database](/guides/production#scale).

Somebody who only signs in through another service has no password, so these forms refuse them. Ask for a fresh sign-in there instead.

## Send the links {#mail}

The emails use the settings of your [password resets](/guides/sign-in#password), on the web server and on the worker. Without `RESET_KEY` people can still change their password, and the rest is hidden.

This tries it out on your machine. It puts the emails in a directory instead of sending them.

```bash
export RESET_KEY="$(openssl rand -hex 32)"
export RESET_ORIGIN=https://blog.example.org RESET_FROM=blog@example.org
export MAIL_OUTBOX="$PWD/tmp/mail"
mkdir -p "$MAIL_OUTBOX"
grail server --worker ./cmd/worker
```

Ask for a new address, open the newest file in `tmp/mail`, and copy the part of the link from `/account` on to your own server.

The words are in `domain/account_mailer`. Run `go run ./cmd/mailers` to [see each email](/guides/email#preview) while you change it.

## Open sign-up {#sign-up}

First decide what a new account may do. On the blog every author can publish, and publishing emails every subscriber. You wouldn’t want a stranger to do that on their first day, so let only [editors](/guides/sign-in#roles) publish.

Then change one line in `web/controllers/accounts_controller.go`.

```go
const AllowSignUp = true
```

And link to the page from `web/views/session/new.html.grail`.

```grail
<p>{{ LinkTo("Create an account", "/account/new") }}</p>
```

Sign-up needs the key too, so without `RESET_KEY` that link leads nowhere.

When you turn it off again, links that were already sent stop working too.

## Give a new account more {#join}

`Join` in `domain/accounts.go` creates the user and signs them in, in one transaction. Whatever else an account needs belongs there, between the two. If it fails, no half-made account is left behind.

Say each account starts with a note of when it joined. Generate the table, then add the row.

```bash
grail generate model Welcome user:references joined_at:datetime
grail db:migrate
```

```go
_, err = Welcomes.Create(ctx, tx, Welcomes.UserID.Set(user.ID), Welcomes.JoinedAt.Set(time.Now()))
if err != nil {
	return NewSession{}, err
}
```

To ask for more on the form, such as a name, add the field to `web/views/accounts/confirm.html.grail`, read it in `Confirmed`, and pass it to `Join`.

## Let people leave {#leave}

Only you know what should happen to the things that a person made, so there is no button to delete an account. Before you write one, decide what goes with the account and what stays. Ask for the password as the other forms do, with `domain.CheckPassword`. Deleting the row in `users` ends the sessions with it.

## Test it {#test}

`web/accounts_test.go` goes through the pages as a person would and reads the emails. `domain/accounts_test.go` covers links that end at the wrong moment and browsers that were signed out. Both pass with sign-up on or off, so run them after each change.

```bash
go test ./domain ./web
```
