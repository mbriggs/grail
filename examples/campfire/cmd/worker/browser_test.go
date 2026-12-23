package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"testing"
	"time"

	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/chat"
	"github.com/mbriggs/grail/examples/campfire/internal/events"
	"github.com/mbriggs/grail/examples/campfire/internal/testapp"
	"github.com/mbriggs/grail/examples/campfire/web"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/web/browsertest"
	"github.com/mbriggs/grail/webpush"
)

func TestBrowserPushDelivery(t *testing.T) {
	testcases.Reference(t, "GRAIL_PLAYWRIGHT")
	db := testapp.Database(t)
	records := sqlite.Wrap(db)
	store := events.Store{DB: records}
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	ada, err := accounts.SetUp(ctx, records, accounts.Registration{Name: "Ada", Email: "ada@example.org", Password: "secret123456"})
	check(err)
	invite, err := accounts.Invitations.Find(ctx, records, 1)
	check(err)
	pat, err := (accounts.MailLinks{}).Join(ctx, records, invite.Code, "", accounts.Registration{Name: "Pat", Email: "pat@example.org", Password: "second secret"})
	check(err)
	_, err = (chat.RoomChange{Type: chat.Open, Name: "Designers"}).Save(ctx, store, 1, 0)
	check(err)
	check(chat.ChangeInvolvement(ctx, store, 1, 2, "everything"))
	public, private, err := webpush.GenerateKey()
	check(err)
	push, err := newProvider(public+"=", private+"=", "mailto:ops@example.org")
	check(err)
	t.Setenv("VAPID_PUBLIC_KEY", public+"=")
	app, err := web.Routes(records)
	check(err)
	server := httptest.NewServer(app)
	defer server.Close()
	defer func() {
		stop, done := context.WithTimeout(context.WithoutCancel(t.Context()), 5*time.Second)
		defer done()
		if err := app.Sockets.Shutdown(stop); err != nil {
			t.Error(err)
		}
	}()
	const endpoint = "https://web.push.apple.com/browser"
	captured := make(chan []byte, 1)
	push.providers.Resolver.LookupNetIP = func(context.Context, string, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("8.8.8.8")}, nil
	}
	push.providers.Transport = func(req *http.Request, ip netip.Addr) error {
		defer testcases.Close(t, req.Body)
		if req.URL.String() != endpoint || ip.String() != "8.8.8.8" || req.Header.Get("Urgency") != "high" || req.Header.Get("Authorization") == "" {
			t.Error("unexpected delivery")
		}
		b, err := io.ReadAll(req.Body)
		if err != nil {
			return err
		}
		select {
		case captured <- b:
		default:
			t.Error("duplicate delivery")
		}
		return nil
	}
	poll, registerErr := push.poll(records)
	if registerErr != nil {
		t.Fatal(registerErr)
	}
	// The browser owns the private key. Only its public subscription and
	// the provider's encrypted request cross this test boundary.
	mux := http.NewServeMux()
	mux.HandleFunc("POST /device", func(w http.ResponseWriter, r *http.Request) {
		_, err := db.ExecContext(r.Context(), `INSERT INTO push_subscriptions(user_id,endpoint,p256dh_key,auth_key,user_agent,created_at,updated_at)
 VALUES(1,?,?,?,'Chromium',1,1)`, endpoint, r.PostFormValue("key"), r.PostFormValue("auth"))
		if err != nil {
			http.Error(w, err.Error(), 500)
		}
	})
	mux.HandleFunc("POST /deliver", func(w http.ResponseWriter, r *http.Request) {
		if ok, err := poll(r.Context()); !ok || err != nil {
			http.Error(w, fmt.Sprint("missing job ", err), 500)
			return
		}
		select {
		case b := <-captured:
			testcases.WriteString(t, w, string(b))
		default:
			http.Error(w, "no delivery", 500)
		}
	})
	provider := httptest.NewServer(mux)
	defer provider.Close()
	browsertest.Run(t, "testdata/delivery.mjs", server.URL, provider.URL, ada, pat)
}
