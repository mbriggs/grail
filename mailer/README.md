# Outbound mail

Use one message for local inspection, preview and delivery. A plain local
message needs three fields. Import `net/mail` for addresses and
`github.com/mbriggs/grail/mailer` for composition, files and SMTP.
For transactional database capture, also import
`github.com/mbriggs/grail/mailer/deliveries`.

```go
msg := mailer.Message{
    To:      []mail.Address{{Address: user.Email}},
    Subject:   "Reset your password",
    Body:      resetURL,
}
return deliveries.Capture(ctx, tx, jobID, msg)
```

Use a printable subject of up to 980 UTF-8 bytes. The encoder folds
long encoded subjects between complete words so mail readers can
recover the original spacing.

For a transport, supply a sender and a stable ASCII ID in `local@domain`
form. At enqueue time, store `crypto/rand.Text()` in the job payload as
`MessageID`. A restored database can reuse job numbers. A random value
keeps new deliveries distinct while retries keep the same ID.
Give the provider the bare envelope addresses and
the encoded bytes. The provider decides whether to deduplicate.

Use `ParseSender` at startup when deriving IDs from a configured sender.
It accepts a bare mailbox or a display name and mailbox. The display name
can contain Unicode. Supply an ASCII domain so the ID can use it too.

```go
sender, err := mailer.ParseSender("Stockroom <support@example.org>")
if err != nil {
    return err
}
msg := sender.Message(delivery.MessageID, "ada@example.org", "Back in stock")
msg.Body = "Tea is available again."
msg.ReplyTo = mail.Address{Address: "help@example.org"}
wire, err := msg.Encode(time.Now())
if err != nil {
    return err
}
recipients, err := msg.Destinations()
if err != nil {
    return err
}
return send(ctx, msg.From.Address, recipients, wire)
```

Pass the stored local ID to `Sender.Message`. It fills in the sender,
Message-ID domain and single recipient. Use `Sender.Domain()` when a reply
address needs the same domain. For a sender with a different Message-ID
domain, construct a `Message` directly.

For personalized mail use one job per recipient. Resolve the current subscription or permission
each time the worker runs. Call the transport outside the transaction.
See [Stockroom](../examples/store/inventory/mailer.go) for provider retries.

Set `Body` for plain text and `HTML` for trusted, contextually escaped HTML.
Supply both for multipart alternatives. When `HTML` is nonempty and
`Body` is empty, the encoder sends a single HTML part.
`Attachments` is an ordered slice of `mailer.Attachment` with a filename
in `Name`, a media type in `Type` and binary `Data`. Encoding buffers the
whole message. Bound attachments in the application. `Message` contains slices.
Compare fields or use `reflect.DeepEqual` in tests.

Use a filename without directory separators or control characters.
The names `.` and `..` are reserved. A leaf media type can include
parameters such as `text/calendar; method=REQUEST`. Supply the filename
only in `Name`. The encoder rejects conflicting `name`, `filename` and
`boundary` parameters. It uses Base64 for file bytes and does not accept
nested `message/*` or `multipart/*` parts.
The encoder uses an extended filename parameter for literal quotes so
Ruby Mail reads them without extra backslashes. The encoded disposition
must fit 970 bytes. A name that looks like a MIME encoded word can still
[display differently across readers](../examples/store/README.md#preview-and-delivery).

For links in email, pass the configured public site address to
`mailer.HTTPSOrigin` at startup. It accepts an HTTPS host with an optional
port and strips a trailing slash. Append an application path such as
`origin + "/session/new?email_address=" + url.QueryEscape(address)`.
Keep the host independent of incoming request headers.
See [Campfire’s account emails](../examples/campfire/accounts/account_mailer.go).

## Additional headers

Use `Headers` to add application fields in order. The same message can go
to the local mailbox, a file or SMTP.

```go
msg.Headers = []mailer.Header{
    {Name: "List-Unsubscribe", Value: "<mailto:leave+42@shop.example>"},
    {Name: "X-Order", Value: "42"},
}
```

Use a unique name with ASCII letters, digits and internal hyphens.
Values must be printable ASCII on one line with no surrounding whitespace.
The full line including the name and separator must fit 998 bytes.
Use the message fields for addresses, subject and threading. Grail reserves
those names along with MIME and transport headers. Capture and delivery
reject invalid fields before writing a message.

Stockroom routes unsubscribe mail through its inbound mailbox.
Only add `List-Unsubscribe-Post: List-Unsubscribe=One-Click` if the
corresponding HTTPS URL accepts the prescribed POST and the sender signs
both headers as described in [RFC 8058](https://www.rfc-editor.org/rfc/rfc8058.html#section-3.1).

## Inline images

Create the attachment before rendering. Pass that same value to the HTML
view and include it in the message.

```go
badge := mailer.Inline("badge.png", "image/png", pngBytes)
msg.Attachments = []mailer.Attachment{badge, invoice}
views, err := mailer.LoadViews[UserMailer, mailer.Attachment](files, "user_mailer/badge")
if err != nil {
    return mailer.Message{}, err
}
return views.Render(UserMailer{}, badge, msg)
```

Use `<img src="{{ data.URL() }}" alt="In stock">` in
`user_mailer/badge.html.grail`. Include the same information as plain
text in `user_mailer/badge.text.grail`.

The generated Content-ID stays with the attachment. If rebuilding on
retry, assign a stable ID such as `badge-42@shop.example` before copying
the attachment into the message or template data. Use ASCII letters,
digits, underscores or hyphens in dot-separated local segments and a
hostname after `@`. Omit brackets and the `cid:` prefix. An empty ID
marks a download.

Encode and Capture reject duplicate or malformed IDs and inline parts
without HTML. The caller must include the referenced parts. Files can
share names. The wire groups inline files with the body before downloads,
preserving order within each group. Capture keeps the original order.

## Browser previews

With generated authentication, run `go run ./cmd/mailers` from the
application root. The [email guide](../examples/guides/web/content/email.md#preview)
walks through previewing the email before testing delivery.

To inspect several messages without starting the application, put a small
command in `cmd/mailers`. Import `github.com/mbriggs/grail/mailer/preview`
and load synthetic messages from disk. In a generated shop the command
uses the domain's password example.

```go
files := os.DirFS("domain")
examples := preview.Catalog{
    "Password reset": func() (mailer.Message, error) {
        return domain.PasswordPreview(files)
    },
}
if err := examples.Serve(); err != nil {
    slog.Error("Mail previews stopped", "error", err)
    os.Exit(1)
}
```

Run `go run ./cmd/mailers` and open the printed loopback URL. Each entry
links to its available HTML and plain-text bodies. Select **Headers** for the
encoded fields, including the subject, Message-ID and MIME type. This link
requires a sender, ID and a message that can be encoded. Bcc stays out of
the preview. Use synthetic addresses, IDs and links.

Edit a template and refresh the open tab. If the edit fails, the terminal
shows the error and the other examples remain available. The index loads
all examples to list the current parts. An open tab loads only its selected
message. Restart the command after editing Go code. See
[Campfire](../examples/campfire/cmd/mailers/main.go) and
[Stockroom](../examples/store/cmd/mailers/main.go).

For an existing development server, mount the handler from `examples.Handler()`
on a single GET path. For fixed examples, use `preview.Index(messages)` or
`preview.New` to show one message directly.

```go
handler, err := preview.New(ticketReply)
if err != nil {
    return err
}
mux.Handle("GET /dev/mail/ticket", handler)
```

The default page shows the HTML body when available. Request
`/dev/mail/ticket?part=text/plain` for the text alternative. Missing
parts return 404. Use `?part=headers` for the header block.

The handler resolves HTML image sources using PNG, JPEG, GIF and WebP
inline attachments. Missing IDs and unsupported formats stay unresolved.
Each occurrence of a resolved image adds its Base64 data to the page.
Duplicate attachment IDs fail at setup. Downloads stay private.
The delivery message keeps its original CID links.

Use trusted outbound templates with synthetic data. The handler adds
a sandbox policy and restricts images to data URLs. It does no HTML
sanitization or access control. Keep it away from inbound messages,
live reset links and production captures.

## SMTP submission

For a worker, open the delivery destination once and pass `delivery.Send`
to the job that renders the message. Call it in [`job.Once`](../job/README.md#call-at-most-once), so that
a job which runs again doesn't send twice. Errors from before the relay had the message
say so, and those are tried again.

```go
delivery, err := mailer.OpenDelivery(os.Getenv, "RESET_OUTBOX")
if err != nil {
    return err
}
defer delivery.Close()
```

Choose one destination. For local development set `RESET_OUTBOX` to a
private directory. For SMTP leave it unset and set `SMTP_ADDRESS` to a
host name. The worker checks settings at startup and connects on each
send. A successful configuration check says nothing about reachability.

The default is STARTTLS on port 587. Set `SMTP_TLS=true` for implicit TLS
on port 465. Use `SMTP_PORT` to override either default. Both modes require
a trusted certificate for the configured host. Set `SMTP_DOMAIN` for a
custom EHLO name. For PLAIN authentication supply both `SMTP_USERNAME`
and `SMTP_PASSWORD`. Omit both for an unauthenticated relay. Each submission
has a 30-second limit and honors earlier context cancellation. A lost
acknowledgement can still mean the message was delivered.

### Mail outside production

A staging system often has a copy of the production database, with real addresses. Set
`MAIL_ONLY_TO` to the people who may get mail from it:

```sh
export MAIL_ONLY_TO="dana@example.org, @staff.example.org"
```

An entry that starts with `@` allows a whole domain, without its subdomains. `OpenDelivery`
then removes everyone else from To, Cc and Bcc. A message with nobody left isn't sent. The
job still succeeds, and the log says how many people were left out, but not who. If you add someone
to the list later, they don't get the messages that were already sent to the others.

`OpenDelivery` refuses a relay unless this is set or `GRAIL_ENV` is `production`. If your staging
system runs with `GRAIL_ENV=production`, nothing refuses for you, so always set the list there.
A worker without one logs at startup that mail goes to everyone.

### A service with its own API

`OpenDeliveryThrough` applies the same rules to a service that you write the call for. It uses the
outbox or `SMTP_ADDRESS` if one is set. Otherwise it calls your function, which can read its
credentials and returns the one that sends:

```go
delivery, err := mailer.OpenDeliveryThrough(os.Getenv, "MAIL_OUTBOX", func() (func(context.Context, mailer.Message) error, error) {
    client, err := service.Open(os.Getenv("SERVICE_KEY"))
    if err != nil {
        return nil, err
    }
    return client.Send, nil
})
```

Your function makes one call for each message. Turn off retries in the service's own client, since
`job.Once` can't see them and a second try can send twice. Return `job.NotApplied(err)` only if the service
certainly refused the whole message. After any other error, `Once` doesn't send again and the job waits
for you. Send to `m.Destinations()`, which has the blind copies too. `MAIL_ONLY_TO` can leave a message
with a copy and nobody in To.

Without `OpenDelivery`, wrap your function in `mailer.OnlyTo`, which refuses an empty list.

### Your own connection

For custom connection policy, give `SendSMTP` an open `*smtp.Client` from Go's `net/smtp`. The application
owns the connection, including its deadline, TLS and authentication.
For a dedicated client, keep the submission result separate from cleanup.

```go
func deliver(client *smtp.Client, msg mailer.Message) error {
    defer client.Close()
    if err := msg.SendSMTP(client, time.Now()); err != nil {
        return err
    }
    // The relay has accepted the message. A failed Quit cannot undo that.
    _ = client.Quit()
    return nil
}
```

The sender normally uses `From` for the envelope. It checks the message before
issuing MAIL and requires SMTPUTF8 for non-ASCII mailbox addresses.
Go's `Client.Extension` returns false both when the greeting fails and
when the relay lacks SMTPUTF8. If the distinction matters, check
`client.Hello(localName)` immediately after connecting, before other
client methods. Keep raw server replies out of logs.
One refused recipient stops submission before DATA. Close the client
on any error. A successful submission also permits reuse of the same
client for the next message.

| Result | What the worker knows |
| --- | --- |
| nil | The relay accepted the message. Delivery to a mailbox can still fail later. |
| `errors.Is(err, mailer.ErrDeliveryUnknown)` | The final reply was missing or unusable. A retry risks a duplicate. In [`job.Once`](../job/README.md#call-at-most-once) the job fails and doesn't send again. Reconcile against the provider using the stable message ID where possible. |
| `errors.AsType[*textproto.Error](err)` succeeds | The relay refused submission. Inspect Code for temporary 4xx or permanent 5xx failure. Grail discards reply text because it can echo blind addresses. |
| Other error | Validation, connection or protocol failure before submission finished. A failed connection keeps the network or certificate error. A refused greeting or sign-in has only its code in the text, so a wrong password never looks like a refused message. Each of these has its own type, which production logs show. |

## Automatic replies

Set `msg.AutoReply = true` for an automatic response such as a
[rejection notice](../mailbox/README.md#reject-with-a-notification).
Encoding adds `Auto-Submitted: auto-replied`. SMTP uses a null reverse
path (`MAIL FROM:<>`) so delivery failures do not generate mail back to
the responder. The visible From address stays intact. For a custom
transport, request the equivalent envelope behavior separately.
Capture preserves the flag.

## Threaded replies

Use `WithParent` with the parsed header from `net/mail.ReadMessage`.
Choose the recipient from the authorized record. Treat message IDs as
display metadata. Anyone can claim to be replying to another ticket.

```go
reply, err := (mailer.Message{
    From:    mail.Address{Address: "desk@example.org"},
    To:      []mail.Address{{Address: ticket.OwnerEmail}},
    ID:        fmt.Sprintf("answer-%d@example.org", jobID),
    Subject:   "Ticket update",
    Body:      "Fixed",
}).WithParent(incoming.Header)
if err != nil {
    return err
}
return deliveries.Capture(ctx, tx, jobID, reply)
```

The copy replaces any previous thread. The parent's Message-ID becomes
`InReplyTo` and goes at the end of `References`. If the parent has no
References, a single In-Reply-To supplies the earlier ancestor. A missing
Message-ID starts a new thread. The sender, recipients, Reply-To, subject
and body stay as supplied by the application.

The sender controls these headers, and they only group messages on a screen, so they
never stop an answer. A Message-ID that is repeated or isn't in the `local@domain` form
starts a new thread. Ancestors that can't be used are left out. To construct a reply directly,
set `InReplyTo` and `References` with bare IDs. Encoding adds the brackets
and folds between references.

## Shared messages

For one ticket reply, use Go's `net/mail.Address` with bare addresses
and optional display names. Everyone receives the same public message.

```go
msg := mailer.Message{
    From:    mail.Address{Address: "desk@example.org"},
    ID:      "ticket-74@example.org",
    Subject: "Re: ticket 74",
    Body:    "Fixed",
    To:      []mail.Address{{Name: "Renée", Address: "owner@example.org"}},
    Cc:      []mail.Address{{Address: "team@example.org"}},
    Bcc:     []mail.Address{{Address: "archive@example.org"}},
}
```

Use `To` for one or more direct recipients. You can
also send only to Cc or Bcc. Supply at least one address. All entries
must validate before you get any destinations. The transport receives
bare addresses in To, Cc, Bcc order, including duplicates. Check your
lists for overlap. A person listed in To or Cc is visible even if you
also include them in Bcc.

`Encode` omits the Bcc field. A provider that infers recipients solely
from the MIME headers cannot deliver blind copies. Pass the envelope
separately and keep it private. Avoid logging the message struct.
Only send shared content to people allowed to see one another's public
addresses. On retry, check current permissions again.

## Paired templates

For multipart mail, load the action once from an embedded directory or
an `fs.FS` rooted at the views directory.

```go
views, err := mailer.LoadViews[UserMailer, User](files, "user_mailer/welcome")
if err != nil {
    return mailer.Message{}, err
}
return views.Render(UserMailer{}, user, mailer.Message{
    To:      []mail.Address{{Address: user.Email}},
    Subject:   "Welcome",
})
```

Put `Welcome {{ data.Name }}` in `user_mailer/welcome.text.grail` and
`<p>Welcome {{ data.Name }}</p>` in `user_mailer/welcome.html.grail`.
Both files are required for this action name.

## Single-format templates

Pass a complete filename when an action sends just one format.

```go
views, err := mailer.LoadViews[UserMailer, User](files, "user_mailer/welcome.text.grail")
```

Use `user_mailer/welcome.html.grail` for an HTML-only action.

Pass [template handlers](../web/README.md#template-handlers) to
`mailer.LoadViews` after the name. Register a separate `mailer.ViewHandler`
for each suffix, such as `.text.card` and `.html.card`. The text part
preserves literal characters and the HTML part applies contextual escaping.
A translation error in either part or its layout rejects the whole set.
Adding a sibling template later leaves this selection unchanged.
See [TestSingleMailView](views_test.go) for both single-format choices.

## Rendering and reloads

The helper receiver is `view`. A literal partial such as
`{% render "name", data %}` resolves to a sibling `_name` in the same
format. Optional `layouts/mailer.text.grail` and
`layouts/mailer.html.grail` each receive the rendered body as `data`.
Use `all:` in Go embed patterns to include files beginning with underscores.

Text uses Go's text/template. HTML uses html/template contextual escaping.
HTML block helpers are unavailable in text. Render returns a copy with
both bodies replaced. An unselected body is cleared. A render error or
an empty selected part returns a zero message and an error. Preview and
delivery can call the same action without an HTTP request. `views.Reload(files)`
publishes all selected formats together after validation. In-flight messages
finish on their original templates.

## Local file delivery

Use a private directory outside the web root. The generated password
worker opens it once, keeps it open through shutdown and passes the
callback to the application mailer.

```go
outbox, err := os.OpenRoot(dir)
if err != nil {
    return err
}
defer outbox.Close()
send := mailer.FileDelivery(outbox)
return send(ctx, msg)
```

Each file contains the MIME message you can open in a mail reader.
The filename is the lowercase SHA-256 hex digest of the exact message
ID plus `.eml`. Reusing the ID replaces the previous file. Use distinct
IDs for distinct deliveries. Only read completed `.eml` files. The worker
writes a private temporary file alongside the destination and renames it
after closing. Use a local filesystem that supports atomic replacement.
A crash can leave a hidden temporary file. Protect the directory and
remove messages and old temporary files when finished.

The file has no blind recipient list. For tests that need it, inspect
`Message.Destinations` or use transactional capture. Do not use the
outbox to relay mail or as proof of delivery to a recipient.

## Local SQLite capture

Run `grail generate install --sqlite job` and `grail db:migrate --sqlite FILE`.
In a SQLite worker, wrap the application pool with `db := sqlite.Wrap(pool)`.
Use the transaction and job ID supplied by the queue.

```go
poll, err := notices.HandleTx(func(ctx context.Context, tx record.Tx, id int64, msg mailer.Message) error {
    return deliveries.Capture(ctx, tx, id, msg)
}).Poll(db)
if err != nil {
    return err
}
```

Use `deliveries.All(ctx, db)` for complete messages or
`deliveries.WriteMailbox(ctx, db, out)` for a text preview without Bcc
or attachment data. Both list by job ID even when a higher priority job
finished first. Capture commits with job completion. A failed attempt
leaves no delivery and a duplicate ID keeps the first committed message.
Migration 014 refuses downgrade while the table holds mail.

## Local PostgreSQL capture

Install the capture tables with `grail generate install job` and `grail db:migrate`.
Capture stores the supplied parts in the job transaction. The first
committed capture wins. Empty attachment and address lists read back as nil. Use
`deliveries.All(ctx, db)` to inspect complete messages in job order or
`deliveries.WriteMailbox(ctx, db, out)` to stream their text alternatives. HTML-only messages show `[HTML only]`.

`All` returns the private Bcc list. The terminal preview omits it.
Capture checks recipients, thread IDs and inline IDs. Encode checks transport fields. Call `Encode` in delivery
tests to check headers, attachment metadata and MIME structure. Re-encoding
can choose new boundaries and dates. Intercept the wire at the transport
to compare exact bytes. Treat captured reset links and attachments as
sensitive data.
