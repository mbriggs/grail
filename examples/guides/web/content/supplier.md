# Fetch a supplier feed

A supplier publishes a daily price list. Give the download a deadline and a byte budget before passing it to the importer.

## Bound one download {#fetch}

Create `domain/feed.go` in the [shop](/guides/getting-started). The application chooses one HTTPS address. The transport checks the destination and connects to the address it checked. A single `RoundTrip` leaves any redirect for the application to handle. This importer refuses redirects.

```go
package domain

import (
	"context"
	"errors"
	"io"
	"net/http"
	"time"

	"github.com/mbriggs/grail/publichttp"
)

func Prices(ctx context.Context) ([]byte, error) {
	return prices(ctx, publichttp.Transport{Timeout: 2 * time.Second})
}

const maxPrices = 1 << 20

func prices(ctx context.Context, transport http.RoundTripper) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "GET", "https://supplier.example/prices.csv", nil)
	if err != nil {
		return nil, err
	}
	res, err := transport.RoundTrip(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, errors.New("supplier did not return the price list")
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, maxPrices+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxPrices {
		return nil, errors.New("price list exceeds 1 MiB")
	}
	return data, nil
}
```

Replace the example address with your supplier's feed when you deploy. The transport timeout limits individual operations. The context bounds the whole download, even if each read makes a little progress. Reading one extra byte distinguishes a file exactly at the limit from a truncated file.

## Exercise the boundary offline {#test}

Create `domain/feed_test.go`. The first call uses Grail's transport with a resolver that returns a loopback address. The other calls supply responses directly so you can test the importer without a supplier account.

```go
package domain

import (
	"context"
	"io"
	"net/http"
	"net/netip"
	"strings"
	"testing"

	"github.com/mbriggs/grail/publichttp"
)

type feedResponse struct {
	status int
	size   int
}

func (f feedResponse) RoundTrip(r *http.Request) (*http.Response, error) {
	body := io.NopCloser(strings.NewReader(strings.Repeat("a", f.size)))
	return &http.Response{StatusCode: f.status, Body: body, Request: r}, nil
}

func TestPrices(t *testing.T) {
	ctx := t.Context()
	blocked := publichttp.Transport{
		LookupNetIP: func(context.Context, string, string) ([]netip.Addr, error) {
			return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil
		},
	}
	if _, err := blocked.Resolve(ctx, "supplier.example"); err == nil {
		t.Fatal("accepted a local destination")
	}
	data, err := prices(ctx, feedResponse{200, maxPrices})
	if err != nil || len(data) != maxPrices {
		t.Fatal(len(data), err)
	}
	for _, response := range []feedResponse{{200, maxPrices + 1}, {302, 0}, {503, 0}} {
		if data, err := prices(ctx, response); err == nil || data != nil {
			t.Fatalf("accepted response %+v", response)
		}
	}
}
```

```bash
go test -count=1 -v ./domain -run '^TestPrices$'
```

## Choose what to import {#policy}

Finish the download before opening a write transaction. Parse the CSV, check the expected columns and validate each price. A successful HTTP response can still contain a sign-in page. Decide whether to reject a whole batch or report bad rows individually. The [transaction guide](/guides/transactions) shows how to keep a rejected batch out of the catalog.

If the supplier moves to a new host, review the destination before changing the configured URL. A public address alone tells you nothing about who supplied the data.
