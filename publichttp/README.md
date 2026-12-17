# Fetching public links

Use `publichttp.Transport` for requests to links submitted by users.
The transport looks up each destination, selects a public IP and dials
that IP directly. It leaves the HTTP host and TLS server name intact.
Each redirect goes through the same check. Environment proxies and
connection reuse are disabled.

This example rejects a local destination before connecting.

```go
package main

import (
    "fmt"
    "net/http"
    "time"

    "github.com/mbriggs/grail/publichttp"
)

func main() {
    client := http.Client{Transport: publichttp.Transport{}, Timeout: 10 * time.Second}
    res, err := client.Get("http://127.0.0.1/")
    if err != nil {
        fmt.Println("preview unavailable")
        return
    }
    defer res.Body.Close()
    fmt.Println(res.StatusCode)
}
```

Set an overall deadline even with the seven-second default per operation.
Limit response bytes while reading. Decide which hosts, ports, redirects
and media types the application accepts. Keep credentials out of these
requests and avoid logging pasted URLs. Public IPs can still route to
internal services on your network. Enforce deployment-specific rules at
the network boundary.

[Campfire](../examples/once/opengraph/fetch.go) skips the preview on
failure. Its [push worker](../examples/once/cmd/worker/provider.go)
uses the same address policy with an allowlist and passes the approved
IP directly to [webpush](../webpush/README.md). A second DNS lookup
could give a different answer.
