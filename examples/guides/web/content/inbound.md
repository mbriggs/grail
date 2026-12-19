# Route a delivery notice

A supplier emails the receiving desk. Notify the stock team once, even when the mail relay submits the same message twice.

## Install receipts {#install}

Use the SQLite shop after [installing authentication](/guides/authentication#install). The job tables are already there. Add the mailbox to the same database.

```bash
bin/grail generate install mailbox
bin/grail db:prepare
```

Three things happen at different times. The relay stores the original bytes and queues routing. The router decides what work the shop needs. The notification worker handles the outgoing message. You can exercise all three in a test without a mail server.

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

Save this in `domain/receiving_test.go`. The worker records a local delivery with the job ID instead of contacting an SMTP server.

```go
package domain

import (
	"context"
	"fmt"
	"net/mail"
	"testing"
	"time"

	"example.com/shop/db"
	"github.com/mbriggs/grail/mailbox"
	"github.com/mbriggs/grail/mailer"
	"github.com/mbriggs/grail/mailer/deliveries"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/testdb"
	_ "modernc.org/sqlite"
)

func TestDockAlert(t *testing.T) {
	ctx := t.Context()
	db := testdb.SQLite(t, database.Migrations)
	raw := []byte("To: receiving@example.org\r\nReply-To: stranger@example.org\r\n\r\nMugs arrived.")
	for _, want := range []bool{true, false} {
		if fresh, err := mailbox.ReceiveSQLite(ctx, db, raw); err != nil || fresh != want {
			t.Fatalf("fresh %v, want %v, error %v", fresh, want, err)
		}
	}
	other := []byte("To: invoices@example.org\r\n\r\nInvoice attached.")
	if fresh, err := mailbox.ReceiveSQLite(ctx, db, other); err != nil || !fresh {
		t.Fatalf("invoice %v, error %v", fresh, err)
	}
	router := mailbox.Router{}
	for _, want := range []bool{true, true, false} {
		worked, err := router.ProcessOneSQLite(ctx, db, RouteNotice)
		if err != nil || worked != want {
			t.Fatalf("routed %v, want %v, error %v", worked, want, err)
		}
	}

	const team = "stock@example.org"
	poll := DockAlerts.PollTx(db, func(ctx context.Context, tx *sqlite.Tx, jobID, receiptID int64) error {
		alert := mailer.Message{
			To:      []mail.Address{{Address: team}},
			Subject: "Check the loading dock",
			Body:    fmt.Sprintf("Delivery notice %d arrived.", receiptID),
		}
		return deliveries.CaptureSQLite(ctx, tx, jobID, alert)
	})
	for _, want := range []bool{true, false} {
		if worked, err := poll(ctx); err != nil || worked != want {
			t.Fatalf("handled %v, want %v, error %v", worked, want, err)
		}
	}
	messages, err := deliveries.AllSQLite(ctx, db)
	if err != nil || len(messages) != 1 || len(messages[0].To) != 1 || messages[0].To[0].Address != team {
		t.Fatalf("expected one internal alert, error %v", err)
	}

	cutoff := time.Now().Add(time.Hour)
	if n, err := mailbox.PurgeBatchSQLite(ctx, db, cutoff, 10); err != nil || n != 2 {
		t.Fatalf("purged %d, error %v", n, err)
	}
	if fresh, err := mailbox.ReceiveSQLite(ctx, db, raw); err != nil || !fresh {
		t.Fatalf("fresh after purge %v, error %v", fresh, err)
	}
}
```

```bash
go test -count=1 -v ./domain -run '^TestDockAlert$'
```

The duplicate creates no new routing job. The router processes the invoice too, but that address produces no alert. The only outgoing message goes to the stock team. The final assertion explains a limit of this guarantee. Once the receipt is gone, identical bytes count as new mail.

## Set a retention window {#retention}

The test deliberately purges everything by using a future cutoff. In service, keep terminal receipts long enough to cover relay retries and operator investigations. Run bounded purge batches using a cutoff in the past. A changed message can arrive with the same Message-ID. If you need one business operation per shipment, enforce that separately with an authenticated shipment identifier and a database constraint.

Use [SQLiteRelay](https://pkg.go.dev/github.com/mbriggs/grail/mailbox#SQLiteRelay) to receive a raw message over HTTPS. Keep the relay separate from the browser form routes. Set a request size limit and supply the relay password through deployment configuration. An acknowledgment means the shop has accepted or recognized the message. Check routing failures and the notification queue separately.
