# Production

Release without an interruption, notice when something breaks, and make it faster.

Your application is online, and now people rely on it. This page is about changing it without interrupting them, noticing when something breaks, and getting back what was lost.

Start with [the blog on a server of your own](/guides/blog-deploy). The examples continue there, with its two services `blog` and `blog-worker`, the programs in `/srv/blog`, the settings in `/etc/blog.env`, and the `as_blog` function. They use `example.org` where your own names belong.

## Release without an interruption {#release}

While the server restarts, nobody answers for a second or two. Let Caddy hold on to the requests that arrive in that time. Change `/etc/caddy/Caddyfile`, then reload it.

```caddyfile
blog.example.org {
	reverse_proxy 127.0.0.1:3000 {
		lb_try_duration 15s
	}
}
```

Caddy keeps trying for up to 15 seconds, so a reader only notices a slow page. The old server does its part. When it’s told to stop, it takes no new requests and gives the running ones ten seconds to finish. Pages with live updates connect again by themselves.

Now a release goes in this order. Try the new programs in a folder of their own first. Replace the ones that work only when that went well.

```bash
sudo mkdir -p /srv/blog-next /srv/blog-previous
sudo install blog-build/server blog-build/worker blog-build/migrate blog-build/create-user blog-build/grail /srv/blog-next/
as_blog /srv/blog-next/grail db:backup "/var/lib/blog/before-$(date +%F-%H%M).sqlite3"
as_blog /srv/blog-next/migrate
as_blog /srv/blog-next/worker check
sudo install /srv/blog/* /srv/blog-previous/
sudo install /srv/blog-next/* /srv/blog/
sudo systemctl restart blog blog-worker
curl --fail --retry 10 --retry-connrefused http://127.0.0.1:3000/ready
```

Installing a program doesn’t touch the one that’s running. Migrations come before the restart because the new server refuses to start while one is missing. If `migrate` or `worker check` fails, stop there. The old version is still running, and still in `/srv/blog` if the machine restarts.

That means the old version works with the new tables for a moment. Adding a table or an optional column is safe. Removing or renaming takes [more than one release](/guides/database#deploy). The same goes for [jobs that are already waiting](/guides/jobs#change).

## Go back {#back}

If the new version misbehaves, put the previous programs back.

```bash
sudo install /srv/blog-previous/* /srv/blog/
sudo systemctl restart blog blog-worker
```

Leave the database as it is. The previous version starts even though there are migrations it doesn’t know, and if they only added something, it works. Restore the backup only if the release destroyed data, since you’d also lose everything written after it.

`go version -m /srv/blog/server` shows which commit a program was built from, in the line with `vcs.revision`.

## Try it somewhere else first {#staging}

For a change that worries you, run a second copy with `GRAIL_ENV=staging`, on its own host name and with its own database. It follows the same rules as production. Its worker refuses to start with a mail server unless `MAIL_ONLY_TO` lists who may get mail.

```bash
GRAIL_ENV=staging
GRAIL_ALLOWED_HOSTS=staging.example.org
MAIL_ONLY_TO=you@example.org
```

A backup of production makes the best test data, and it also holds your readers’ addresses. Protect the copy just as well. Grail refuses to start on it until you’ve said that it’s meant for staging, which you do in the copy.

```sql
UPDATE grail_metadata SET value='staging' WHERE key='environment';
```

Jobs that were waiting in production are in the copy too. `MAIL_ONLY_TO` holds back their mail, but nothing holds back a job that calls another service. Look at what’s waiting before you start the copy’s worker.

## Know that it’s running {#health}

| Address | Answers 200 when |
| --- | --- |
| `/up` | the server runs |
| `/ready` | it also reaches its database |

Have a service outside your network ask `https://blog.example.org/ready` every minute, and write to you when it fails. A check on the same machine goes down with it. If something restarts your application automatically, give it `/up`. Restarting doesn’t help when it’s the database that’s away.

## Hear about errors {#errors}

Every unexpected error is a line in the log. So is every job that gives up.

```bash
sudo journalctl -u blog -u blog-worker --since "1 hour ago"
```

A line has the kind of error, the route and a request ID. The visitor gets the same ID in the `X-Request-ID` header. The line leaves out the error’s message, because that can contain what somebody typed. Search the log for that ID to follow one request.

You won’t read the log every day, so send the errors to where you will see them. A subscriber gets each one, along with the log. This one posts to an address that takes JSON, such as a chat’s webhook. For a service that collects errors, call its Go package instead. Save it as `internal/alert/alert.go`.

```go
// Package alert tells us about errors that nobody handled.
package alert

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"sync/atomic"
	"time"

	"github.com/mbriggs/grail/report"
)

// Watch sends errors to ALERT_URL, at most one a minute. The log has them all.
func Watch(ctx context.Context) context.Context {
	url := os.Getenv("ALERT_URL")
	if url == "" {
		return ctx
	}
	var last atomic.Int64
	return report.WithSubscriber(ctx, "alert", func(ctx context.Context, e report.Event) {
		now, before := time.Now().Unix(), last.Load()
		if e.Handled || now-before < 60 || !last.CompareAndSwap(before, now) {
			return
		}
		if err := send(ctx, url, e); err != nil {
			slog.Warn("alert not sent", "error_type", fmt.Sprintf("%T", err))
		}
	})
}

var client = http.Client{Timeout: 3 * time.Second}

func send(ctx context.Context, url string, e report.Event) error {
	text := fmt.Sprintf("%T in %s", e.Err, e.Source)
	for _, name := range []string{"route", "request_id", "queue", "job_id"} {
		if value, ok := e.Fields[name]; ok {
			text += fmt.Sprintf(", %s %v", name, value)
		}
	}
	body, err := json.Marshal(map[string]string{"text": text})
	if err != nil {
		return err
	}
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return err
	}
	r.Header.Set("Content-Type", "application/json")
	w, err := client.Do(r)
	if err != nil {
		return err
	}
	defer w.Body.Close()
	if w.StatusCode >= 300 {
		return fmt.Errorf("alert refused with %d", w.StatusCode)
	}
	return nil
}
```

`e.Message()` has the text of the error, and `e.Fields` whatever your code added. Send those only to a service that may see your users’ data. The request waits for the subscriber, so give it a short time limit. When everything fails at once, one message a minute is enough, and your visitors don’t all wait for the chat.

In `main.go`, replace the last line of `run`. Import `net` and `example.com/blog/internal/alert`.

```go
	return web.Serve(ctx, &http.Server{
		Addr: os.Getenv("GRAIL_ADDR"), Handler: handler, ReadHeaderTimeout: 5 * time.Second,
		BaseContext: func(net.Listener) context.Context { return alert.Watch(context.Background()) },
	})
```

In `cmd/worker/main.go`, do the same for jobs, above the line that returns `runtime.Run`.

```go
	ctx = alert.Watch(ctx)
```

## Watch the jobs {#jobs}

When the worker stops, no page looks different. Mail just doesn’t arrive. Look at these now and then, and after every release.

```bash
as_blog /srv/blog/grail jobs:processes
as_blog /srv/blog/grail jobs:status domain-send-post
as_blog /srv/blog/grail jobs:effects
```

The first lists the workers that are alive. In the second, `HumanLatency` is how long the oldest job has been ready and waiting, and `Failed` counts the jobs that gave up. The third lists calls whose outcome nobody knows, such as an email that may or may not have gone out. [The jobs guide](/guides/jobs#failures) says what to do with each.

## Back up, and practise the restore {#backup}

Have the server make a copy every night. Save this as `/etc/systemd/system/blog-backup.service`.

```ini
[Unit]
Description=Copy the database of the blog

[Service]
Type=oneshot
User=blog
EnvironmentFile=/etc/blog.env
WorkingDirectory=/var/lib/blog
ExecStart=/bin/sh -c '/srv/blog/grail db:backup "/var/lib/blog/nightly-$$(date +%%F-%%H%%M%%S).sqlite3"'
ExecStartPost=/usr/bin/find /var/lib/blog -name "nightly-*.sqlite3" -mtime +14 -delete
```

And this as `/etc/systemd/system/blog-backup.timer`. Then run `sudo systemctl enable --now blog-backup.timer`.

```ini
[Unit]
Description=Copy the database of the blog every night

[Timer]
OnCalendar=*-*-* 03:30:00
Persistent=true

[Install]
WantedBy=timers.target
```

Have another machine fetch the copies. If the server could reach the place where they’re kept, whoever breaks into it could delete them too. Fetch uploaded files as well, since they aren’t in the database.

A few times a year, restore one on a machine that has nothing else of yours, and note how long it takes. Keep the worker off while you do, or it sends the mail that was waiting. [Back up and restore](/guides/backup) has the commands for both databases. With a nightly copy you can lose a day. If that’s too much, copy more often, or use a PostgreSQL host that can go back to any minute.

## Change a secret {#secrets}

Change a secret when it may have leaked, or when somebody who knew it leaves. Edit `/etc/blog.env`, then restart both services.

| Secret | What changing it does |
| --- | --- |
| `SECRET_KEY_BASE` | Nobody is signed out. An open page that loses its connection gets no live updates until it’s loaded again. Grail also forgets which browsers people have signed in from, so its limit on guesses counts there too until they next sign in. |
| `RESET_KEY` | Password links from the last 15 minutes stop working. |
| `SMTP_PASSWORD` | Nothing, if you change it at the mail provider first. |

To change `SECRET_KEY_BASE` without either, put the old one in `SECRET_KEY_BASE_PREVIOUS`, unless it leaked. With several servers, first give the new secret to all of them as the previous one. Then swap the two. Take the old one out 30 days after the last server has changed, when Grail forgets those browsers anyway. A page that’s been open since then needs to be loaded again for live updates.

Sessions are rows in the database, so a new secret doesn’t end them. To sign everybody out, run `DELETE FROM sessions`.

## When one server isn’t enough {#scale}

A single server with SQLite goes a long way, and it’s the least work. All its programs have to run on one machine, next to the file. Move to PostgreSQL when you want a second web server, or when the application has to stay up while a machine fails.

With several servers, whatever one of them keeps to itself has to go to a place they share.

- **Settings.** `SECRET_KEY_BASE` and `RESET_KEY` are the same on all of them.
- **Uploaded files** go to [a storage service](https://github.com/mbriggs/grail/blob/main/storage/README.md) instead of the disk.
- **Limits** are counted by each server on its own, so two let through twice as much. Run `grail generate install cache` and `grail db:migrate`, then count in the database. In `web/routes.go`, this takes the place of the line with `memory.NewCounters`. Import `github.com/mbriggs/grail/cache` instead of `cache/memory`.

```go
app.Limits = cache.Store{DB: db, Namespace: "limits"}
```

Sessions, live updates and jobs already go through the database. You can also run several workers, and a schedule still queues each run once.

The load balancer should ask `/ready`, and send visitors only to servers that answer 200. Run `migrate` once, then restart one server at a time.

## Make it faster {#speed}

Measure first. Run your own build against a copy of the real data, and have a load tester ask for your most used pages, several at a time. Note how many it gets per second and how long the slowest few take. Change one thing, then measure again. A slow page is often waiting for the database, so look at [its queries](/guides/find-records) before you change any of these.

| Setting | When to change it |
| --- | --- |
| Connections on SQLite | A generated web server opens four, in `main.go`. Raise `SetMaxOpenConns` and `SetMaxIdleConns` together if more slow reads than that run at once. Writes still go one at a time. |
| Connections on PostgreSQL | The default is four, or one for each processor if there are more. Set it with `pool_max_conns=20` in `DATABASE_URL`. All programs together have to stay below the database’s `max_connections`. |
| `statement_timeout=15000` in the web server’s `DATABASE_URL` | Ends a query after 15 seconds, so that one can’t hold up the rest. Leave it out for the worker, `migrate` and `grail`. PgBouncer refuses it unless you list it in `ignore_startup_parameters`. |
| `runtime.Worker.Concurrency` in `cmd/worker/queues.go` | Jobs wait while the machine has nothing to do. Each running job can hold a connection, so leave the worker a few more. Without a free one, Grail can’t renew its claim on a long job, and the job runs twice. |
| `GOMEMLIMIT` | In a container with little memory. Set it to about nine tenths of what the container may use. |

Go uses every processor by itself, so there are no processes or threads to count. A response has to finish within 30 seconds. After that the visitor gets nothing, but your code keeps running, so give calls to other services a time limit of their own. Work that takes longer belongs in [a job](/guides/jobs).

## Upgrade Grail {#upgrade}

Do it in a branch, and read what changed.

1. Point `go.mod` at the new version and run `go mod tidy`.
2. Get the tables that the new version needs. Name the parts your application uses.
3. Regenerate the records, and run all the tests.

```bash
grail generate install job cable
grail db:migrate
grail db:generate
go vet ./...
go test -count=1 ./...
bin/browser
```

The first command only adds migrations that are missing. Code that a generator once wrote is yours, so an upgrade doesn’t change it. To see what’s new there, generate a fresh application and compare. [Upgrade Grail](/guides/upgrades) goes further.

## When something is wrong {#trouble}

| What you see | Where to look |
| --- | --- |
| The server doesn’t start | `sudo journalctl -u blog -n 20`. It names the setting or the missing migration. |
| “Forbidden host.” | `GRAIL_ALLOWED_HOSTS` lacks the name in the address bar. |
| “HTTPS required.” | The request didn’t come through the proxy, or `GRAIL_TRUSTED_PROXIES` doesn’t list its address. |
| `/up` answers and `/ready` doesn’t | The database. Look at its log, and at the free space on the disk. |
| Mail doesn’t arrive | `jobs:processes` first, then `jobs:failures` and `jobs:effects`. |
| One page fails | Search the log for its request ID. Then repeat it on your own machine, where the browser shows the line. |

Free disk space is worth an alert of its own. A full disk stops the database and the log at the same time, and `/ready` may not notice.

## Where to go next {#next}

- [Background jobs](/guides/jobs#failures), and how they fail
- [Back up and restore](/guides/backup), before you need it
- [Commands and settings](/guides/commands)
