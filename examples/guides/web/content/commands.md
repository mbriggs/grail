# Commands and settings

See what the grail command does, and add commands and settings of your own.

You work on an application with one command, grail, and tell it where it runs with environment variables. This page shows what the command can do, which settings there are, and how to add your own of both.

The examples use the [finished blog](/guides/blog-subscribers).

## Which grail runs {#grail}

Your application has a Grail of its own, `bin/grail`. Its version is the one in `go.mod`, so everybody who works on the application gets the same. The `grail` you installed looks for that one and runs it, also from a folder further down. On a machine without an installed `grail`, such as one that runs your tests, write `bin/grail`.

`bin/grail help` lists every command that your version has.

| Command | What it does |
| --- | --- |
| `grail new ../blog` | Starts an application. Add `--sqlite` if you don’t want PostgreSQL. |
| `grail server` | Runs it, and rebuilds it when you save a file |
| `grail routes` | Lists the addresses it answers, and the code behind each |
| `grail generate` | Writes code for you |
| `grail db:migrate` and others | Look after the database |
| `grail jobs:queues` and others | Look after [background jobs](/guides/jobs#watch) |
| `grail lint` and `grail fmt` | Find mistakes, and format templates |
| `grail check --deploy` | Checks the host names, the proxy and the keys for a server |

For tests, use [`go test` and `bin/browser`](/guides/testing).

## Run it while you work {#server}

```bash
grail server --worker ./cmd/worker
```

Leave out `--worker` if you don’t need background jobs. The address is `http://127.0.0.1:3000`. `-p 4000` takes another port, and `-b 0.0.0.0` lets other devices on your network in, so use that only on a network you trust.

When something fails, the browser shows the error and your code. Jobs have no page for that. With `--debug-errors`, their messages go to the terminal. They can contain your users’ data, so don’t use it while you share your screen.

To see which code answers an address, ask for it.

```bash
grail routes GET /posts/1
grail routes comments
```

The second finds every route with that word in its address or code. Both start your application to ask it, so they need its database.

## Let it write code {#generate}

| `grail generate …` | Writes |
| --- | --- |
| `scaffold Link url:string` | A table, its form and pages, and a test |
| `scaffold --in billing Invoice number:string` | The same, in [a module](/guides/modules) |
| `controller Reports Overview` | Pages without a table |
| `controller Archive --from posts title body` | Pages for a table you already have |
| `migration AddNoteToPosts note:text` | [A change to the database](/guides/database) |
| `job domain SendDigest` | [A background job](/guides/jobs) |
| `authentication` | [Accounts and sign-in](/guides/sign-in) |
| `live` | Live updates, and the JavaScript they need |
| `stimulus counter` | [A script for a part of a page](/guides/pages) |
| `browser` | [Tests in a real browser](/guides/testing#browser) |
| `oauth`, then `mcp` | [Access for other applications](https://github.com/mbriggs/grail/blob/main/oauth/README.md) and [for AI agents](https://github.com/mbriggs/grail/blob/main/mcp/README.md) |

`grail generate job --help` shows what one of them takes, with an example. `g` is short for `generate`. The code is yours from then on. A generator doesn’t replace a file that you changed. If it has to add a line to a file you changed too much, it prints the line instead.

There’s no command that takes generated code away again. Commit before you generate, and Git is that command. If you already ran the migration, take that back first, while its file is still there.

```bash
grail db:rollback
git status --short
```

Then remove the new files from that list, and restore the changed ones with `git restore`.

## Work with the database {#database}

| Command | What it does |
| --- | --- |
| `grail db:prepare` | Makes the database if there’s none, and runs what’s missing. Right for a new checkout. |
| `grail db:migrate` | Runs new migrations |
| `grail db:rollback` | Takes back the newest |
| `grail db:migrate:status` | Lists them all, with what has run |
| `grail db:generate --check` | Fails if the Go code no longer matches the tables |
| `grail db:backup copy.sqlite3` | Copies an SQLite database that’s in use |

[Shape the database](/guides/database) explains the first four.

## Check your code {#check}

```bash
grail lint
grail fmt -w web
```

`lint` finds what the compiler can’t, such as a query inside a loop, or a page that no controller loads. `fmt` formats your templates, as `go fmt ./...` does for Go. Where your tests run for everybody, use `grail fmt --check .`, which changes nothing and fails instead.

## Tell it where it runs {#environments}

`GRAIL_ENV` has four values. Any other stops the application, so that a typing mistake can’t turn off what protects it. The `grail` commands take `development` if you leave it out. A server you built yourself doesn’t start then.

| `GRAIL_ENV` | Use it | What’s different |
| --- | --- | --- |
| `development` | On your own machine | Errors are shown in the browser. `grail server` sets it for you. |
| `test` | For a database that only tests use | You rarely set it. Browser tests do so themselves. |
| `staging` | On a server for trying things out | The same rules as in production, but [mail goes only to the addresses](/guides/production#staging) in `MAIL_ONLY_TO`. |
| `production` | On the real server | Needs HTTPS, its host names and its proxy, and doesn’t start without them. |

On SQLite, each environment has a file of its own, such as `db/development.sqlite3`. On PostgreSQL, `DATABASE_URL` decides which database you get. Without it, the usual `PGDATABASE` and its relatives do. Either way the database remembers its environment. A server for production refuses one that was made for development, and the other way round.

## Settings {#settings}

Settings are environment variables. There’s no settings file, and Grail doesn’t read `.env`. For one command, put them in front.

```bash
GRAIL_SQLITE_PATH="$PWD/db/try.sqlite3" grail db:prepare
```

These are the ones you’ll need most.

| Setting | For |
| --- | --- |
| `GRAIL_ENV` | Where it runs |
| `GRAIL_ADDR` | The address and port it listens on |
| `DATABASE_URL` or `GRAIL_SQLITE_PATH` | The database |
| `GRAIL_ALLOWED_HOSTS`, `GRAIL_TRUSTED_PROXIES` | [The names it answers to, and the proxy in front](/guides/blog-deploy#settings) |
| `SECRET_KEY_BASE` | Signing. `grail server` makes one up and keeps it for you. |
| `RESET_KEY`, `RESET_ORIGIN`, `RESET_FROM` | Emails for a forgotten password |
| `SMTP_ADDRESS` and the other `SMTP_` settings, or `MAIL_OUTBOX` | Sending mail, or writing it to a folder instead |
| `MAIL_ONLY_TO` | Who may get mail outside production |
| `GRAIL_APP_TEST_URL` | The database for tests, on PostgreSQL |

Everything else is Go code. How many jobs run at once is in `cmd/worker/queues.go`, and how long a session lasts is in `domain/authentication.go`. Change it there. Only make a setting of what differs from one server to the next, or has to stay out of Git.

## Add a setting of your own {#own}

Say you want to close the comments on a day when nobody can look after them, without a new release. Save this as `web/settings.go`.

```go
package web

import (
	"errors"
	"os"
	"strconv"
)

// commentsClosed reads BLOG_COMMENTS_CLOSED. Without it, comments are open.
func commentsClosed() (bool, error) {
	value := os.Getenv("BLOG_COMMENTS_CLOSED")
	if value == "" {
		return false, nil
	}
	closed, err := strconv.ParseBool(value)
	if err != nil {
		return false, errors.New("set BLOG_COMMENTS_CLOSED to true or false")
	}
	return closed, nil
}
```

In `web/controllers/application_controller.go`, add a field to `ApplicationController`.

```go
	CommentsClosed bool
```

In `web/routes.go`, set it below `app := application(db)`.

```go
	closed, err := commentsClosed()
	if err != nil {
		return nil, err
	}
	app.CommentsClosed = closed
```

Every controller and template now has the answer. In `web/views/posts/show.html.grail`, put the comment form in a condition.

```grail
{% if view.CommentsClosed %}
<p>Comments are closed today.</p>
{% else %}
{% FormWith(data.Form) do |f| %}
	{{ f.Rows() }}
	{{ f.Submit("Post comment") }}
{% end %}
{% end %}
```

Somebody may still have the page open from before, so the server has to refuse too. Put this at the top of `Comment` in the posts controller.

```go
	if c.CommentsClosed {
		return c.RedirectWithNotice(c.Paths.Show(id), "Comments are closed today."), nil
	}
```

To close the comments, set `BLOG_COMMENTS_CLOSED=true` and restart the server.

Read a setting once, when the application starts, and return an error if it makes no sense. Then a mistake shows up while you deploy, and not when the first reader comes along. For the same reason, don’t log a value that could be a password. Say the name of the setting instead.

## Keep secrets out of Git {#secrets}

A secret is a setting that lets somebody in, such as a password for the mail server. Grail has no encrypted file for them in your repository. Keep them where the application runs, readable only by it. On a server of your own that’s [a file outside the project](/guides/blog-deploy#settings). A hosting company has a page for them, often called secrets or environment.

On your own machine you rarely need a real one. Leave out the mail settings and write mail to a folder with `MAIL_OUTBOX`. If you do need a few, put them in `.env`, which a new application’s `.gitignore` leaves out, and load it in the terminal you start the server from.

```bash
set -a; . ./.env; set +a
```

They stay set until you close that terminal, so run your tests in another one.

If a secret ever gets into Git, removing it in the next commit doesn’t help, because it’s still in the history. Make a new one where it came from.

## Write a command of your own {#command}

Some work has no page, such as correcting data once or making a list for somebody. Make it a small Go program in `cmd`. It can use all of your domain code. This one prints the addresses of your subscribers. Save it as `cmd/subscribers/main.go`.

```go
// Command subscribers prints everybody who gets new posts by email.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"

	"example.com/blog/domain"
	"example.com/blog/internal/boot"
)

func main() {
	if err := run(context.Background()); err != nil {
		slog.Error("Could not list subscribers", "error", err)
		os.Exit(1)
	}
}

func run(ctx context.Context) (result error) {
	pool, err := boot.Database(ctx)
	if err != nil {
		return err
	}
	defer func() { result = errors.Join(result, pool.Close()) }()

	r := domain.Subscribers
	subscribers, err := r.Order(r.Email.Asc()).All(ctx, boot.Wrap(pool))
	if err != nil {
		return err
	}
	for _, s := range subscribers {
		fmt.Println(s.Email)
	}
	return nil
}
```

```bash
GRAIL_SQLITE_PATH="$PWD/db/development.sqlite3" go run ./cmd/subscribers
```

`boot.Database` opens the same database as the server, with the same checks. On PostgreSQL, `pool.Close` returns nothing, so write `defer pool.Close()`. `cmd/create-user` shows how to take an argument and ask for a password.

For a server without Go, [build it](/guides/blog-deploy#build) next to the others. If it should run every night, make it [a job with a schedule](/guides/jobs#schedule) instead. Then you see when it fails.

If you want to try something out with real records, write a test with `testapp.Records(t)`. Grail has no console like Rails has.

## Where to go next {#next}

- [Put the blog online](/guides/blog-deploy), step by step
- [Production](/guides/production)
- [All commands in detail](https://github.com/mbriggs/grail/blob/main/cmd/grail/README.md)
