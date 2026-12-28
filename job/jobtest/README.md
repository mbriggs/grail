# Test queued work

Import `github.com/mbriggs/grail/job/jobtest` to run a queue in a test without
waiting for a schedule, a retry delay or a lease. It works on PostgreSQL and
SQLite.

```go
poll, err := Restocks.Handle(send).Poll(db)
if err != nil {
    t.Fatal(err)
}
if ok, err := poll(ctx); !ok || !errors.Is(err, offline) {
    t.Fatal(ok, err)
}
jobtest.Idle(t, poll) // The retry isn't due yet.
jobtest.MakeDue(t, db, Restocks)
jobtest.Work(t, poll)
```

| Call | What it does |
| --- | --- |
| `Work(t, poll)` | Polls once. Fails the test unless a job ran and succeeded. |
| `Idle(t, poll)` | Polls once. Fails the test if a job was ready. |
| `MakeDue(t, db, queue)` | Makes scheduled jobs, retries and jobs that wait on the queue due now. |
| `ExpireLeases(t, db, queue)` | Ends the lease on each claimed job, as if its worker had died. |
| `Refill(t, db, rate)` | Makes room in a `job.Rate` again. Use `MakeDue` too for the jobs that wait for it. |
| `MissStart(t, db, queue)` | Lets the `StartWithin` of each waiting job run out, so the next poll drops it. |

`Work` says that a job ran. Check the mail, rows or messages it should have
produced yourself. Call the poll directly when you expect an error.

To work every ready job, including those that jobs add, call
`job.Runtime{Handlers: handlers}.Drain(ctx, db)`. It stops at the first error, or if the
work never ends.

`MakeDue`, `ExpireLeases` and `MissStart` return how many jobs they found. A job whose worker
failed to save the outcome is still claimed, so it needs `ExpireLeases`. An
ordinary failure needs `MakeDue`. None of them changes attempts, resumes a paused
queue or retries a parked failure. Use the queue's `Resume` and `Retry` for those.

`MakeDue` skips a job that is waiting for another to release a
[concurrency limit](../README.md#concurrency-across-workers). `ExpireLeases`
leaves the reservation of a job that hasn't started.

Commit the job before polling. On PostgreSQL a worker with its own connection
can't see rows in a test's open transaction.

[Campfire](../../examples/campfire/chat/import_job_test.go) uses both calls to
recover an import that failed and then lost its acknowledgement.
