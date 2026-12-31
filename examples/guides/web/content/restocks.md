# Queue a restock after a sale

Sell one mug. When inventory falls from five units to four, queue a stock review. If the sale rolls back, the review should disappear too.

## Set up background jobs {#install}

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

Save this in `domain/sale.go`. The transaction supplies one `record.Tx`. Pass the same handle to `Products.Find`, `Products.Save` and `Restocks.Enqueue`.

```go
package domain

import (
	"context"
	"errors"

	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/record"
)

type Restock struct {
	ProductID int64
}

const Restocks job.Queue[Restock] = "stock.review"

func SellOne(ctx context.Context, db record.DB, id int64) error {
	return db.Transaction(ctx, func(tx record.Tx) error {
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

The shop opens SQLite with immediate write transactions. The writer takes its turn before reading the count. Every operation inside the callback uses `tx`, including the enqueue. An enqueue error aborts the sale. On SQLite, using the outer `db` by mistake waits on the lock this transaction holds, so the request appears to hang. Run `bin/grail lint` to find it. When the caller supplies an existing Grail transaction, the inner operation uses a savepoint and the outer caller decides whether to commit.

The exported field becomes part of a JSON message. Keep the queue name and field readable across deployments while old jobs remain. Pass the ID so the worker can check the current stock before ordering anything.

## Prove the rollback {#rollback}

Save this in `domain/sale_test.go`. Give `Handle` the function that
receives each review. Calling `Poll(db)` checks the worker configuration
and returns a function the test can run one job at a time. The test
needs no background process or timer. [Work and Idle](https://pkg.go.dev/github.com/mbriggs/grail/job/jobtest)
each poll once. `Work` fails the test unless a job succeeded, and `Idle` fails
it if a job was ready.

Call `testapp.Records(t)` once and pass the same database to the worker and the product queries. A second call would create a separate database where the worker could never see the sale.

```go
package domain

import (
	"context"
	"errors"
	"testing"

	"example.com/shop/internal/testapp"
	"github.com/mbriggs/grail/job/jobtest"
	"github.com/mbriggs/grail/record"
)

func TestRestock(t *testing.T) {
	ctx := t.Context()
	db := testapp.Records(t)
	mug, err := Products.Create(ctx, db, Products.Name.Set("Mug"), Products.InventoryCount.Set(5))
	if err != nil {
		t.Fatal(err)
	}
	var delivered []Restock
	poll, err := Restocks.Handle(func(_ context.Context, _ int64, r Restock) error {
		delivered = append(delivered, r)
		return nil
	}).Poll(db)
	if err != nil {
		t.Fatal(err)
	}
	cancelled := errors.New("sale cancelled")
	err = db.Transaction(ctx, func(tx record.Tx) error {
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
	jobtest.Idle(t, poll)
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
	jobtest.Work(t, poll)
	jobtest.Idle(t, poll)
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

A single enqueue can lead to multiple attempts. A worker can stop after a supplier accepts a request but before it acknowledges the job. Wrap the request in [job.Once](https://pkg.go.dev/github.com/mbriggs/grail/job#Once), so that a second attempt doesn't order again. If nobody can tell whether the supplier accepted it, the job fails and waits for you.

## Run a worker {#worker}

If the shop has no worker yet, run `bin/grail generate worker` and
`bin/grail db:prepare`. The [authentication generator](/guides/password-reset#configuration)
also creates a worker, or adds password mail to the generated one.
Leave `cmd/worker/main.go` as generated until you have added sign-in.

The worker needs a function to call for each review. Save this one in
`domain/restock_review.go`. It only writes a log line, so you can run it before you
have a warehouse to call.

```go
package domain

import (
	"context"
	"log/slog"
)

// RequestReview can run again with the same job ID after a failure.
func RequestReview(ctx context.Context, id int64, item Restock) error {
	slog.InfoContext(ctx, "review stock", "job", id, "product", item.ProductID)
	return nil
}
```

In `cmd/worker/queues.go`, import `example.com/shop/domain` if it isn’t there
yet and add this line above `// grail:jobs`.

```go
runtime.Handlers = append(runtime.Handlers, domain.Restocks.Handle(domain.RequestReview))
```

```bash
go run ./cmd/worker check
```

Start both processes with `bin/grail server --worker ./cmd/worker`. No page
in the shop calls `SellOne` yet. Once yours does, the sale that takes a product to
four units writes `review stock` in the worker’s log.

For your next job, `bin/grail generate job` writes the queue,
its handler and two tests, and registers it there. To send email from
a job, pass `mail.Send` to its handler. Set `MAIL_OUTBOX` to a private directory
while you develop, or `SMTP_ADDRESS` and `MAIL_ONLY_TO` to use a relay. After authentication,
the entry point adds password mail to your jobs when `RESET_KEY` is set.
The worker rotates between queues. Keep network calls outside database
transactions. For a local alert, [the inventory example](https://github.com/mbriggs/grail/blob/main/cmd/grail/testdata/inventory.go)
writes the alert and acknowledges the job in one transaction.

| Task | Queue call |
| --- | --- |
| Request a review as part of a sale | `Restocks.Enqueue(ctx, tx, item)` with the sale transaction |
| Request a review on its own | `Restocks.Submit(ctx, db, item)` |
| Schedule a [separate review for later](/guides/batches#timeline) | `Restocks.SubmitWith(ctx, db, item, job.Options{At: when})` |
| Call the warehouse over the network | `Restocks.Handle(send).Poll(db)` |
| Write a local row and acknowledge the job together | `Restocks.HandleTx(recordReview).Poll(db)` |

The same [queue](https://pkg.go.dev/github.com/mbriggs/grail/job#Queue)
works on PostgreSQL. There, lock the product row before reading the count
or use a conditional update. Two PostgreSQL writers can otherwise read
the same count and both save four.
