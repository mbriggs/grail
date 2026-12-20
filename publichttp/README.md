# Fetching public links

Use `publichttp.NewClient` for requests to links submitted by users.
The transport checks each destination and dials one public IP directly.
It prefers IPv4 when both families are available and preserves the
original HTTP host and TLS server name. For the well-known NAT64 prefix,
the embedded IPv4 address must also pass the public address checks.
Each redirect goes through the same check. HTTPS requests negotiate
HTTP/2 when the server supports it. Environment proxies and connection
reuse are disabled for both HTTP/1.1 and HTTP/2.

The client accepts ports 80 and 443, follows up to five redirects and
rejects a move from HTTPS to HTTP. It clears all headers on each hop,
including the Referer, and refuses to replay request bodies. The default
response limit is 5 MiB. A larger declared body fails at `Do`. If a stream
exceeds the limit, the reader returns an `*http.MaxBytesError`. Read to
EOF and check the error before using the bytes. Close the body on success.

This example rejects a local destination before connecting.

```go
package main

import (
    "fmt"
    "time"

    "github.com/mbriggs/grail/publichttp"
)

func main() {
    client := publichttp.NewClient(10 * time.Second)
    res, err := client.Get("http://127.0.0.1/")
    if err != nil {
        fmt.Println("preview unavailable")
        return
    }
    defer res.Body.Close()
    fmt.Println(res.StatusCode)
}
```

## Choose limits

```go
client := publichttp.Options{
    Timeout: 10 * time.Second,
    MaxBytes: 1 << 20,
    MaxRedirects: 2,
    RequireAbsoluteRedirects: true,
}.Client()
```

A negative redirect limit disables redirects. The default accepts both
absolute and relative destinations. Keep the default transport to get
address checks on every hop. For a custom DNS resolver, set the
`Transport` field to a `publichttp.Transport{LookupNetIP: lookup}`.
An arbitrary replacement such as `http.DefaultTransport` bypasses the
address checks. Keep the cookie jar unset.

The client timeout covers redirects and body reads. A nonpositive value
selects seven seconds. For a custom `Transport`, set an overall deadline.
DNS uses that deadline when present. Other
operations and lookups without a deadline default to seven seconds.
Set `Transport.Timeout` to cap each operation, including DNS. A custom
resolver must honor its context.
When using a bare `Transport`, set your own port, redirect and response
size policy. Check which media types the application accepts. Keep credentials out of these
requests and avoid logging pasted URLs. Public IPs can still route to
internal services on your network. Enforce deployment-specific rules at
the network boundary.

[Campfire](../examples/campfire/opengraph/fetch.go) skips the preview on
failure. File [imports](../examples/campfire/imports/download.go) permit
relative redirects and spool each response within a separate size budget.
The [push worker](../examples/campfire/cmd/worker/provider.go)
uses the same address policy with an allowlist and passes the approved
IP directly to [webpush](../webpush/README.md). A second DNS lookup
could give a different answer.
