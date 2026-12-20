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

The job ID answers “Which warehouse request is this?” The generation answers “Which failure did I see?” Follow the job through two browser tabs.

| What the operator does | What the queue does |
| --- | --- |
| Open the failure list in both tabs | Both tabs see the same failed attempt. |
| Retry in the first tab | The job gets a fresh attempt budget. The warehouse is still offline, so the job fails again. |
| Discard from the second tab | The old generation no longer matches. `Discard` returns false and leaves the new failure alone. |
| Refresh and retry after the warehouse recovers | The handler receives the original job ID and product ID. |

Try passing `second` to `Discard` in the test. This time the selection is current, so the discard succeeds and the “stale discard” assertion fails. Restore `first` to finish the recovery.

## Recover a queue {#recovery}

1. Check the queue's [Stats](https://pkg.go.dev/github.com/mbriggs/grail/job/sqlite#Queue.Stats). Pause new claims if more calls would compound the outage. Work already claimed can continue.
2. Fix the cause. On SQLite, page through `Failures` using the last job ID as the next cursor. Start again at zero to catch older jobs that failed while you were paging.
3. Confirm the earlier attempt's outcome with the warehouse. Retry only requests you can safely repeat. A retry resets the attempt budget. If the selection is stale, refresh the list.
4. Resume a paused queue and watch the failed and ready counts. Discard a failure only when you intend to remove that work permanently.

On PostgreSQL, use the queue's [Admin](https://pkg.go.dev/github.com/mbriggs/grail/job#Admin) operations with the failure IDs returned by that backend. Keep the operator interface separate from customer routes.

## Recover a PostgreSQL delivery {#postgresql}

In the [PostgreSQL shop](/guides/migrations#postgresql), install the [queue](/guides/restocks#install) first. Both shops use the same installation commands. Use a dedicated test database server. This exercise captures mail in a table without contacting a relay. It fails the job immediately after writing the message. The next attempt should find no previous message.

Save as `domain/dispatch_test.go`.

```go
package domain

import (
	"context"
	"errors"
	"net/mail"
	"os"
	"testing"

	"example.com/pgshop/db"
	"github.com/jackc/pgx/v5"
	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/mailer"
	"github.com/mbriggs/grail/mailer/deliveries"
	"github.com/mbriggs/grail/testdb"
)

func TestRecoverDelivery(t *testing.T) {
	ctx := t.Context()
	db := testdb.Postgres(t, os.Getenv("GRAIL_APP_TEST_URL"), database.Migrations)
	const queue job.Queue[string] = "stock.alert"
	err := pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		return queue.Enqueue(ctx, tx, "Enamel mug")
	})
	if err != nil {
		t.Fatal(err)
	}
	stopped := errors.New("warehouse stopped")
	runner := job.Runner[string]{Queue: queue, Rules: []job.Rule[string]{
		{Name: "outage", Attempts: 1, Match: func(err error) bool {
			return errors.Is(err, stopped)
		}},
	}}
	capture := func(ctx context.Context, tx pgx.Tx, id int64, product string) error {
		return deliveries.Capture(ctx, tx, id, mailer.Message{
			To: []mail.Address{{Address: "warehouse@example.org"}},
			Subject: "Stock review", Body: product,
		})
	}
	worked, err := runner.WorkOneTx(ctx, db, func(ctx context.Context, tx pgx.Tx, id int64, product string) error {
		if err := capture(ctx, tx, id, product); err != nil {
			return err
		}
		return stopped
	})
	if !worked || !errors.Is(err, stopped) {
		t.Fatal(worked, err)
	}
	if messages, err := deliveries.All(ctx, db); err != nil || len(messages) != 0 {
		t.Fatal("capture survived rollback", err)
	}

	admin := queue.Admin()
	failures, err := admin.Failures(ctx, db, 0, 10)
	if err != nil || len(failures) != 1 {
		t.Fatal(failures, err)
	}
	for _, want := range []int64{1, 0} {
		if n, err := admin.Retry(ctx, db, failures[0].ID); err != nil || n != want {
			t.Fatal(n, err)
		}
	}
	if worked, err := runner.WorkOneTx(ctx, db, capture); !worked || err != nil {
		t.Fatal(worked, err)
	}
	messages, err := deliveries.All(ctx, db)
	if err != nil || len(messages) != 1 || messages[0].Body != "Enamel mug" {
		t.Fatal("expected one committed message", err)
	}
}
```

```bash
go test -count=1 -v ./domain -run '^TestRecoverDelivery$'
```

The first retry affects one failure. The repeated selection affects zero. On PostgreSQL, page through failures by **failure ID**. On SQLite the cursor uses the **job ID**. In both cases keep the failure identity returned by the database for the retry.

Use `WorkOneTx` for short operations in the same database. A rollback cannot recall a message already accepted by SMTP. For a network call, use [PerformOne](https://pkg.go.dev/github.com/mbriggs/grail/job#Queue.PerformOne) and reconcile delivery separately.
