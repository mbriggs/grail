# Outbound mail

Use one message for local inspection, preview and delivery. A plain local
message needs three fields.

```go
msg := mailer.Message{
    Recipient: user.Email,
    Subject:   "Reset your password",
    Body:      resetURL,
}
return mailer.Capture(ctx, tx, jobID, msg)
```

For a transport, supply a sender and a stable ID. Keep the same ID when
retrying the same job. Give the provider the bare envelope addresses and
the encoded bytes. The provider decides whether to deduplicate.

```go
msg.From = "support@example.org"
msg.FromName = "Stockroom"
msg.ReplyTo = "help@example.org"
msg.ID = fmt.Sprintf("reset-%d@example.org", jobID)
wire, err := msg.Encode(time.Now())
if err != nil {
    return err
}
return send(ctx, wire)
```

Use one job per recipient. Resolve the current subscription or permission
each time the worker runs. Call the transport outside the transaction.
See [Stockroom](../examples/store/inventory/mailer.go) for provider retries.

Supply trusted, contextually escaped HTML in `HTML` alongside `Body`.
`Attachments` is an ordered slice of `mailer.Attachment` with a filename
in `Name`, a media type in `Type` and binary `Data`. Encoding buffers the
whole message. Bound attachments in the application. `Message` now
contains a slice, so compare fields or use `reflect.DeepEqual` in tests.

## Local PostgreSQL capture

Run `grail generate install job` and `grail db:migrate` before deploying
the new reader or writer. See the [job upgrade notes](../job/README.md).
Capture stores the supplied parts in the job transaction. The first
committed capture wins. Old text-only rows remain readable. Use
`mailer.All(ctx, db)` to inspect complete messages in job order or
`mailer.WriteMailbox(ctx, db, out)` to stream their text alternatives.

Local capture does not run transport validation. Call `Encode` in delivery
tests to check headers, attachment metadata and MIME structure. Re-encoding
can choose new boundaries and dates. Intercept the wire at the transport
to compare exact bytes. Treat captured reset links and attachments as
sensitive data.
