# Inbound mail

Install the job queue and receipt table together in one database.
For [SQLite](#sqlite-receipts), use the SQLite installer. For PostgreSQL run

```sh
grail generate install job mailbox
grail db:migrate
```

Mount the relay beside browser routes, outside form protection. Wrap the
mux with [trusted proxy handling](../web/README.md) when TLS terminates
upstream. Keep the relay password in deployment configuration.

```go
db := pg.Wrap(pool)
mux.Handle("/inbound", mailbox.Relay{
    DB: db, Password: password, MaxBytes: 1 << 20,
})
```

Submit the raw message over HTTPS with POST, content type
`message/rfc822` and Basic credentials using the username
`actionmailbox`. Missing configuration or an insecure connection gives
404. Send exactly one Authorization header and one Content-Type header.
Repeated values, even identical ones, return 401 and 415 respectively
before the relay reads the body. A 204 acknowledges a new receipt and routing job committed together,
or a duplicate already retained. Retry the same bytes after an uncertain
commit. Changing any byte, even with the same Message-ID, creates a new
receipt. The size limit bounds each request. Choose it with concurrent
uploads in mind.

## SQLite receipts

```sh
grail generate install --sqlite job mailbox
grail db:migrate --sqlite app.sqlite
```

Wrap the SQLite pool once at startup. Both engines use the same relay,
router and handler signature. Give the relay a pool so it owns the commit.
It rejects a transaction because releasing a savepoint cannot guarantee delivery.

```go
db := sqlite.Wrap(pool)
mux.Handle("/inbound", mailbox.Relay{
    DB: db, Password: password, MaxBytes: 1 << 20,
})
router := mailbox.Router{Attempts: 2, Wait: job.Fixed(time.Minute, 0)}
poll, err := router.Poll(db, handle)
if err != nil {
    return err
}
return (job.Worker{Queues: []job.Poll{poll}}).Run(ctx)
```

Keep the handler short. It holds the SQLite writer. The [ticket example](sqlite_ticket_test.go)
stores a comment and enqueues a reply together, then reads the current
owner in the reply worker. Use `mailbox.BounceWith(queue, id)` with
a `job.Queue` to request a notification on rejection.

For a custom ingress, call `mailbox.Receive(ctx, db, raw)` with
the original bytes. Inspect failed rows in `grail_mailbox_inbound_emails`
and use `mailbox.Retry(ctx, db, id)` after fixing the cause. A
pending receipt with a parked job needs [job recovery](#recovery-and-retention).

Call `mailbox.PurgeBatch(ctx, db, cutoff, 500)` once per page.
The cutoff is exclusive. SQLite records processing time in Unix
milliseconds and deletes ties in receipt ID order. A busy writer can
delay the whole page. Configure a busy timeout on each connection and
retry a failed page. Only a committed deletion allows a fresh receipt
for identical bytes.

## Route one message

```go
router := mailbox.Router{Attempts: 2, Wait: job.Fixed(time.Hour, 0)}
worked, err := router.ProcessOne(ctx, db, handleReply)
```

A handler takes `(context.Context, record.Tx, *mail.Message)` and returns
an error. Use the supplied transaction for database writes and enqueues.
Keep external effects in separate jobs. For multiple routes, use a Go
switch and return from the first match. Construct an application mailbox
inside that branch for a fresh receiver per attempt. See the
[function and embedded mailbox comparison](routes_test.go).

The worker parses headers with net/mail and rejects malformed top-level
content types, including multipart without a boundary. To read a message body,
call `parts, err := (mailbox.MIME{}).Decode(msg)`. An invalid or oversized
body returns `mailbox.ErrBounce` without partial results. Each part has
a declared `Kind`, decoded `Data`, and optional attachment `Name` and
inline `CID`. Text bodies are converted to UTF-8 before charging one
shared byte limit. Attachments
keep their original bytes after transfer decoding, even for text files.
See the [tested character sets and limits](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#ticket-character-sets). Treat the sender and
recipient headers as untrusted. [Stockroom](../examples/store/inventory/inbound.go)
requires one To address and a live subscription token.

For a [threaded reply](../mailer/README.md#threaded-replies), pass
`msg.Header` to `WithParent` after choosing the authorized ticket.
[The retry example](thread_test.go) enqueues the ticket ID and thread
data in the receipt transaction. Its worker reads the current owner
before capturing the response.

A successful handler commits its changes and marks the receipt delivered.
Return `mailbox.ErrBounce` for permanent rejection. The worker rolls
back application changes and records a bounce without sending a message.
Other errors retry, including a bounce joined with another failure.
The attempt budget includes the first try. The zero router defaults to
five attempts over about six minutes, as for [any job](../job/README.md).

## Route by recipient

Parse the recipients once and list the most specific route first.

```go
recipients, err := mailbox.Recipients(msg.Header)
if err != nil {
    return err
}
switch {
case recipients.Contains("tickets@example.org"):
    return acceptTicket(ctx, tx, msg)
case recipients.Contains("help@example.org"):
    return help(ctx, tx, msg)
default:
    return mailbox.ErrBounce
}
```

`Contains` compares the entire address case-insensitively. To inspect
names or match a pattern, range over the parsed `*mail.Address` values.
The order is To, Cc, Bcc, X-Original-To, X-Forwarded-To. Duplicates across
fields are retained. Each forwarding field can repeat and holds one
address. A single blank To, Cc or Bcc contributes no addresses.
Encoded display names support UTF-8, ASCII, ISO-8859-1 and Windows-1252.
A repeated To, Cc or Bcc field or a parse error returns `ErrBounce` and no addresses.

Use these fields only to choose a handler. They can include private
addresses and sender-supplied forwarding claims. Ordinary formatting
redacts the list. Iteration and JSON encoding expose its contents.
Keep reply recipients and authorization separate. For example,
[Stockroom](../examples/store/inventory/inbound.go) reads To directly
so a forwarded address cannot cancel a subscription.

## Read the original receipt

Inside either routing handler, `mailbox.Current(ctx)` supplies the database
ID and original message. For example, after authorizing the ticket, the
[SQLite desk](sqlite_ticket_test.go) can store the unmodified source
alongside the parsed comment.

```go
receipt, ok := mailbox.Current(ctx)
if !ok {
    return errors.New("missing inbound receipt")
}
_, err := tx.ExecContext(ctx,
    "INSERT INTO comments(ticket, body, receipt, source) VALUES(?,?,?,?)",
    ticketID, body, receipt.ID, receipt.Source())
return err
```

`Source()` copies the original bytes each time, even after reading the
body or changing the parsed headers. Keep the context within the handler.
Retaining it keeps the message in memory. Purging a receipt leaves any
application archive intact. Give that copy its own retention policy.

## Reject with a notification

After authorizing a ticket, return a typed notification request from
the handler. Use an identifier that existed before this attempt.

```go
const rejections job.Queue[int64] = "desk.rejection"
if ticket.Closed {
    return mailbox.BounceWith(rejections, ticket.ID)
}
```

The worker rolls back the handler. It then commits the bounced receipt
and the notification job together. A direct enqueue inside the rejected
handler would roll back with everything else. If notification enqueue
fails, repair the failure and retry the parked routing job by failure ID.
Joining a bounce with an independent error still invokes ordinary retry
handling. Use `ErrBounce` alone for silent rejection.

The [notification worker](bounce_test.go) looks up the current owner.
Use an authorized address even if the incoming From or Reply-To points
elsewhere. Set [AutoReply](../mailer/README.md#automatic-replies) on the
outgoing message. Send external mail outside the routing transaction.

The router checks the original headers before the handler runs. It
suppresses the notification for automatic submissions, ambiguous
Auto-Submitted values, null or invalid return paths, duplicate return
paths and delivery or disposition reports. Missing markers cannot prove
a human sent the message. Apply application policy and rate limits too.

## Receive files with a ticket

The [ticket handler](tickets_test.go) runs inside the [first matching
route](routes_test.go). It inserts a ticket, walks mixed, related and alternative
parts in wire order and stores the decoded bytes with the same transaction.
Return `mailbox.ErrBounce` for rejected content and propagate database
errors for retry. A failed attempt rolls back even the first insert.
A delivered ticket keeps its own files when the original email expires.

Use `Walk` to stage one part at a time. It consumes the message body
once and returns the first callback error unchanged.

```go
limits := mailbox.MIME{MaxParts: 8, MaxBytes: 64 << 10, MaxBodyBytes: 1 << 20}
return limits.Walk(msg, func(part mailbox.Part) error {
    return savePart(ctx, tx, ticketID, part)
})
```

These are the defaults. MaxParts includes containers and cannot exceed
128. MaxBodyBytes counts the encoded body including multipart framing.
Set the relay limit separately to bound the whole message including headers.

The decoder converts bodies in common Western, Central European, Cyrillic, Turkish
and East Asian encodings to UTF-8 and checks ASCII and UTF-8 declarations.
Undeclared text must be UTF-8, and another encoding bounces. A signed message or
a delivery report is read like `multipart/mixed`, and its signature becomes an
attachment. Grail doesn't check signatures. A file without a name is called
`attachment`, since only body text has an empty `Name`. It
uses `multipart.Reader.NextRawPart` so transfer decoding happens once.
Treat HTML, filenames
and declared types as untrusted. Attachments retain
their original bytes after transfer decoding, including text files.

The parts of an attached multipart, such as a forwarded conversation, are all
attachments. Text in one takes the attachment's name if it has none.

The shop shows inline parts by their content ID. Under `multipart/related` a part
marked `inline` must have a valid ID. In other parts a bad one is left out. It uses
the same content ID syntax as [outbound mail](../mailer/README.md#inline-images)
and rejects duplicate inline IDs. Resolve a `cid:` reference with the ticket
and the authenticated agent in the same query. Assign agents separately
from message routing. The example does no content inspection or HTML
sanitization and never serves the supplied HTML directly.

## Recovery and retention

Relay database failures report under `grail.mailbox.relay`. Exhausted
handlers report under `grail.mailbox.route` with `receipt_id` after the
outermost managed commit. A rollback or lost commit reply suppresses that
notification. A caller-owned raw pgx transaction can only report an
attempt (`grail.mailbox.attempt`). Ordinary bounces are quiet.

Custom subscribers receive the cause, which may contain private mail.
The default logger omits error text and stacks. Inspect failed receipts
directly when delivery of a report is uncertain.

```sql
SELECT id, processed_at FROM grail_mailbox.inbound_emails
WHERE status = 'failed' ORDER BY processed_at;
```

After fixing the cause, call `mailbox.Retry(ctx, db, id)`. A true result
with no error means the failed receipt returned to pending with a fresh
routing job. A simultaneous retry or purge that loses the race changes
nothing. A receipt also fails if workers kept dying while they handled it, until its job
had no attempts left. With a caller-owned transaction, both Retry and Receive still
depend on the outer commit.

If recording a terminal status or enqueuing a bounce reply failed, the receipt remains pending.
Use the [job failure tools](../job/README.md) on queue `grail.mailbox.route`
and retry by job failure ID instead.

Use `mailbox.Purge(ctx, db, cutoff)` for a whole range or
`mailbox.PurgeBatch(ctx, db, cutoff, 500)` for one bounded worker turn.
Both delete delivered, bounced and failed receipts processed
strictly before the cutoff, including their raw sources and duplicate
markers. Recover failures first. An identical message received after
purge can run again. Schema rollback refuses to drop retained receipts.

For repeated pages, [Stockroom](../examples/store/README.md#inbound-retention)
keeps one cursor per serial sweep. Install the [receipt order index](migrations/002_receipt_order.sql)
with `grail generate install mailbox` and `grail db:migrate`. Plan for a
write lock while PostgreSQL rebuilds the index.

```go
sweep := mailbox.Sweep{Before: cutoff}
for {
    n, err := sweep.Next(ctx, db, 500)
    if err != nil {
        return err
    }
    if n < 500 {
        break
    }
}
```

Each call deletes the oldest available receipts ahead of the cursor.
Use a pool or connection for a separate commit per page. If you roll
back an enclosing transaction, discard its cursor. Keep the cutoff fixed.
A short page ends this pass. Start a fresh sweep periodically to catch
late arrivals and rows skipped during cleanup or operator retry.
A batch size limits deletions. The first page may still read many locked
rows. [Measured contention](https://github.com/mbriggs/grail/blob/14d659ed/docs/archive/COVERAGE-HISTORY.md#locked-receipt-backlogs) shows
why carrying the cursor across pages matters.
