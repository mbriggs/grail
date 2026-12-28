package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/mbriggs/grail/examples/store/inventory"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/mailer/deliveries"
	"github.com/mbriggs/grail/record/pg"
)

func TestReplyWorker(t *testing.T) {
	localMail(t)
	ctx := t.Context()
	db := testdb.Postgres(t, os.DirFS("db/migrate"))
	records := pg.Wrap(db)
	t.Setenv("DATABASE_URL", db.Config().ConnString())
	t.Setenv("STORE_INBOUND_RETENTION_DAYS", "")
	t.Setenv("STORE_SECRET_KEY_BASE", "")
	t.Setenv("STORE_FALLBACK_SECRET_KEY_BASE", "")
	t.Setenv("GRAIL_TRUSTED_PROXIES", "192.0.2.1/32")
	input := inventory.ProductInput{Name: "Tea"}
	item, err := input.Save(ctx, records, 0)
	check(t, err)
	check(t, inventory.Subscribe(ctx, records, item.ID, "ada@example.org"))
	input.InventoryCount = 1
	_, err = input.Save(ctx, records, item.ID)
	check(t, err)
	check(t, run([]string{"work"}, io.Discard))
	messages, err := deliveries.All(ctx, records)
	check(t, err)
	if len(messages) != 1 || !strings.HasPrefix(messages[0].ReplyTo.Address, "stop+") {
		t.Fatal("missing reply address")
	}
	raw := "To: " + messages[0].ReplyTo.Address + "\r\n\r\nStop"
	post := func(handler http.Handler, target, remote string, want int) {
		t.Helper()
		r := httptest.NewRequestWithContext(t.Context(), "POST", target, strings.NewReader(raw))
		r.SetBasicAuth("actionmailbox", "local")
		r.Header.Set("Content-Type", "message/rfc822")
		r.RemoteAddr = remote
		r.Header.Set("X-Forwarded-For", "192.0.2.100")
		r.Header.Set("X-Forwarded-Proto", "https")
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("status %d want %d", w.Code, want)
		}
	}
	t.Setenv("STORE_RELAY_PASSWORD", "")
	disabled, err := storeHandler(records)
	check(t, err)
	const direct = "https://shop.example.org/inbound"
	const proxy = "http://shop.example.org/inbound"
	post(disabled, direct, "192.0.2.2:443", 404)
	t.Setenv("STORE_RELAY_PASSWORD", "local")
	handler, err := storeHandler(records)
	check(t, err)
	ready := httptest.NewRecorder()
	handler.ServeHTTP(ready, httptest.NewRequestWithContext(t.Context(), "GET", "/ready", nil))
	if ready.Code != 200 || ready.Body.String() != "ready" {
		t.Errorf("GET /ready: %d %q", ready.Code, ready.Body)
	}
	post(handler, proxy, "192.0.2.2:443", 404)
	post(handler, proxy, "192.0.2.1:443", 204)
	post(handler, direct, "192.0.2.2:443", 204)
	verify := func(status string, want int) {
		t.Helper()
		var got string
		var n int
		check(t, db.QueryRow(ctx, `SELECT (SELECT status FROM grail_mailbox.inbound_emails),count(*) FROM subscribers`).Scan(&got, &n))
		if got != status || n != want {
			t.Fatal(got, n)
		}
	}
	verify("pending", 1)
	check(t, run([]string{"work"}, io.Discard))
	verify("delivered", 0)

	// A new subscription has a new token. Even after the deduplication
	// marker expires, redelivery must not cancel the replacement.
	input.InventoryCount = 0
	_, err = input.Save(ctx, records, item.ID)
	check(t, err)
	check(t, inventory.Subscribe(ctx, records, item.ID, "ada@example.org"))
	_, err = db.Exec(ctx, "UPDATE grail_mailbox.inbound_emails SET processed_at=clock_timestamp()-interval '31 days'")
	check(t, err)
	check(t, run([]string{"work"}, io.Discard))
	post(handler, direct, "192.0.2.2:443", 204)
	verify("delivered", 1)
	t.Setenv("STORE_INBOUND_RETENTION_DAYS", "30")
	check(t, run([]string{"work"}, io.Discard))
	post(handler, direct, "192.0.2.2:443", 204)
	verify("pending", 1)
	check(t, run([]string{"work"}, io.Discard))
	verify("bounced", 1)
}
