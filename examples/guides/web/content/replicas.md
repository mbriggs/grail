# Choose when to read from a replica

A packer moves a parcel from West to East. The next page still says West. Find out which database answered the question before you ask the packer to save again.

## Decide how fresh a read must be {#freshness}

Start with one database. If a report slows down packing, you might run it against a second copy. A PostgreSQL standby replays changes from the primary database, also called the **writer**. A change can commit on the writer before it reaches the standby. That delay is **replication lag**.

Grail runs a query on the handle you pass it. The same `Parcels.Find` call can answer two different questions.

| What does the reader need? | Where to read |
| --- | --- |
| How busy was each depot this morning? | A replica is fine if the report can tolerate a delay. |
| Where did I just send this parcel? | Show the row returned by `Save`. After a redirect, read from the writer. |
| Which depot should I print on the label? | Check the current assignment on the writer in the transaction that records the dispatch. |

Waiting two seconds after a write only helps if the replica catches up within two seconds. It also does nothing for a second packer who opens the parcel on another device.

## Reproduce a stale read {#lag}

In either shop, follow the [parcel scaffold](/guides/migrations#barcodes) through the passing `TestParcels` check. You can leave the server stopped. On PostgreSQL, check the [test role](/guides/records#postgresql) first.

Create `domain/replica_test.go`. Each call to `testapp.Database(t)` gives you a separate, empty database. Start both with the same parcel, then change only the writer. This holds the second copy one edit behind for the whole test. You can run it on a laptop without configuring replication or guessing how long to wait.

```go
package domain_test

import (
	"errors"
	"testing"
	"time"

	"example.com/shop/domain"
	"example.com/shop/domain/parcel"
	"example.com/shop/internal/testapp"
	"github.com/mbriggs/grail/record/core"
)

func TestParcelLag(t *testing.T) {
	ctx := t.Context()
	writer := testapp.Database(t)
	replica := testapp.Database(t)
	input := parcel.Input{
		Barcode: "0071", Depot: "West", Manifest: 4294967296, Weight: 0.25,
		ScannedAt: time.Date(2026, 12, 18, 14, 30, 0, 0, time.UTC),
	}
	first, err := input.Save(ctx, writer, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	start, err := input.Save(ctx, replica, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if start.ID != first.ID || start.LockVersion != first.LockVersion {
		t.Fatal("the two copies must start at the same ID and version")
	}

	move := input
	move.Depot = "East"
	moved, err := move.Save(ctx, writer, first.ID, first.LockVersion)
	if err != nil {
		t.Fatal(err)
	}
	shown, err := domain.Parcels.Find(ctx, replica, first.ID)
	if err != nil || shown.Depot != "West" {
		t.Fatalf("replica: depot %q, error %v", shown.Depot, err)
	}

	input.Weight = 0.5
	_, err = input.Save(ctx, writer, shown.ID, shown.LockVersion)
	if !errors.Is(err, core.ErrStale) {
		t.Fatalf("expected a conflict, got %v", err)
	}
	current, err := domain.Parcels.Find(ctx, writer, shown.ID)
	if err != nil || current.Depot != "East" || current.LockVersion != moved.LockVersion {
		t.Fatalf("reload: depot %q, version %d, error %v", current.Depot, current.LockVersion, err)
	}
}
```

```bash
go test -count=1 -v ./domain -run '^TestParcelLag$'
```

The second packer corrected the weight, but the form would also send West back to the writer. The version check rejected the whole edit. The packer can now [review the latest version](/guides/migrations#stale) and reapply the weight change.

In `domain/parcel/input.go`, the generated input returns `sqlite.ErrStale` or `record.ErrStale`. Both refer to the same [`core.ErrStale`](https://pkg.go.dev/github.com/mbriggs/grail/record/core#ErrStale), so the test works with either database.

## Reload after a conflict {#reload}

In the last `Parcels.Find` call, change `writer` to `replica` and rerun the test. The reload returns West again. A packer who retries from that page will get another conflict. Restore `writer` and check that the test passes.

Both test databases accept writes. In production, give reports a read-only connection. Keep every step of a write on the same transaction handle, including any reads that decide whether to proceed.

For a test with a real standby, [Stockroom pauses PostgreSQL replay](https://github.com/mbriggs/grail/blob/main/examples/store/replica_test.go), checks the stale result and resumes replay. The [SQLite inventory printer](https://github.com/mbriggs/grail/blob/main/examples/sqlite/snapshot_test.go) reads a file made with `sqlite.Backup`. That file stays at the old count until you take a new snapshot.
