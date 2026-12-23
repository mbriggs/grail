# Recover a failed stock review

A worker calls the warehouse and the warehouse is offline. Find the failed job, retry it and make sure an old browser tab cannot discard a later failure.

## Choose an attempt budget {#attempts}

Start with the [SQLite restock queue](/guides/restocks#sale). The example uses one attempt so you can observe a parked job immediately. In production, set an attempt limit and delay for temporary outages. Treat a permanently removed product separately. Repeating a request for a product that no longer exists will not bring it back.

The worker can lose its connection just after the warehouse accepts a request. If the warehouse supports idempotency keys, use a stable identifier for the operation. In this shop one job represents one request, so its ID works across attempts.

## Reproduce the outage {#failure}

Save this as `domain/retry_test.go`. The test needs the
[queue migrations](/guides/restocks#install) and drives each attempt
itself. Use `Submit` here because the test requests a review on its own.

```go
package domain

import (
	"context"
	"errors"
	"testing"

	"example.com/shop/internal/testapp"
	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/job/jobtest"
)

func TestReviewRetry(t *testing.T) {
	ctx := t.Context()
	db := testapp.Records(t)
	if err := Restocks.Submit(ctx, db, Restock{ProductID: 7}); err != nil {
		t.Fatal(err)
	}
	offline := errors.New("warehouse offline")
	runner := job.Runner[Restock]{Queue: Restocks, Attempts: 1}
	online := false
	var delivered int64
	poll, err := runner.Handle(func(_ context.Context, id int64, review Restock) error {
		if !online {
			return offline
		}
		if review.ProductID != 7 {
			t.Error("wrong product", review)
		}
		delivered = id
		return nil
	}).Poll(db)
	if err != nil {
		t.Fatal(err)
	}
	fail := func() job.Failure {
		t.Helper()
		if worked, err := poll(ctx); !worked || !errors.Is(err, offline) {
			t.Fatal(worked, err)
		}
		rows, err := Restocks.Failures(ctx, db, 0, 10)
		if err != nil || len(rows) != 1 || rows[0].Attempts != 1 {
			t.Fatal(rows, err)
		}
		return rows[0]
	}
	first := fail()
	if n, err := Restocks.Retry(ctx, db, first.ID); n != 1 || err != nil {
		t.Fatal(n, err)
	}
	second := fail()
	if second.JobID != first.JobID || second.ID == first.ID {
		t.Fatal(first, second)
	}
	if n, err := Restocks.Discard(ctx, db, first.ID); n != 0 || err != nil {
		t.Fatal("stale discard", n, err)
	}
	online = true
	if n, err := Restocks.Retry(ctx, db, second.ID); n != 1 || err != nil {
		t.Fatal(n, err)
	}
	jobtest.Work(t, poll)
	if delivered != first.JobID {
		t.Fatal("expected original request", first.JobID, delivered)
	}
	jobtest.Idle(t, poll)
}
```

```bash
go test -count=1 -v ./domain -run '^TestReviewRetry$'
```

The job ID answers “Which warehouse request is this?” The failure ID answers “Which failure did I see?” Follow the job through two browser tabs.

| What the operator does | What the queue does |
| --- | --- |
| Open the failure list in both tabs | Both tabs see the same failed attempt. |
| Retry in the first tab | The job gets a fresh attempt budget. The warehouse is still offline, so the job fails again. |
| Discard from the second tab | The old failure ID no longer matches. `Discard` returns zero and leaves the new failure alone. |
| Refresh and retry after the warehouse recovers | The handler receives the original job ID and product ID. |

Try passing `second.ID` to `Discard` in the test. This time the selection is current, so the discard succeeds and the “stale discard” assertion fails. Restore `first.ID` to finish the recovery.

This runner parks the job after one attempt. With a larger budget, a failed job waits before its next attempt. Call [jobtest.MakeDue(t, db, Restocks)](https://pkg.go.dev/github.com/mbriggs/grail/job/jobtest#MakeDue) to test that attempt without waiting.

## Recover a queue {#recovery}

1. Check the queue's [Stats](https://pkg.go.dev/github.com/mbriggs/grail/job#Queue.Stats). Pause new claims if more calls would compound the outage. Work already claimed can continue.
2. Fix the cause. Page through `Failures`, passing the last failure’s `Cursor()` each time. Start again at zero to catch jobs that failed while you were paging.
3. Confirm the earlier attempt's outcome with the warehouse. Retry only requests you can safely repeat. A retry resets the attempt budget. If the selection is stale, refresh the list.
4. Resume a paused queue and watch the failed and ready counts. Discard a failure only when you intend to remove that work permanently.

[Retry](https://pkg.go.dev/github.com/mbriggs/grail/job#Queue.Retry) and `Discard` also accept several failure IDs and return how many jobs changed. Copy each ID whole, since PostgreSQL and SQLite fill in different parts. Keep the operator interface separate from customer routes.

## Recover a PostgreSQL delivery {#postgresql}

In the [PostgreSQL shop](/guides/migrations#postgresql), install the [queue](/guides/restocks#install) first. Both shops use the same installation commands. Use a dedicated test database server. This exercise captures mail in a table without contacting a relay. It fails the job immediately after writing the message. The next attempt should find no previous message.

Save as `domain/dispatch_test.go`.

```go
package domain

import (
	"context"
	"errors"
	"net/mail"
	"testing"

	"example.com/shop/internal/testapp"
	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/mailer"
	"github.com/mbriggs/grail/mailer/deliveries"
	"github.com/mbriggs/grail/record"
)

func TestRecoverDelivery(t *testing.T) {
	ctx := t.Context()
	db := testapp.Records(t)
	const queue job.Queue[string] = "stock.alert"
	if err := queue.Submit(ctx, db, "Enamel mug"); err != nil {
		t.Fatal(err)
	}
	stopped := errors.New("warehouse stopped")
	runner := job.Runner[string]{Queue: queue, Rules: []job.Rule[string]{
		{Name: "outage", Attempts: 1, Match: func(err error) bool {
			return errors.Is(err, stopped)
		}},
	}}
	online := false
	capture := func(ctx context.Context, tx record.Tx, id int64, product string) error {
		err := deliveries.Capture(ctx, tx, id, mailer.Message{
			To:      []mail.Address{{Address: "warehouse@example.org"}},
			Subject: "Stock review", Body: product,
		})
		if err == nil && !online {
			return stopped
		}
		return err
	}
	poll, err := runner.HandleTx(capture).Poll(db)
	if err != nil {
		t.Fatal(err)
	}
	worked, err := poll(ctx)
	if !worked || !errors.Is(err, stopped) {
		t.Fatal(worked, err)
	}
	if messages, err := deliveries.All(ctx, db); err != nil || len(messages) != 0 {
		t.Fatal("capture survived rollback", err)
	}

	failures, err := queue.Failures(ctx, db, 0, 10)
	if err != nil || len(failures) != 1 {
		t.Fatal(failures, err)
	}
	online = true
	for _, want := range []int64{1, 0} {
		if n, err := queue.Retry(ctx, db, failures[0].ID); err != nil || n != want {
			t.Fatal(n, err)
		}
	}
	if worked, err := poll(ctx); !worked || err != nil {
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

Use `HandleTx` for short operations in the same database. The first
attempt captures a message, then returns an error. The transaction
rolls back, so the retry leaves exactly one message. A rollback cannot
recall mail already accepted by SMTP. For a network call, use
[Handle](https://pkg.go.dev/github.com/mbriggs/grail/job#Runner.Handle)
and reconcile delivery separately.
