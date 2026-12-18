# Web Push

Generate the application identity once with
`publicKey, privateKey, err := webpush.GenerateKey()`. Check the error
before saving the pair. Keep the private key in the worker’s secret
store. Changing identities requires new subscriptions.

With separate web and worker processes, use `webpush.ParsePublicKey`
in the web process to validate the configured public key and give the
result to PushManager.subscribe as `applicationServerKey`. Compare it
with `sender.PublicKey()` at worker startup. Both inputs accept padded
or unpadded base64url. The public point must be uncompressed and the
private scalar must be 32 bytes.

Use one sender per worker process.

```go
sender, err := webpush.New(privateKey, "mailto:ops@example.org")
if err != nil {
    return err
}
defer sender.CloseIdleConnections()
```

Authorize each delivery against current account and device state. Resolve
the HTTPS endpoint again, allow only trusted provider hosts and ports,
and reject private and special-purpose addresses. Pass the approved
`netip.Addr` and the browser’s subscription keys to the sender.

```go
ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
defer cancel()
req, err := sender.Request(ctx, endpoint, p256dh, auth, payload)
if err != nil {
    return err
}
req.Header.Set("Urgency", "high")
return sender.Send(req, ip)
```

The encrypted body fits one 4096-byte record with up to 3993 payload
bytes. The default TTL is four weeks. Send pins the approved address,
checks TLS against the original hostname and ignores redirects and
proxy settings. Keep request URLs, keys and headers out of logs.
On `webpush.ErrExpired` (410), remove the subscription only if it has
not been renewed. Other HTTP failures retain their status. For example,
`errors.Is(err, webpush.StatusError(429))` identifies a rate limit.
Check for context cancellation before scheduling a retry.
A lost response can mean the provider already accepted the notification.
Leave idempotency headers unset unless the provider actually deduplicates
requests. They can cause Go to replay a POST after a lost response.

The sender retains pools for up to 15 approved IP addresses, with up to
10 idle connections per pool for 30 seconds. Reuse requires the same
host and port within that pool. Bound concurrent sends in the worker.

See [Campfire’s worker](../examples/campfire/cmd/worker/provider.go) and
[endpoint checks](../examples/campfire/accounts/push.go).
