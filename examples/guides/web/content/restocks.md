# Queue a restock after a sale

Sell one mug. When inventory falls from five units to four, queue a stock review. If the sale rolls back, the review should disappear too.

## Install the queue {#install}

Start with the [SQLite shop](/guides/shop). If you already [installed authentication](/guides/authentication#install), the job tables are ready. Otherwise stop the shop server and run these commands from the shop directory.

```bash
bin/grail generate install job
bin/grail db:prepare
```

Installing the queue leaves the shop's sign-in rules alone. You can add authentication later. The installer recognizes the job migrations it already copied.

## Choose the boundary {#boundary}

The product and the queue live in the same database, so one transaction can write both.

The packing page warns about any count below five. The warehouse wants one review when a sale crosses that threshold. Direct count edits in the product form still have their own policy.

| Sale | Stock after commit or rollback | Reviews waiting |
| --- | ---: | ---: |
| Cancel the first sale | 5 | 0 |
| Sell one mug | 4 | 1 |
| Sell another mug | 3 | 1 |

Why enqueue inside the transaction? Imagine the server stops just after committing a sale. If you planned to enqueue the review in an [after-commit callback](/guides/transactions#boundary), the shop could restart with four mugs and no review. Writing the job alongside the sale closes that gap.

## Write both changes {#sale}

Save this in `domain/sale.go`.

```go
package domain

import (
	"context"
	"errors"

	"github.com/mbriggs/grail/job/sqlite"
	"github.com/mbriggs/grail/record/sqlite"
)

type Restock struct {
	ProductID int64
}

const Restocks sqlitejob.Queue[Restock] = "stock.review"

func SellOne(ctx context.Context, db sqlite.DB, id int64) error {
	return sqlite.TransactionFunc(ctx, db, func(tx *sqlite.Tx) error {
		p, err := Products.Find(ctx, tx, id)
		if err != nil {
			return err
		}
		if p.InventoryCount <= 0 {
			return errors.New("out of stock")
		}
		p.InventoryCount--
		if _, err := Products.Save(ctx, tx, p); err != nil {
			return err
		}
		if p.InventoryCount == 4 {
			return Restocks.Enqueue(ctx, tx, Restock{ProductID: id})
		}
		return nil
	})
}
```

The shop opens SQLite with immediate write transactions. The writer takes its turn before reading the count. Every operation inside the callback uses `tx`, including the enqueue. An enqueue error aborts the sale. When the caller supplies an existing Grail transaction, the inner operation uses a savepoint and the outer caller decides whether to commit.

The exported field becomes part of a JSON message. Keep the queue name and field readable across deployments while old jobs remain. Pass the ID so the worker can check the current stock before ordering anything.

## Prove the rollback {#rollback}

Save this in `domain/sale_test.go`. A single poll lets the test observe delivery without starting a background process or guessing how long to wait.

```go
package domain

import (
	"context"
	"errors"
	"testing"

	"example.com/shop/db"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/testdb"
	_ "modernc.org/sqlite"
)

func TestRestock(t *testing.T) {
	ctx := t.Context()
	db := testdb.SQLite(t, database.Migrations)
	mug, err := (ProductInput{Name: "Mug", InventoryCount: 5}).Save(ctx, db, 0)
	if err != nil {
		t.Fatal(err)
	}
	var delivered []Restock
	poll := Restocks.Poll(db, func(_ context.Context, _ int64, r Restock) error {
		delivered = append(delivered, r)
		return nil
	})
	if poll == nil {
		t.Fatal("invalid queue configuration")
	}
	cancelled := errors.New("sale cancelled")
	err = sqlite.TransactionFunc(ctx, db, func(tx *sqlite.Tx) error {
		if err := SellOne(ctx, tx, mug.ID); err != nil {
			return err
		}
		return cancelled
	})
	if !errors.Is(err, cancelled) {
		t.Fatal(err)
	}
	row, err := Products.Find(ctx, db, mug.ID)
	if err != nil || row.InventoryCount != 5 {
		t.Fatalf("after cancellation: %v, %v", row, err)
	}
	if worked, err := poll(ctx); worked || err != nil {
		t.Fatalf("unexpected work after cancellation: %v, %v", worked, err)
	}
	for _, want := range []int64{4, 3} {
		if err := SellOne(ctx, db, mug.ID); err != nil {
			t.Fatal(err)
		}
		row, err := Products.Find(ctx, db, mug.ID)
		if err != nil || row.InventoryCount != want {
			t.Fatalf("want %d mugs, got %v, %v", want, row, err)
		}
		stats, err := Restocks.Stats(ctx, db)
		if err != nil || stats.Ready != 1 {
			t.Fatalf("at %d mugs, want one review, got %d, %v", want, stats.Ready, err)
		}
	}
	if worked, err := poll(ctx); !worked || err != nil {
		t.Fatalf("expected one review: %v, %v", worked, err)
	}
	if worked, err := poll(ctx); worked || err != nil {
		t.Fatalf("unexpected second review: %v, %v", worked, err)
	}
	if len(delivered) != 1 || delivered[0].ProductID != mug.ID {
		t.Fatalf("deliveries %v", delivered)
	}
}
```

```bash
go test -count=1 -v ./domain -run '^TestRestock$'
```

Try changing `p.InventoryCount == 4` to `p.InventoryCount < 5`. The first sale still passes. The second leaves two reviews waiting for the same product. Restore the equality check and run the test again.

[Campfire’s import queue](https://github.com/mbriggs/grail/blob/main/examples/campfire/chat/imports.go) uses the same pattern. The transaction records a pending import and queues its ID. A worker can pick up that ID as soon as the transaction commits.

## Plan for retries {#retry}

Try [recovering a failed review](/guides/recovery) with a simulated outage before connecting the worker to a real warehouse.

A single enqueue can lead to multiple attempts. A worker can stop after a supplier accepts a request but before it acknowledges the job. Use the job ID supplied to the handler as a stable reference for that supplier request. Check that the supplier can recognize a repeat before automating purchases.

The generated password worker consumes its own queue. To run this poll continuously, include it in the `Queues` of a [job.Worker](https://pkg.go.dev/github.com/mbriggs/grail/job#Worker) with a real review handler. Decide what to do when a product has been removed or restocked since the sale.

On PostgreSQL, protect the read with a row lock before decrementing, or use a conditional update. Use the PostgreSQL [job.Producer](https://pkg.go.dev/github.com/mbriggs/grail/job#Producer) with the same transaction. The SQLite writer rule above is specific to the shop’s connection settings.
