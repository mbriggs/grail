# Checking concurrent protocols

Job limits, SQLite leases, cache refreshes, cable retention and Action Cable
sockets depend on the order of events across workers and connections. Tests
run that order against the real code and database.

## Designing one

Before you write a protocol, a small TLA+ model can try every order of its
steps and show which guard it needs. State what must always hold, then remove
one guard at a time and read the counterexample. Turn each counterexample into
a Go test, plant the fault in the real code and see the test fail. Then delete
the model. It describes the design, so it can't notice when the code changes.

Grail kept seven models until December 2026. The job package changed in 31
commits while one touched a model. Each model came with faults that it had to
catch. Planted in the code instead, on SQLite and PostgreSQL where both apply,
Go tests caught them all.

## Faults to plant again

Plant these after changing one of the protocols.

| Protocol | Fault | Caught by |
| --- | --- | --- |
| [SQLite lease](../job/lease_sqlite.go) | Check the attempt instead of the token, only the token, or only the deadline | [TestDelayedWrite](../job/lease_sqlite_test.go) |
| [PostgreSQL claim](../job/execution_postgres.go) | Complete a job without its token | [TestExpiredClaim](../job/execution_test.go) |
| [Job limits](../job/migrations/026_turns.sql) | Fill a free place after the limit was lowered | [TestCapacitySchedule](../job/capacity_schedule_test.go) |
| [Batches](../job/migrations/001_job_baseline.sql) | Count a job that failed and was retried twice | [TestBatchRetry](../job/batch_sqlite_test.go) |
| [Cache refresh](../cache/fetch.go) | Take a lease that is still valid, publish without the token, or prune during a refresh | [TestFetchBatchEngines](../cache/batch_test.go) |
| Cache refresh | Give back another loader's lease, or never prune a crashed loader's entry | [TestEveryRefreshOrder](../cache/every_test.go) |
| Cleanup | Wait for a locked row, by removing one `SKIP LOCKED` | [TestCleanupWaitsForNobody](../job/cleanup_postgres_test.go) and its counterparts |
| [Cable retention](../cable/log.go) | Forget the position of an empty topic, or read across a gap | [TestCursorSchedule](../cable/schedule_test.go) |
| [Shared polling](../cable/shared.go) | Wake a listener that took the place of another | [TestSharedLateNotification](../cable/shared_test.go) |
| [Source change](../actioncable/channel.go) | Deliver an event of the old source, or drop its refusal | [TestRetiredSourceEvents](../actioncable/disconnect_test.go) |
| [Subscription](../actioncable/channel.go) | Close it before its stream ended | [TestSubscriptionLifetimes](../actioncable/lifetime_test.go) |
| Subscription | Let a stream go on before its message was written | [TestSlowSubscriber](../actioncable/pressure_test.go) |

`sim.Every` tries each short sequence of operations. Use it for a protocol with
few operations, and split a slow one into its start and its finish. We tried it
on job limits, SQLite leases and cable retention too. It found only what the
tests above already catch, so those three tests are gone.

A deadlock between two database connections needs both at once. Hold the lock
on one and run the other, as [TestSweepWaitsForNobody](../oauth/oauth_test.go)
does.
