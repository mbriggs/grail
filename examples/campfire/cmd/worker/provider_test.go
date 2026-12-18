package main

import (
	"context"
	"net/http"
	"net/netip"
	"os"
	"testing"

	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/chat"
	"github.com/mbriggs/grail/testdb"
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
	db := testdb.SQLite(t, os.DirFS("../../db/migrate"))
	if _, err := accounts.SetUp(ctx, db, accounts.Registration{Name: "Ada", Email: "ada@example.org", Password: "secret"}); err != nil {
		t.Fatal(err)
	}
	sender, err := webpush.New("yfWPiYE-n46HLnH0KqZOF1fJJU3MYrct3AELtAQ-oRw", "mailto:ops@example.org")
	if err != nil {
		t.Fatal(err)
	}
	const endpoint = "https://web.push.apple.com/one"
	if _, err := db.Exec(`INSERT INTO push_subscriptions(user_id,endpoint,p256dh_key,auth_key,user_agent,created_at,updated_at)
 VALUES(1,?,?,'AAAAAAAAAAAAAAAAAAAAAA','test',1,1)`, endpoint, sender.PublicKey()); err != nil {
		t.Fatal(err)
	}
	var lookups, sends int
	public := netip.MustParseAddr("8.8.8.8")
	answer := public
	poll := provider{sender, func(_ context.Context, _, host string) ([]netip.Addr, error) {
		lookups++
		if host != "web.push.apple.com" {
			t.Error(host)
		}
		return []netip.Addr{answer}, nil
	}, func(r *http.Request, ip netip.Addr) error {
		defer r.Body.Close()
		sends++
		if ip != public || r.URL.String() != endpoint {
			t.Error("unexpected destination", ip)
		}
		return nil
	}}.poll(db)
	for _, tc := range []struct {
		endpoint       string
		addr           netip.Addr
		lookups, sends int
	}{
		{endpoint, public, 1, 1},
		{endpoint, netip.MustParseAddr("10.0.0.5"), 1, 0},
		{"https://other.example/one", public, 0, 0},
		{"https://web.push.apple.com:22/one", public, 0, 0},
	} {
		sends, lookups = 0, 0
		if err := chat.TestNotification(ctx, db, 1, 1); err != nil || lookups != 0 {
			t.Fatal("enqueue", err, lookups)
		}
		// Change the stored endpoint or DNS answer between enqueue and delivery.
		if _, err := db.Exec("UPDATE push_subscriptions SET endpoint=?", tc.endpoint); err != nil {
			t.Fatal(err)
		}
		answer = tc.addr
		if worked, err := poll(ctx); err != nil || !worked || lookups != tc.lookups || sends != tc.sends {
			t.Fatalf("%s: %d lookups, %d sends, worked=%v err=%v", tc.endpoint, lookups, sends, worked, err)
		}
	}
}
