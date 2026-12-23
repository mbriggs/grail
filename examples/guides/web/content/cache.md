# Cache a shipping quote

Two people check the cost of shipping the same box. The shop can reuse the carrier’s answer. Then someone adds another mug to the box. How does the shop know to ask for a new price?

## Decide what makes a hit {#identity}

Suppose the packing desk requests quotes from one carrier for a fixed destination. Each shipment has a unique ID and a revision that changes whenever the weight or dimensions change.

| Choice | Example | When to change it |
| --- | --- | --- |
| Namespace | `parcel:quotes:v1` | You switch carriers or change the stored format. |
| Key | `shipment-42` | You quote another shipment. |
| Version | `1` | Someone changes the weight or dimensions. |
| Lifetime | One minute | The carrier changes how long it honors a quote. |

If two customers pay different rates for the same shipment, include the rate plan in the key. Use a version for changes that replace the previous answer. Use separate keys when you need both answers at once.

You can run the following test in the [SQLite shop](/guides/shop). It stores the cache in its own disposable database. No application migration or running carrier service is required.

## Count the requests {#fetch}

Create `domain/quotes_test.go`. The loader stands in for the carrier. Three calls to `Fetch` should make only two requests.

```go
package domain

import (
	"context"
	"testing"
	"time"

	"github.com/mbriggs/grail/cache"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/testdb"
	_ "modernc.org/sqlite"
)

func TestQuotes(t *testing.T) {
	db := testdb.SQLite(t, cache.SQLiteMigrations())
	store := cache.Store{DB: sqlite.Wrap(db), Namespace: "parcel:quotes:v1"}
	checkQuotes(t, cache.Typed(store, cache.JSON[int64]{}))
}

func checkQuotes(t *testing.T, quotes cache.Values[int64]) {
	t.Helper()
	requests := 0
	for _, parcel := range []struct {
		revision string
		grams    int64
		want     int64
	}{
		{"1", 500, 750},
		{"1", 500, 750},
		{"2", 800, 1050},
	} {
		load := func(context.Context) (int64, error) {
			requests++
			return 250 + parcel.grams, nil
		}
		price, err := quotes.WithVersion(parcel.revision).Fetch(
			t.Context(), "shipment-42", cache.FetchOptions{TTL: time.Minute}, load,
		)
		if err != nil || price != parcel.want {
			t.Fatalf("quote %d cents, want %d, error %v", price, parcel.want, err)
		}
	}
	if requests != 2 {
		t.Fatalf("carrier received %d requests", requests)
	}
}
```

```bash
go test -count=1 -v ./domain -run '^TestQuotes$'
```

The first request stores 750 cents. The second reads that value without calling the loader. The third replaces it with 1050 cents even though the first minute has yet to elapse.

Try changing the last row to `{"1", 800, 1050}`. The test now reports a quote of 750 cents. The loader knows about grams, but the cache sees only the shipment key and revision. Restore version `"2"` and run the test again.

In a shop that stores a revision on the shipment, update it in the same transaction as the weight. The carrier can also change its rates without any edit to the shipment. That’s why the price still needs a lifetime.

## Keep one price on the page {#local}

The packing page shows the same quote beside the shipment and in the order total. The carrier updates its rates between those two reads. Should the page show two different prices?

Create `domain/quote_page_test.go` in the SQLite shop. [cache.OpenSQLiteMemory](https://pkg.go.dev/github.com/mbriggs/grail/cache#OpenSQLiteMemory) gives this test a private SQLite cache that lives until you close its connection. `quotes.Local()` has a different job. It remembers the first read for one request, even if another request changes the shared price.

```go
package domain

import (
	"testing"
	"time"

	"github.com/mbriggs/grail/cache"
	_ "modernc.org/sqlite"
)

func TestQuotePage(t *testing.T) {
	ctx := t.Context()
	store, err := cache.OpenSQLiteMemory(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	quotes := cache.Typed(store, cache.JSON[int64]{})
	const key = "shipment-42"
	price := func(view cache.Values[int64], want int64) {
		t.Helper()
		got, found, err := view.Get(ctx, key)
		if err != nil || !found || got != want {
			t.Fatalf("got %d, found %v, error %v, want %d", got, found, err, want)
		}
	}

	if err := quotes.Set(ctx, key, 750, time.Minute); err != nil {
		t.Fatal(err)
	}
	page := quotes.Local()
	price(page, 750)
	if err := quotes.Set(ctx, key, 800, time.Minute); err != nil {
		t.Fatal(err)
	}
	price(page, 750)
	price(quotes.Local(), 800)
}
```

```bash
go test -count=1 -v ./domain -run '^TestQuotePage$'
```

Change `page := quotes.Local()` to `page := quotes` and rerun the test. The order total sees 800 while the shipment still shows 750. Restore the local view. Create it once per request and pass it to both readers. Sharing that view across requests could keep showing an old price.

The same call works with a file-backed or PostgreSQL cache. A local view also remembers misses. If this request needs to see its own write immediately, write through the same view.

## Use PostgreSQL {#postgresql}

To try the same contract in the [PostgreSQL shop](/guides/migrations#postgresql), copy `quotes_test.go` there. Remove the SQLite driver import, switch `"github.com/mbriggs/grail/record/sqlite"` to `"github.com/mbriggs/grail/record/pg"`, replace `"github.com/mbriggs/grail/testdb"` with `"github.com/mbriggs/grail/testdb/pg"`, add `"os"` and replace `TestQuotes` with this version.

```go
func TestQuotes(t *testing.T) {
	db := pgtest.Fresh(t, os.Getenv("GRAIL_APP_TEST_URL"), cache.Migrations())
	store := cache.Store{DB: pg.Wrap(db), Namespace: "parcel:quotes:v1"}
	checkQuotes(t, cache.Typed(store, cache.JSON[int64]{}))
}
```

Use the direct `GRAIL_APP_TEST_URL` from the PostgreSQL shop on a dedicated test server. The test role needs permission to create databases. The test creates a private database and drops it at cleanup.

```bash
go test -count=1 -v ./domain -run '^TestQuotes$'
```

## Handle busy periods {#misses}

In a running application, share the store across requests. Use a pool for `Fetch`. Calling it while holding the only available connection in a transaction can stall the request. Supply the request context to the carrier so it can stop work when the caller leaves.

The first caller to find a missing quote claims the right to refresh it for a limited time. Other callers can wait for that result. If the first caller stalls, its lease expires and another caller can try. Both calls can reach the carrier. Ask for a price in the loader. Keep purchases out of it.

If the cache database fails, the caller receives an error. Before sending everyone straight to the carrier, try the [two-depot outage exercise](/guides/cache-operations#failure).

## Retire old quotes {#cleanup}

Expiry stops a reader from using an old quote. Reclaiming disk space is a separate job. Schedule [Prune](https://pkg.go.dev/github.com/mbriggs/grail/cache#Store.Prune) on the underlying store with a bounded batch size. When changing the stored format, switch the namespace and keep pruning the old one until its entries have expired.
