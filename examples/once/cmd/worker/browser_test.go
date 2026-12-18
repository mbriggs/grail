package main

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/mbriggs/grail/examples/once/accounts"
	"github.com/mbriggs/grail/examples/once/chat"
	"github.com/mbriggs/grail/examples/once/web"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/testdb"
	"github.com/mbriggs/grail/webpush"
)

func TestBrowserPushDelivery(t *testing.T) {
	testcases.Reference(t, "GRAIL_PLAYWRIGHT")
	db := testdb.SQLite(t, os.DirFS("../../db/migrate"))
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	ada, err := accounts.SetUp(ctx, db, accounts.Registration{Name: "Ada", Email: "ada@example.org", Password: "secret123456"})
	check(err)
	invite, err := accounts.Invitations.Find(ctx, db, 1)
	check(err)
	pat, err := (accounts.InvitationsByMail{}).Join(ctx, db, invite.Code, "", accounts.Registration{Name: "Pat", Email: "pat@example.org", Password: "second secret"})
	check(err)
	_, err = (chat.RoomChange{Type: chat.Open, Name: "Designers"}).Save(ctx, db, 1, 0)
	check(err)
	check(chat.ChangeInvolvement(ctx, db, 1, 2, "everything"))
	key, err := ecdh.P256().GenerateKey(rand.Reader)
	check(err)
	sender, err := webpush.New(base64.RawURLEncoding.EncodeToString(key.Bytes()), "mailto:ops@example.org")
	check(err)
	t.Setenv("VAPID_PUBLIC_KEY", sender.PublicKey())
	app, err := web.Routes(db)
	check(err)
	server := httptest.NewServer(app)
	defer server.Close()
	defer app.Sockets.Shutdown(ctx)
	const endpoint = "https://web.push.apple.com/browser"
	captured := make(chan []byte, 1)
	lookup := func(context.Context, string, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("8.8.8.8")}, nil
	}
	poll := provider{sender, lookup, func(req *http.Request, ip netip.Addr) error {
		defer req.Body.Close()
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
	}}.poll(db)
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
			w.Write(b)
		default:
			http.Error(w, "no delivery", 500)
		}
	})
	provider := httptest.NewServer(mux)
	defer provider.Close()
	cmd := exec.CommandContext(ctx, "node", "testdata/delivery.mjs", server.URL, provider.URL, ada, pat)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}
