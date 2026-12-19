# Operate a shared quote cache

Two depots share a rate plan. Spread quotes across two databases, count requests separately from prices and see what happens when one database closes.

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

When two desks request the same missing quote, [Fetch](/guides/cache#fetch) lets one loader claim the key. Use a pool so the loader can run outside a transaction. Give each call a deadline. The second desk waits for the result unless you allow a previously cached quote during a refresh with `StaleFor`. A cold miss has no such fallback.

Size the lease for a slow carrier response plus database waits. If it expires, another desk can take over. The first loader can still finish its carrier request, but its old token cannot replace the new owner's quote. Keep the loader free of purchases. Confirm the price again before charging the buyer.
