# Route a delivery notice

A supplier emails the receiving desk. The mail relay sends the notice twice after losing the first acknowledgment. The stock team should get one alert.

## Install receipts {#install}

Start with the SQLite shop and [install the queue](/guides/restocks#install). Add the mailbox to the same database.

```bash
bin/grail generate install mailbox
bin/grail db:prepare
```

Follow one notice through three steps. The relay stores the original message and queues it for routing. A router chooses who to alert. A worker sends the alert. You can exercise all three locally without a mail server.

## Give the relay its own endpoint {#endpoint}

In `web/routes.go`, import `"os"` and `"github.com/mbriggs/grail/mailbox"`. In `ServerHandler`, replace the line that calls `web.TrustProxies(routes, trusted)` with the following code.

```go
app := http.NewServeMux()
app.Handle("/inbound", mailbox.SQLiteRelay{
	DB:       db,
	Password: os.Getenv("RELAY_PASSWORD"),
	MaxBytes: 1 << 20,
})
app.Handle("/", routes)
handler, err := web.TrustProxies(app, trusted)
```

The browser routes keep their form protection. The relay accepts an HTTPS POST with HTTP Basic authentication and a raw `message/rfc822` body of at most one MiB. Configure the sending relay with username `actionmailbox` and the same password you supply to the server. The test below sets a password for its own process.

A 204 response tells the relay it can stop retrying. The shop has either committed the receipt and its routing job together or recognized a previous delivery. The stock team might still be waiting for the alert.

## Choose who to notify {#route}

Save this in `domain/receiving.go`. A delivery notice is a reason to check the loading dock. Only the people receiving the goods can confirm quantities and update stock.

```go
package domain

import (
	"context"
	"errors"
	"net/mail"

	"github.com/mbriggs/grail/job/sqlite"
	"github.com/mbriggs/grail/mailbox"
	"github.com/mbriggs/grail/record/sqlite"
)

const DockAlerts sqlitejob.Queue[int64] = "stock.dock"

func RouteNotice(ctx context.Context, tx *sqlite.Tx, msg *mail.Message) error {
	to, err := mailbox.Recipients(msg.Header)
	if err != nil {
		return err
	}
	if !to.Contains("receiving@example.org") {
		return mailbox.ErrBounce
	}
	receipt, ok := mailbox.Current(ctx)
	if !ok {
		return errors.New("routing without a receipt")
	}
	return DockAlerts.Enqueue(ctx, tx, receipt.ID)
}
```

The recipient list can include blind recipients and forwarding headers. Use it only to select a route. The shop controls the destination for alerts. Nothing in a supplier's message gives the sender access to an order.

Returning `mailbox.ErrBounce` rejects the notice silently. Returning a database error rolls back the handler's work and lets the router apply its retry policy. Use the supplied transaction so a successful alert enqueue and the delivered status commit together.

## Replay the relay request {#duplicate}

Save this in `web/receiving_test.go`. The test starts your shop on a local HTTPS server. The server and worker share the [temporary SQLite file](/guides/testing#isolation) that `requestDB` creates. The test submits the notice twice and then an invoice with the same Message-ID. Predict how many messages the router will see and how many alerts the worker will send.

```go
package web_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/mail"
	"strings"
	"testing"
	"time"

	"example.com/shop/domain"
	"example.com/shop/web"
	"github.com/mbriggs/grail/mailbox"
	"github.com/mbriggs/grail/mailer"
	"github.com/mbriggs/grail/mailer/deliveries"
	"github.com/mbriggs/grail/record/sqlite"
)

func TestDockAlert(t *testing.T) {
	ctx := t.Context()
	db := requestDB(t)
	t.Setenv("RELAY_PASSWORD", "local-test")
	handler, err := web.ServerHandler(db, "")
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewTLSServer(handler)
	defer server.Close()
	post := func(raw string) {
		t.Helper()
		r, err := http.NewRequestWithContext(ctx, "POST", server.URL+"/inbound", strings.NewReader(raw))
		if err != nil {
			t.Fatal(err)
		}
		r.SetBasicAuth("actionmailbox", "local-test")
		r.Header.Set("Content-Type", "message/rfc822")
		res, err := server.Client().Do(r)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != http.StatusNoContent {
			t.Fatal(res.Status)
		}
	}
	const id = "Message-ID: <42@supplier.example>\r\n"
	const notice = id + "To: receiving@example.org\r\nReply-To: stranger@example.org\r\n\r\nMugs arrived."
	post(notice)
	post(notice)
	post(id + "To: invoices@example.org\r\n\r\nInvoice attached.")

	router := mailbox.Router{}
	for _, want := range []bool{true, true, false} {
		worked, err := router.ProcessOneSQLite(ctx, db, domain.RouteNotice)
		if err != nil || worked != want {
			t.Fatalf("routed %v, want %v, error %v", worked, want, err)
		}
	}

	const team = "stock@example.org"
	category := mailer.Header{Name: "X-Shop-Notice", Value: "delivery"}
	capture := func(ctx context.Context, tx *sqlite.Tx, jobID, receiptID int64) error {
		alert := mailer.Message{
			To:      []mail.Address{{Address: team}},
			Subject: "Check the loading dock",
			Body:    fmt.Sprintf("Delivery notice %d arrived.", receiptID),
			Headers: []mailer.Header{category},
		}
		return deliveries.CaptureSQLite(ctx, tx, jobID, alert)
	}
	poll, err := domain.DockAlerts.HandleTx(capture).Poll(db)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []bool{true, false} {
		if worked, err := poll(ctx); err != nil || worked != want {
			t.Fatalf("handled %v, want %v, error %v", worked, want, err)
		}
	}
	messages, err := deliveries.AllSQLite(ctx, db)
	if err != nil || len(messages) != 1 || len(messages[0].To) != 1 || messages[0].To[0].Address != team {
		t.Fatalf("expected one internal alert, error %v", err)
	}
	if got := messages[0].Headers; len(got) != 1 || got[0] != category {
		t.Fatalf("missing delivery category in %v", got)
	}

	cutoff := time.Now().Add(time.Hour)
	if n, err := mailbox.PurgeBatchSQLite(ctx, db, cutoff, 10); err != nil || n != 2 {
		t.Fatalf("purged %d, error %v", n, err)
	}
	if fresh, err := mailbox.ReceiveSQLite(ctx, db, []byte(notice)); err != nil || !fresh {
		t.Fatalf("fresh after purge %v, error %v", fresh, err)
	}
}
```

```bash
go test -count=1 -v ./web -run '^TestDockAlert$'
```

Three requests get a 204. Two reach the router. Only one generates an alert.

| Request | What happened |
| --- | --- |
| Notice | The worker captured one message to the stock team. It ignored the supplier's Reply-To address. |
| Identical retry | The retained receipt matched every byte, so the shop queued no new work. |
| Invoice | The bytes changed. The router saw a second receipt and rejected the invoice address. |

The team can file mail by `X-Shop-Notice: delivery` even if the subject
changes. The worker chooses this [additional header](https://pkg.go.dev/github.com/mbriggs/grail/mailer#Header)
itself. Try removing the `Headers` line from the message. The recipient
check still passes, but the captured email has lost its category.
Restore the line and run the test again.

Try a fourth case. Add `Cc: receiving@example.org` to the invoice. The current rule alerts the team because [Recipients](https://pkg.go.dev/github.com/mbriggs/grail/mailbox#Recipients) includes Cc. If invoices must always go to the billing desk, reject the invoice address first. Then add `north-dock@example.org` as a second address for receiving. Test both changes together.

If the first POST returns 404, check that the relay has a password and that Grail sees HTTPS. Behind a proxy, [configure the trusted proxy addresses](/guides/deployment#proxy). A 401 points to the credentials. A 415 means the relay sent the wrong content type.

## Set a retention window {#retention}

The test uses a future cutoff to remove both processed receipts. The last call hands the original bytes straight to `ReceiveSQLite`. With the receipt gone, the shop accepts them as new mail.

In service, use a cutoff in the past and purge in small batches. Keep receipts long enough to cover relay retries and operator investigations. If you need one stock adjustment per shipment, enforce that separately with a verified shipment identifier and a database constraint.

The test drives the router and the notification worker one job at a time.
The web server accepts mail. Run both polls in a
[worker](/guides/restocks#worker) to process it continuously.
`HandleTx` commits the captured message and the acknowledgement together.
For SMTP, use `Handle` and plan for [repeated delivery](/guides/restocks#retry).
