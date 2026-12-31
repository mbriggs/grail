package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/mail"
	"os"
	"strings"
	"testing"

	"github.com/mbriggs/grail/examples/store/inventory"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/mailbox"
	"github.com/mbriggs/grail/mailer/deliveries"
	"github.com/mbriggs/grail/record/pg"
)

func localMail(t *testing.T) {
	t.Helper()
	t.Setenv("GRAIL_ENV", "test")
	for _, key := range []string{"STORE_MAIL_URL", "STORE_MAIL_FROM", "STORE_MAIL_ORIGIN", "STORE_MAIL_TOKEN"} {
		t.Setenv(key, "")
	}
}

func TestDeliveryWorker(t *testing.T) {
	ctx := t.Context()
	db := testdb.Postgres(t, os.DirFS("db/migrate"))
	records := pg.Wrap(db)
	t.Setenv("DATABASE_URL", db.Config().ConnString())
	localMail(t)
	input := inventory.ProductInput{Name: "Tea"}
	item, err := input.Save(ctx, records, 0)
	check(t, err)
	check(t, inventory.Subscribe(ctx, records, item.ID, "ada@example.org"))
	input.InventoryCount = 1
	_, err = input.Save(ctx, records, item.ID)
	check(t, err)

	t.Setenv("STORE_MAIL_TOKEN", "private")
	for _, cmd := range []string{"work", "worker", "workers"} {
		if runErr := run([]string{cmd}, io.Discard); runErr == nil || !strings.Contains(runErr.Error(), "STORE_MAIL") || strings.Contains(runErr.Error(), "private") {
			t.Fatalf("%s accepted incomplete configuration or leaked credentials: %v", cmd, runErr)
		}
	}

	replies := make(chan string, 2)
	provider := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		msg, readMessageErr := mail.ReadMessage(r.Body)
		if readMessageErr != nil || msg.Header.Get("From") != "alerts@shop.example.net" || msg.Header.Get("To") != "ada@example.org" || r.Header.Get("Authorization") != "Bearer private" {
			t.Error("incorrect provider message")
			w.WriteHeader(400)
			return
		}
		select {
		case replies <- msg.Header.Get("Reply-To"):
		default:
			t.Error("extra delivery")
		}
		w.WriteHeader(http.StatusAccepted)
	}))
	defer provider.Close()
	t.Setenv("STORE_MAIL_URL", provider.URL)
	t.Setenv("STORE_MAIL_ORIGIN", "https://store.example.org")
	t.Setenv("STORE_MAIL_FROM", "alerts@shop.example.net")
	check(t, runWorker(ctx, records, "work", provider.Client().Transport))
	messages, err := deliveries.All(ctx, records)
	check(t, err)
	if len(replies) != 1 || len(messages) != 0 {
		t.Fatal("expected queued message to reach only the provider")
	}

	reply := <-replies
	if !strings.HasSuffix(reply, "@shop.example.net") {
		t.Fatal("reply address does not use the configured domain")
	}
	_, err = mailbox.Receive(ctx, records, []byte("To: "+reply+"\r\n\r\nStop"))
	check(t, err)
	check(t, runWorker(ctx, records, "work", provider.Client().Transport))
	var remaining int
	check(t, db.QueryRow(ctx, "SELECT count(*) FROM subscribers").Scan(&remaining))
	if remaining != 0 {
		t.Fatal("reply did not cancel subscription")
	}
}
