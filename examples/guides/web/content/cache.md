# Cache a shipping quote

Reuse a carrier quote for a minute. When the package weight changes, get a fresh quote immediately.

## Decide what makes a hit {#identity}

Suppose the packing desk requests quotes from one carrier for a fixed destination. Each shipment has a unique ID and a revision that changes whenever the weight or dimensions change.

Use the shipment ID as the **key** and its revision as the **version**. Keep the format and carrier in the **namespace**. A second carrier should have its own namespace. If different customers have different rates, include the rate plan in the identity too.

You can run the following test in the SQLite shop. It stores the cache in its own disposable database. No application migration or running carrier service is required.

## Count the requests {#fetch}

Create `domain/quotes_test.go`. The loader stands in for the carrier. Three calls to `Fetch` should make only two requests.

```go
package domain

import (
	"context"
	"testing"
	"time"

	"github.com/mbriggs/grail/cache"
	"github.com/mbriggs/grail/testdb"
	_ "modernc.org/sqlite"
)

func TestQuotes(t *testing.T) {
	db := testdb.SQLite(t, cache.SQLiteMigrations())
	store := cache.SQLite{DB: db, Namespace: "parcel:quotes:v1"}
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

The first request stores 750 cents. The second reads that value without calling the loader. The third replaces it with 1050 cents even though the first minute has yet to elapse. The carrier can change its prices independently. Choose a lifetime within the period for which it will honor a price.

## Use PostgreSQL {#postgresql}

To try the same contract in the [PostgreSQL shop](/guides/migrations#postgresql), copy `quotes_test.go` there. Remove the SQLite driver import, add `"os"` to the imports and replace only `TestQuotes` with this version.

```go
func TestQuotes(t *testing.T) {
	db := testdb.Postgres(t, os.Getenv("SHOP_TEST_ADMIN_URL"), cache.Migrations())
	store := cache.Postgres{DB: db, Namespace: "parcel:quotes:v1"}
	checkQuotes(t, cache.Typed(store, cache.JSON[int64]{}))
}
```

Use a dedicated test server and a role with permission to create databases. Substitute its direct URL for the example. The test creates a private database and drops it at cleanup.

```bash
SHOP_TEST_ADMIN_URL=postgres:///postgres go test -count=1 -v ./domain -run '^TestQuotes$'
```

## Handle busy periods {#misses}

In a running application, share the store across requests. Use a pool for `Fetch`. Calling it while holding the only available connection in a transaction can stall the request. Supply the request context to the carrier so it can stop work when the caller leaves.

On a cold miss the database coordinates loaders with a lease. Another loader may run after the lease expires. Keep the loader safe to repeat. Never charge a customer in it. If the cache database fails, the caller receives an error. Decide whether contacting the carrier directly during an outage would overload it.

## Retire old quotes {#cleanup}

Expiry stops a reader from using an old quote. Reclaiming disk space is a separate job. Schedule [Prune](https://pkg.go.dev/github.com/mbriggs/grail/cache#SQLite.Prune) on the underlying store with a bounded batch size. When changing the stored format, switch the namespace and keep pruning the old one until its entries have expired.
