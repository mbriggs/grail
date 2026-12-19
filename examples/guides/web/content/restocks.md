# Queue a restock after a sale

Sell one mug. When inventory falls from five units to four, queue a stock review. If the sale rolls back, the review should disappear too.

## Choose the boundary {#boundary}

Use the SQLite shop after [installing authentication](/guides/authentication#install). That step installed the job tables. The product and the queue live in the same database, so one transaction can write both.

The packing page warns about any count below five. Here we want a single alert when a sale crosses that threshold. Selling the next mug should leave the existing alert alone. This example adds a domain operation for sales. Direct count edits in the product form still have their own policy.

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
	for range 2 {
		if err := SellOne(ctx, db, mug.ID); err != nil {
			t.Fatal(err)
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

After cancellation the mug still has five units and the queue is empty. Two committed sales then produce one review. A later delivery bringing the count back to five would allow another alert on the next sale.

## Plan for retries {#retry}

Try [recovering a failed review](/guides/recovery) with a simulated outage before connecting the worker to a real warehouse.

A single enqueue can lead to multiple attempts. A worker can stop after a supplier accepts a request but before it acknowledges the job. Use the job ID supplied to the handler as a stable reference for that supplier request. Check that the supplier can recognize a repeat before automating purchases.

The generated password worker consumes its own queue. To run this poll continuously, include it in the `Queues` of a [job.Worker](https://pkg.go.dev/github.com/mbriggs/grail/job#Worker) with a real review handler. Decide what to do when a product has been removed or restocked since the sale.

On PostgreSQL, protect the read with a row lock before decrementing, or use a conditional update. Use the PostgreSQL [job.Producer](https://pkg.go.dev/github.com/mbriggs/grail/job#Producer) with the same transaction. The SQLite writer rule above is specific to the shop’s connection settings.
