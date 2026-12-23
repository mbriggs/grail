# Correctness in Grail

This guide explains how to verify the [design principles](DESIGN.md#correctness) in practice. Record demonstrated behavior and remaining gaps in [coverage](VERIFICATION_MATRIX.md).

For each critical operation, state what must remain true when it succeeds,
fails, retries or stops halfway through. Put the check as close as possible
to the state change. Prefer a database constraint for a rule shared by
concurrent writers. Keep the decision separate from I/O when that makes
the rule easier to see and test.

## Evidence for a change

1. Write the observable contract and identify who owns the state. Include
   the point at which a caller can safely act on the result. An unknown
   commit outcome must stay unknown.
2. Choose an independent way to predict results. Enumerate small state
   spaces, generate histories for larger ones and control competing
   operations with barriers. Run the same histories against real adapters
   wherever they promise the same behavior. For a PostgreSQL lock race,
   [WaitForBlock](internal/testdb/block.go) checks that the intended holder
   blocks the competing backend before the test releases the lock.
3. Exercise failure paths. Reproduce a defect before fixing it or check that
   a deliberately broken implementation fails the test. Keep the smallest
   reproducer, seed or schedule in the package tests.
4. Record the bounds. A finite model covers its specified transitions.
   A race run checks the schedules it observed. A Rails comparison covers
   the cases exercised against that checkout. Record skipped dependencies
   when reporting results.

When a concurrent protocol needs formal verification, specify its state,
allowed transitions, safety properties and progress assumptions. Check
bounded interleavings and replay counterexamples in the implementation.
Document which real operations correspond to each transition and which
failures the model omits. The [protocol studies](docs/formal.md) include
replay commands and examples of what the Go tests caught independently.

## Verifying views

Use three observations for the same input. Compare output bytes for
escaping, inspect the browser's parsed DOM, then submit the controls
through real middleware and check the durable result. For example, a
nested form can strand a method override or token on the wrong form.
Check the control's form owner and the actual request. Exercise conditional
attributes, unsafe URL schemes, SVG and MathML, title, textarea, script
and style contexts, and template content inside a Turbo Stream.

- **Block boundaries.** Compare against hand-written html/template
  fixtures. A separately compiled body returning template.HTML needs
  its own checks. Try unbalanced tags, a changed parser context, and
  blocks in attributes, loops and alternate branches. Reject unsupported
  contexts before output. Test ignored callback errors and skipped and
  repeated bodies. Probe retained and concurrent calls under the race
  detector. D42 requires synchronous use. Record what the renderer can
  detect and what remains the helper author's responsibility.
- **Atomic responses.** Inject errors and panics in actions, helpers,
  nested partials and layouts. A failed buffered render must leak no
  partial bytes, success status, Location, proposed session or flash
  cookie, or named content into the next render. Test direct streams
  separately after the first flush. On rejected edits (422 or 409),
  assert no mutation, queued job or broadcast. Redisplay safe malformed
  input and search the response for submitted secrets.
- **Cache isolation.** Vary viewer, permissions, order and template
  revision. Compare hits and misses to uncached output for that viewer.
  Keep tokens and private controls out of shared entries. Verify named
  content behavior on a hit and invalidate when nested templates change.
- **Reload.** Pause a render between page, partial and layout using
  barriers. Publish a second version and finish both requests. Each must
  see one coherent version. Fail a reload, serve the last good set, then
  fix the source and check recovery and original file diagnostics.

### Rails fixtures and rendering costs

Record the Rails commit, loaded defaults and effective values. At
`72fd525d9c`, Rails application `load_defaults "8.2"` sets
`action_dispatch.strict_accept_header = true` and
`action_controller.forgery_protection_verification_strategy = :header_only`.
Standalone modules start with false and `:header_or_legacy_token`.
Run token comparisons with the latter strategy explicitly enabled and
test header-only behavior separately. Pin `action_view.default_enforce_utf8`
to false and `action_view.button_to_generates_button_tag` to true for
the 8.2 profile. Record intentional differences in the ledger.

```sh
go test ./examples/store/web/controllers -run '^$' -bench '^BenchmarkEditorBlock$' -benchmem -count=5
go test ./examples/campfire/web -run '^$' -bench '^Benchmark(MessagePages|MessageDelivery)$' -benchmem -count=5
```

Campfire measures a plain post and a signed mention with 1, 32 and 128
subscribers. Each reader has a separate session and must receive the
publisher’s rendered bytes. Compare SQL calls during publication and
delivery separately. Readers can share a log read when they overlap.
Each reader still needs an access check. Timings end at the channel
callback and exclude socket writes and browser rendering.

Check that each benchmark ran. Compare identical pages and audience
sizes, count queries and allocations, and report cold validation and
warm rendering separately. Measure edit-to-browser latency, concurrent
tail latency and retained memory separately from Go loop timings.

## Examples and limits

These examples illustrate verification techniques. Consult the
[coverage ledger](VERIFICATION_MATRIX.md) for evidence by capability and the
[view plan](docs/roadmap.md#evidence-required-for-the-view-layer)
for checks still to implement.

| Contract | Executable evidence | Remaining boundary |
| --- | --- | --- |
| A peer that ignores WebSocket close cannot hold up server drain | [Socket checks](actioncable/server_test.go) exercise a non-reading peer, normal close codes and literal origin checks | Application cleanup hooks must still return |
| Stopping a session suppresses late replies and revoking a stream interrupts waiting producers | [Socket interruptions](actioncable/interruption_test.go) exercise four callback boundaries, failed cleanup and cancellation after the peer sees welcome but before the server write returns. [Virtual time](actioncable/disconnect_test.go) checks cancellation while the writer is unavailable. | Frames already handed to the socket, network failure during disconnect |
| SQLite joins preserve predicates and matching rows | [SQLite execution](arel/sqlite_execution_test.go) checks joins, literal patterns, UPDATE RETURNING and rejected syntax | Arbitrary nested projections |
| SQLite timestamp equality and range boundaries agree with writes | [Arel](arel/sqlite_execution_test.go) walks seven instants one row at a time from a native default. [SQLite inventory](examples/sqlite/timestamp_boundary_test.go) checks a generated predicate after an explicit touch with the shared SQLite driver. | Mixed legacy encodings |
| SQLite DATE columns preserve the caller’s day across UTC midnight | [Arel](arel/sqlite_execution_test.go) checks direct and expression predicates, aggregates and priority ordering in two zones. [Generated models](recordgen/testdata/sqlite_test.go) check raw stored values, date primary keys and equality after a touch. | Untyped SQL, arbitrary function results and legacy timestamps stored in DATE columns |
| Generated records type-check and expose the requested columns | [Schema graphs](recordgen/graph_test.go) run both engines and generation modes, check deterministic source and field nullability with Go types, and run Go vet on isolated ID-only and connected packages. | At most four tables with integer keys, acyclic references, indexes, defaults, timestamps and PostgreSQL enums. |
| Compiled reads, existence checks and writes agree with row membership | [Statement trees](arel/statement_tree_test.go) execute 256 cases on each engine and compare six rows against a bit set. Fuzzing executes SQLite and checks both compilers for contiguous slots and empty output on build errors. | Bounded predicates, membership subqueries, ordering, pagination, updates and deletes on an integer table. |
| Composite cursor bounds select the expected rows in both directions | [512 database checks](arel/batch_bound_test.go) compare PostgreSQL and SQLite results to a three-bit rank model for every direction, pivot and inclusive or exclusive endpoint. | Non-null integers. The planner still chooses the access path. |
| Batch walks check all page shapes before calling user code | [1,512 compiler comparisons](record/batch_test.go) and boundary cases in [Stockroom](examples/store/batches_test.go) and [SQLite](examples/sqlite/batches_test.go) | Assumes native driver limits. The visitor owns any additional filters and assignments. |
| SQLite recovers after a page limit rejects a WAL write | [Capacity test](record/sqlite/transaction_test.go) forces SQLITE_FULL, checks that no commit callback runs, retries on the pool and truncates the WAL without retaining partial rows. | Physical disk exhaustion during checkpoint |
| SQLite rejects closed scopes, failed savepoint cleanup and invalid cursor boundaries | [Savepoint checks](record/sqlite/transaction_test.go) verify the surviving parent row and prevent autocommit writes on nested and outer handles after an SQLite conflict rollback. [Key checks](record/sqlite/key_test.go) cover NULL cursors and mutable BLOBs across explicit touches and deletes. | Custom key types and concurrent handle use |
| Callback failures respect transaction boundaries | [Two PostgreSQL sessions](job/callback_producer_test.go) force a repeatable-read conflict after both inserts, then retry immediately. [Member resolution](job/batch_progress_test.go) injects a callback deadlock after completion, failure or deletion and checks the next holder. | The deadlock test injects the SQLSTATE. It does not model the lock graph. |
| Duplicate owners reach the same nested graph through the first owner | [PostgreSQL](recordgen/testdata/association_test.go) and [SQLite](examples/sqlite/associations_test.go) check inverse addresses, nested results and bind counts. | Shared graph identity depends on keeping the loaded slice in place. |
| Direct association updates and deletes respect ownership | [Both engines and Rails](record/pg/association_writes_test.go) retain the declared filter, caller predicate and owner. [PostgreSQL](examples/store/lookup_test.go) waits for a blocked writer before committing or rolling back a transfer, including grouped pages with and without joins. It covers allowed and disallowed destinations with an ID subquery as a negative control. [Mixed predicates](arel/persistence_test.go) compare grouped page selection with the write filter, including NULLs and joined operands on either side of a comparison. [SQLite](examples/sqlite/bulk_test.go) transfers between statements. [Generated keys](recordgen/testdata/sqlite_test.go) exercise affinity, collation and mutable binary keys. | Group aggregates, joins and permissions outside direct row comparisons still depend on the snapshot. |
| A unique child index must establish uniqueness under the association comparison | [SQLite generated code](recordgen/sqlite_test.go) loads both numeric and case variants and rejects link writes until an index matches both parents. [PostgreSQL](recordgen/association_test.go) distinguishes deterministic reordering from a custom operator class. | Conservative inference can leave a safe association plural. Custom operator equivalence is not inferred. |
| A link delete never removes multiple matches | [SQLite inventory](examples/sqlite/associations_test.go) drops the pair index and exercises the pool, native and managed transaction paths. [PostgreSQL links](recordgen/testdata/association_test.go) assert SQLSTATE 21000. | Other writers changing the schema or bypassing the generated API |
| Keyed updates and counter deltas respect optimistic locking | [Counter histories](record/pg/counter_history_test.go) vary write order, version offsets, savepoint rollback and outer abort on both engines. A stale final touch must roll back prior writes. | Raw SQL |
| An explicit touch checks the version after an upsert | [Upsert histories](record/pg/counter_history_test.go) exercise conflict updates, filtered conflicts and savepoints on both engines. [Stockroom](examples/store/bulk_test.go) conflicts on a partial index without supplying the primary key. [SQLite](examples/sqlite/bulk_test.go) updates one row twice. | Key reuse and direct execution of built statements |
| Large SQLite broadcasts commit all topic positions together | [A trigger aborts the last of 16,386 inserts](cable/messages_test.go), then a retry checks every binary payload and position. [Encrypted stock replay](examples/sqlite/stock_test.go) covers outer rollback and commit. | The packed input requires SQLite JSON support and space for a contiguous payload buffer. |
| Oversized encrypted messages leave valid neighbors intact | [Writer tests](cable/encryption_test.go) enqueue three messages and read the two accepted messages in order from both engines. | Storage failures after enqueue |
| Writes and hooks follow the enclosing transaction outcome | [Transaction histories](record/pg/history_test.go) compare stored rows and ordered callbacks to an ancestry model across all 16 rejection masks for a four-scope tree. PostgreSQL also runs 16 server-error cases. [Dropped replies](record/pg/commit_reply_test.go) suppress callbacks after either server outcome. | Partial writes, mid-command cancellation and arbitrary nesting |
| Forward, rollback, redo and target runs select versions in order without changing the input history | [Planner model](migrate/plan_test.go) checks 64 histories of six sparse versions, seven step counts for three operations and seven targets against a bit set | SQL execution and missing files |
| Missing files cannot redirect a migration to another version | [1,950 missing-file comparisons](migrate/plan_test.go) cover all eight operations. [PostgreSQL and SQLite](migrate/preflight_test.go) exercise repeated targets across gaps. | Four versions in the missing-file model. A present script can still contain invalid SQL. |
| A mismatched environment stops a multi-database migration before bookkeeping writes | [PostgreSQL preflight tests](migrate/preflight_test.go) check both database orders, an incomplete metadata schema and retry after refusal. | Separate commits after preflight. External writers can bypass advisory locks. |
| Killing a migration process before or after commit preserves the matching journal and rows | [SQLite](migrate/crash_test.go) and [PostgreSQL](migrate/crash_postgres_test.go) pause after a write inside the transaction and again in a separate run at the first progress write after commit. The parent kills the process, inspects the database, then restarts twice. | Transactional scripts only. The database host stays up. |
| A migration outside a transaction must finish before recording success | [Boundary tests](migrate/boundary_test.go) exercise a dangling PostgreSQL transaction, failed SQLite initialization and a snapshot round trip | Previously committed SQL cannot be undone |
| Planning SQLite migrations leaves the writer slot free and stale plans cannot apply over changed history | [Two-connection tests](migrate/sqlite_test.go) hold a writer in WAL and DELETE modes and inject a committed migration in another scope during file reads. [CLI test](cmd/grail/sqlite_test.go) preserves a pending snapshot until prepare. | History comparison detects version changes. It cannot detect out-of-band schema edits with unchanged versions. |
| Copying a SQLite rebuild preserves referencing rows | [Database regression](migrate/sqlite_test.go) and [header fuzzing](migrate/files_test.go) | Arbitrary migration SQL |
| A claim sees the latest checkpoint and only the current owner can advance it | [Lease histories](job/claim_history_test.go) cover all 64 sequences of three transitions drawn from checkpoint, automatic retry, manual replay and expiry. A volatile PostgreSQL function inserts zero to three replays between snapshot and claim. A token mismatch must roll back the claim. | Longer histories, network failure at commit and external side effects |
| A transactional pause commits the page and cursor together | [Pause boundaries](job/pause_test.go) cover 32 combinations of cursor and handler wrapping, singleton joins and a joined failure. Both runners check what hooks, delays and parked failures see at the resumption limit. | External work cannot roll back with the page |
| SQLite replaces only the worker that lost its registration | [Worker replacement](job/supervisor_sqlite_test.go) advances a virtual clock to immediately before the heartbeat, the renewal itself and the end of the restart delay. An injected cleanup failure leaves a row for pruning. | One supervisor, two workers, real SQLite. |
| Only confirmed renewals extend ownership | [Virtual time and shutdown tests](job/heartbeat_test.go) cover all 16 four-beat success and outage combinations followed by token loss, sustained outages, delayed starts, handler unwind and PostgreSQL claim release. TestHeartbeatLockExpiry uses pg_blocking_pids to prove both a claim and registration renewal wait before expiry, then checks locked recovery, pruning and takeover after the deadline | Driver cancellation latency, process death and remote side effects |
| Queue clears lock in admission order and preserve concurrent claims and retries | [12 two-session schedules](job/clear_contention_test.go) reverse heap order, observe a real lock wait and probe later admissions before resolving the worker transaction. | One worker and one administrator under Read Committed. Other operations can acquire locks in different orders. |
| A locked reservation cannot consume the last place on a recovery page | [Nine two-session lock schedules and a three-slot shared group](job/expiry_history_test.go) check ownership, promotion events, retained locks and live leases. | One contended key. Long runs of locked keys can increase work per page. |
| Contended admission allows independent jobs to proceed | [48 lock schedules and same-key callbacks](job/admission_history_test.go), [upgrade and downgrade with pending work](job/admission_test.go) | [Generic plan checks](job/dispatch_plan_test.go) use a fixed backlog. Sustained fairness remains open. |
| A slow cache claim rechecks its token before loading | [Delayed lease tests](cache/lease_delay_test.go) hold PostgreSQL inserts through commit and rollback, replace an acknowledged claim on another connection, and exhaust a SQLite pool for two virtual lease durations. | The renewal response can itself be delayed. Loaders can outlast leases. |
| Cache waiters back off after a lost claim and forget misses after publication | [Virtual time](cache/wait_test.go) checks eight attempts and cancellation during repeated takeovers. [PostgreSQL interleavings](cache/local_test.go) place a negative read inside a lease wait and a forced refresh inside an outstanding read. | No fairness guarantee under continuous contention. External writes can still be hidden by unrelated request-local hits. |
| Expired memory entries give up space before live entries | [80 virtual-time cases](cache/memory_test.go) cross each expiry mask for four keys with each possible single read or no read. A second sweep checks deadline tracking. [Rate limit tests](web/limit_test.go) mix short burst counters and long login windows. | Equal-size entries in the model. Live keys still compete within the budget. |
| SQLite bulk reads can use a committed WAL snapshot during maintenance | [Two pools](cache/sqlite_test.go) check plain and versioned reads with zero busy timeout before and after a delete commits. [Inventory](examples/sqlite/sheet_test.go) serves warm label sheets during an uncommitted delete on single and sharded stores. | Requires separate connections and a driver that honors read-only transaction options. Cold misses still require a writer. |
| Maintenance respects cache bounds and cancellation | [Virtual-time SQLite maintenance](cache/sqlite_test.go) checks initial and periodic sweeps. [Lifetime tests](cache/lifetime_test.go) compare TTL, age and lease combinations across both engines. [Query plans](cache/expiry_plan_test.go) check a fresh namespace and [competing PostgreSQL sweepers](cache/entries_test.go) check rollback and lock skipping. | Crashes during eviction |
| A conflicting PostgreSQL counter write respects expiry while blocked | [Two connections](cache/postgres_test.go) confirm the lock wait with pg_blocking_pids, expire the first writer's row before commit, then check the stored count and deadline after increment, conditional initialization and replacement. | A fresh insert following a competing rollback still uses statement time. |
| Conditional cache writes can replace a value that expired while waiting | [Delayed writes](cache/lease_delay_test.go) exhaust the SQLite pool for two virtual minutes and force a PostgreSQL conflict across connections. A live replacement survives a competing revision. PostgreSQL Fetch also claims the expired value without entering the lease wait loop. | The SQLite test controls pool delay. PostgreSQL inserts after a competing rollback use statement time. |
| SQLite cache reads include pool waits in the elapsed lifetime | [Seven concurrent readers](cache/lease_delay_test.go) start before expiry. Virtual time advances to the exact deadline before the only connection becomes available. Single, bulk, local, fetch, counter, existence and statistics reads agree. | SQLite can still wait on a file lock after binding the clock. |
| SQLite pool waits preserve relative write lifetimes and respect absolute deadlines | [Six queued writes](cache/lease_delay_test.go) wait one virtual minute. Set and Fetch publish for another minute, an expired import fails to insert and all three pruning paths remove eligible rows. [Query plans](cache/expiry_plan_test.go) check the TTL and age indexes. | The same suite holds a separate WAL writer through SetMulti and SetVersions and checks the full batch TTL at unlock. A file lock wait can still consume the TTL of Set and Fetch. |
| Subscribers share delivery and can cancel | [Shared polling](cable/shared_test.go) | Network partitions and revocation races |
| Replay starts after the saved position, including any delivered but unsaved message | [PostgreSQL and SQLite replay](cable/shared_test.go) switches from a direct reader to a shared listener mid-page, appends while catching up and checks 1,031 positions through the last signed 64-bit value. A further batch fails atomically. | The application owns cursor durability and idempotency. A browser reconnect needs its own recovery policy. |
| Text extracted for search preserves visible word boundaries | [Action Text comparisons](richtext/plain_text_test.go) check formatting. [TestRichMessageText](examples/campfire/web/searches_test.go) compares nested lists, quotes and an edited caption with the stored SQLite index. [Fuzzing](richtext/content_test.go) checks the tag and attribute policy after HTML5 parsing. | The text comparison covers allowed markup. Inline attachment visibility needs separate checks. |
| A reconnect preserves reading position across a gap longer than a page | [Missed messages](examples/campfire/web/testdata/missed.mjs) checks 45 and 85 posts and deletion of the first visible post. [Catch-up](examples/campfire/web/testdata/catch-up.mjs) checks scroll anchoring at two viewport widths. [Tied timestamps](examples/campfire/chat/permalink_test.go) check the centered window among 4,001 simultaneous posts. [Room queries](examples/campfire/web/history_test.go) include the session and transaction boundaries. | Chromium requires GRAIL_PLAYWRIGHT. A missing permalink anchor falls back to the latest page. |
| Resource declarations select the intended action | [26 requests](web/routes_test.go) cover singleton, nested, scoped and overlapping routes. The live comparison checks the same requests against Rails Journey. | Arbitrary declaration order, optional formats and route constraints |
| A failed room form preserves the draft without changing permissions | [Submission tests](examples/campfire/web/room_forms_test.go) inspect returned controls and check persisted room state. | Other forms and concurrent changes to eligible members |
| Only committed visibility changes invalidate a member’s sidebar | [Rollback](examples/campfire/chat/involvement_test.go) checks the topic position inside and outside the transaction. [Concurrent writers](examples/campfire/web/involvements_test.go) request the same change and publish one refresh. | The log position establishes publication. Delivery to a disconnected client needs a separate check. |
| A canceled TLS handshake releases the caller and its socket | A [silent TCP peer](internal/testcases/tls.go) waits for a ClientHello from [public HTTP](publichttp/cancellation_test.go), [push delivery](webpush/cancellation_test.go) or [SMTP](mailer/cancellation_test.go), then checks for EOF on cancellation | A canceled push can retire idle connections sharing its provider address. |
| An incomplete commit reply leaves the outcome unknown to callbacks | [PostgreSQL recovery](record/pg/transport_test.go) stalls or truncates a real reply, checks the durable write and makes a second query through the same one-slot pool. Server lock and statement timeouts also check rollback. | The server remains available. |
| HTTP handlers and application connections can drain together | [Server test](web/server_test.go) | Shutdown hooks must honor their deadline |

## Running the checks

Verification runs locally. Install the Go version in go.mod and put PostgreSQL
client and server tools on PATH. The runner starts a disposable socket-only
cluster unless you set `GRAIL_TEST_URL`. Use a dedicated test database.

| Command | Scope |
| --- | --- |
| `bin/verify` or `bin/verify fast` | Run the [contract suites](tools/testlog/contracts.txt) while editing, and reject functions too complex to meet the [CRAP ceiling](#crap-ceiling) at any coverage. |
| `bin/verify full` | Before committing, run shuffled race tests across the workspace, coverage, static checks, driver isolation checks, cross-builds, benchmark smoke and short fuzz runs. |
| `bin/verify deep` | Run bench and controls serially, then Linux soaks alongside bounded host checks, then the PostgreSQL matrix alongside race seed replay and longer fuzz runs. |
| `bin/verify release` | Start from a clean checkout. Check a cold Linux module cache, two-hour soak, PostgreSQL matrix and 100-table compile. Read the dated JSON result in the repository root. |

For optional overnight exploration, run `bin/verify discovery` with Docker or
Podman and local PostgreSQL binaries available. The four regular tiers keep
their existing budgets. Discovery runs three workloads in parallel.

* Replay fuzz seeds under the race detector, then fuzz each compiled target
  for `GRAIL_FUZZTIME=30m` with `GRAIL_FUZZ_JOBS=4` concurrent targets.
* Split `GRAIL_SIM_RUNS=100000` distinct seeds across the contract tests
  ending in `Schedule`. Two workers run race-enabled batches of at most 250
  on the host with twice the usual operation count. Existing model commands
  include transaction aborts, migration failures, cancellation and retries.
  Set `GRAIL_SIM_SEED` to fix the first seed. For one failing seed, run
  `GRAIL_SIM_SEED=123 GRAIL_SIM_RUNS=1 bin/verify schedules` to exercise
  every model with the longer trace.
* Soak both example apps on Linux with and without the race detector for
  `GRAIL_SOAK=6h`. The overall run continues until all workloads finish.

For a short check use `GRAIL_FUZZTIME=10s GRAIL_SIM_RUNS=90 GRAIL_SOAK=15s bin/verify discovery`.
If a target spends the entire short budget replaying cached seeds and exits
successfully without reporting executions, the verifier gives it one minute
to reach mutations. A failing test still stops that target immediately.
Budgets under a minute skip input minimization, which can otherwise use the
whole run. Fuzz a failing input for longer to minimize it.
The summary and timing history link to a persistent `metrics_dir` beside
the history file. Each target's JSONL captures Go's execution count, new
interesting inputs and corpus size over time. Use these as signals of
coverage growth. Go's progress output does not measure statement coverage.
Model files record seed ranges and batch outcomes. The two soak directories
contain per-app samples every 300 rounds and at completion, including
window p99 latency in microseconds, memory in bytes, goroutines and open
descriptors. Compare late samples with early ones before changing budgets.

Use `bin/verify postgres`, `upgrade`, `formal`, `browsers`, `guides`, `drivers`,
`controls`, `bench`, `soak` or `fuzz` to isolate a slice. Progress and failure tails go to stderr.
Stdout contains one JSON object with elapsed time, slice results and replay
commands. On failure, `log_dir` contains the retained logs and available
coverage, server or trace artifacts. Failed Linux slices keep their inner logs under `containers/`. Use `bin/verify deep-fuzz` to repeat both the race seed replay and three-minute fuzz runs.

Local runs share a per-user lock across worktrees. While another run is active,
the verifier prints `WAIT` once a minute. `fast` stays available. Timings start
after the wait. At most two PostgreSQL majors run together.

Each invocation appends one JSON line to `~/.local/state/grail/verify.jsonl`
or `$XDG_STATE_HOME/grail/verify.jsonl`. Set `GRAIL_VERIFY_HISTORY` to choose
a different file. Each line records the UTC start time, platform, Go version,
build revision when available, dirty state, and total and per-slice milliseconds.
The static slice includes `check_ms` for each command. Fast, coverage and report
include `package_ms` from Go's package completion events. Packages run in
parallel, so their times overlap and exclude compilation.
Use `GRAIL_VERIFY_LINUX=1 bin/verify soak` to repeat the Linux soak locally.
Compare successful runs on the same platform before changing a budget.

```sh
jq -r 'select(.tier=="full" and .passed) | [.started_at,.revision,.elapsed_ms,.slice_ms.static] | @tsv' "${XDG_STATE_HOME:-$HOME/.local/state}/grail/verify.jsonl"
```

The [verification
matrix](VERIFICATION_MATRIX.md) explains the evidence for each gate.

`bin/verify controls` checks the original test,
then substitutes one source change with `go test -overlay` and requires
the expected failure message. Replay schedules by setting
`GRAIL_SIM_SEED` to the value printed by a failing test and `GRAIL_SIM_RUNS=1`.
The record, cache, cable, Action Cable, migration, Campfire and job capacity models
replay shorter schedules to isolate the same failure. The lease test prints
its full trace.

The local database matrix splits 1,000 seeds for each model across the four
server versions. Set `GRAIL_SIM_RUNS` to advance through consecutive seeds.
Record, cable, cache and migrations exercise SQLite and PostgreSQL. The
[migration model](migrate/schedule_test.go) checks the version set, SQL effects
and number of committed scripts after every step, including cancellations,
constraint failures and lost progress writes. The [stream model](actioncable/schedule_test.go)
holds back acknowledgments while two clients switch, revoke and reconnect.
[Campfire](examples/campfire/chat/schedule_test.go) checks room grants,
account state, queued removals and disconnect messages across edits and rollbacks.
The [job capacity model](job/capacity_schedule_test.go) checks both engines
after every enqueue, completion, failure and retry while limits change.
The lease schedule exercises PostgreSQL.

Point `GRAIL_TEST_URL` at a test server and run both builds.

```sh
for race in false true; do
  GRAIL_SOAK=15m go test -race="$race" -tags=soak -timeout=25m -count=1 -v \
    -run '^TestSoak$' ./examples/campfire/web ./examples/store/web || exit 1
done
```

Store serves product pages while a transactional worker refreshes and
prunes cached entries. Campfire handles authenticated reads, avatar uploads,
socket reconnects, typing events, queue polling and cable trimming. Both
applications kill a worker mid-transaction during warmup and every 3,000
rounds. The surviving worker must complete the job without a partial cache
write or duplicate broadcast. The tests reject unhandled reports and check
p99 latency, retained rows, goroutines and descriptors. At four seconds, a slow
round logs the unfinished operations and goroutine stacks. At five seconds,
the round fails and reports any earlier task errors. Both builds limit
live heap growth to 32 MiB and Go runtime memory growth to 256 MiB after
warmup. Linux measures resident memory in both builds and enforces the
256 MiB growth limit on the ordinary binary. This keeps the race
detector’s shadow memory out of the application budget. Deep runs last
15 minutes and releases run both builds for two hours.

[Worker recovery](job/crash_test.go) runs on every full check against both
databases. A [child process](internal/testcases/crash.go) reports when it
has claimed a job, written a receipt inside a transaction, or committed
the receipt and acknowledgement. The parent kills it at that point and
checks redelivery and the final receipt count. The tests advance abandoned
lease deadlines explicitly. They do not simulate a database power loss.

[Campfire import recovery](examples/campfire/chat/import_crash_test.go)
kills the worker during a message insert, archive deletion or queue
acknowledgement. The test verifies the lease before advancing its deadline,
then checks the restored messages, file, authors, reactions and queue.

[Disk upload recovery](storage/crash_test.go) kills a publisher after its
first write. The parent verifies the incomplete bytes exist only in a
staging file, retries publication under the same key and checks that the
sweeper removes the abandoned file only once it reaches the cutoff.

Run `bin/verify upgrade` from a checkout containing both pinned commits.
The first run creates missing detached worktrees at
`../grail-upgrade-prior` (N-2) and `../grail-upgrade-n1` (N-1).
Set `GRAIL_N2` and `GRAIL_N1` to choose other paths. Existing directories
must be clean checkouts at the expected revisions. The runner never resets them.
The [runner](tools/verify/upgrade.go) checks the pinned revisions and verifies
ancestor writes, overlapping readers and writers, and final cutover on both engines.

The [driver test](record/sqlite/testdata/drivers) has its own module so
the alternative SQLite driver stays out of application dependencies.
Run `bin/verify drivers` to require both drivers under the race detector.
The test pins a reader while a second writer commits, checks that a
truncate checkpoint stays blocked until the reader finishes, and verifies
that a read-only connection can write again after it returns to the pool.

[Linux CI](.github/workflows/verify.yml) runs `coverage`, `static` and `controls`
in parallel on pull requests and pushes to main. Failed jobs print the full
verification logs. Run the other full checks locally.

Coverage compares the Go files selected for scoring before testing and after
scoring. If the files differ, rerun in a stable worktree. Edits reverted
between those checks can go undetected.

Full verification needs golangci-lint v2.16.0, govulncheck v1.11.0,
ffmpeg and ffprobe on PATH. The [same lint rules](.golangci.yml)
apply to the framework and all four example modules, including unchanged
files. The [fixed layouts](tools/testlog/layouts.txt) preserve positional
literals and serialized formats. The verification contract checks their
field order independently of lint. Field alignment suggestions are disabled
across the workspace. The additional tagged lint pass covers the packages
with soak, editloop, starterlint or pooltest files.

Full verification runs `go mod tidy -diff` to check the module
and populate the download cache. [TestReleasedShop](cmd/grail/release_test.go)
requires a Git checkout and PostgreSQL. It packages tracked files and non-ignored untracked files selected by
`git ls-files`. Child Go commands use
`-trimpath`, a private module cache and file proxies for synthetic releases
and cached dependencies. Checksum database lookup is disabled only in those
offline children. With `GRAIL_TEST_URL` set, replay with
`go test ./cmd/grail -run '^TestReleasedShop$'`. See [limits](docs/archive/COVERAGE-HISTORY.md#public-imports).

`bin/verify fuzz` [lists compiled targets](tools/testlog/fuzz.go).
Each target needs a nonempty Go corpus in `testdata/fuzz/<Name>` and
at least one execution after warmup. Use `GRAIL_FUZZ_JOBS` for concurrent
targets and `GRAIL_FUZZ_PARALLEL` for workers per target.

Ordinary runs reject unexpected skips. Optional reference checks must
identify an absent dependency through the test event stream.
`bin/verify external` runs all packages with the race
detector and rejects skipped tests and skipped packages. Go also emits a
package skip for directories with no test files. The checker distinguishes
these by Go's `[no test files]` diagnostic. The [live comparison inventory](tools/testlog/discover.go)
follows calls from each test to local helpers, `testcases.Reference` and
`testcases.RailsFixture`. Mark tests that should run on all three engines
with a `// grail:cross` comment above the test function. The runner rejects
missing and unlisted comparisons. A dependency used in several subtests
counts once per passing top-level test per run. The inventory test checks
names against the Go sources and enforces [independent minimum counts](tools/testlog/reference.go).
The external run also requires each named target in the [Campfire
comparison list](tools/testlog/testdata/campfire-reference.txt) to pass on
every run. Without Playwright it excludes only the browser targets.

Locally, set `GRAIL_PLAYWRIGHT` to the playwright-core
package directory to include Chrome. Install the Trix version pinned in
Rails' yarn.lock beside it with
`npm install --ignore-scripts --no-save playwright-core@1.65.1 trix@2.0.5 axe-core@4.10.3`.
Set `GRAIL_AXE` to the absolute path of `node_modules/axe-core/axe.min.js`
for the Guides accessibility scan. The full external run requires it.
Run `GRAIL_BROWSER_ENGINE=webkit bin/verify browsers` for the smaller
cross-engine suite. It also accepts `firefox` and `chromium`. The browser tier
shares a local Playwright server per engine. With Playwright configured,
`external` shares Chromium across packages. Each script connects separately
and owns its contexts. Direct test runs and scripts with custom launch
options start their own browsers. Install
the selected engine with `node_modules/.bin/playwright-core install webkit`,
substituting the engine name. For bundled Chromium, set
`GRAIL_BROWSER_CHANNEL=chromium`. Point `GRAIL_RAILS_ROOT` at Rails
for the WebSocket client. The suite exercises real HTTPS cookies, form
submission, rich text, socket revocation, Campfire login and media, and
the Guides accessibility scan. Skips and missing live dependencies fail.

Run `bin/verify guides` after changing a scaffold or a guide. It follows every
command and edit in the guides on both engines and needs only
`GRAIL_PLAYWRIGHT`. [CI](.github/workflows/verify.yml) runs it on each pull request.

Use FFmpeg with tile grid support for HEIC and AVIF. The [Campfire media test](examples/campfire/web/testdata/media.mjs) also needs
`ffmpeg` with libx264 and `ffprobe` on PATH.
The [gallery form](examples/sqlite/testdata/gallery_form.mjs) uses Trix from
that directory's sibling package. Without `GRAIL_PLAYWRIGHT`, the command excludes
`TestBrowser*` and `TestLiveBrowsers`. With Playwright, each test that uses both
Rails and a browser must report both dependencies. [TestNewApp](cmd/grail/new_test.go)
also runs a browser subtest inside each generated shop when Playwright
is configured, checks its pass line and rejects skips in both the initial
and edited shop's child test output.
Use the [locked gems](tools/reference/Gemfile.lock). Run
`BUNDLE_GEMFILE="$PWD/tools/reference/Gemfile" bundle check` and install missing
gems with the same Gemfile. For the live suite run
`BUNDLE_GEMFILE="$PWD/tools/reference/Gemfile" bundle exec bin/verify external`.
The default local channel uses installed Chrome. The command auto-discovers sibling `../rails`, `../solid_queue`,
`../solid_cache` and `../solid_cable` checkouts when the corresponding environment variables are unset. `bin/verify report` and
`bin/verify report --zero-cov` use the same PostgreSQL setup and skip checks when
collecting profiles. See [coverage](VERIFICATION_MATRIX.md) for reference checkouts.

### Reproducing a failure

Use the failing subtest name to replay a single history. For example, with
`GRAIL_TEST_URL` set, the following runs a manual retry, checkpoint and
automatic retry in sequence. Replace the sequence with the failing name.
For order-dependent failures, copy the `shuffle=SEED` printed on the package's
`FAIL` or `ok` line into `go test -shuffle=SEED` and rerun that package.

```sh
go test -race ./job -run '^TestLeaseHistories$/^PYR$' -count=1 -v
go test ./migrate -run '^$' -fuzz '^FuzzSQLiteRebuildHeader$' -fuzztime 30s
```

The [gate](tools/verify/tiers.go) runs `go test -race` with one atomic coverage profile
for all packages. A function scoring above 15 fails the check.
The scorer checks itself under the same threshold. The [policy test](tools/crap/main_test.go)
rejects a higher ceiling, optimistic treatment of missing code, allowlists and exclusions.
The gate also rejects invalid profile headers, conflicting statement counts and
failures to write the report. A [real Go profile](tools/crap/testdata/closures/closures.go)
tests that a callback's branches and statements belong to its own score.
Constructing a callback counts toward the enclosing function. Invoking its
body counts toward the callback. Generated files and test files are excluded.

Full runs flag newly uncovered functions against the [reviewed inventory](tools/crap/zero.txt).
Use `bin/verify report --zero-cov` to inspect all zero-coverage functions.
A new gap fails full verification even if another gap disappears. The checker distinguishes entries missing from this build
from functions covered in this run. Neither fails verification. Check platform
differences and repeat the run before removing intermittent entries. Entries
never exempt code from the CRAP gate. Only main entrypoints may appear in
the inventory. Cover other gaps with tests. Keys include the
file and function name. Literals also carry a source hash because another
closure can take a deleted sibling's position. Reformatting one can therefore
prompt review. Closure allowlist entries require the same hash so an
ordinal alone cannot transfer an exemption. A matching name cannot
establish behavioral coverage.

### Typed application checks

Run `bin/grail lint .` in a generated app. To check each compiled package
through the Go build cache, build the vet driver in Grail and pass its
absolute path to the application’s vet command.

```sh
go build -o /tmp/grail-vet ./tools/grailvet
go vet -vettool=/tmp/grail-vet github.com/mbriggs/grail/...
```

The [module plugin](tools/graillint/plugin.go) registers as `grail` from
`github.com/mbriggs/grail/tools/graillint`. It uses the same analyzer as
the vet driver. The empty validation error diagnostic offers a fix when
the return signature is exactly `error`. Filter diagnostics use literal
method lists in the same file. Embedded controllers may inherit additional
filter names.

### CRAP ceiling

The full gate enforces a maximum score of 15 with no allowlist. Run
`bin/verify report` to inspect scores and `bin/verify report --zero-cov`
to list uncovered functions. Rows show three decimal places and the summary shows one. The
gate compares the unrounded score.

At full coverage the score equals cyclomatic complexity (CC).
When CC alone exceeds the limit, tests cannot close the
gap. Review the decisions a reader has to follow. When CC fits, inspect
the uncovered paths and test the behavior a mistake would change.

### Measuring generic query builders

Run these from the same checkout with a consistent Go version and CPU budget.

```sh
bin/verify bench
go test ./arel -run '^$' -bench '^BenchmarkQuery$' -benchmem -count=5
```

The [compile check](tools/verify/bench.go) warms imports, compiles chat and a
32-table schema from source and measures peak RSS. Release uses 100 tables.

Use the [fixed baselines](docs/archive/record.md#pointer-tag-baseline) and
[D23](docs/archive/DECISIONS.md#d23-use-build-costs-to-guide-review). Investigate
roughly 5% growth in archive size or repeatable edit-to-test time,
including cumulative growth. Record machine load, schema and toolchain
changes before attributing a timing difference to the implementation.
