# Operate a shared quote cache

Two depots share a rate plan. Spread quotes across two databases, increment a counter twice under the same key and see what happens when one database closes.

## Decide whether to split {#shards}

Start with [one quote store](/guides/cache). Add a second database only when the first has a measured capacity or throughput limit. A shard name is a stable routing input. Changing the set of names can send an existing key to a different database. Sharding gives a key one home. It does not replicate that key.

## Simulate an outage {#failure}

Save this test as `domain/depots_test.go` in the SQLite shop. Both databases use the same namespace. Generate a disposable encryption key for this test only. In a running application, supply the same persistent keys to every reader and writer.

```go
package domain

import (
	"crypto/rand"
	"testing"
	"time"

	"github.com/mbriggs/grail/cache"
	"github.com/mbriggs/grail/testdb"
	_ "modernc.org/sqlite"
)

func TestDepots(t *testing.T) {
	ctx := t.Context()
	stores := make(map[string]cache.SQLite)
	for _, name := range []string{"north", "south"} {
		db := testdb.SQLite(t, cache.SQLiteMigrations())
		stores[name] = cache.SQLite{DB: db, Namespace: "depot:v1"}
	}
	store, err := cache.NewSharded(stores)
	if err != nil {
		t.Fatal(err)
	}
	key := make([]byte, 32)
	rand.Read(key)
	ring, err := cache.NewKeyring(key)
	if err != nil {
		t.Fatal(err)
	}
	quotes := cache.Typed(store, cache.JSON[int64]{}).Encrypted(ring)
	const shipment = "shipment-42"
	if err := quotes.Set(ctx, shipment, 750, time.Minute); err != nil {
		t.Fatal(err)
	}
	for want := int64(1); want <= 2; want++ {
		n, err := store.Increment(ctx, shipment, time.Minute)
		if err != nil || n != want {
			t.Fatal(n, err)
		}
	}
	if price, ok, err := quotes.Get(ctx, shipment); err != nil || !ok || price != 750 {
		t.Fatal(price, ok, err)
	}
	owner := stores[store.ShardFor(shipment)]
	if err := owner.DB.Close(); err != nil {
		t.Fatal(err)
	}
	if _, _, err := quotes.Get(ctx, shipment); err == nil {
		t.Fatal("expected an error from the unavailable shard")
	}
}
```

```bash
go test -count=1 -v ./domain -run '^TestDepots$'
```

The counter reaches two and the price stays at 750 cents. Only the typed quote value is encrypted. Keys, counter values and expiry times remain visible to the database. Use an opaque identifier for a shipment.

A failed read does not establish that the entry is absent. Decide whether to fail the request, serve an already available fallback or call the carrier within a separate rate limit. Avoid turning an outage into an unlimited stream of carrier requests.

## Rotate the key {#rotation}

[NewKeyring](https://pkg.go.dev/github.com/mbriggs/grail/cache#NewKeyring) writes with the last key. First give every reader both keys with the old one last. Then put the new one last on every writer. Retain the old key until every value written with it has expired or been replaced. Include stale-read windows. A read alone never rewrites a quote.

## Bound storage {#capacity}

Set a TTL for each quote. Run maintenance on each database, leaving room for new inserts between passes. A batch size limits deletions. Exact entry and byte limits can still require scanning a namespace. Start with time-based expiry when it meets your requirements. Monitor storage and the cost of pruning as the catalog grows.

## Handle the morning rush {#rush}

Two desks ask for the same shipment at once. One calls the carrier. What does the other desk see?

| State of the quote | What the second desk does |
| --- | --- |
| No quote yet | Waits for the first desk to finish. |
| Expired, same shipment revision | Waits by default. With `StaleFor`, it can use the old quote during the refresh until that grace period ends. |
| Weight changed and revision advanced | Waits for a quote at the new weight, even with `StaleFor`. |

Give each [Fetch](/guides/cache#fetch) call a deadline and use a connection pool. The first desk can release its database connection while it waits for the carrier.

The first desk holds a lease for one minute by default. If the carrier usually takes longer, set `Lease` to cover the carrier request and database waits. Once the lease expires, another desk can take over. The first request may still finish, but it can no longer overwrite the second desk’s price.

Both desks could end up calling the carrier. Ask for a quote in the loader and buy the label separately, after confirming the price.
