# Fetch a supplier feed

A supplier publishes a daily price list. Give the download a deadline and a byte budget before passing it to the importer.

## Bound one download {#fetch}

The supplier agreed to publish prices at one HTTPS address. If that
address redirects to a login page, the shop should stop. A 200 response
from the login page would tell you nothing about the price list.

Set `MaxRedirects` to −1 and `MaxBytes` to 1 MiB. Use
[publichttp.Options](https://pkg.go.dev/github.com/mbriggs/grail/publichttp#Options)
to apply both limits to an ordinary Go HTTP client.

Create `domain/feed.go` in the [shop](/guides/shop).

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
	client := publichttp.Options{
		Transport: transport, Timeout: 10 * time.Second,
		MaxBytes: maxPrices, MaxRedirects: -1,
	}.Client()
	req, err := http.NewRequestWithContext(ctx, "GET", "https://supplier.example/prices.csv", nil)
	if err != nil {
		return nil, err
	}
	res, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, errors.New("supplier did not return the price list")
	}
	data, err := io.ReadAll(res.Body)
	if err != nil {
		return nil, err
	}
	return data, nil
}
```

Replace the example address with your supplier’s feed when you deploy.
The transport gives each read two seconds to make progress. The ten-second
deadline covers the whole download, including the address lookup.

The client rejects an oversized `Content-Length` immediately. If the
server omits the length, Grail counts the bytes as you read. Read to the
end and discard any partial result on error. Otherwise the importer
could accept half a price list.

## Exercise the boundary offline {#test}

Create `domain/feed_test.go`. The first call supplies a resolver that returns
a loopback address. The remaining calls substitute responses for a real
connection. The login page would return 200 if the importer followed the
redirect.

```go
package domain

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/netip"
	"strings"
	"testing"

	"github.com/mbriggs/grail/publichttp"
)

type feedResponse struct {
	length int64
	status int
	size   int
}

func (f feedResponse) RoundTrip(r *http.Request) (*http.Response, error) {
	headers := make(http.Header)
	if r.URL.Path == "/login" {
		f.status = http.StatusOK
	} else if f.status == http.StatusFound {
		headers.Set("Location", "/login")
	}
	body := io.NopCloser(strings.NewReader(strings.Repeat("a", f.size)))
	return &http.Response{
		StatusCode: f.status, ContentLength: f.length,
		Header: headers, Body: body, Request: r,
	}, nil
}

func TestPrices(t *testing.T) {
	ctx := t.Context()
	blocked := publichttp.Transport{
		LookupNetIP: func(context.Context, string, string) ([]netip.Addr, error) {
			return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil
		},
	}
	if _, err := prices(ctx, blocked); err == nil {
		t.Fatal("accepted a local destination")
	}
	data, err := prices(ctx, feedResponse{status: 200, size: maxPrices, length: -1})
	if err != nil || len(data) != maxPrices {
		t.Fatal(len(data), err)
	}
	for _, length := range []int64{maxPrices + 1, -1, 32} {
		response := feedResponse{status: 200, size: maxPrices + 1, length: length}
		data, err := prices(ctx, response)
		var limit *http.MaxBytesError
		if data != nil || !errors.As(err, &limit) || limit.Limit != maxPrices {
			t.Fatalf("length %d: got %d bytes and %v", length, len(data), err)
		}
	}
	for _, response := range []feedResponse{{status: 302}, {status: 503}} {
		if data, err := prices(ctx, response); err == nil || data != nil {
			t.Fatalf("accepted response %+v", response)
		}
	}
}
```

```bash
go test -count=1 -v ./domain -run '^TestPrices$'
```

A file exactly 1 MiB long passes. One extra byte fails whether the
supplier announces the correct size, omits it or claims the file is
only 32 bytes. Change `MaxRedirects` to zero and rerun the test. Zero
selects the default of five redirects, so the shop accepts the login
page. Restore `-1`.

## Choose what to import {#policy}

Finish the download before opening a write transaction. Parse the CSV, check the expected columns and validate each price. A successful HTTP response can still contain a sign-in page. Decide whether to reject a whole batch or report bad rows individually. The [transaction guide](/guides/transactions) shows how to keep a rejected batch out of the catalog.

If the supplier moves to a new host, review the destination before changing the configured URL. A public address alone tells you nothing about who supplied the data.

## When to follow redirects {#redirects}

A reader who pastes a short link expects to see the title of its
destination. [publichttp.NewClient](https://pkg.go.dev/github.com/mbriggs/grail/publichttp#NewClient)
follows up to five redirects and limits each body to 5 MiB. Pass a
timeout for the entire request. Grail checks each destination and clears
the original headers before following a redirect.

[Campfire's previewer](https://github.com/mbriggs/grail/blob/main/examples/campfire/opengraph/fetch.go) goes further. It gives the page and its image one shared deadline. When the preview takes too long, the message still goes through.
