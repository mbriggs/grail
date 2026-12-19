# Catch up on stock changes

A packing desk goes offline for lunch. When it reconnects, find out which products sold while it was away.

## Keep a short history {#history}

Continue with the SQLite shop from [Queue a restock](/guides/restocks). Install the cable tables once.

```bash
bin/grail generate install cable
bin/grail db:prepare
```

A worker takes a job from a queue. Here **every desk** needs to see the same changes. Publish to one topic and let each desk keep its own position in the topic. Reading leaves the message available for the other desks.

## Publish with the sale {#publish}

Save this in `domain/packing.go`. Call `SellAndNotify` for sales that should update the desks. The message carries a product ID. A desk can look up the latest count even if several more mugs have sold since the message was written.

```go
package domain

import (
	"context"
	"strconv"

	"github.com/mbriggs/grail/cable"
	"github.com/mbriggs/grail/record/sqlite"
)

const StockTopic = "packing.stock"

func SellAndNotify(ctx context.Context, db sqlite.DB, id int64) error {
	return sqlite.TransactionFunc(ctx, db, func(tx *sqlite.Tx) error {
		if err := SellOne(ctx, tx, id); err != nil {
			return err
		}
		log := cable.SQLite{DB: tx}
		_, err := log.Broadcast(ctx, StockTopic, []byte(strconv.FormatInt(id, 10)))
		return err
	})
}
```

`SellOne` runs inside a savepoint. The outer transaction commits the stock change, any restock job and the message together. Returning a broadcast error rolls back all three.

## Reconnect a desk {#reconnect}

Save this in `domain/packing_test.go`. Start a new desk by reading the head **before** loading its inventory. A sale during the load may trigger an extra refresh. Reading the head afterward could skip that sale entirely.

```go
package domain

import (
	"errors"
	"strconv"
	"testing"
	"time"

	"example.com/shop/db"
	"github.com/mbriggs/grail/cable"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/testdb"
	_ "modernc.org/sqlite"
)

func TestPackingDesk(t *testing.T) {
	ctx := t.Context()
	db := testdb.SQLite(t, database.Migrations)
	log := cable.SQLite{DB: db}
	mug, err := (ProductInput{Name: "Mug", InventoryCount: 5}).Save(ctx, db, 0)
	if err != nil {
		t.Fatal(err)
	}
	start, err := log.Head(ctx, StockTopic)
	if err != nil {
		t.Fatal(err)
	}
	cancelled := errors.New("cancel sale")
	err = sqlite.TransactionFunc(ctx, db, func(tx *sqlite.Tx) error {
		if err := SellAndNotify(ctx, tx, mug.ID); err != nil {
			return err
		}
		return cancelled
	})
	if !errors.Is(err, cancelled) {
		t.Fatal(err)
	}
	for range 2 {
		if err := SellAndNotify(ctx, db, mug.ID); err != nil {
			t.Fatal(err)
		}
	}
	cursor := start
	for range 2 {
		page, err := log.Read(ctx, StockTopic, cursor, 1)
		if err != nil || len(page) != 1 || string(page[0].Payload) != strconv.FormatInt(mug.ID, 10) {
			t.Fatalf("stock page %v, %v", page, err)
		}
		row, err := Products.Find(ctx, db, mug.ID)
		if err != nil || row.InventoryCount != 3 {
			t.Fatalf("stock %v, %v", row, err)
		}
		cursor = page[0].Position
	}
	if head, err := log.Head(ctx, StockTopic); err != nil || head != cursor {
		t.Fatalf("unexpected head %d, %v", head, err)
	}
	if n, err := log.Trim(ctx, time.Now().Add(time.Hour), 10); err != nil || n != 2 {
		t.Fatalf("trimmed %d, %v", n, err)
	}
	if _, err := log.Read(ctx, StockTopic, start, 10); !errors.Is(err, cable.ErrGap) {
		t.Fatalf("expected a gap, got %v", err)
	}
}
```

```bash
go test -count=1 -v ./domain -run '^TestPackingDesk$'
```

Both messages lead to a count of three. The cancelled sale left no message. Advance the cursor only after the refresh succeeds. If a desk crashes before saving the cursor, repeating a refresh is safe.

## Recover from a gap {#gap}

The test moves the cutoff into the future to discard both messages immediately. In production, run `TrimOlderThan` periodically with a retention period longer than a typical outage. It trims across topics in bounded batches. A position stays meaningful after trimming.

When a desk gets `cable.ErrGap`, read a fresh head and reload the whole inventory before resuming from that head. Jumping to the head alone would leave stale counts on screen.

Keep database access on the server. For a continuous reader, use [Stream.Resume](https://pkg.go.dev/github.com/mbriggs/grail/cable#Stream.Resume) and close the subscription when the desk disconnects. Check who may see the inventory before streaming any changes to a browser.
