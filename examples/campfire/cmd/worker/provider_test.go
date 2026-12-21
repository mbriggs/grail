package main

import (
	"context"
	"net/http"
	"net/netip"
	"testing"

	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/chat"
	"github.com/mbriggs/grail/examples/campfire/internal/testapp"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/webpush"
)

func TestPushKeyMismatch(t *testing.T) {
	public, _, err := webpush.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	_, private, err := webpush.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := newProvider(public+"=", private+"=", "mailto:ops@example.org"); err == nil {
		t.Fatal("accepted mismatched keys")
	}
}

func TestPushDeliveryAddress(t *testing.T) {
	ctx := t.Context()
	db := testapp.Database(t)
	records := sqlite.Wrap(db)
	if _, err := accounts.SetUp(ctx, records, accounts.Registration{Name: "Ada", Email: "ada@example.org", Password: "secret"}); err != nil {
		t.Fatal(err)
	}
	key, private, err := webpush.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	push, err := newProvider(key, private, "mailto:ops@example.org")
	if err != nil {
		t.Fatal(err)
	}
	const endpoint = "https://web.push.apple.com/one"
	if _, err := db.ExecContext(t.Context(), `INSERT INTO push_subscriptions(user_id,endpoint,p256dh_key,auth_key,user_agent,created_at,updated_at)
 VALUES(1,?,?,'AAAAAAAAAAAAAAAAAAAAAA','test',1,1)`, endpoint, key); err != nil {
		t.Fatal(err)
	}
	var lookups, sends int
	public := netip.MustParseAddr("8.8.8.8")
	answer := public
	push.providers.Resolver.LookupNetIP = func(_ context.Context, _, host string) ([]netip.Addr, error) {
		lookups++
		if host != "web.push.apple.com" {
			t.Error(host)
		}
		return []netip.Addr{answer}, nil
	}
	push.providers.Transport = func(r *http.Request, ip netip.Addr) error {
		defer testcases.Close(t, r.Body)
		sends++
		if ip != public || r.URL.String() != endpoint {
			t.Error("unexpected destination", ip)
		}
		return nil
	}
	poll, registerErr := push.poll(records)
	if registerErr != nil {
		t.Fatal(registerErr)
	}
	for _, tc := range []struct {
		addr           netip.Addr
		endpoint       string
		lookups, sends int
	}{
		{endpoint: endpoint, addr: public, lookups: 1, sends: 1},
		{endpoint: endpoint, addr: netip.MustParseAddr("10.0.0.5"), lookups: 1, sends: 0},
		{endpoint: "https://other.example/one", addr: public, lookups: 0, sends: 0},
		{endpoint: "https://web.push.apple.com:22/one", addr: public, lookups: 0, sends: 0},
	} {
		sends, lookups = 0, 0
		if err := chat.TestNotification(ctx, records, 1, 1); err != nil || lookups != 0 {
			t.Fatal("enqueue", err, lookups)
		}
		// Change the stored endpoint or DNS answer between enqueue and delivery.
		if _, err := db.ExecContext(t.Context(), "UPDATE push_subscriptions SET endpoint=?", tc.endpoint); err != nil {
			t.Fatal(err)
		}
		answer = tc.addr
		if worked, err := poll(ctx); err != nil || !worked || lookups != tc.lookups || sends != tc.sends {
			t.Fatalf("%s: %d lookups, %d sends, worked=%v err=%v", tc.endpoint, lookups, sends, worked, err)
		}
	}
}
