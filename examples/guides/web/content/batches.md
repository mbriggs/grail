# Track a warehouse review

Review two products and notify the warehouse once the group finishes. One product is urgent. A third review belongs to tomorrow’s shift.

## Separate the queues {#queues}

Use the SQLite [restock queue](/guides/restocks#sale). Each review carries a product ID. A separate queue receives the final counts. The batch groups work for reporting. It cannot roll back one completed review if another fails.

Add `domain/batch_test.go`. The test supplies product IDs directly because the handler only records the order in which it sees them.

```go
package domain

import (
	"context"
	"slices"
	"testing"
	"time"

	"example.com/shop/internal/testapp"
	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/job/admin"
	"github.com/mbriggs/grail/job/sqlite"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/sqlite"
)

func TestWarehouseReview(t *testing.T) {
	ctx := t.Context()
	db := testapp.Database(t)
	const summaries sqlitejob.Queue[job.BatchResult] = "stock.summary"
	opts := sqlitejob.BatchOptions{
		Description: "Evening stock check",
		OnFinish: sqlitejob.BatchCallback{Queue: summaries},
	}
	id, err := sqlitejob.StartBatch(ctx, sqlite.Wrap(db), opts, func(tx record.Tx, id job.BatchID) error {
		normal := job.Options{Batch: id, Priority: 10}
		if err := Restocks.EnqueueWith(ctx, tx, Restock{ProductID: 7}, normal); err != nil {
			return err
		}
		urgent := job.Options{Batch: id, Priority: 1}
		return Restocks.EnqueueWith(ctx, tx, Restock{ProductID: 8}, urgent)
	})
	if err != nil {
		t.Fatal(err)
	}
	later := job.Options{At: time.Now().Add(24 * time.Hour)}
	if err := Restocks.SubmitWith(ctx, sqlite.Wrap(db), Restock{ProductID: 9}, later); err != nil {
		t.Fatal(err)
	}

	var seen []int64
	review, err := Restocks.Handle(func(_ context.Context, _ int64, item Restock) error {
		seen = append(seen, item.ProductID)
		return nil
	}).Poll(db)
	if err != nil {
		t.Fatal(err)
	}
	for i, want := range []bool{true, true, false} {
		if worked, err := review(ctx); err != nil || worked != want {
			t.Fatalf("review poll %d worked = %v, want %v, error = %v", i+1, worked, want, err)
		}
	}
	if !slices.Equal(seen, []int64{8, 7}) {
		t.Fatalf("review order = %v, want [8 7]", seen)
	}
	stats, err := Restocks.Stats(ctx, db)
	if err != nil || stats.Scheduled != 1 {
		t.Fatal(stats, err)
	}

	batch, err := admin.SQLiteBatch(ctx, db, id)
	if err != nil || batch.Pending != 0 || batch.Completed != 2 || batch.FinishedAt != nil {
		t.Fatal("before maintenance", batch, err)
	}
	if worked, err := sqlitejob.BatchMaintenance(db)(ctx); err != nil || !worked {
		t.Fatal("finish the batch", worked, err)
	}
	var summary job.BatchResult
	notify, err := summaries.Handle(func(_ context.Context, _ int64, result job.BatchResult) error {
		summary = result
		return nil
	}).Poll(db)
	if err != nil {
		t.Fatal(err)
	}
	if worked, err := notify(ctx); !worked || err != nil {
		t.Fatal("expected a warehouse summary", worked, err)
	}
	if summary.ID != id || summary.Completed != 2 || summary.Total != 2 || summary.Failed != 0 {
		t.Fatal(summary)
	}
	if worked, err := notify(ctx); worked || err != nil {
		t.Fatal("unexpected second summary", worked, err)
	}
}
```

```bash
go test -count=1 -v ./domain -run '^TestWarehouseReview$'
```

## Read the timeline {#timeline}

Why is `FinishedAt` still nil when both reviews have completed? The test runs three steps separately so you can see when the summary becomes available.

| Step | What changes |
| --- | --- |
| Poll the review queue | Product 8 runs before 7 because priority 1 comes before 10. Both reviews finish. |
| Run batch maintenance | Grail marks the batch finished and queues the summary in one transaction. |
| Poll the summary queue | The warehouse receives the totals for products 8 and 7. |

Try skipping the maintenance call. The summary poll finds no work even though the reviews succeeded. Restore the call before continuing.

Priority determines which ready job a worker takes next. With multiple workers, it cannot guarantee which finishes first.

`EnqueueWith` adds products 7 and 8 in the batch transaction. If the
second enqueue fails, the first rolls back too. `SubmitWith` schedules
product 9 separately. It has a future time and no batch ID. The summary
can arrive while that review is still scheduled.

The test uses 24 elapsed hours. To schedule the same local time tomorrow, follow the [calendar guide](/guides/calendar). Do not wait for tomorrow in the test. The scheduled count tells you the job is still waiting.

## Keep the group moving {#operations}

Poll the work queue and the summary queue. Run batch maintenance too, either through the dispatcher’s default maintenance or a shared maintenance poller. Choose `OnSuccess` instead of `OnFinish` if a failure should prevent the notification. Check [BatchStatus](https://pkg.go.dev/github.com/mbriggs/grail/job/admin#SQLiteBatch) when a summary is late and investigate [parked failures](/guides/recovery).

The summary is itself a job. A retry can repeat its external effect. Use the batch ID to deduplicate the warehouse notification.
