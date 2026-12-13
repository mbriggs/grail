# Correctness in Grail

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
   wherever they promise the same behavior.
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
failures the model omits.

## Examples and limits

| Contract | Executable evidence | Remaining boundary |
| --- | --- | --- |
| Writes and hooks follow the enclosing transaction outcome | [Transaction histories](record/history_test.go) compare stored rows and ordered callbacks to an ancestry model across all 16 rejection masks for a four-scope tree. PostgreSQL also runs 16 server-error cases. | Lost connections during commit and arbitrary nesting |
| Forward, rollback and redo select versions in order without changing the input history | [Planner model](migrate/plan_test.go) checks 64 histories of six sparse versions, seven step counts and three operations against a bit set | SQL execution, missing files and target-version semantics |
| Copying a SQLite rebuild preserves referencing rows | [Database regression](migrate/sqlite_test.go) and [header fuzzing](migrate/files_test.go) | Arbitrary migration SQL |
| A claim sees the latest checkpoint and only the current owner can advance it | [Lease histories](job/claim_history_test.go) cover all 64 sequences of three transitions drawn from checkpoint, automatic retry, manual replay and expiry. A volatile PostgreSQL function inserts zero to three replays between snapshot and claim. A token mismatch must roll back the claim. | Longer histories, network failure at commit and external side effects |
| A transactional pause commits the page and cursor together | [Pause boundaries](job/pause_test.go) cover eight combinations of cursor wrapping, handler wrapping and a joined failure | External work cannot roll back with the page |
| Only confirmed renewals extend ownership | [Virtual time and shutdown tests](job/heartbeat_test.go) cover all 16 four-beat success and outage combinations followed by token loss, sustained outages, delayed starts, handler unwind and PostgreSQL claim release | Driver cancellation latency, process death and remote side effects |
| Contended admission allows independent jobs to proceed | [48 lock schedules and same-key callbacks](job/admission_history_test.go), [upgrade and downgrade with pending work](job/admission_test.go) | Fairness under sustained contention |
| Maintenance respects cache bounds and cancellation | [SQLite maintenance](cache/sqlite_test.go) | Crashes during eviction |
| Subscribers share delivery and can cancel | [Shared polling](cable/shared_test.go) | Network partitions and revocation races |
| HTTP handlers and application connections can drain together | [Server test](web/server_test.go) | Shutdown hooks must honor their deadline |

## Running the checks

Use a disposable PostgreSQL server with permission to create test databases.
Set GRAIL_TEST_URL to its connection URL. See [coverage](COVERAGE.md) for
reference checkouts. Run from the repository root.

```sh
go vet ./...
(cd examples/sqlite && go vet ./...)
bin/crap
go test ./migrate -run '^$' -fuzz '^FuzzSQLiteRebuildHeader$' -fuzztime 30s
```

The [gate](bin/crap) runs both Go modules with the race detector and merges
their statement coverage. A function scoring above 30 fails the check.
Missing coverage counts against the function. The scorer excludes itself.
Use the score to find complicated decisions that lack tests. Preserve the
behavioral checks when simplifying those decisions.
