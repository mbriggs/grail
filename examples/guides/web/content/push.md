# Retire an expired push subscription

A seller wants a low-stock alert when the shop is closed in their browser. Send a Web Push notification to a saved device. If the provider reports that the subscription has expired, retire just that subscription.

## Separate the two identities {#keys}

The shop needs one stable signing identity. Generate a pair once with [webpush.GenerateKey](https://pkg.go.dev/github.com/mbriggs/grail/webpush#GenerateKey). Keep the private value in the worker's secret store. Give the browser the public value as the application server key when it subscribes through its service worker.

Each browser supplies a separate subscription. Save its endpoint, `keys.p256dh` and `keys.auth` with the signed-in user and a unique subscription ID. Keep the endpoint and key material out of logs.

Suppose a seller's phone has subscription 1. A worker starts sending a notification. Before the provider replies, the seller subscribes again on the same phone. Give the replacement ID 2. If the provider then tells the worker that subscription 1 expired, deleting by user or device would also silence the new subscription.

Choose the permitted push service domains for your audience. Call `Providers.Check` before accepting a subscription. It compares the endpoint with your list without a DNS lookup. A domain entry includes its subdomains. An empty list accepts nothing. The sender looks up the address at each delivery.

## Practice a failed delivery {#test}

Create `domain/push_test.go` in the [shop](/guides/shop). The test generates disposable keys for both sides and simulates two replies. A rate limit leaves the subscription in place. An expired subscription removes just the ID the worker used. No DNS request or notification leaves your machine.

```go
package domain

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"net/http"
	"net/netip"
	"testing"
	"time"

	"github.com/mbriggs/grail/publichttp"
	"github.com/mbriggs/grail/webpush"
)

func sendAlert(ctx context.Context, sender *webpush.Sender, providers webpush.Providers,
	id int64, alert webpush.Notification, retire func(int64) error) error {
	err := sender.Send(ctx, providers, alert)
	if errors.Is(err, webpush.ErrExpired) {
		return retire(id)
	}
	return err
}

func TestPushExpiry(t *testing.T) {
	_, private, err := webpush.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	sender, err := webpush.New(private, "mailto:shop@example.org")
	if err != nil {
		t.Fatal(err)
	}
	defer sender.CloseIdleConnections()

	device, _, err := webpush.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	var secret [16]byte
	rand.Read(secret[:])
	alert := webpush.Notification{
		Endpoint: "https://push.example.org/device",
		P256dh:   device,
		Auth:     base64.RawURLEncoding.EncodeToString(secret[:]),
		Payload:  []byte("Review low stock"),
		TTL:      "300",
	}
	ip := netip.MustParseAddr("1.1.1.1")
	lookups := 0
	var reply error
	providers := webpush.Providers{
		Domains: []string{"push.example.org"},
		Resolver: publichttp.Transport{
			LookupNetIP: func(context.Context, string, string) ([]netip.Addr, error) {
				lookups++
				return []netip.Addr{ip}, nil
			},
		},
		Transport: func(r *http.Request, approved netip.Addr) error {
			defer r.Body.Close()
			if approved != ip || r.Header.Get("TTL") != "300" {
				t.Fatal("unexpected destination or lifetime")
			}
			return reply
		},
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err := providers.Check(alert.Endpoint); err != nil {
		t.Fatal(err)
	}
	subscriptions := map[int64]bool{1: true}
	retire := func(id int64) error {
		delete(subscriptions, id)
		return nil
	}
	reply = webpush.StatusError(http.StatusTooManyRequests)
	err = sendAlert(ctx, sender, providers, 1, alert, retire)
	if !errors.Is(err, reply) || !subscriptions[1] {
		t.Fatalf("rate limit left subscriptions %v, error %v", subscriptions, err)
	}

	subscriptions[2] = true
	reply = webpush.ErrExpired
	err = sendAlert(ctx, sender, providers, 1, alert, retire)
	if err != nil || subscriptions[1] || !subscriptions[2] || lookups != 2 {
		t.Fatalf("subscriptions %v after %d lookups, error %v", subscriptions, lookups, err)
	}
}
```

```bash
go test -count=1 -v ./domain -run '^TestPushExpiry$'
```

Expect two address lookups for subscription 1, one for each delivery attempt. Registration makes none. In production, leave the two test callbacks unset. Grail connects directly to the checked address over HTTPS and does not follow redirects.

## Decide what to retry {#outcomes}

Queue the subscription ID. Reload it in the worker and check that the user still wants notifications. Skip deleted subscriptions. Reuse the sender across deliveries and bound each call with a context deadline. The five-minute TTL limits how long a provider may hold the message for an offline device.

- A successful send means the provider accepted the request. The service worker still has to display the notification.
- On `errors.Is(err, webpush.ErrExpired)` the provider returned HTTP 410. Delete the subscription by its original ID. Leave newer subscriptions for that user intact.
- Other unsuccessful HTTP responses produce [webpush.StatusError](https://pkg.go.dev/github.com/mbriggs/grail/webpush#StatusError). Keep the subscription on rate limits and temporary outages. Bound retries by the useful lifetime of the alert.

For updates visible only while a page is open, [subscribe to a channel](/guides/stock-channel) instead.
