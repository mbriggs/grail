# Fetching public links

Use `publichttp.NewClient` for requests to links submitted by users.
The transport checks each destination and dials one public IP directly.
It prefers IPv4 when both families are available and preserves the
original HTTP host and TLS server name. For the well-known NAT64 prefix,
the embedded IPv4 address must also pass the public address checks.
Each redirect goes through the same check. Environment proxies and
connection reuse are disabled.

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

The client timeout covers redirects and body reads. A nonpositive value
selects seven seconds. For a custom `Transport`, set an overall deadline.
DNS uses that deadline when present. Other
operations and lookups without a deadline default to seven seconds.
Set `Transport.Timeout` to cap each operation, including DNS. A custom
resolver must honor its context.
Limit response bytes while reading. Decide which hosts, ports, redirects
and media types the application accepts. Keep credentials out of these
requests and avoid logging pasted URLs. Public IPs can still route to
internal services on your network. Enforce deployment-specific rules at
the network boundary.

[Campfire](../examples/campfire/opengraph/fetch.go) skips the preview on
failure. Its [push worker](../examples/campfire/cmd/worker/provider.go)
uses the same address policy with an allowlist and passes the approved
IP directly to [webpush](../webpush/README.md). A second DNS lookup
could give a different answer.
