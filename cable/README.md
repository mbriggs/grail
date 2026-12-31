# Cable

Choose a refresh signal when the receiver can reload current state. Choose retained messages when each payload matters. The two modes can share one PostgreSQL listener.

A `cable.Log` takes a [record.DB](../record/README.md). At startup wrap a native
pool with `pg.Wrap(pool)` or `sqlite.Wrap(db)`. Inside a managed transaction
pass the callback’s `record.Tx` directly. The log selects its SQL from the handle’s dialect.

## Refresh signals

Import `github.com/mbriggs/grail/cable/pg` as `cablepg` for PostgreSQL notifications.

```go
notifications := new(cablepg.Listener)
hub := &notifications.Hub
go notifications.Listen(ctx, pool.Config().ConnConfig)
select {
case <-notifications.Ready():
case <-ctx.Done():
    return ctx.Err()
}
changes, stop := hub.Subscribe("room:42", "user:7")
defer stop()
```

Use `cablepg.Publish(ctx, tx, "room:42")` in the writer's transaction, or call `pg_notify('grail_cable', topic)` from a trigger. PostgreSQL delivers on commit. The fixed channel carries only topic names, which must be nonempty UTF-8 under 8,000 bytes without NUL. Keep private information out of topic names. Notifications coalesce in the database and in each subscription's one-slot buffer.

Use a dedicated session per listener with a direct or session-pooled DSN. A transaction pool cannot retain LISTEN state. The hub owns the notification callback on its connection. It delivers signals even while waiting for an idle probe to finish. Connection cleanup uses a one-second timeout and honors listener cancellation. It probes idle connections every 30 seconds by default, retries with jittered exponential backoff and logs disconnections via slog. Ready signals the first successful LISTEN. A reconnect signals each subscription once, even when it follows several topics. A pending signal can absorb that refresh. Subscribe before reading the initial state to avoid a lost update between the initial read and registration. Stop unregisters the subscription and leaves its channel open.

For a private feed, check access again before returning refreshed data. A signal can arrive after membership ends. See the [coalescing and reconnect tests](postgres_test.go).

## Retained messages

In a generated application, install the scripts and apply them to the
configured database. The launcher selects the application's engine.

```sh
bin/grail generate install cable
bin/grail db:migrate
```

On PostgreSQL, Go and SQL publishers use `grail_cable.broadcast(text, bytea)` to allocate the next position, store the payload and notify subscribers in the same transaction. A rollback undoes all three operations.

```sql
SELECT grail_cable.broadcast('inventory', convert_to('restocked', 'UTF8'));
```

SQL writes store the supplied bytes directly. Use the Go encrypted publisher for encrypted streams. See [TestSQLBroadcast](messages_test.go) for a transaction using the SQL function.

Outside a generated application, select SQLite with `grail generate install --sqlite cable` and `grail db:migrate --sqlite app.db`. PostgreSQL stores rows in the grail_cable schema. SQLite uses grail_cable_topics and grail_cable_messages in the main database. The SQLite driver must support STRICT tables, RETURNING, materialized CTEs and unixepoch with subsecond precision.

For a standalone SQLite test, import `_ "modernc.org/sqlite"` and
[testdb](../testdb/README.md). The temporary database needs only the
cable migrations.

```go
db := testdb.SQLite(t, cable.SQLiteMigrations())
log := cable.Log{DB: sqlite.Wrap(db)}
listener := &cable.Listener{Source: log}
```

To wake SQLite subscribers in the same process, share one hub per
database. Set it on the stream for reads and on the log for writes.

```go
hub := new(cable.Hub)
listener := &cable.Listener{Source: cable.Log{DB: sqlite.Wrap(db)}, Hub: hub}

// Inside record.Transaction, publish with the business write.
log := cable.Log{DB: tx, Hub: hub}
_, err := log.Broadcast(ctx, "room:42", []byte("hello"))
```

The pool signals after a successful statement. A Grail SQLite transaction
signals after the outer commit. Rolling back a savepoint discards its
signals. Batches wake each topic once. Encryption uses the same path.
Raw `*sql.Tx` and `*sql.Conn` handles rely on polling because the log
cannot observe their commit. Other processes continue to poll as well.
SQLite needs no background listener or startup wait.

When using `NewWriter`, set the hub directly on its pool-backed log.
Pass the same hub to any log you construct inside a transaction.

In a PostgreSQL application with a running hub, subscribe before publishing.

```go
log := cable.Log{DB: pg.Wrap(pool)}
stream := &cable.Listener{Source: log, Hub: hub}
sub, err := stream.Subscribe(ctx, "room:42")
if err != nil {
    return err
}
defer sub.Close()

// From a publisher, optionally in an application transaction.
_, err = log.Broadcast(ctx, "room:42", []byte("updated"))
if err != nil {
    return err
}
msg, err := sub.Next(ctx)
```

For SQLite, use `cable.Log{DB: sqlite.Wrap(db), Hub: hub}` as the source and pass
the same hub to the stream. You can omit both `Hub` fields if all writes
come from other processes. With either engine, readers need a connection
that sees new commits.

`Subscribe` starts at the current head. `Resume` takes the last position
you processed. Positions start at one on each topic and keep increasing
after trimming. Persist a position only after handling its message. Call
`Next` from one goroutine per subscription. `Close` cancels an outstanding
read. The listener cancels a shared database query when its last waiting
reader leaves. If you cancel just the context passed to `Next`, you can retry.

By default each listener polls every 100 ms while readers are waiting and
reads up to 64 messages at a time. A hub can wake the reader sooner. If
several signals arrive together or one goes missing, the next read still
starts from that subscription’s cursor. Payloads are opaque bytes. Storage
defaults to plaintext. Applications own access control, serialization,
size limits, cursor storage and idempotency.

PostgreSQL serializes writers on one row per topic so a later position cannot commit ahead of an earlier one. A single BroadcastBatch locks topics in sorted order and preserves input order within each topic. Transactions issuing several individual writes should take topic locks in a consistent order. Each batch gets one database timestamp across all topics, so all its messages become eligible for trimming together. The trim page size can still split a batch. Both engines break timestamp ties by topic and then position. PostgreSQL skips locked rows, so readers must still handle gaps. SQLite serializes writes and uses a trigger to advance the head atomically. Direct writes to the message tables bypass these conventions.

SQLite keeps each batch in one statement, including batches larger than 16,383 messages. Up to 1,024 messages use ordinary parameters. Larger batches use SQLite’s built-in JSON functions to read a topic and byte offset for each message from one parameter. A second parameter holds the concatenated binary payloads. This requires an extra copy of the payloads and both parameters must fit SQLite’s configured length limit. For payloads totaling over 16 MiB, Grail keeps direct binds whenever the pairs still fit the default 32,766 variables. Size application batches for available memory. Use `go test ./cable -run '^$' -bench BenchmarkSQLiteBroadcastBatch` to measure writes inside an existing transaction.

### Several topics in one transaction

On PostgreSQL a broadcast locks its topic until the transaction ends. Two transactions
that use the same two topics in opposite orders wait for each other, and PostgreSQL ends
one of them with a deadlock (SQLSTATE `40P01`). Use one of these:

- Send them with one `BroadcastBatch`, which sorts the topics.
- Broadcast in the same order everywhere, such as by topic name.
- Broadcast last, just before the commit, so that the locks are short. This makes a
  deadlock rare, but not impossible.

`record.IsRetryable` recognizes the deadlock. Run the whole transaction again if that is
safe. SQLite has one writer at a time, so it can't happen there. See
[TestTopicOrder](messages_postgres_test.go).

## Encrypted retained messages

Construct an encrypted log with a dedicated random 32-byte key supplied by your application. Use the same configuration on the publisher and reader. Both PostgreSQL and SQLite expose `Encrypted`. The raw store remains available, so keep it out of code that should only publish encrypted messages.

```go
config, err := cable.NewEncryption(currentKey)
if err != nil {
    return err
}
log := (cable.Log{DB: pg.Wrap(pool)}).Encrypted(config)
listener := &cable.Listener{Source: log, Hub: hub}

// Publish inside an existing transaction.
_, err = (cable.Log{DB: tx}).Encrypted(config).Broadcast(ctx, topic, payload)
```

The wrapper also supports BroadcastBatch, NewWriter, Trim and cursor replay. A batch is encrypted before the database write. The asynchronous writer queues plaintext in memory until it flushes. A decryption error discards the affected read batch and leaves the subscription cursor unchanged. Other cursors in a shared poll can still receive messages.

Grail uses its own binary envelope with AES-256-GCM, a random nonce and a key identifier. Authentication binds the header and topic to the payload. The database assigns positions after encryption. A valid ciphertext can be replayed within its original topic. The envelope does not authenticate positions, timestamps or the presence of every message. Topic names, ciphertext lengths, compression flags and key identifiers remain visible. Applications still own authorization, transport security and replay handling.

The default uncompressed limit is 16 MiB per message. Configure `MaxBytes` on a copy before sharing it. Account for concurrent batches and database buffers separately. For messages over 140 bytes Grail tries zlib before encryption and keeps the smaller representation. Set `Compress = false` for writes where length could reveal sensitive content. Readers can still open previously compressed messages. Missing keys, failed authentication or unexpected plaintext return `cable.ErrDecryption`. An invalid configuration returns `cable.ErrEncryption` even on idle reads, head lookups and empty broadcast batches. Oversized payloads return `cable.ErrTooLarge`.

### Migration and rotation

Use a fresh topic when enabling encryption or switching from a different envelope format. Stop writers and drain asynchronous batches before switching topics. Start readers with a fresh cursor and reload authoritative state.

The last key passed to NewEncryption writes. Every supplied key can read. Deploy `NewEncryption(nextKey, currentKey)` everywhere, then switch to `NewEncryption(currentKey, nextKey)`. Retire the old key once no retained messages or queued writes need it. Use independent keys for separate applications and stores. Rotate before the [Go random-nonce GCM limit](https://pkg.go.dev/crypto/cipher#NewGCMWithRandomNonce) of 2³² encryptions per key across all processes, including writes that roll back.

See the [PostgreSQL and SQLite tests](encryption_test.go) and [Stockroom replay and rollback](../examples/sqlite/stock_test.go).

## Shared polling

For multiple subscribers, create one listener per database and access boundary. Keep it for the lifetime of the application. Use a connection pool. A custom reader must give every subscriber to the same topic and position the same view. Authorize each subscriber separately before subscribing and recheck access as needed.

```go
listener := &cable.Listener{Source: log, Hub: hub}
sub, err := listener.Subscribe(ctx, "room:42")
if err != nil {
    return err
}
defer sub.Close()
message, err := sub.Next(ctx)
```

Use `listener.Subscribe(ctx, topic)` for live updates. Each subscriber
starts after the current committed head. To catch up, use
`listener.Resume(topic, after)` with the last position you applied.
Pass zero to read from the beginning. `Next` checks the history and can
return `ErrGap` even if `Resume` succeeded. For a stock display,
[read the head before reloading the list](../examples/guides/web/content/live-stock.md).

Only callers waiting in `Next` participate in polling. The first waiter
starts the poller. It stops when the last waiter leaves. Each topic and
cursor pair shares a read, even when callers join an in-flight query.
PostgreSQL and SQLite read messages for up to 64 pairs per statement
with an independent `BatchSize` per pair. Custom readers and wrappers
use their own `Read` method once per pair.

For groups larger than 64 pairs, SQLite first checks up to 1,024
positions in one `json_each` query. A thousand idle topics therefore
cost one statement per poll. A cursor behind or ahead of the current
position still takes the normal read path, including gap detection
and decryption. A local wakeup arriving during the check schedules
another read even if the snapshot still shows no change.

An optional Hub wakes affected cursors on commit. PostgreSQL also wakes all cursors on reconnect. One poller serves the listener. Each waiting cursor registers directly with the Hub without a watcher goroutine. The Hub snapshots registrations under its lock and releases it before scheduling reads. The listener ignores late notifications for retired registrations, even when a new caller resumes at the same position.

The fallback interval starts when a full sweep finishes, so a slow database still gets a pause between sweeps. A notification wakes its topic immediately without resetting the fallback timer for quiet topics. A stalled database call can delay other topics on the same listener. A shared query has its own ten-second timeout and runs independently of request context values. Canceling a caller or closing its subscription releases that waiter. The last waiter for a query cancels it. Errors return from Next and callers can retry at the same position.

Payloads are copied on delivery. A slow consumer holds at most its current batch and reads more on demand. If retention overtakes it, Next reports ErrGap. One cursor's gap leaves other cursors usable. See the [fan-out and batch tests](shared_test.go) and [SQLite stock displays](../examples/sqlite/stock_test.go).

### Fan-out with lagging readers

[BenchmarkSharedFanout](fanout_test.go) resumes 32 subscriptions on
one retained PostgreSQL topic. Each reads 16 messages of 1 KiB in batches
of eight. In the second run, eight readers start at different older
positions and pause after one delivery until the other 24 finish.
Every reader checks positions and mutates its own payload copy.

| Per 512 deliveries | Same position | Eight lagging |
| --- | ---: | ---: |
| Elapsed | 229 µs | 454 µs |
| SQL queries | 3.30 | 5.84 |
| Cursors read | 3.30 | 18.57 |
| Go heap bytes allocated | 611,270 | 768,156 |

Medians of three one-second runs with Go 1.27.3 and PostgreSQL 18.7 on
an Apple M5 Pro over a local socket. Scheduling determines which reads
coalesce. Different positions can share a query through independent
index seeks. Solid Cable posts callbacks from its channel listener to
an executor. Grail lets each reader pull from its own position. The
measurement includes subscription setup and catch-up, excluding socket
writes to browsers and time spent waiting for a new broadcast.

## Batching and retention

Broadcast and BroadcastBatch run on the supplied connection or transaction. For asynchronous publication, NewWriter accepts a pool-backed store and WriterOptions. Enqueue copies the payload into memory and can return ErrFull or ErrStopped. With an EncryptedLog, Enqueue rejects oversized payloads with ErrTooLarge before batching. Process failure can lose a queued message. Defaults are 256 queued messages, four per batch, a one-millisecond collection window and ten-second database timeouts. Close drains accepted messages. OnError receives asynchronous failures and Close returns the first one. The writer does not retry failed batches.

Use `log.Trim(ctx, before, limit)` for an exclusive cutoff, including times between two stored timestamps. For elapsed retention, use `log.TrimOlderThan(ctx, 24*time.Hour, 500)`. Both native stores and their encrypted wrappers measure a positive age on the database clock within the delete statement. A message expires only when its measured age strictly exceeds retention. PostgreSQL measures whole microseconds and SQLite whole milliseconds. At one tick of retention a one-tick-old message survives. At any shorter positive retention it expires. PostgreSQL skips locked rows.

`WriterOptions.Retention` enables background trimming proportional to successful writes with a default trim batch of 100. It is disabled by default. From the first Close, remaining writes and trims share one final database timeout. After that deadline the writer reports unfinished batches and skips maintenance. Canceling a Close wait leaves the drain running. Call Close again to retrieve its result. Stores must honor context cancellation. The writer uses `TrimOlderThan` when available. A custom store implementing only `BatchStore` receives a cutoff based on the writer's clock. For low-volume topics or strict retention schedules, call the trim method periodically as well.

Topic heads remain after the payloads are gone. Direct and shared reads return ErrGap with no messages if the cursor is ahead of the head or any position in the requested page through the committed head is missing. A gap beyond the page leaves that page readable. The [retention tests](retention_test.go) exercise every subset of four messages on both engines. To recover, subscribe first and reload authoritative state, accounting for messages overlapping that reload.

Budget one head row per distinct topic ever published. Deleting a head
resets its position. A returning reader can then silently miss a broadcast. Keep the head
for as long as the topic could be used again. For [remote disconnects](../actioncable/README.md),
choose a stable user identity when all their sessions should close together.
Session-specific disconnects cost one head per targeted session.

## Reference coverage

The local Action Cable PostgreSQL adapter and subscriber map inform listener ownership and readiness. Solid Cable's message model, batched broadcaster, trimming and trim job inform the retained stream. Grail uses explicit per-topic cursors and a bounded in-memory writer. Solid Cable’s Listener and Action Cable’s SubscriberMap inform shared polling. Solid Cable’s message encryption concern and Rails Active Record encryption inform compression and key selection. The separate [Action Cable server](../actioncable/README.md) implements the JSON WebSocket protocol and channel lifecycle.
