# Run the shop outside the checkout

Build the web server and password worker, copy them to an empty directory and check what each process needs to start.

## Build the pair {#build}

Use the [authenticated shop](/guides/password-reset#configuration). Stop the server and worker. This rehearsal uses local development data and sends no email. Start in the shop directory with a fresh destination.

```bash
bin/grail db:check
mkdir -m 700 ../shop-build
go build -trimpath -o ../shop-build/server .
go build -trimpath -o ../shop-build/worker ./cmd/worker
go build -trimpath -o ../shop-build/migrate ./cmd/migrate
```

The same commands build both applications. SQLite binaries omit the PostgreSQL driver.

Run `go version -m ../shop-build/server` to see what went into the binary. If you still see `pgx` in the SQLite build, check the application's imports. Code that [walks through records](/guides/find-records#batches) only needs `record`. Importing the PostgreSQL adapter `record/pg` for its options would bring in its driver. Both engines can still appear in `go.mod`.

On SQLite set an absolute path before changing directories. In the PostgreSQL shop keep `DATABASE_URL` in the environment and skip this line.

```bash
export GRAIL_SQLITE_PATH="$PWD/db/development.sqlite3"
```

The binaries include migrations and templates. The database and any [private files](/guides/portrait) live separately. If you added portraits, set `PORTRAIT_DIR` to the absolute path of the persistent directory on the server. Check that the service account can read and write there before accepting traffic.

## Check worker configuration {#worker}

In the same shell, use a test key and a placeholder relay. Leave the worker stopped after the check.

```bash
cd ../shop-build
unset GRAIL_RELOAD_VIEWS MAIL_OUTBOX SMTP_USERNAME SMTP_PASSWORD
export RESET_KEY="$(openssl rand -hex 32)"
export RESET_ORIGIN=https://shop.example.org
export RESET_FROM="Shop <support@example.org>"
export SMTP_ADDRESS=smtp.example.org
export SMTP_PORT=587
export SMTP_TLS=false
export MAIL_ONLY_TO=you@example.org
./worker check
```

The check opens the database and validates settings without contacting the relay. `MAIL_ONLY_TO` names who may get mail. Keep it on every system that isn’t production, since a copy of the database has your customers’ addresses. In production leave it out and set `GRAIL_ENV=production`. Here `false` selects STARTTLS. For implicit TLS use `true` and your relay’s port. Put only the host in `SMTP_ADDRESS`. Configure both `SMTP_USERNAME` and `SMTP_PASSWORD` if the relay requires authentication.

Try the local delivery setting alongside SMTP. This check should fail because the worker needs a single destination.

```bash
MAIL_OUTBOX="$PWD" ./worker check
```

## Check the web process {#web}

Keep the test key from the previous step. Listen on loopback. A built server won’t start until `GRAIL_ENV` says where it runs. Here that’s your own machine.

```bash
unset GRAIL_TRUSTED_PROXIES
export GRAIL_ENV=development
export GRAIL_ADDR=127.0.0.1:3000
./server
```

Visit [the health endpoint](http://127.0.0.1:3000/up), then [sign in](http://127.0.0.1:3000/session/new). The first request checks process liveness. The second loads a real template. Before directing traffic to a new instance, ask `/ready`, which also reaches the database in a generated shop. Stop the server with Ctrl+C.

## Put a proxy in front {#proxy}

Only configure trusted proxies when a proxy actually controls access to the listener. Give `GRAIL_TRUSTED_PROXIES` a comma-separated list of its address prefixes. The immediate trusted peer must supply one lowercase `X-Forwarded-Proto` value and a valid `X-Forwarded-For` chain. Have the proxy replace untrusted forwarding headers, validate the public host and terminate HTTPS. A direct request to the application from a trusted address without the required metadata gets 400. The health endpoint remains available.

## Check the production settings {#production}

With `GRAIL_ENV=production` the server won't start until it knows its host names and its proxy. Go back to the shop directory and check a set of settings before you deploy them.

```bash
GRAIL_ENV=production GRAIL_ALLOWED_HOSTS=shop.example.org \
  GRAIL_TRUSTED_PROXIES=10.0.0.0/8 GRAIL_ADDR=:3000 bin/grail check --deploy
```

Expect `Deployment settings passed.` Remove `GRAIL_ALLOWED_HOSTS` and run it again to see what the server would say.

| Setting | What to give it |
| --- | --- |
| `GRAIL_ALLOWED_HOSTS` | The host names visitors use, separated by commas. |
| `GRAIL_TRUSTED_PROXIES` | The addresses your proxy connects from. |
| `GRAIL_ADDR` | `:3000` if the proxy runs on another machine or outside the container. Without it the server only listens on the machine itself. |
| `SECRET_KEY_BASE` | At least 32 random bytes, if the shop has sign-in, live pages or agents. Use the same value on every server. |

In production the server refuses requests that didn't arrive at the proxy over HTTPS, and tells browsers to use HTTPS for the next year.

## Roll out a revision {#rollout}

1. Rehearse the [SQLite](/guides/backup) or [PostgreSQL](/guides/postgres-restore) restore. Run `./migrate` once, with the same `GRAIL_ENV` as the server. On PostgreSQL it can sign in as the owner of the tables, so that the server and worker don’t have to. Keep changes compatible with processes still serving the previous revision.
2. Supply both processes with the same database and persistent reset key. Replace the demonstration origin, sender and relay. Check the worker again. Test a real delivery to a controlled mailbox before accepting customer requests.
3. Supervise `./server` and `./worker` separately. Start only the queues you configured. The default worker handles password mail. Register [stock reviews](/guides/restocks#worker) when the warehouse is ready.
4. Drain traffic before sending SIGTERM. Allow at least the server’s ten-second shutdown window. Check active jobs and delivery outcomes before retrying work. Match [request IDs](/guides/reporting) across logs and keep reset URLs private.

## Stop a busy worker {#drain}

The generated [Runtime](https://pkg.go.dev/github.com/mbriggs/grail/job#Runtime) takes one job at a time. Measure time spent waiting for delivery before raising `runtime.Worker.Concurrency`. Each additional poll can use another database connection and another relay connection. Make the handler and error handler safe for concurrent calls.

On shutdown the worker stops taking new work and gives active polls 30 seconds by default. It then cancels their contexts and waits for them to return. Give external calls deadlines and allow the supervisor time beyond the grace period. Test with a slow delivery before choosing a shorter limit.

The process also ends when the database has stopped answering, if your handlers return once their context ends. It then waits up to five more seconds for the pool to close. With the default grace period, allow at least 45 seconds between SIGTERM and SIGKILL.

## Leave the worker enough connections {#connections}

A worker with too few database connections can run a long job twice. While a `Handle` job runs, Grail renews its claim every 20 seconds, and each renewal needs a connection. If other jobs hold every connection for a minute, the claim ends. Grail cancels the job's context, and the job can start again.

A `Handle` job also needs a connection to save its result. If the database is away at that moment, Grail keeps trying until the claim ends, which is usually 40 to 60 seconds. After that the finished job runs again. Once a stopping worker's grace period is over, Grail tries for five more seconds. A worker that is killed can't save anything, so guard an outside effect with [job.Once](https://pkg.go.dev/github.com/mbriggs/grail/job#Once) or make it safe to repeat.

A `HandleTx` job holds a connection for as long as it runs, and other jobs may hold more. Add up what your jobs can hold at the same time in one process, then leave a few connections free for claims, renewals and the dispatcher. pgx's default is the larger of four and the number of CPUs. Set the size in the URL with `pool_max_conns=20`. All processes together must stay below PostgreSQL's `max_connections`.

To stop a slow query from holding a connection of the web server, add `statement_timeout=15000` to its `DATABASE_URL`. That is 15 seconds. Leave it out for the worker and `./migrate`, whose statements can take longer, and for `bin/grail`, because `pg_dump` refuses the setting in a URL.

## Decide whether to send again {#smtp}

A relay can refuse a recipient before accepting any message body. [SendSMTP](https://pkg.go.dev/github.com/mbriggs/grail/mailer#Message.SendSMTP) retains the SMTP refusal code on a `*textproto.Error`. A temporary 4xx refusal may clear. Investigate a permanent 5xx refusal before retrying.

Losing the final acknowledgement is different. The relay may already have the whole message. Check for [ErrDeliveryUnknown](https://pkg.go.dev/github.com/mbriggs/grail/mailer#ErrDeliveryUnknown) and reconcile with the relay first. A mail job that uses [job.Once](https://pkg.go.dev/github.com/mbriggs/grail/job#Once), as the generated password mail does, fails at once in that case and never sends by itself again. A worker killed while it was sending ends the same way. Once the relay confirms acceptance, a failed QUIT does not undo it.
