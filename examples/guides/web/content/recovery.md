# Recover a failed stock review

A worker calls the warehouse and the warehouse is offline. Find the failed job, retry it and make sure an old browser tab cannot discard a later failure.

## Choose an attempt budget {#attempts}

Start with the [SQLite restock queue](/guides/restocks#sale). The example uses one attempt so you can observe a parked job immediately. In production, set an attempt limit and delay for temporary outages. Treat a permanently removed product separately. Repeating a request for a product that no longer exists will not bring it back.

The worker can lose its connection just after the warehouse accepts a request. If the warehouse supports idempotency keys, use a stable identifier for the operation. In this shop one job represents one request, so its ID works across attempts.

## Reproduce the outage {#failure}

Save this as `domain/retry_test.go`. The test drives each attempt explicitly. It needs the queue migrations installed with authentication and no running worker.

```go
package domain

import (
	"context"
	"errors"
	"testing"

	"example.com/shop/db"
	"github.com/mbriggs/grail/job/sqlite"
	"github.com/mbriggs/grail/testdb"
	_ "modernc.org/sqlite"
)

func TestReviewRetry(t *testing.T) {
	ctx := t.Context()
	db := testdb.SQLite(t, database.Migrations)
	if err := Restocks.Enqueue(ctx, db, Restock{ProductID: 7}); err != nil {
		t.Fatal(err)
	}
	offline := errors.New("warehouse offline")
	runner := sqlitejob.Runner[Restock]{Queue: Restocks, Attempts: 1}
	poll := runner.Poll(db, func(context.Context, int64, Restock) error {
		return offline
	})
	fail := func() sqlitejob.FailureID {
		t.Helper()
		if worked, err := poll(ctx); !worked || !errors.Is(err, offline) {
			t.Fatal(worked, err)
		}
		rows, err := Restocks.Failures(ctx, db, 0, 10)
		if err != nil || len(rows) != 1 || rows[0].Attempts != 1 {
			t.Fatal(rows, err)
		}
		return rows[0].FailureID
	}
	first := fail()
	if ok, err := Restocks.Retry(ctx, db, first); !ok || err != nil {
		t.Fatal(ok, err)
	}
	second := fail()
	if second.JobID != first.JobID || second.Generation == first.Generation {
		t.Fatal(first, second)
	}
	if ok, err := Restocks.Discard(ctx, db, first); ok || err != nil {
		t.Fatal("stale discard", ok, err)
	}
	if ok, err := Restocks.Retry(ctx, db, second); !ok || err != nil {
		t.Fatal(ok, err)
	}
	recovered := runner.Poll(db, func(_ context.Context, id int64, review Restock) error {
		if id != first.JobID || review.ProductID != 7 {
			t.Error("wrong request", id, review)
		}
		return nil
	})
	if worked, err := recovered(ctx); !worked || err != nil {
		t.Fatal(worked, err)
	}
	if worked, err := recovered(ctx); worked || err != nil {
		t.Fatal("unexpected work", worked, err)
	}
}
```

```bash
go test -count=1 -v ./domain -run '^TestReviewRetry$'
```

The two failures share a job ID. Each has a different generation. Passing the first failure to `Discard` after the second failure returns false. An operator looking at yesterday's list cannot accidentally delete today's failure.

## Recover a queue {#recovery}

1. Check the queue's [Stats](https://pkg.go.dev/github.com/mbriggs/grail/job/sqlite#Queue.Stats). Pause new claims if more calls would compound the outage. Work already claimed can continue.
2. Fix the cause. Page through `Failures` using the last job ID as the next cursor. Start again at zero to catch older jobs that failed while you were paging.
3. Confirm the earlier attempt's outcome with the warehouse. Retry only requests you can safely repeat. A retry resets the attempt budget. If the selection is stale, refresh the list.
4. Resume a paused queue and watch the failed and ready counts. Discard a failure only when you intend to remove that work permanently.

On PostgreSQL, use the queue's [Admin](https://pkg.go.dev/github.com/mbriggs/grail/job#Admin) operations with the failure IDs returned by that backend. Keep the operator interface separate from customer routes.
