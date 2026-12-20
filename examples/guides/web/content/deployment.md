# Run the shop outside the checkout

Build the web server and password worker, copy them to an empty directory and check what each process needs to start.

## Build the pair {#build}

Use the [authenticated shop](/guides/password-reset#configuration). Stop the server and worker. This rehearsal uses local development data and sends no email. Start in the shop directory with a fresh destination.

```bash
bin/grail db:check
mkdir -m 700 ../shop-build
go build -trimpath -o ../shop-build/server .
go build -trimpath -o ../shop-build/passwords ./cmd/passwords
```

If you deploy only on SQLite, add `-tags=grail_sqlite` after `go build` in both commands to leave the PostgreSQL adapters out of the binaries. Keep the default build for the CLI, tests and any application that uses PostgreSQL.

Run `go version -m ../shop-build/server` to see what went into the binary. If you still see `pgx` in the SQLite build, check the application's imports. The [stock export](/guides/queries#low-stock) uses `record/core` for batch options. Importing the PostgreSQL package `record` just for those options would bring in its driver. Both engines can still appear in `go.mod`.

On SQLite set an absolute path before changing directories. In the PostgreSQL shop keep `DATABASE_URL` in the environment and skip this line.

```bash
export GRAIL_SQLITE_PATH="$PWD/db/development.sqlite3"
```

The binaries include migrations and templates. The database and any [private files](/guides/portrait) live separately. If you added portraits, set `PORTRAIT_DIR` to the absolute path of the persistent directory on the server. Check that the service account can read and write there before accepting traffic.

## Check worker configuration {#worker}

In the same shell, use a test key and a placeholder relay. Leave the worker stopped after the check.

```bash
cd ../shop-build
unset GRAIL_RELOAD_VIEWS RESET_OUTBOX SMTP_USERNAME SMTP_PASSWORD
export RESET_KEY="$(openssl rand -hex 32)"
export RESET_ORIGIN=https://shop.example.org
export RESET_FROM="Shop <support@example.org>"
export SMTP_ADDRESS=smtp.example.org
export SMTP_PORT=587
export SMTP_TLS=false
./passwords check
```

The check opens the database and validates settings without contacting the relay. Here `false` selects STARTTLS. For implicit TLS use `true` and your relay’s port. Put only the host in `SMTP_ADDRESS`. Configure both `SMTP_USERNAME` and `SMTP_PASSWORD` if the relay requires authentication.

Try the local delivery setting alongside SMTP. This check should fail because the worker needs a single destination.

```bash
RESET_OUTBOX="$PWD" ./passwords check
```

## Check the web process {#web}

Keep the test key from the previous step. Listen on loopback.

```bash
unset GRAIL_TRUSTED_PROXIES
export GRAIL_ADDR=127.0.0.1:3000
./server
```

Visit [the health endpoint](http://127.0.0.1:3000/up), then [sign in](http://127.0.0.1:3000/session/new). The first request checks process liveness. The second loads a real template. Complete a read against the database before directing traffic to a new instance. Stop the server with Ctrl+C.

## Put a proxy in front {#proxy}

Only configure trusted proxies when a proxy actually controls access to the listener. Give `GRAIL_TRUSTED_PROXIES` a comma-separated list of its address prefixes. The immediate trusted peer must supply one lowercase `X-Forwarded-Proto` value and a valid `X-Forwarded-For` chain. Have the proxy replace untrusted forwarding headers, validate the public host and terminate HTTPS. A direct request to the application from a trusted address without the required metadata gets 400. The health endpoint remains available.

## Roll out a revision {#rollout}

1. Rehearse the [SQLite](/guides/backup) or [PostgreSQL](/guides/postgres-restore) restore. Run migrations from the release checkout once, using the target environment. Keep changes compatible with processes still serving the previous revision.
2. Supply both processes with the same database and persistent reset key. Replace the demonstration origin, sender and relay. Check the worker again. Test a real delivery to a controlled mailbox before accepting customer requests.
3. Supervise `./server` and `./passwords` separately. Start only the queues you configured. The password worker never processes [restocks](/guides/restocks).
4. Drain traffic before sending SIGTERM. Allow at least the server’s ten-second shutdown window. Check active jobs and delivery outcomes before retrying work. Match [request IDs](/guides/reporting) across logs and keep reset URLs private.

## Stop a busy worker {#drain}

The generated [Worker](https://pkg.go.dev/github.com/mbriggs/grail/job#Worker) polls one queue with one goroutine. Measure time spent waiting for delivery before raising `Concurrency`. Each additional poll can use another database connection and another relay connection. Make the handler and error handler safe for concurrent calls.

On shutdown the worker stops taking new work and gives active polls 30 seconds by default. It then cancels their contexts and waits for them to return. Give external calls deadlines and allow the supervisor time beyond the grace period. Test with a slow delivery before choosing a shorter limit.

## Decide whether to send again {#smtp}

A relay can refuse a recipient before accepting any message body. [SendSMTP](https://pkg.go.dev/github.com/mbriggs/grail/mailer#Message.SendSMTP) retains the SMTP refusal code on a `*textproto.Error`. A temporary 4xx refusal may clear. Investigate a permanent 5xx refusal before retrying.

Losing the final acknowledgement is different. The relay may already have the whole message. Check for [ErrDeliveryUnknown](https://pkg.go.dev/github.com/mbriggs/grail/mailer#ErrDeliveryUnknown) and reconcile with the relay before manually replaying the job. Once the relay confirms acceptance, a failed QUIT does not undo it.
