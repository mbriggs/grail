# Cache stores

PostgreSQL and SQLite share cached bytes and fixed-window counters across processes. The memory store holds immutable strings and preserves named types such as template.HTML.

## Typed values

Pass a `cache.Store` to `cache.Typed` to share application code across
PostgreSQL, SQLite, sharded and request-local stores. Call `cards.Local()`
once per request to keep the configured codec, encryption and version
while starting a fresh request cache.

For tests and development, `memory.Open(ctx)` from
[`cache/memory`](memory) opens a private in-memory SQLite store. Close
`store.DB` when done. It uses a single connection and keeps data until
expiry, deletion or shutdown. Use the bounded string LRU for a fixed
memory budget. Use a dedicated namespace for each family of compatible values. Configure the view before sharing it among goroutines.

```go
type Card struct {
    Title string
    Tags  []string
}

store := cache.Postgres{DB: pool, Namespace: "cards:v1"}
cards := cache.Typed(store, cache.JSON[Card]{})
cards.MaxBytes = 2 << 20

card, err := cards.WithVersion(revision).Fetch(ctx, key, cache.FetchOptions{
    TTL: time.Hour,
}, func(ctx context.Context) (Card, error) {
    return buildCard(ctx, key)
})
```

`cache.Text[string]{}` stores strings directly. A named string type also works. Use `cache.JSON[T]{}` for JSON or supply a `cache.Codec[T]` with `Encode` and `Decode` methods. A nil codec selects JSON when the type is explicit. Use a concrete destination type whose data round-trips through the codec. With JSON, pointers can preserve null. A cached null counts as a hit. `SkipNil` omits a nil loader result, including a typed nil pointer or slice.

The typed view supports single and bulk reads, writes, deletions and refreshes. `SetVersions` accepts a `map[string]cache.Versioned[Card]`. All values are encoded before a batch write starts. Each fetched miss publishes independently. `SetIfAbsent` checks the physical entry's lifetime, so a malformed live entry still prevents insertion. Use `Fetch` to regenerate it. Use the original store for maintenance and fixed-window counters.

### Compression and compatibility

Grail tries zlib at 1,024 serialized bytes and keeps the compressed payload only if it is smaller. Set `CompressThreshold` on a copy of the view to change the threshold. Zero disables compression for new writes. Readers still decompress existing values. A custom `Compressor` supplies compression and a streaming reader. `MaxBytes` defaults to 16 MiB per serialized value. It bounds decompression output and rejects oversized writes with `cache.ErrTooLarge`. Allow separately for the memory used by the database driver, serializer and decoded Go objects.

The database stores expiry and revision outside the encoded value. Grail checks them before decoding. The value has an eight-byte header with a format signature, compression flag and CRC-32 checksum. The checksum detects accidental corruption. Only trust cached markup from a store controlled by the application. The format is specific to Grail. Existing byte stores and Rails Marshal entries use different formats. For incompatible application schemas, change the namespace. For a codec or compression change, choose a new namespace or register both readers during the rollout. Retire or prune the previous namespace separately.

Invalid codec data counts as a miss. Encrypted values have separate authentication checks below. Set `OnDecodeError` to observe decode failures. Keep this callback and custom codecs safe for concurrent calls. A refresh can claim the corrupt bytes it observed, and checks a competing replacement before returning it. A failed load or encode releases its lease. Database errors propagate to the caller. [SQLite labels](../examples/sqlite/labels.go) exercise the text codec and [repair test](../examples/sqlite/labels_test.go) with a local view.

### Rolling format upgrades

Use `WithFormats` to read the same Go type across releases that use different codecs or compression algorithms. The first argument is the ID written by the current view. Each additional `Format[T]` supplies a reader. Its codec defaults to JSON and its compressor defaults to zlib. The returned view replaces any previous reader list. IDs must be distinct and within 0 through 127. Reserve each ID for one encoding in this namespace. The original frame uses ID zero.

For example, migrate a string cache from text to JSON over two releases.

```go
// Deploy everywhere first. Continue writing text.
before, err := cache.Typed(store, cache.Text[string]{}).WithFormats(
    0, cache.Format[string]{ID: 1, Codec: cache.JSON[string]{}},
)
if err != nil {
    return err
}

// Once every process understands ID 1, switch the writer to JSON.
after, err := cache.Typed(store, cache.JSON[string]{}).WithFormats(
    1, cache.Format[string]{ID: 0, Codec: cache.Text[string]{}},
)
if err != nil {
    return err
}
```

Readers dispatch by ID before decompressing. A failed decoder never falls through to another codec. Encryption authenticates the frame before dispatch. Unknown IDs are misses reported through `OnDecodeError` with `cache.ErrUnknownFormat`. A fetch may regenerate and replace such an entry. Roll back to a release that understands both IDs to avoid unnecessary regeneration.

Reads leave the original bytes, revision and expiry intact. Writes and successful refreshes use the active format. Keep the old reader until all old writers have stopped and their data has expired, including stale-read windows. For entries without expiry, explicitly refresh them or clear the namespace before retiring the reader. Keep the new write ID when dropping the old reader with `WithFormats(1)`.

Normal reads require Grail frames. See the [database and encryption matrix](formats_test.go), [original frame fixtures](codec_test.go) and [inventory upgrade and rollback](../examples/sqlite/labels_test.go).

## Importing older entries

Use `Import` for a one-time copy from a trusted export into a fresh destination namespace. Map each source key to its application key explicitly. Solid Cache may have shortened long keys. Only copy rendered fragments when the template, escaping rules, audience and version scheme still match.

```go
labels := cache.Typed(store, cache.Text[string]{})
entry, err := cache.DecodeRailsString(exportedValue, labels.MaxBytes)
if err != nil {
    return err
}
inserted, err := labels.WithVersion(revision).Import(ctx, key, entry, nil)
```

Export trusted, decrypted strings from Solid Cache. `DecodeRailsString` preserves UTF-8, binary and US-ASCII bytes in two Active Support formats. Both support optional zlib compression.

- Rails 7.0 packs the value, optional deadline and revision into one Marshal array. The payload and revision each have their own byte limit. The whole record must fit twice that limit plus 64 framing bytes, before and after decompression.
- Rails 7.1 stores the revision in the header and compresses only the payload. The revision limit includes any Marshal framing, including for UTF-8 revisions beginning with the Marshal signature.

Use `cache.Bytes{}` or `cache.Text[string]{}` for binary strings. JSON replaces invalid UTF-8. Version matching uses the original bytes, so identical bytes with different Ruby encoding tags share a revision. Rails 7.0 can reuse the payload string as the revision. Grail recognizes that one Marshal reference. Convert other object references, Ruby objects, named encodings and custom compression at the source. Malformed zlib streams match `ErrCorrupt` and size violations match `ErrTooLarge`. Run the [live Ruby comparison](import_test.go) with `GRAIL_ACTIVE_SUPPORT_LIB` set to the absolute path of `rails/activesupport/lib`.

For unframed values, build a `cache.ImportEntry` directly with Payload, optional Version and absolute ExpiresAt. A zero time means no expiry. Pass the source codec as the last argument. Nil selects the destination codec. Import applies the destination's current format, compression, size limits and encryption. Decode errors return to the caller.

An insert preserves the source revision and deadline at database precision. A versioned view skips missing or different revisions. A nil error with inserted false means the entry expired, the revision failed that check, or a row already exists. This includes expired rows and active refresh leases. Import never updates a row. Finish the copy before pruning or deleting destination keys so a replay cannot resurrect removed data.

## Encrypted values

Enable encryption on the typed view. Use a fresh, dedicated namespace and load independent random 32-byte keys from application secret storage. The application supplies the same keys to every process. A single key is sufficient to start.

```go
ring, err := cache.NewKeyring(currentKey)
if err != nil {
    return err
}
store := cache.Postgres{DB: pool, Namespace: "private-cards:v1"}
cards := cache.Typed(store, cache.JSON[Card]{}).Encrypted(ring)
```

Use `cache.Bytes{}` for opaque binary values or `cache.Text[string]{}` for strings. The same view works with sharding and request-local caching. The local view retains ciphertext. The typed view decrypts on each decode. The application can still access and overwrite raw bytes through the underlying store, so use the encrypted view consistently.

Grail serializes, optionally compresses and then encrypts the entire frame with AES-256-GCM. Reads authenticate before decompressing or decoding. The format is Grail-specific. The authenticated data binds a value to its namespace and key and includes a revision digest when written with a version. The usual unversioned wildcard rules apply. The database can still see keys, namespaces, revisions, expiration and lease metadata, key references, ciphertext lengths and counters. Encryption leaves the source database, application memory and HTTP responses outside its scope. It cannot prevent deletion or replay of a valid older value for the same key and revision. Encrypted views disable compression by default because compressed lengths can reveal information. Set a positive `CompressThreshold` after calling `Encrypted` to opt in.

A missing key, plaintext in an encrypted view or failed authentication returns `cache.ErrDecryption`. A normal fetch encountering that error returns it without running the loader. Bulk reads discard partial hits. Explicit writes, forced refreshes and ordinary misses caused by expiry or revision changes can replace an entry. The zero keyring cannot encrypt or decrypt. Check constructor errors at startup.

### Rotate keys

The last key in the ring writes. All supplied keys can read. To rotate without a window where a reader lacks the new key, deploy in three steps.

1. Deploy `cache.NewKeyring(nextKey, currentKey)` to every reader and writer. Writes still use the current key.
2. Deploy `cache.NewKeyring(currentKey, nextKey)`. New writes use the next key. Reads leave existing ciphertext unchanged.
3. Once every writer has switched and old values have expired or been replaced, deploy `cache.NewKeyring(nextKey)`. Include any stale-read intervals and account for entries with no TTL. Clear the namespace or explicitly refresh long-lived entries before retiring their key.

New GE2 writes derive an independent AES key for each entry using HKDF-SHA256 and a random 32-byte salt. Readers accept GE1 and GE2. During a rolling upgrade, pass `ring.WithLegacyWrites()` to `Encrypted` until all readers support GE2, including any rollback targets. Then remove the option.

For legacy writes, rotate before the [Go random-nonce GCM limit](https://pkg.go.dev/crypto/cipher#NewGCMWithRandomNonce) of 2³² encryptions per key. Count all processes, namespaces and shards using that key, including encryption attempts that never reach storage. The application manages this budget.

See the [database and rotation tests](encryption_test.go), [Ruby OpenSSL fixture](codec_test.go) and [encrypted label requests](../examples/sqlite/sheet_test.go).

## Entry versions

Keep a stable key for each resource and store its revision with the cached value. All three stores support `WithVersion`. The returned view shares storage and capacity with the original store. Writing a new version replaces the previous value under the same key.

```go
key := "products/" + strconv.FormatInt(product.ID, 10)
revision := strconv.FormatInt(int64(product.LockVersion), 10)
data, err := store.WithVersion(revision).Fetch(ctx, key, cache.FetchOptions{
    TTL: time.Hour,
}, func(ctx context.Context) ([]byte, error) {
    return renderProduct(ctx, product)
})
```

A read misses when the stored and requested versions are both present and differ. An empty string counts as a version. As in Active Support, unversioned reads accept any revision and legacy unversioned values match any requested version. Clear legacy values or start a new namespace when introducing version checks for previously cached content. Include all rendered dependencies in the revision. A revision is an equality check, so a writer with an older snapshot can still replace a newer entry. Readers of the newer revision will miss and rebuild.

`Delete` and `Clear` apply across versions. `SetIfAbsent` preserves a live entry even if its version differs. Rate-limit counters are independent. Campfire uses the message ID as a stable key and a digest of the exact markup as the version of the sanitized fragment.

## PostgreSQL

Run `grail generate install cache` followed by `grail db:migrate`. Commit the installed migrations. Existing applications with the original unscoped counter migration can run the same command. Install the version column before deploying the new cache code. Upgrade every writer before enabling versioned writes, since older code can overwrite the value without updating its revision. Rolling back the version migration discards versioned entries and in-flight refreshes and keeps stable unversioned values.

```go
store := cache.Postgres{DB: pool, Namespace: "catalog:v2"}
data, err := store.Fetch(ctx, key, cache.FetchOptions{
    TTL: time.Minute,
    StaleFor: 10 * time.Second,
}, func(ctx context.Context) ([]byte, error) {
    return renderCatalog(ctx, key)
})
```

## SQLite

Install with `grail generate install --sqlite cache` and `grail db:migrate --sqlite path/to/app.sqlite`. To put the cache in a dedicated file, use a separate migration directory or pass `cache.SQLiteMigrations()` to a separate runner as in [SQLite inventory](../examples/sqlite/labels.go).

```go
store := cache.SQLite{DB: db, Namespace: "catalog:v2"}
```

The SQLite CLI keeps cache and cable tables visible in `db:inspect`. For code generation, list them explicitly in `grail.json` to opt in.

Pass a `*sql.DB` configured with a busy timeout on every connection. The inventory example uses WAL and a single connection per handle. SQLite serializes writes to a file. A separate cache file isolates refresh claims and pruning from application writes. SQLite stores deadlines as Unix microseconds using the application's clock. Allow for lock waits when sizing leases. Use a local filesystem and the same clock for all writers.

The schema uses STRICT tables and stores binary values in BLOB columns. Counter overflow fails the update. Bulk operations reuse a prepared statement inside one transaction so large batches stay within the bind limit. Bulk reads request a read-only transaction. With modernc SQLite and WAL, a second connection can read committed entries during a write even with `_txlock=immediate`. A single-connection pool still serializes operations.

SQLite samples the clock after obtaining a connection. An entry that expires while the caller waits for the pool counts as a miss. Imports keep their absolute deadlines, and pruning includes entries that expired during the wait. Relative TTLs for new writes and refresh publications start after the pool wait. Bulk reads and writes use one time per batch. SetMulti, SetVersions and SetIfAbsent reserve the writer before sampling the clock. This costs one extra statement per bulk write. A file lock wait can still consume lifetime on single Set and refresh publication.

## Sharding

Use `NewSharded` with a map of PostgreSQL stores or a map of SQLite stores. Run cache migrations separately on each database. Keep ownership of the pools in the application.

```go
store, err := cache.NewSharded(map[string]cache.Postgres{
    "east": {DB: east, Namespace: "cards:v1"},
    "west": {DB: west, Namespace: "cards:v1"},
})
if err != nil {
    return err
}
cards := cache.Typed(store.Local(), cache.JSON[Card]{})
```

All shards must use the same namespace. Supply one to 2,053 distinct nonempty names. Use a separate database per name. The constructor copies the map and leaves the databases open. Apply `WithVersion` to the resulting store. Use `store.ShardFor(key)` to diagnose placement without opening a connection.

Grail uses Solid Cache's Maglev algorithm. It sorts the shard names, generates a 2,053-slot table and looks up the CRC-32 of each namespaced key. For keys over 1,024 bytes including the namespace, routing uses the Solid Cache suffix with the first 32 hex digits of SHA-256. This matches the reference app's defaults. Each database still encodes the original key for storage. Versions play no part in routing. A value, its refresh lease and its independent counter all go to the same database.

- Bulk operations group keys by shard and visit the affected databases in name order. FetchMulti still visits distinct misses in input order. A read error discards partial hits and stops fetch before loaders run.
- Writes commit independently per database. A failed shard produces a `*cache.ShardError` with its name and underlying error. Unless the context is canceled, other shards still run. Multiple errors are joined. Delete and maintenance counts include completed work. Retrying a failed batch can repeat successful writes.
- Clear reaches every shard in the namespace. Prune and Maintenance apply the limits and batch size **per shard**. For example, a batch of 100 over four shards can delete up to 400 entries.
- Keep the same names and membership across processes. Adding, removing or renaming a shard can move keys. There is no replication, automatic failover or data migration. A moved key can miss or expose a previous value if it returns to an old shard. Plan for cold starts and expiry when changing membership. Keep a stable topology for rate limits because moving a key can reset a counter or split a window.

See the [routing fixtures](maglev_test.go), [database tests](sharded_test.go) and [two-file SQLite example](../examples/sqlite/sheet_test.go).

## Counters

Use `ReadCounter` to inspect a signed 64-bit counter without creating it or extending its lifetime. A missing or expired counter returns `(0, false, nil)`. A live zero returns `(0, true, nil)`.

```go
limit := web.RateLimit{Scope: "signup", Max: 10, Within: 3 * time.Minute}
key := limit.CounterKey(subject)
attempts, found, err := store.ReadCounter(ctx, key)
```

Keep the key out of logs because it contains the subject. Rate limits require a window of at least one microsecond. Use `DeleteCounter(ctx, key)` to reset a limit. It reports whether it removed a stored entry, which may already have expired.

- `Increment`, `Decrement` and `Add` start a missing counter at zero, apply the change atomically and preserve a live counter's deadline. Even adding zero creates a missing counter. Overflow returns an error and leaves the value intact.
- `WriteCounter(ctx, key, value, ttl)` replaces both the value and the deadline. `WriteCounterIfAbsent` does this only for missing or expired counters and reports whether it wrote.
- A zero TTL now disables time-based expiry for direct counter operations. Counter values are independent of content versions. Clearing the content cache preserves counters.
- PostgreSQL checks a conflicting counter after acquiring its row lock. If the window expired during the wait, the next adjustment starts a fresh window. A new insert uses the statement start time, including when a competing insert rolls back. Time spent waiting in that case or waiting for the caller to commit can consume part of the window.
- Sharded stores route every counter operation for a key to the same shard. Request-local views always consult the backing store. Observers receive read, write, increment, decrement and delete events.
- `cache.NewMemoryCounters(maxBytes)` gives tests and single-process applications a separate memory budget. Eviction can reset live counters. Use a shared database when limits must survive process restarts or apply across workers.

## Shared database behavior

- Get returns bytes, a hit flag and an error. Nil values are stored as empty bytes. TTL zero keeps values until deletion or eviction. Positive durations must be at least one microsecond.
- SetIfAbsent atomically replaces a missing or expired value. SQLite reserves the writer in a transaction before checking expiry. PostgreSQL checks a conflicting row under its lock and starts the replacement TTL there. A PostgreSQL insert with no conflict uses statement time, including when a competing insert rolls back. An explicit write or deletion takes precedence over an in-flight loader.
- GetMulti omits misses. SetMulti and DeleteMulti are atomic per database batch. PostgreSQL uses one statement per batch. Clear removes values in the selected namespace. Long keys over 1,024 bytes are represented by a digest.

Use a pool or autocommit connection for Fetch. One caller claims an expired or missing entry and runs the loader outside a database transaction. Other callers wait with context cancellation or receive expired data within their requested StaleFor interval. Waiters back off from 5 to 100 milliseconds between polls, including when a competitor claims the lease between a poll and a retry. Get always checks expiry. Configure Lease above the expected loader duration and database latency. The default is one minute.

If a successful claim took at least half the lease, Grail makes one conditional update before calling the loader. This accounts for time spent waiting for a connection, a lock or the database response. The update can extend only the original token. If someone else published or took over, the caller returns to the normal wait path. Ordinary claims still take one write. The renewal can itself be delayed. An expired lease permits another caller to run the loader, so loaders should tolerate duplicate execution. Tokens prevent late writes or releases after takeover. Failed renewals and loader errors trigger a bounded cleanup attempt. If release also fails, the caller receives both errors and a stranded claim expires at its deadline. Panics propagate after cleanup.

### Expiry discovered during a fetch

Use `FetchWith` when the loaded value determines how long to keep it.
For example, a supplier can return both a price and its validity window.

```go
quote, err := prices.WithVersion(revision).FetchWith(ctx, sku,
    cache.FetchOptions{TTL: time.Hour},
    func(ctx context.Context, write *cache.WriteOptions) (Quote, error) {
        q, err := supplier.Price(ctx, sku)
        if err != nil {
            return Quote{}, err
        }
        write.ExpiresAt(q.ValidUntil)
        write.SetVersion(q.Revision)
        return q, nil
    })
```

The lookup uses the requested revision. The next lookup needs the
published revision to match a versioned read. Each loader starts with
the store version and fetch TTL. Inspect them with `Version` and `TTL`.
`ExpiresIn` and `ExpiresAt` replace each other. `Deadline` reports a fixed
expiry. Use `ExpiresIn(0)` for no expiry. A fixed deadline must be nonzero
and in UTC years 1 through 9999. Both engines round down to microseconds.

The caller still receives a successful loader result if publication
runs late or loses its lease. Check validity at use time for time-sensitive
values. An expired entry can still qualify for an explicit `StaleFor`.
Use the options only inside the loader.

### Bulk reads and refreshes

Use `SetVersions(ctx, map[string]cache.VersionedValue{...}, ttl)` and `GetVersions(ctx, map[string]string{...})` for a distinct revision per key in a single batch. These explicit revisions take precedence over a shared `WithVersion` view.

For a typed cache, use `FetchBatch` when one query can load all
missing keys. It calls the loader at most once, with distinct claimed
misses in sorted order. Return exactly those keys. A loader or encoding
failure publishes nothing. Writes publish independently, so a database
failure during publication can leave earlier entries cached. Allow enough
lease time for the whole batch.

```go
found, err := cards.FetchBatch(ctx, keys, cache.FetchOptions{TTL: time.Hour},
    func(ctx context.Context, missing []string) (map[string]Card, error) {
        return loadCards(ctx, db, missing)
    })
```

`FetchMulti(ctx, keys, options, load)` and `FetchVersions(ctx, revisions, options, load)` call `load(ctx, key)` for each distinct miss. The former visits misses in input order. The latter accepts a map and has no ordering guarantee. Both read hits together, then publish each miss independently using the same lease protection as `Fetch`. If a loader fails, previous successful loads remain cached. A reader can use `StaleFor` only for a matching revision. A loader that fails to replace an existing value leaves its original version intact.

Set `Force` to run the loader even for a hit. Set `SkipNil` to return a nil result without publishing it. A non-nil empty slice remains cacheable. A skipped load releases the lease and leaves any previous value unchanged.

### Eviction

MaxAge measures time since the key first entered the FIFO queue. Replacing a value with Set or Fetch renews its TTL and preserves its original eviction position and age. Delete the key before writing to start a new lifetime.

When MaxAge is the only limit, Prune checks both TTL and age and takes eligible entries in FIFO order. A live refresh lease protects an entry. PostgreSQL skips rows locked by another transaction. MaxEntries and MaxBytes still require a namespace scan.

Cache migration 4 for PostgreSQL and 2 for SQLite add an index on namespace and creation time. The queries work without this index, but a sweep can scan fresh entries. Allow for an index build that blocks writes during migration. PostgreSQL probes up to 1,025 deadline matches across the two indexes. If the probe fills, Prune walks FIFO directly. A large backlog near the tail or many leased entries can still require a long scan. Run `go test ./cache -run "Test(PruneAge|SQLitePruneAge)" -bench BenchmarkPruneFresh` with `GRAIL_TEST_URL` set to inspect the indexed paths and measure a sweep of 20,000 fresh entries.

Prune removes at most one batch of expired and excess entries per shard.
For periodic cleanup, pass a pool-backed store's `Prune` method to
`Maintenance.Run`.

```go
sweep := cache.Maintenance{
    Limits: cache.Limits{MaxAge: 14 * 24 * time.Hour, MaxEntries: 100_000, MaxBytes: 64 << 20},
    Batch: 100, MaxBatches: 2, Interval: time.Second,
}
err := sweep.Run(ctx, store.Prune)
```

Run starts immediately. This example tries a second batch if the first
removed at least 100 entries across all shards. It waits a full second
after each run, including slow runs. Leave MaxBatches at zero for one
batch. A larger budget increases the time spent competing with writers.

By default the first failure returns to the caller. Set Retry to report
and classify transient errors as in the [label printer](../examples/sqlite/labels.go).
Returning true ends the current run and retries after the interval.
Each attempt selects victims afresh. A failed sharded call can have
already committed deletions on other shards. Cancel the context and wait
for Run to return before closing the database.

Limits are maintenance targets. The TTL-only path uses an expiration index. Capacity checks count eligible entries and, when needed, sum stored key, version and payload lengths. If the cache is within limits and nothing has expired, neither engine needs running totals. When over capacity, Grail evicts the oldest eligible entries until both limits fit or the batch fills. A large new value can displace several older ones. See [measurements under writes](../docs/archive/COVERAGE-HISTORY.md#exact-capacity-under-writes). Both stores skip active refreshes. PostgreSQL also skips locked rows. SQLite holds its writer lock for the sweep. Limits exclude counters, database overhead and indexes. Payloads default to plaintext. Use the encrypted typed view to protect stored values.

### Capacity and sampling

[BenchmarkCapacityEviction](capacity_bench_test.go) compares exact
`MaxBytes` pruning with a test-only approximation of Solid Cache's
`Entry::Size::Estimate` and `Entry::Expiration`. On 60,000 live rows,
deleting 100 entries at a target of 90% of the total took 4.54 ms
with exact pruning and 0.79 ms with sampling. Both runs include transaction start
and rollback. These are medians of three 500 ms runs on PostgreSQL
18.7 over a local socket, Go 1.27.3, Apple M5 Pro.

The sample counts the largest 10,000 entries, estimates the remainder
from one fifth of the hash space, then chooses 100 of the oldest 300.
The fixture gives both paths extra stored byte counts, hash buckets and
two indexes. It excludes the write cost of maintaining them, leases,
expiration, multiple namespaces, gaps in IDs and moving-average history.
The two methods can evict different keys.

Against the exact byte sum, **16 of 51** fixed hash intervals triggered
an unnecessary sweep with 0.5% headroom and **8 of 51** missed a sweep
when the target was 0.5% below the total. The intervals overlap. These
counts demonstrate errors in both directions on one distribution.
Keep exact targets for callers who rely on them. Sampling would require
an explicit tolerance for premature eviction and overshoot.

## When the database is unavailable

Grail returns database errors to the caller. A cache observer records
a failed operation without its key or value. A failed read during
`Fetch` stops before the loader runs. A failed publication may happen
after the loader has already run. Never infer that retrying is safe
from the cache error alone.

| Operation | Solid Cache transient fallback | Grail on database failure |
| --- | --- | --- |
| Read, multi-read | nil, empty map | No hit and an error |
| Write, multi-write | nil, false | Error |
| Delete, multi-delete, clear | false, zero, nil | No confirmed removal and an error |
| Increment | nil | Zero and an error |
| Fetch during an outage | Loader result, reports both failed read and failed write | Read error, no load |

The [Ruby probe](testdata/failsafe.rb) injects six Active Record exceptions
at connection checkout on a single shard. Solid Cache reports each as a
handled warning and calls its error handler. The [PostgreSQL tests](failure_test.go)
terminate a backend, block reads and writes through lock and statement
timeouts, and cancel the caller. The original entry survives these failures.
A separate test drops the server reply to a counter increment. The
caller sees an error and the observer records zero confirmed changes.
A second connection reads one. Retrying could increment the counter twice.

Choose fallback at the application boundary. [SQLite labels](../examples/sqlite/labels.go)
can render the current product after a busy cache reports a warning.
[Three simultaneous misses](../examples/sqlite/labels_test.go) meet
behind a WAL writer. One request cancels before claiming. The other two
each report a busy database and render independently without publishing.
[A label sheet](../examples/sqlite/sheet.go) stops trying to fill misses
after one busy fetch and reuses each rendered label for repeated copies.
A failed invalidation or counter change still reaches its caller.

## Events and statistics

Attach an observer to a request or worker context to trace database caches, including their typed and request-local views.

```go
ctx = cache.WithObserver(ctx, cache.LogEvents(logger))
value, err := store.Fetch(ctx, key, cache.FetchOptions{TTL: time.Hour}, load)
```

Use a custom `func(context.Context, cache.Event)` to collect metrics. Observers run synchronously and may run concurrently. Keep them short and avoid calling the cache from the observer. Passing nil disables observation. Events omit keys, namespaces, payloads, lease tokens and error text. The observer receives the caller's context, which may contain application data.

- A batch issues one read event across all shards. Count includes duplicate inputs. Hits counts distinct usable values. LocalHits counts the subset served from request memory. See the [cold, warm and edited label sheets](../examples/sqlite/sheet_test.go).
- A single fetch hit emits Read followed by FetchHit. On a cold miss expect Read, Generate and Write. During identifies the enclosing Fetch or FetchMulti. Force skips the read. Each batch miss can independently generate and publish. Nested cache calls in a loader have their own events.
- When the first lease claim loses, one `LeaseWait` event covers all subsequent inspections and retries for that key. Duration excludes the initial claim and the loader. Polls counts inspections, including an immediate read of a value published just after the miss. A hit means the caller reused a value. Stale is true only for an accepted expired value within StaleFor. A successful wait with zero hits acquired the lease and proceeds to Generate. A canceled wait sets Failed. See the [two competing label requests](../examples/sqlite/labels_test.go).
- Generate includes typed encoding. A failed loader emits a failed event and a panic still propagates. A skipped nil value has no Write event. A successful publish attempt with Affected equal to zero lost the lease.
- Failed describes the recorded operation. Always check the returned error. Lease polling, claim and release operations have no individual events. A failed multi-shard write may have committed on some shards.

Call `store.Stats(ctx)` periodically for diagnostics. Each responding shard scans its namespace once. A single store uses the name `default`. Shards take independent snapshots and return successful results alongside any errors. Versions share a namespace. Counters and request-local copies are excluded.

Entries counts stored values, including Expired. Refreshing counts active leases even for cold loads. OldestAge is nil without stored values. Bytes measures encoded keys, revisions and payloads including lease rows. Database overhead is excluded. Compare these measurements against the limits passed to Prune or Maintenance. Grail computes exact counts instead of estimating from the ID range as Solid Cache does.

## Request-local caching

Call `Local()` on a PostgreSQL, SQLite or sharded store once per request or unit of work. Pass the resulting `cache.Local` value to the functions serving that request. Copies and `WithVersion` views share state. Each call to `Local()` starts empty. The [inventory label sheet](../examples/sqlite/sheet.go) reads a batch of versions and reuses the results for duplicate products.

```go
local := store.Local()
products, err := local.GetVersions(ctx, revisions)
```

- Single-key reads remember both hits and misses. Bulk reads reuse matching hits and retry misses. Values are copied on read and write. Local reads check expiration and revision. Unversioned entries still match any revision.
- Writes go through to the database. Failed writes and unsuccessful conditional inserts evict the affected local entries. Fetch warms the view only after a successful publication. A lost lease cannot install the losing result. Stale values returned to waiters stay outside the view. Attempting a refresh invalidates earlier local reads of the key, even if a forced loader skips publication. After a waiter observes another worker’s value, the next Get reads its version and deadline from the store.
- Changes made elsewhere can remain invisible until the request ends. Use the original store for a fresh read or `local.Reset()` to forget just this request's entries. `Clear` removes shared values too. `Prune` resets the local view. Counters always reach the database.
- The view is safe to share among request goroutines with a concurrent database pool. It never holds its mutex while calling loaders or the database. Concurrent writes can cause an extra read to resolve their order. Keep the lifetime short. There is no size limit or cross-request invalidation, and a view must never outlive its backing transaction. Use a pool for fetches.

## Memory

```go
fragments := cache.NewMemory[string](64 << 20)
fragments.Set("key", rendered, time.Minute)
value, hit := fragments.Get("key")
```

To invalidate a group, pass a predicate such as
`fragments.DeleteMatched(regexp.MustCompile("^products/").MatchString)`.
The predicate sees the full stored key across all versions. The sweep
takes a temporary snapshot proportional to the number of keys, runs the
predicate outside the lock and counts only entries it actually removes.
Replacing an entry during matching protects its new value. For every
key use `Clear`. For known database keys use `DeleteMulti`. Long database
keys are stored as digests and cannot be searched by their original text.

Access updates recency. Size accounting includes a 240-byte allowance per entry, matching Rails MemoryStore. This is an estimated payload budget. A negative TTL rejects a write without disturbing the existing entry. An oversized replacement still invalidates the old entry.

On overflow, both memory stores remove expired entries first, then evict the least recently used live entries toward 75% of the budget. The incoming entry stays if it fits. A live counter may still reset under pressure from other live keys. The store skips scanning until an entry could have expired. Removing or replacing the earliest entry may cause one unnecessary scan.

Rails MemoryStore also runs cleanup before pruning. In a live comparison, Rails removed one more item even when cleanup had reached the target. Grail stops as soon as the target is met.

## Reference coverage

The sibling Solid Cache checkout supplies store/api.rb, store/stats.rb, store/expiry.rb and entry/expiration.rb. Rails supplies activesupport/lib/active_support/cache.rb, cache/strategy/local_cache.rb and cache/memory_store.rb. The database refresh lease also coordinates cold misses. The memory store is specialized for immutable strings. The typed format follows the compression and decode-failure behavior in Rails cache/coder.rb. Solid Cache entry/encryption.rb and Rails Active Record encryption/key_provider.rb inform the encryption and rotation behavior. Rails cache/serializer_with_fallback.rb informs format dispatch. Grail uses explicit application-assigned IDs.
