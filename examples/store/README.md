# Stockroom

Use a fresh database if switching from the previous [job migrations](../../job/README.md#jobs).

A small inventory app for exercising Grail as it evolves. It uses the repository's Go module, the real Grail CLI and a PostgreSQL database. The routes, model rules, controllers, templates and tests are hand-written. Only `inventory/records.gen.go` is generated.

[grail.json](grail.json) selects the inventory package. The generated Product and Subscriber types share that package with their methods, validation and restock delivery. The [web package](web) owns both product and subscription handlers because a failed subscription renders the product page. Main wires the application together and runs the worker or mailbox command.

## Run locally

Use Go 1.27 or newer, a running PostgreSQL server and matching client tools on PATH. From the repository root, choose a dedicated local database. Adjust the URL for your PostgreSQL role and socket or host.

```sh
cd examples/store
export DATABASE_URL=postgres:///grail_store_development
go run ../../cmd/grail db:prepare
GRAIL_ENV=development go run .
```

Open [the inventory](http://127.0.0.1:3000/products). The default address is loopback. Set `STORE_ADDR` to change it. This development example has no login or authorization.

On a fresh database, prepare loads an available local snapshot or runs the migrations, then inserts six products. Repeating prepare preserves edits. The local snapshot is ignored so a fresh checkout exercises the migrations. Run commands in this directory so the CLI operates on the store's files.

Create, update, delete and subscription redirects set an [encrypted flash](../../web/README.md#flash-messages) containing the destination path and notice text. The matching GET consumes it. A later write replaces any pending notice. Notices expire after one minute. Product names longer than 96 bytes are omitted from the notice to bound the cookie size. By default each development server generates its own random cookie key at startup. Set STORE_SECRET_KEY_BASE to the same high-entropy secret across replicas to preserve confirmations across restarts and redirects between servers. Use at least 32 random bytes encoded as hex.

## Rotate notice keys

`STORE_SECRET_KEY_BASE` issues and reads notices. The optional `STORE_FALLBACK_SECRET_KEY_BASE` reads notices only. Both secrets must be distinct. To keep redirects working throughout a rolling deployment, use these settings on every replica before advancing to the next step.

| Step | Current | Fallback |
| --- | --- | --- |
| Prepare readers | Existing secret | New secret |
| Switch writers | New secret | Existing secret |
| Retire the old key | New secret | Unset |

Wait for the one-minute notice lifetime to pass after the last writer switches before retiring the old key. A fallback without a current secret fails startup.

## Try a failed save

1. Open New product. Leave the name blank and paste `twelve` into the count.
2. Submit. The response has status 422, shows both errors and keeps the submitted text. No product is inserted.
3. Supply a name and a count of 3. The server redirects to the saved product. The inventory marks it as low stock.
4. Edit the count to 0. The status changes to out of stock. Search the name on the inventory page, then open the product and expand Delete product to remove it.

To edit every product at once, choose **Count stock** on the inventory page. One bad count
saves nothing and keeps the rest as typed. If stock changed since the page opened, only
the rows you typed in ask you to check them. The page lists up to 200 products.

Choose **Français** on a new or existing product form to try the Canadian
French editor. The form keeps `?locale=fr-CA` through validation and
conflict recovery. The rest of the shop stays in English. If a restock
delivery fails, the staff report uses the submitting editor's language
and the store's Toronto time zone. The buyer's email is independent of
the staff language.

The [application catalog](locale/messages.go) supplies fixed labels to
the view. For validation, `Form.Localize` first tries the field and code,
then the product-wide code. An unknown issue keeps its original text.
The [staff report](inventory/restock.go) resolves the subject from
French and the pluralized body from Canadian French. It formats counts
with grouping separators and preserves the digits in product links.
Unsupported editor locales use English.

## Reading from a standby

Stockroom uses one writer by default. When routing reads separately,
keep the submitted version and send the edit and conflict reload to
the writer. A [standby test](replica_test.go) fetches an edit page after
a committed restock while replay is paused. The writer rejects the old
version even though the page was just opened.

## Partial product edits

Use `PATCH /api/products/{id}` for a stock count or a rename. For example,
open a product in the browser and run this in the console to mark it sold out.

```js
const version = Number(document.querySelector('[name="version"]').value)
const token = document.querySelector('[name="authenticity_token"]').value
await fetch("/api" + location.pathname, {
  method: "PATCH",
  headers: {"Content-Type": "application/json", "X-CSRF-Token": token},
  body: JSON.stringify({version, inventory_count: 0})
})
```

Reload after success (204) or a version conflict (409). JSON uses a flat
object with an integer `version` and one or both of `name` and
`inventory_count`. URL-encoded and multipart bodies use `version`,
`product[name]` and `product[inventory_count]`. A missing version or
malformed JSON returns 400. Invalid fields or no permitted changes in the
request return 422. An unchanged value succeeds without a version bump.
The full HTML editor still requires both fields.

Send `Accept: application/json` to receive field messages for rejected
edits. For example, a negative stock count returns 422 with
`{"inventory_count":["Stock cannot be negative."]}`. The action puts
object-level messages under `base`. Input encoding and response format
are independent. Plain text is the default. A client that accepts neither
format gets 406 before the edit. Middleware and infrastructure failures
use their own error responses.

## Reserving stock

[ReserveStock](inventory/product.go) applies a positive reservation quantity to a single product with a conditional decrement. It returns the updated product and true on success. A missing product or insufficient stock returns false without an error. The [concurrent reservation test](counters_test.go) starts two clients requesting seven units each from ten available units. One succeeds, leaving three. Inventory forms still use version-checked replacement edits.

## Try back-in-stock mail

[ProductInput.Save](inventory/product.go) compares the locked product with the row returned by PostgreSQL. Only a saved transition from zero stock to a positive count enqueues mail. The [trigger test](store_test.go) holds stock on one edit and releases it on a later name-only edit.

1. Open an out-of-stock product. Enter an address such as `reader@example.org` and subscribe. Repeating the same address keeps the original token. [Subscribers.FindOrCreate](inventory/subscriber.go) uses the unique product and email pair. The [race test](lookup_test.go) exercises two PostgreSQL connections contending for the same subscription.
2. Edit the product and raise its stock above zero. A subscription form still open in another tab now redirects to the current product without adding a subscriber or showing a confirmation. This also applies to invalid addresses because the restocked page has no subscription form to correct.
3. In another terminal, use the same store directory and DATABASE_URL.

```sh
go run . work
go run . mailbox
```

4. Open the printed unsubscribe path on the local server and confirm the POST. Try another zero-to-positive stock change. The mailbox keeps previous deliveries.

PostgreSQL assigns a unique token on insert. To revoke a leaked link
while keeping the subscription, replace the token with its database
default in an authorized maintenance transaction.

```sql
UPDATE subscribers SET token = DEFAULT WHERE id = $1 RETURNING token
```

After commit, the old confirmation form and old reply address no longer
work. Both paths check the token in the DELETE. A rollback leaves the
old link usable. Existing mail still contains the old link. A subsequent
restock loads the current token.

On Unix you can run the worker and dispatcher as [separate supervised processes](../../job/README.md#separate-worker-processes). From this directory, with DATABASE_URL set and migrations applied, run the following commands.

```sh
go build -o ./stockroom .
./stockroom workers
```

Use `grail jobs:processes` in another terminal to see their PIDs and shared supervisor ID. Interrupt the parent to drain both services. Each process opens its own database pool.

The worker checks for [missed concurrency releases](../../job/README.md#recovering-blocked-jobs) alongside batch maintenance. By default mail stays in PostgreSQL. Run `go run . work` to drain ready jobs or `go run . worker` to keep polling until SIGTERM or interrupt. Use `grail jobs:processes` to inspect [supervised services](../../job/README.md#supervising-workers-and-schedulers). The one-shot drain runs without registration. Use `grail jobs:status stockroom.restock` to inspect delivery. See [queue administration](../../job/README.md#queue-administration) for pause, resume and failure recovery. A failed attempt rolls back handler writes. Serialization failures and deadlocks share a three-attempt budget with polynomial delays and jitter. Other transient errors use the five-attempt default. Exhausted jobs are parked for inspection. A subscription lasts across restocks until canceled. The [job resolver](../../job/README.md#job-arguments-and-record-references) reloads SubscriberID under a shared lock and verifies ProductID. Cancellation before processing discards the delivery. The job keeps the original product name and uses the current subscriber address. Use test addresses because the mailbox stores addresses and unsubscribe links in plain text.

Edit and delete forms submit the integer lock_version. A stale version returns 409. A successful update increments the version, and unchanged submissions preserve it. The Product update also locks the row before comparing stock so concurrent restocks enqueue only once. The model writes changed fields and reads subscribers in [pages of 500](inventory/restock.go). Each page uses PostgreSQL COPY to enqueue one job per subscriber in the same transaction. The [rollback test](batches_test.go) forces the third COPY to fail, verifies the original stock and empty queue, then retries all 1,003 subscribers. It also verifies [administrative clear events](../../job/README.md#job-events) at 500, 1,000 and 1,003 completed members when an operator cancels the queued deliveries. Each restock with subscribers creates one [job batch](../../job/README.md#job-batches). Run `grail jobs:batches` before and after draining mail to see pending, completed and failed counts. If any deliveries exhaust retries, the worker captures one summary for `inventory@example.invalid` through `stockroom.restock_failed`. The [callback producer](../../job/README.md#callback-enqueue-hooks) assigns priority -5 when all deliveries failed. Run the worker to finalize these batches. The summary records the original batch outcome even if an operator retries a delivery. A canceled subscription counts as a completed discard. Rolling back the update removes the batch and its jobs. Opening an edit form in two tabs and saving changes in both demonstrates stale edit protection. The second submission returns 409 and offers a reload link.

### Failure reports

A failed unsubscribe request logs the route pattern, keeping the token out
of the request report. The worker uses `job.WithLogging` for events and reports. It adds
`receipt_id` to the standard job fields. The optional external transport can return a provider diagnostic
containing the full message. Stockroom reduces it to a known error class
before job handling, including when the transport panics. Wrap
`inventory.ErrMailUnavailable` to request the provider retry policy.
Other transport errors lose their original identity and use the default
retry policy. Treat job payloads, captured mail and database diagnostics
as private. The queue stores the text of errors returned by handlers.

### Preview and delivery

Run `go run ./cmd/mailers` here and open the printed loopback URL to
compare the HTML and plain-text versions of the sample restock email.
Select **Headers** to check the per-subscription unsubscribe address.
Edit either template under `inventory/restock_mailer` and refresh.
It uses synthetic data and needs no database or mail service.

From this directory run `go run . preview > restock.eml` to inspect a
synthetic message without a database or a transport. The default worker
[captures](../../mailer/deliveries/store.go) both alternatives per job in PostgreSQL.
The mailbox command prints the plain part. Local capture, preview and
delivery render the same [paired templates](inventory/restock_mailer)
through [mailer.LoadViews](../../mailer/README.md#paired-templates).
Local links remain relative. External links include the store origin.

To send subscriber mail through a [provider](inventory/provider.go), set
all four variables on every delivery worker. Use a test account first.
The next drain can send any queued restock, including earlier retries.

| Variable | Example or requirement |
| --- | --- |
| `STORE_MAIL_URL` | HTTPS endpoint accepting a POST of `message/rfc822` |
| `STORE_MAIL_TOKEN` | Bearer token from the worker's secret environment |
| `STORE_MAIL_FROM` | Bare address such as `alerts@shop.example.net` |
| `STORE_MAIL_ORIGIN` | Public HTTPS origin such as `https://shop.example.net` for links |

Leave all four empty for local capture. Partial settings fail startup
before polling. The worker renders a preview to validate the sender and
links without contacting the endpoint. It allows 15 seconds per request,
refuses redirects and expects HTTP 202. A 503 requests a retry. Other
failures use the queue's ordinary failure policy. The one-shot `work`
command stops on the first failure, so run it again for the retry.
Batch failure summaries still go to the local mailbox.

Restart all workers together when changing transport. Local and remote
workers compete for the same jobs. Keep the sender domain stable because
it determines the Message-ID and which reply addresses the worker accepts.
The `List-Unsubscribe` mail link uses the same per-subscription address as
`Reply-To`. Route mail to that domain into the inbound mailbox. The browser
link still requires confirmation before removing a subscription.

Stockroom uses the product ID in mail subjects when the name contains
control characters or exceeds 128 UTF-8 bytes. This leaves space for MIME
encoding. The HTML body still shows the full escaped name.

The two paths share a restock event and subscriber lookup. Local capture
writes in the job transaction. External delivery uses Handle, so
network I/O holds no database connection. ErrMailUnavailable requests
one immediate retry in this example. A 503 followed by an unsubscribe
prevents a second request. An active subscription gets the same Message-ID
and decoded content on retry. A cancellation after lookup cannot recall
a request.

[The acknowledgement test](inventory/mail_test.go) records a successful
send, then interrupts the worker's PostgreSQL DELETE. Losing the reply
after deletion leaves the queue empty. Cancelling before deletion lets
the job run again after lease expiry. A replacement subscription at the
same address receives no retry. For an unchanged subscription the
transport receives two messages with the same Message-ID. Use a provider
that deduplicates on a stable key if duplicates are unacceptable.

[The Rails comparison](inventory/testdata/preview.rb) decodes both previews
through Ruby Mail and checks the addresses, display names, Reply-To, subject, alternatives in order
and three ordered attachments including an empty file and a Unicode CSV
filename. A second message verifies a quoted filename with a plus sign
and a percent sign, all 256 byte values and a literal encoded-word subject. Filenames can differ across readers. Go preserves
`=?UTF-8?B?VGVh?=` literally while Ruby Mail reads it as `Tea` even with
a percent-encoded filename parameter. The comparison ignores dates, generated IDs,
boundaries and choice of transfer encoding. [The public encoder](../../mailer/README.md)
accepts one bare recipient. Stockroom checks that the normalized address
fits the encoder's 980-byte header value limit before subscribing.
The encoder buffers the message. Inline images, SMTP
and multiple recipients remain outside this example.

Set `STORE_RELAY_PASSWORD` to enable the [inbound relay](../../mailbox/README.md)
at `POST /inbound` with a 1 MiB limit. Use HTTPS or a TLS terminator
configured through `GRAIL_TRUSTED_PROXIES`. Run `go run . work` to drain
replies and notifications. Forward replies for `stop+TOKEN` at the sender
domain to this relay. Local capture uses `example.org`. The
[application check](replies_test.go) posts the same reply through a
trusted proxy and direct TLS and runs the actual worker command.
A 204 means PostgreSQL accepted the source and routing job together or
already has that exact source. A SHA-256 digest covers all bytes, including
any Message-ID. A missing ID needs no substitute. Changed bytes with the
same ID create a separate receipt.

[Stockroom](inventory/inbound.go) accepts one To address of the form
`stop+<subscription token>@example.org`. If the handler fails, its
unsubscribe rolls back. Stockroom allows one retry after an hour. The test
checks the subscription while the reply waits, then advances only the
routing job to its deadline. A successful unsubscribe
suppresses the next outbound retry after a provider failure. Purging a
terminal receipt also ends duplicate suppression. If the customer signs
up again, the old reply then bounces because the replacement subscription
has a new token.

If the worker loses PostgreSQL's commit reply, it reports an error in
both cases. After a successful commit the subscription and job are gone
and the receipt is delivered. After a rejected commit the subscription
remains and the pending receipt survives cleanup. A duplicate submission
creates no extra job in either case. Once the database fault clears,
the next poll performs only the outstanding unsubscribe. The server serves
the relay only when configured. Run the worker separately.

### Inbound retention

Stockroom retains inbound mail indefinitely by default. Set
`STORE_INBOUND_RETENTION_DAYS=30` on the worker to delete terminal
receipts older than thirty 24-hour periods. Choose a whole number from
1 to 65535. Invalid values stop worker startup. Leave it empty to disable
cleanup. Apply the same setting to every worker and restart them together.

**This also deletes failed receipts and duplicate markers.** Inspect and
[retry failures](../../mailbox/README.md#recovery-and-retention) first.
The first sweep includes mail processed before the setting was enabled.
A replay after purge can run the handler again. Stockroom checks the
subscription token so an old reply cannot cancel a new subscription.

The [maintenance poll](retention.go) runs at the first opportunity in
`work`, `worker` and the worker process of `workers`. It uses
one PostgreSQL timestamp per sweep. The worker resumes after the last
deleted processing time and receipt ID so it passes a locked backlog
once per sweep. Apply the receipt order migration before deploying the
worker. Each turn deletes up to 500 receipts
and yields to the other queues. A full page keeps cleanup eligible on
the next turn. A short page schedules the next sweep an hour later,
including any rows skipped because another transaction held a lock.
A failed page surfaces
a worker error and becomes eligible for retry after one minute. A one-shot
drain stops on error. Restarting checks immediately. Pending and processing
receipts survive. The policy applies only to inbound mail. Outbound
captures have a separate lifetime.

## Follow a request

Set `STORE_LOG_SQL=1` on both the server and worker to include pgx
query durations. Edit a sold-out product with subscribers and increase
its stock. Find the POST response's `X-Request-ID` in the browser
network panel. Look up that value under `request_id` in both logs.
[Observation](observe.go) records request time, query durations and
enqueue events. Each subscriber gets a separate job ID. Follow the
same job ID through its attempts until completion or failure.

The pgx tracer covers Query, QueryRow and Exec, including the subscription
lookup during delivery. The enqueue event covers the bulk COPY. Logging
omits SQL text, arguments and provider diagnostics. The request ID
identifies related work and grants no access.

| File | Responsibility |
| --- | --- |
| [web/routes.go](web/routes.go) | Product, subscription and API routes |
| [Browser requests](../../web/README.md) | Cross-origin checks, CSRF cookie and form token, bounded form parsing and PATCH, PUT or DELETE overrides |
| [ProductsController](web/controllers/products_controller.go) | Allowlisted form fields, raw input, integer parsing, redirects and HTTP error handling |
| [SubscribersController](web/controllers/subscribers_controller.go) | Sign up for a restock alert, confirm and cancel a subscription |
| [ProductUpdatesController](web/controllers/product_updates_controller.go) | Partial updates with JSON or text responses |
| [ProductSummaries](inventory/summary.go) | Product search and subscriber counts |
| [inventory/product.go](inventory/product.go) | Required name, nonnegative inventory and the validated save entry point |
| [web/views/products](web/views/products) | Shared create and edit form, inventory and product detail templates |
| [inventory/subscriber.go](inventory/subscriber.go) | Email validation, duplicate handling and synchronization with restocks |
| [inventory/restock.go](inventory/restock.go) | Typed queue, cancellation check and local delivery |
| [store_test.go](store_test.go) | Request and database assertions, including generated model drift |

Non-HTTP code should call `inventory.ProductInput.Save` to share validation. A zero ID creates a product. Positive IDs update existing records. The generated write helpers remain lower-level operations. The migration also enforces required fields and nonnegative stock.

The reference is `../rails/guides/source/getting_started.md` in the Rails checkout alongside Grail, revision `72fd525d9c`. The store uses the product resource, required name, nested parameter names, shared form and failed-save behavior. It uses explicit Go routes and a 303 redirect after successful writes. Inventory counts are required and stored as PostgreSQL integers.

## Test and extend

From the store directory, point GRAIL_TEST_URL at a **maintenance database** on a disposable PostgreSQL instance. The role needs permission to create databases.

```sh
export GRAIL_TEST_URL=postgres:///postgres
go test -race -count=1 ./...
```

The request test creates its own database, runs the store migrations, checks the generated source byte for byte and drops that database afterward. It never uses DATABASE_URL. Without GRAIL_TEST_URL the validation and invalid-form tests still run. From the repository root, run `go test ./examples/store/...`.

When changing the schema, add a file in db/migrate and run the following from this directory against the development database.

```sh
go run ../../cmd/grail db:migrate
go run ../../cmd/grail db:generate --check
go test -race -count=1 ./...
```

Keep application behavior in separate files so regeneration preserves it. Templates and CSS are embedded in the binary. Restart the server after editing them.
