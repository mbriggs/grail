# Checking concurrent protocols

## Nightly checks

Run `GRAIL_TLC=/path/to/tla2tools.jar bin/verify formal` with the pinned jar
below. The [runner](../tools/verify/formal.go) reads the same [package
contracts](../tools/testlog/contracts.txt) as the verification matrix.
It requires an exhausted state space, then changes individual assumptions.
Each negative control must exit 12 on its named invariant. A syntax error
or the wrong counterexample fails the check. Replay also needs Go, Python 3.10
or newer and the PostgreSQL server tools on PATH.

| Model | What the finite model checks | Negative controls |
| --- | --- | --- |
| [Socket](../actioncable/testdata/formal/Socket.tla) | Confirmation and close order, producer handoff, shutdown | Close before joining, release a producer too early |
| [Switch](../actioncable/testdata/formal/Switch.tla) | Two stream generations, authorization and successful handoff | Omit the generation check, filter errors, ignore a denied change |
| [Lease](../job/testdata/formal/Lease.tla) | SQLite ownership during retry, expiry, drain and reclaim | Use attempts, the token alone or the deadline alone |
| [Admission](../job/testdata/formal/Admission.tla) | Three jobs, one key, two limits, two claims per job and one batch | Fill a low slot after a limit cut, accept an old claim, count a retried failure twice |
| [Replay](../job/testdata/formal/Replay.tla) | Admission transitions that implement 18 schedules on PostgreSQL and SQLite | Refill a slot too early and disagree with measured counts |
| [Refresh](../cache/testdata/formal/Refresh.tla) | Two refreshers, expiry, direct replacement and pruning of a single key | Steal a live lease, let a superseded loader publish or release, prune a live refresh |
| [Retention](../cable/testdata/formal/Retention.tla) | Three appends, arbitrary message removal and two listener registrations | Drop an empty topic’s head, skip a gap, wake a replacement listener |

The durable cable head survives trimming. In-memory registrations retire.
A cache lease’s expiry permits a new owner to take over. Completion still
uses the token, so a replacement write takes precedence. In the job model
a limit cut preserves existing reservations. The next release must reduce
the excess before any new admission. The same error appeared in both live
engines under the [capacity schedule](../job/capacity_schedule_test.go).
Run `bin/verify formal` for replay. With `GRAIL_TEST_URL` set, inspect both adapters using `go test -json -count=1 -run=^TestCapacitySchedule$ ./job`. Each
`grail.admission` attribute lists the operations and the measured counts
of ready, blocked and parked jobs after each operation. The
[converter](../job/testdata/formal/observations.py) requires all schedules
on both adapters and checks that they agree. Replay then checks those
counts against every enabled choice of job and slot in Admission. An
operation with no enabled transition fails deadlock checking. Replay
covers counts for up to three jobs, leaving lease expiry and stale
acknowledgements to the full Admission model.

## Rails calibration

[rails-formal at 6020ad7](https://github.com/rafaelfranca/rails-formal/tree/6020ad7f882d822a78a9116cdc14613440e2e0c6/action_cable/pubsub)
models two callers that can confirm a subscription. The worker finishes
subscribing and the adapter reports success. In TLC's 20-state trace both
decrement the counter, read zero and check the unsent flag before either
transmits. Both send. [Rails #59751](https://github.com/rails/rails/pull/59751)
makes the right to send an atomic claim. The sent flag still records
completion. One subscriber suffices, with no broker failure.

Use [TLA+ tools v1.7.4](https://github.com/tlaplus/tlaplus/releases/tag/v1.7.4)
(`tla2tools.jar` SHA-256 `936a262061c914694dfd669a543be24573c45d5aa0ff20a8b96b23d01e050e88`),
which the [local runner](../tools/verify/formal.go) pins. The Rails figures below come from
a build of v1.8.0 that upstream has since replaced under the same address.
From Grail with sibling checkouts, set `jar` to the
absolute jar path and run in a fresh results directory.

```sh
ref=$PWD/../rails-formal/action_cable/pubsub
results=$(mktemp -d)
cp "$ref/PubSub.tla" "$ref/before_59751.cfg" "$ref/confirmed_once.cfg" "$results/"
(
  cd "$results" || exit 1
  sed 's/ClaimsConfirmation = FALSE/ClaimsConfirmation = TRUE/' before_59751.cfg > repaired.cfg
  for name in before_59751 repaired confirmed_once; do
    java -XX:+UseParallelGC -Xmx1g -cp "$jar" tlc2.TLC -workers 1 -seed 1 \
      -config "$name.cfg" PubSub.tla > "$name.log" 2>&1 && code=0 || code=$?
    echo "$name $code"
  done
)
```

| ConfirmedOnce configuration | Generated | Distinct | Result | TLC elapsed |
| --- | ---: | ---: | --- | ---: |
| before_59751 | 89 | 59 | Violation, exit 12 | <1 s |
| Only ClaimsConfirmation changed | 86 | 55 | Exhausted, exit 0 | <1 s |
| confirmed_once | 1,166,190 | 328,222 | Exhausted, exit 0 | 7 s |

These are single-worker observations on Java 25.0.2, macOS arm64.
The wider Redis configuration allows two subscribers, rejection, departure
and one drop. All three disable deadlock checking, messages and shutdown.
They check at most one confirmation, without promising a successful one.

### Ruby replay

With Rails 72fd525d9c012ecfe8177eeeb7988000a7cd873b, Ruby 4.0.10 and
the Action Cable test dependencies including minitest-mock 5.27.0,
run the reference test twice. For the second run change only
[Channel::Base](https://github.com/rails/rails/blob/5a046ace6cf/actioncable/lib/action_cable/channel/base.rb)
in a private copy of the library so the autoloader sees the replacement.

```sh
ac=../rails/actioncable
cp -R "$ac/lib" "$results/lib"
curl -fsSL https://raw.githubusercontent.com/rails/rails/5a046ace6cf/actioncable/lib/action_cable/channel/base.rb \
  -o "$results/lib/action_cable/channel/base.rb"
for lib in "$ac/lib" "$results/lib"; do
  ruby -I"$ac/test" -I"$lib" -I../rails/activesupport/lib -I../rails/actionpack/lib \
    -I../rails/actionview/lib "$ref/double_confirmation_test.rb" || echo "Failed with $lib"
done
```

The test pauses the worker after decrement and holds the adapter inside
transmit. This reverses TLC's send order while preserving the competing
checks. The original failed at assertion three with two confirmations.
The single-file substitution passed all seven assertions with no skips.

[Grail's command loop](../actioncable/channel.go) has one confirmation
writer and starts the producer after a successful write. Its model needs
to distinguish two lifetimes of the same identifier and account for
cleanup while producers are sending. The Rails replay establishes no
Grail guarantee.

## One Grail socket

**Recommendation.** Keep this model for changes to delivery and cleanup
ordering. Use the Go regression on every normal test run. Revisit TLC
if a design adds buffering, concurrent writers or asynchronous removal.
The original socket trial found no new implementation defect. Nightly
checks now replay both the baseline and its controls.

[Socket.tla](../actioncable/testdata/formal/Socket.tla) describes the
[session loop](../actioncable/server.go) and [subscriptions](../actioncable/channel.go)
starting after welcome. Lifetimes 1 and 3 reuse identifier A.
Lifetime 2 uses B. Each accepted handler starts one producer after a
successful confirmation. Each can send at most one payload and optionally
reject. Duplicate subscribes and absent unsubscribes have no effect.

| Action | Go boundary |
| --- | --- |
| Subscribe, Accept | execute installs a subscription and calls its handler. The writer stays occupied until the handler returns and confirmation succeeds or fails. |
| Receive, Producer | run offers a payload or an error on the unbuffered events channel. The producer waits for the socket write result unless canceled. A waiting error can rendezvous via Remove or exit on cancellation. |
| Remove, Close | Unsubscribe, rejection and deferred teardown delete the entry and cancel it. The serial writer waits for done before calling Close and can then send a rejection. |
| Write, Shutdown | Cancellation can interrupt a handler or overlap a write. A write already started may succeed. Failure stops command processing and initiates teardown. |

The model combines handoff, identity check and start of a message write.
Cancellation before the write can be represented by stopping before
handoff for these wire and cleanup properties. It does not check what a
sender observes between those steps. A failed write means the server did
not finish it successfully. The peer may already have received bytes.
There is no buffered event to outlive an entry. The model cannot assess
a queue redesign without adding that state.

### Replay

Use the jar from the calibration. Run from Grail in a scratch directory
so TLC's generated traces stay outside the checkout.

```sh
results=$(mktemp -d)
cp actioncable/testdata/formal/* "$results/"
(
  cd "$results" || exit 1
  for name in NoReuse NoRejection NoWriteFailure NoOverlap NoDrainAfterFailure; do
    sed "s/^INVARIANTS.*/INVARIANT $name/; /^PROPERTY/d" Socket.cfg > "$name.cfg"
  done
  for name in Socket EarlyReturn EarlyClose NoReuse NoRejection NoWriteFailure NoOverlap NoDrainAfterFailure; do
    code=0
    java -XX:+UseParallelGC -Xmx1g -cp "$jar" tlc2.TLC -workers 1 -seed 1 \
      -config "$name.cfg" Socket.tla > "$name.log" 2>&1 || code=$?
    echo "$name $code"
    grep -E 'Error:|distinct states found|Finished in' "$name.log"
  done
)
```

The normal run exited 0 at depth 27 with 11,404 generated and 4,320
distinct states. Each run took under one second by TLC's timer.
ConfirmedOnce counts successful confirmations per lifetime. Ordered
requires confirmation by delivery and remembers a write after removal.
Joined checks every closed lifetime. The five deliberately false probes
each exited 12 on the named invariant. They witnessed payloads from all
three lifetimes, a rejection write, a failed write, shutdown overlapping
a message write and complete drain after both delivery and failure.

ShutdownCompletes requires an idle writer and no outstanding lifetimes
after stopping. Finite commands and producer steps make weak fairness of
Next sufficient. Removing `WF_vars(Next)` in a scratch copy produced exit
13 and a stuttering trace. Progress assumes handlers, writes and Close
return and producers honor cancellation. This supplies no time bound.
The check excludes broker recovery, multi-source streams, read-loop
termination, disconnect reasons, transport deadlines and callback panics.

### Comparing the fault with Go

EarlyReturn releases a producer on handoff. TLC exited 12 after 27
distinct states. The five-state trace reaches Subscribe, Accept, Write
confirmation and Receive from the initial state. Backpressure requires
the producer to stay in writing while the socket writes its message,
unless shutdown has begun. The [slow reader test](../actioncable/pressure_test.go)
checks the resulting authorization order with three real messages.

EarlyClose relaxes the producer wait. TLC exited 12 after 58 distinct
states. The six states were initial, subscribe A, accept, write the
confirmation, remove A and close A while its producer was ready.
[The WebSocket regression](../actioncable/lifetime_test.go) holds A's
stream until cancellation, checks a late send with an uncanceled caller,
and observes stream exit at Close. It also delivers B and reuses A.
The test passed 25 race-enabled runs. To reproduce the injected fault,
use a Go overlay moving the done wait after Close in session.remove.

```sh
python3 - "$results" <<'PY'
import json, sys
from pathlib import Path
out = Path(sys.argv[1])
source = Path("actioncable/channel.go").resolve()
text = source.read_text()
start = text.index("if sub.done != nil", text.index("func (c *session) remove"))
end = text.index("if sub.channel.Close", start)
pos = text.index("\n}", end)
overlay = out / "early.go"
overlay.write_text(text[:start] + text[end:pos] + "\n\t" + text[start:end] + text[pos:])
(out / "early.json").write_text(json.dumps({"Replace": {str(source): str(overlay)}}))
PY
go test -race -count=25 -run '^TestSubscriptionLifetimes$' ./actioncable
go test -race -overlay "$results/early.json" -count=1 -run '^TestSubscriptionLifetimes$' ./actioncable
```

The overlay failed with “Close preceded stream exit”. The model finds an
allowed ordering deterministically. A Go scheduler could instead let the
producer finish first. The [interruption tests](../actioncable/interruption_test.go)
also exercise real callback and transport barriers. The [revocation
tests](../actioncable/disconnect_test.go) cover blocked sibling producers
outside this bound. Maintaining the model and its
configurations requires revisiting the mapping whenever those ordering
assumptions change.

## Replacing a live source

[Switch.tla](../actioncable/testdata/formal/Switch.tla) starts after
confirmation with one occupied slot. The writer can take a change
command or receive an event. An old producer can exit normally or deny
access. A separate send has passed both context checks and may still be
encoding. The Go select may choose the writer even when cancellation is
ready. Rails [stops a named stream](https://github.com/rails/rails/blob/72fd525d9c012ecfe8177eeeb7988000a7cd873b/actioncable/lib/action_cable/channel/streams.rb#L124-L151)
by removing its callback. Grail also waits for the producer's result.

There are two paths for a denial. If the writer receives the error, the
producer can cancel its context before the writer inspects it. If the
writer takes a change command first, cancellation releases the producer
from the handoff and the writer reads its result at join. Both paths
must preserve the denial. Only payloads use the source cancellation check.

Use the calibration jar above. The normal configuration checks that a
retired payload cannot reach a replacement, a new producer starts only
after a clean exit, an accepted denial cannot disappear, and a waiting
change eventually resolves. Weak fairness assumes progress through the
finite steps, including callback completion.

```sh
results=$(mktemp -d)
echo "$results"
cp actioncable/testdata/formal/Switch.* "$results/"
cd "$results" || exit 1
for name in none noFence dropResult filterErrors NoLateHandoff NoLateInspection; do
  case "$name" in
    No*) sed "s/^INVARIANTS.*/INVARIANT $name/; /^PROPERTY/d" Switch.cfg ;;
    *) sed "s/\"none\"/\"$name\"/" Switch.cfg ;;
  esac > "$name.cfg"
  code=0
  java -XX:+UseParallelGC -Xmx1g -cp "$jar" tlc2.TLC -workers 1 -seed 1 \
    -config "$name.cfg" Switch.tla > "$name.log" 2>&1 || code=$?
  echo "$name $code"
  grep -E 'Error:|distinct states found|depth of' "$name.log"
done
```

TLC explored 97 generated and 56 distinct states to depth 7, exit 0.
Each fault and both reachability probes exited 12. The probes reach a
late payload handoff after replacement and a pending error inspection
after cancellation in the correct protocol.

| Fault | Shortest counterexample | Go replay |
| --- | --- | --- |
| noFence | Change, Return, Finish, Join, Offer, Handoff violates NoStale | Removing the source check let a retired payload reach the writer. |
| filterErrors | Return, ErrorEvent, Finish, Inspect violates NoLostEvent | Applying the cancellation check to errors swallowed ErrUnauthorized. |
| dropResult | Change, Return, Finish, Join violates Authorized | Discarding the result at join acknowledged a switch after revocation. |

Each fault was applied separately with a temporary Go overlay.
[Writer regressions](../actioncable/disconnect_test.go) wait for the
real error handoff and producer cancellation. For the late payload they
inject the winning select branch directly at deliver after a real change.
[Socket regressions](../actioncable/switch_test.go) force the join path
and inspect the wire result. This bound covers one replacement and one
late send. It excludes concurrent changes to other slots, writes already
underway, transport failures and messages published during registration.

## SQLite lease ownership

A retry after a busy writer must check ownership again. The
[lease competition test](../job/lease_sqlite_test.go) exercises
completion around expiry. Graceful release adds another case. Worker A
gets a busy result while renewing attempt one. A releases the interrupted
job. B claims attempt one. A retries the renewal. Checking the attempt
number lets A extend B's lease. Checking only the token instead lets A
renew an expired job before B arrives.

[Lease.tla](../job/testdata/formal/Lease.tla) starts just
after A claims a single job. A and B stand for distinct claim tokens,
even if the same process takes the job twice. Each successful write in
[lease.go](../job/lease_sqlite.go) takes one SQLite writer turn.

| Action | Implementation or test event |
| --- | --- |
| Delay | Renew, Finish or Release returns SQLITE_BUSY. A keeps the original claim. |
| Expire | The deadline passes. The replay sets available_at to zero under the writer lock. |
| Drain | Release clears the token and restores the attempt budget after interruption. |
| Reclaim | Take replaces the token and increments attempts on a due row. |
| Retry | The delayed statement runs again. A matching row counts as success even if the deadline happens to stay the same. |

The safety property requires that every successful retry still owns the
live lease. The results cover serialized writes with at most one pending
retry at a time. They assume unique tokens and no backwards clock step.
They say nothing about cancellation delivery, busy wait fairness, external
effects or whether a handler eventually stops.

One write isn't in the model. A job whose handler never started gives its claim back
with only the token as proof, even after the deadline. Nothing of it can be stale, and
whoever took the job meanwhile replaced the token. The [waiting test](../job/waiting_sqlite_test.go)
covers both.

Use the [same TLC jar](#rails-calibration) from the repository root.

```sh
out=$(mktemp -d)
cp job/testdata/formal/Lease.* "$out/"
(
  cd "$out" || exit 1
  for fence in token attempt tokenOnly deadlineOnly; do
    sed "s/\"token\"/\"$fence\"/" Lease.cfg > "$fence.cfg"
    code=0
    java -XX:+UseParallelGC -Xmx1g -cp "$jar" tlc2.TLC -workers 1 -seed 1 \
      -config "$fence.cfg" Lease.tla > "$fence.log" 2>&1 || code=$?
    echo "$fence $code"
  done
)
go test -race -count=5 -shuffle=on -run 'TestDelayedWrite|TestCompetingLeaseCompletion|TestStockJobs' ./job ./examples/sqlite
```

| SQL guard on the job ID | TLC distinct states | Exit | Failing Go histories |
| --- | ---: | ---: | --- |
| Token and live deadline | 29 | 0 | None |
| Attempt and live deadline | 26 | 12 | All three writes after drain and reclaim |
| Token only | 17 | 12 | All three after expiry before reclaim |
| Live deadline only | 25 | 12 | All three after either kind of reclaim |

[TestDelayedWrite](../job/lease_sqlite_test.go) runs each write on
a WAL connection while another holds BEGIN IMMEDIATE, verifies SQLITE_BUSY
and retries after the chosen transition. For the three fault runs, Go
overlays replaced the token predicate and argument with attempts and
c.Attempt, removed the deadline, or removed the token and its argument.
The unmodified implementation passed five race runs.

TLC isolated the equal-attempt sequence in five states. The Go tests also
cover a still-live claim, real contention and the replacement's ability
to finish. Keep the small model for changes to retry or drain ordering.
The Go tests run in regular verification.

The model treats completion as one step. [TestStockJobCrash](../examples/sqlite/queue_test.go)
checks that assumption on SQLite WAL. Each process first commits a claim.
The first exits immediately after claiming. The second exits after the
typed handler inserts the label. The third exits after the fenced delete,
before commit, from a temporary SQLite trigger. Only the leased job
survives each exit, with one more attempt charged. The parent forces
expiry between attempts. The fourth process exits from
the typed handler's first after-commit callback. The parent sees one label for the expected revision
and no job. This covers process exit on either side of commit. It says
nothing about power loss, an exit during commit or a physical printer.

## Interrupted PostgreSQL commits

The [Rails interruption model](https://github.com/rafaelfranca/rails-formal/tree/6020ad7f882d822a78a9116cdc14613440e2e0c6/active_record/interrupt)
separates sending a command from receiving its reply. In Grail that
distinction matters even when a callback belongs to a released savepoint.
[Transaction](../record/pg/transaction.go) transfers its callbacks to the
parent. Only the outer transaction can confirm the final outcome.

A temporary TLC model started with one commit and one rollback callback
registered in a savepoint. Release made the parent ready. Cancellation
before COMMIT led to a cleanup ROLLBACK. Otherwise the client sent COMMIT
and the server accepted it or rejected a deferred constraint. Each of
the three outcomes could reach the client or lose its reply. The two
callback counts must stay zero until confirmation, then exactly the
matching count must be one. TLC explored 12 distinct states. Treating
every missing reply as a rollback first failed after cancellation.

[TestTransactionReply](../record/pg/commit_reply_test.go) exercises all six
paths. After RELEASE, the test connection can consume the next nonempty
read and return an error without delivering those bytes to pgx. A second
connection checks the stored rows even when the first one closed.

| Server outcome | Rows | Callback with reply | Callback without reply |
| --- | ---: | --- | --- |
| COMMIT accepted | 1 | Commit | None |
| Deferred unique violation | 0 | Rollback | None |
| Cancellation followed by cleanup ROLLBACK | 0 | Rollback | None |

Run with a test database using
`go test -race -count=5 -shuffle=on -run '^TestTransactionReply$' ./record`.
In separate Go overlays, replacing the unknown-outcome call to
`hooks.Close()` with `hooks.Rollback()` in Commit failed the first two
lost replies. The same fault in Rollback failed the third. The direct
test covers every modeled path, so we kept it and retired the model.
This leaves partial writes, mid-command cancellation, server crashes
and reconnects outside the experiment.

[Job recovery](../job/savepoint_test.go) uses the same
[connection wrapper](../internal/testdb/reply.go) at two different
boundaries. Losing a savepoint reply closes the connection with the
outer transaction still open. Losing the final COMMIT reply leaves two
possibilities. The worker emits Interrupted in both and runs neither
transaction callback. An independent connection reads the queue and
handler writes before polling again.

| COMMIT outcome | Pending jobs | Handler rows | Next poll |
| --- | ---: | ---: | --- |
| Accepted | 0 | 1 | Idle |
| Deferred unique violation | 1 | 0 | Runs once, commit callback fires |

Both paths end with one handler row and an empty queue. This exercises
database-only work in HandleTx. It gives no guarantee about an external
service receiving a request once.
