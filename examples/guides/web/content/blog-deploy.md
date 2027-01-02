# Put the blog online

Run your blog on a server of your own, with HTTPS, a worker that sends the mail, and a backup you have tried.

Start with the [finished blog](/guides/blog-subscribers). You need a Linux server you can sign in to, a domain name that points to it, and an account with a mail provider that accepts SMTP. The commands use `blog.example.org`. Put your own name there.

## Slow down strangers {#limits}

Two forms on your blog are open to anyone, comments and email sign-up. On the internet, programs find such forms and fill them in all day. Allow each visitor ten in ten minutes.

In `web/routes.go`, give every controller a place to count. Import `github.com/mbriggs/grail/cache/memory` and add this below `app := application(db)`.

```go
app.Limits = memory.NewCounters(16 << 20)
```

In `web/controllers/posts/posts_controller.go`, add this to the list in `Filters`.

```go
{
	Before: web.Limit[*PostsController](web.RateLimit{Scope: "public-forms", Max: 10, Within: 10 * time.Minute}, nil),
	Only:   []string{"POST comments"},
},
```

In the subscribers controller, import `time` and do the same for `Create`.

```go
{
	Before: web.Limit[*SubscribersController](web.RateLimit{Scope: "public-forms", Max: 10, Within: 10 * time.Minute}, nil),
	Only:   []string{"Create"},
},
```

A limit is a filter, like the sign-in check. After ten tries the visitor gets status 429, “too many requests”, and the action doesn’t run. Both limits have the same `Scope`, so they share one count.

Save this as `web/limits_test.go`.

```go
package web_test

import (
	"net/url"
	"testing"

	"example.com/blog/web"
	"github.com/mbriggs/grail/web/webtest"
)

func TestPublicFormLimit(t *testing.T) {
	handler, err := web.Routes(requestDB(t))
	if err != nil {
		t.Fatal(err)
	}
	visitor := webtest.New(t, handler, "https://blog.example")
	address := url.Values{"subscriber[email]": {"cy@example.org"}}
	for range 10 {
		visitor.Submit("/subscribers/new", "/subscribers", address, 303)
	}
	visitor.Submit("/subscribers/new", "/subscribers", address, 429)
}
```

```bash
go test ./...
```

## Build it {#build}

Go turns the blog into programs that need nothing else on the server. Templates, styles and migrations are inside them.

```bash
mkdir -p ../blog-build
export GOOS=linux GOARCH=amd64
go build -trimpath -o ../blog-build/server .
go build -trimpath -o ../blog-build/worker ./cmd/worker
go build -trimpath -o ../blog-build/migrate ./cmd/migrate
go build -trimpath -o ../blog-build/create-user ./cmd/create-user
go build -trimpath -o ../blog-build/grail github.com/mbriggs/grail/cmd/grail
unset GOOS GOARCH
```

If your server has an ARM processor, use `GOARCH=arm64`. The last program is the `grail` command, which you’ll use for backups and failed jobs.

## Write down the settings {#settings}

On your own machine the blog fills in what’s missing. In production it refuses to start until you’ve decided. Save this as `../blog-build/blog.env`, outside your repository, because it holds secrets.

```bash
GRAIL_ENV=production
GRAIL_ALLOWED_HOSTS=blog.example.org
GRAIL_TRUSTED_PROXIES=127.0.0.1/32
GRAIL_ADDR=127.0.0.1:3000
GRAIL_SQLITE_PATH=/var/lib/blog/blog.sqlite3
SECRET_KEY_BASE=replace-me
RESET_KEY=replace-me
RESET_ORIGIN=https://blog.example.org
RESET_FROM="Blog <blog@example.org>"
BLOG_ORIGIN=https://blog.example.org
BLOG_FROM="Blog <blog@example.org>"
SMTP_ADDRESS=smtp.example.org
SMTP_USERNAME=replace-me
SMTP_PASSWORD=replace-me
```

| Setting | Why it’s there |
| --- | --- |
| `GRAIL_ENV` | Turns on HTTPS and the checks below, and lets mail go to real people. |
| `GRAIL_ALLOWED_HOSTS` | The blog answers only to its own name. |
| `GRAIL_TRUSTED_PROXIES` | The program in front of the blog. Only it may say who a visitor is, which the limits depend on. |
| `GRAIL_ADDR` | Listens on the server itself, so visitors have to come through that program. |
| `SECRET_KEY_BASE` | Signs the live connections, and lets sign-in recognize browsers it has seen. |
| `RESET_KEY` | Protects password reset links. |

Run this twice, and use one result for `SECRET_KEY_BASE` and the other for `RESET_KEY`.

```bash
openssl rand -hex 32
```

Then check the settings before you send them anywhere.

```bash
(set -a; . ../blog-build/blog.env; grail check --deploy)
```

Expect `Deployment settings passed.` The parentheses keep these settings out of your terminal afterwards.

## Set up the server {#server}

Copy the folder over and sign in.

```bash
scp -r ../blog-build you@blog.example.org:
ssh you@blog.example.org
```

The next commands run on the server. They create a user for the blog that can’t sign in and owns nothing but its own data. If someone finds a hole in your blog, that’s all they reach.

```bash
sudo useradd --system --home-dir /var/lib/blog --create-home blog
sudo chmod 700 /var/lib/blog
sudo mkdir -p /srv/blog
sudo install blog-build/server blog-build/worker blog-build/migrate blog-build/create-user blog-build/grail /srv/blog/
sudo install -m 640 -g blog blog-build/blog.env /etc/blog.env
rm -r blog-build
```

Create the tables and your account, then check that the worker accepts its settings.

```bash
as_blog() { sudo -u blog sh -c 'set -a; . /etc/blog.env; cd /var/lib/blog; exec "$@"' sh "$@"; }
as_blog /srv/blog/migrate
as_blog /srv/blog/create-user you@example.org
as_blog /srv/blog/worker check
```

## Keep it running {#services}

Linux uses systemd to start programs, and to start them again if they stop. Save this as `/etc/systemd/system/blog.service`.

```ini
[Unit]
Description=Blog
After=network-online.target
Wants=network-online.target

[Service]
User=blog
EnvironmentFile=/etc/blog.env
ExecStart=/srv/blog/server
Restart=on-failure
NoNewPrivileges=true
ProtectSystem=strict
ReadWritePaths=/var/lib/blog

[Install]
WantedBy=multi-user.target
```

Save the worker’s as `/etc/systemd/system/blog-worker.service`.

```ini
[Unit]
Description=Blog worker
After=network-online.target
Wants=network-online.target

[Service]
User=blog
EnvironmentFile=/etc/blog.env
ExecStart=/srv/blog/worker
Restart=on-failure
TimeoutStopSec=45
NoNewPrivileges=true
ProtectSystem=strict
ReadWritePaths=/var/lib/blog

[Install]
WantedBy=multi-user.target
```

When it’s told to stop, the worker finishes the email it’s sending. `TimeoutStopSec` gives it the time.

```bash
sudo systemctl daemon-reload
sudo systemctl enable --now blog blog-worker
curl -i http://127.0.0.1:3000/ready
```

`/ready` answers 200 once the blog can reach its database. If it doesn’t, `sudo journalctl -u blog` shows why.

## Add HTTPS {#https}

A web server in front of the blog handles HTTPS. [Caddy](https://caddyserver.com/docs/install) gets a certificate by itself and renews it. Install it, then make this the whole of `/etc/caddy/Caddyfile`.

```caddyfile
blog.example.org {
	reverse_proxy 127.0.0.1:3000
}
```

```bash
sudo systemctl reload caddy
```

Open your blog in a browser. Sign in, publish a post, and subscribe with an address of your own to see that mail arrives. Then try a post in two windows to check that comments still appear by themselves.

## Back it up, and check the backup {#backup}

Everything your readers and authors wrote is in one file. Don’t copy it while the blog is running, because you could catch it halfway through a change. The `grail` command makes a safe copy.

```bash
as_blog /srv/blog/grail db:backup /var/lib/blog/backup-1.sqlite3
```

Run it every day from a timer and move each copy to another machine. A backup on the same server is gone when the server is.

You only know that a backup works once you’ve opened one. The file belongs to the `blog` user, so first make a copy you can read.

```bash
sudo install -m 600 -o "$USER" /var/lib/blog/backup-1.sqlite3 "$HOME/"
```

On your own machine, fetch it and start the blog with it.

```bash
scp you@blog.example.org:backup-1.sqlite3 .
GRAIL_SQLITE_PATH="$PWD/backup-1.sqlite3" grail server
```

Your posts should all be there. Delete both copies when you’re done, since they hold people’s addresses.

## Release a change {#release}

1. Run `go test ./...` and `bin/browser`, then build again.
2. Copy the folder to the server and make a backup.
3. Replace the programs in `/srv/blog` with `sudo install`, as before.
4. Run `as_blog /srv/blog/migrate`.
5. Run `sudo systemctl restart blog blog-worker`.

The old version runs for a moment after the migration. Adding a column is fine. Before you remove one, first release a version that no longer uses it.

## Where to go next {#next}

You’ve built and deployed an application with accounts, private drafts, live pages, background jobs and email. From here, [running it in production](/guides/production) goes on where this page ends, and the other guides cover one subject each.
