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

Each message has a **position** on its topic. The **head** is the latest position the shop has published. A desk keeps a **cursor**, the last position it has applied. Two desks can fall behind by different amounts.

Save this in `domain/packing_test.go`. Both desks start with five mugs. While they’re away the shop sells two. One desk catches up in time. The other returns after the shop has cleared the history.

```go
package domain

import (
	"errors"
	"strconv"
	"testing"
	"time"

	"example.com/shop/internal/testapp"
	"github.com/mbriggs/grail/cable"
	"github.com/mbriggs/grail/record/sqlite"
)

func TestPackingDesk(t *testing.T) {
	ctx := t.Context()
	db := testapp.Database(t)
	records := sqlite.Wrap(db)
	log := cable.SQLite{DB: records}
	mug, err := Products.Create(ctx, records, Products.Name.Set("Mug"), Products.InventoryCount.Set(5))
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
	refresh := func(after, want int64) int64 {
		t.Helper()
		page, err := log.Read(ctx, StockTopic, after, 1)
		if err != nil || len(page) != 1 || string(page[0].Payload) != strconv.FormatInt(mug.ID, 10) {
			t.Fatalf("stock page %v, %v", page, err)
		}
		row, err := Products.Find(ctx, records, mug.ID)
		if err != nil || row.InventoryCount != want {
			t.Fatalf("stock %v, %v", row, err)
		}
		return page[0].Position
	}
	cursor := refresh(start, 3)
	cursor = refresh(cursor, 3)
	if head, err := log.Head(ctx, StockTopic); err != nil || head != cursor {
		t.Fatalf("unexpected head %d, %v", head, err)
	}
	if n, err := log.Trim(ctx, time.Now().Add(time.Hour), 10); err != nil || n != 2 {
		t.Fatalf("trimmed %d, %v", n, err)
	}
	if _, err := log.Read(ctx, StockTopic, start, 10); !errors.Is(err, cable.ErrGap) {
		t.Fatalf("expected a gap, got %v", err)
	}

	// The second desk needs a fresh inventory.
	resume, err := log.Head(ctx, StockTopic)
	if err != nil {
		t.Fatal(err)
	}
	items, err := Products.All(ctx, records)
	if err != nil || len(items) != 1 || items[0].InventoryCount != 3 {
		t.Fatalf("inventory %v, %v", items, err)
	}
	// A third mug sells while the desk is drawing the list.
	if err := SellAndNotify(ctx, db, mug.ID); err != nil {
		t.Fatal(err)
	}
	refresh(resume, 2)
}
```

```bash
go test -count=1 -v ./domain -run '^TestPackingDesk$'
```

The first desk reads two messages. Both lead to a count of three because each refresh reads the latest stock. The cancelled sale left no message. Save the cursor only after the refresh succeeds. If a desk crashes before saving it, repeating a refresh is safe.

## Recover from a gap {#gap}

The test moves the cutoff into the future to discard both messages immediately. The head stays at position 2. The second desk still has position 0. When it asks for the next message, `Read` returns `cable.ErrGap`.

Read the head **before** loading the inventory. Follow the third sale through the test to see why.

| What the desk does | What it sees |
| --- | --- |
| Read the head | Position 2 |
| Load the inventory | Three mugs |
| Draw the list while another mug sells | Still three mugs |
| Read from position 2 | A new sale at position 3 |
| Refresh the mug | Two mugs |

Move the call to `Head` below the third sale and rerun the test. The desk starts at position 3, so the last read returns an empty page and the count stays at three. Put the call back. The same ordering applies when a new desk loads its first inventory.

In production, run `TrimOlderThan` periodically with a retention period longer than a typical outage. It trims across topics in bounded batches.

Keep database access on the server. For a continuous reader, use [Stream.Resume](https://pkg.go.dev/github.com/mbriggs/grail/cable#Stream.Resume) and close the subscription when the desk disconnects. Check who may see the inventory before streaming any changes to a browser.

## Wake a desk in the same process {#local}

By default, the server checks SQLite for new sales at regular intervals. If the same server also takes orders, it can wake the listener as soon as a sale commits.

Use one [Hub](https://pkg.go.dev/github.com/mbriggs/grail/cable#Hub) per database in that process. Pass the hub to the listener in `cable.Stream{Source: log, Hub: hub}`. On the writing side, `cable.WithSQLiteHub` lets you reuse `SellAndNotify` unchanged.

Try this in `TestPackingDesk`. Replace `ctx := t.Context()` with these lines. The test subscribes directly to the signal so you can tell when it arrives.

```go
hub := new(cable.Hub)
ctx := cable.WithSQLiteHub(t.Context(), hub)
wake, stop := hub.Subscribe(StockTopic)
defer stop()
```

Just before `for range 2`, check that the cancelled sale left the desk asleep.

```go
select {
case <-wake:
	t.Fatal("a cancelled sale woke the desk")
default:
}
```

Immediately after the loop, check for a signal and rerun the test.

```go
select {
case <-wake:
default:
	t.Fatal("no signal after commit")
}
```

Two sales can share one signal. The desk still reads both messages from the database. A separate worker can write a sale without sending any local signal, so the listener keeps polling.
