# Error reporting

Install subscribers on the context passed to a worker or an HTTP request.
Each subscriber receives the original error, severity, disposition, source,
fields and a stack captured where the error was reported.

```go
ctx = report.WithSubscriber(ctx, "log", report.Log(nil, "operation"))
ctx = report.WithFields(ctx, report.Fields{"operation": "refresh"})
ctx = report.Scope(ctx)
if err := refresh(ctx); err != nil {
    report.Send(ctx, err, report.Options{})
    return cachedValue, nil
}
```

`Send` defaults to a handled warning with source `application`.
Use `return report.Record(ctx, err)` to report an unhandled error and return
the same error. Nil errors and contexts without subscribers are ignored.
A subscriber can be replaced by name or disabled in a child context by
passing nil to `WithSubscriber`. `WithDefaultSubscriber` adds one only if nothing has its
name yet, and leaves it off if it was disabled.

## Scope and delivery

Start a fresh scope for each independent operation. [Web requests](../web/README.md)
and [job attempts](../job/README.md) do this automatically when configured.

Within a scope, reporting a pointer error marks it and its unwrapped
pointer causes as seen. The first unhandled report still reaches
subscribers after a handled report. For example, reporting a failed
refresh as a warning and then returning the same failure when the cache
is empty produces two events. If the outcome is already known, report
it once. See the [tracking example](../examples/guides/web/content/reporting.md).

Repeating a report or wrapping an already reported error does not send
another event at the same disposition. Joining an additional failure
or wrapping a shared sentinel in two independent operations still
produces separate reports. Traversal stops after 64 visits. Value
errors have no stable identity and can be delivered repeatedly.
Outside a scope every call is independent.

Use `ctx = report.WithoutField(ctx, "request_id")` when unrelated work
inherits a subscriber from another request. This removes the field
from the child context and keeps the parent's fields intact.
Event fields override inherited fields. `WithMiddleware` can filter or add
fields before delivery. If a filter panics or returns nil, the next filter
receives an empty map so partially redacted fields cannot escape. A panic
logs a generic message and delivery of the original error continues.
Subscribers receive independent copies of fields and stack bytes. The stack is where the
error was reported, or where a panic in a job or an MCP tool happened. `Message()` is the
error's text without the stack of such a panic. If an error happened on another goroutine,
pass its stack in `Options.Stack`.
Their context retains the caller’s values without its cancellation or
deadline. Set a timeout on any I/O you do in a subscriber.
Subscribers run synchronously in registration order and may be
called concurrently by separate operations. Keep them short and avoid
waiting on resources held by the caller. A subscriber panic is logged and
delivery continues. Recursive reports through the supplied subscriber
context are ignored.

Only trusted subscribers should receive raw errors and stacks. `report.Log`
uses the supplied slog logger or the default logger. It includes the error
type, the types it wraps as `cause_types`, a PostgreSQL `sqlstate` or SQLite `error_code`, source, handled flag and explicitly selected fields. Keep secrets out
of source names and selected fields.

For private local debugging run `bin/grail server --debug-errors`. This
also logs the error message. The server enables it for the app and its worker
only in development. Other fields still require explicit selection and the
stack stays out of the log, except for a panic in a job, whose message ends with it. Messages may include credentials or user data,
so keep this output out of shared logs. For a standalone process, pass
`report.WithEnvironment(ctx, os.Getenv)` to the worker at startup. To
enable diagnostics set both `GRAIL_ENV=development` and `GRAIL_DEBUG_ERRORS=1` for that run.

## Handling a rejection

Grail transactions return the original operation error after a successful
rollback. If cleanup fails, both adapters return a `*RollbackError`. Only
the rollback failure participates in `errors.Is` and `errors.As`. Inspect
`OpErr` for diagnostics and let the failed rollback reach the reporter.

```go
if errors.Is(err, inventory.ErrStale) {
    w.WriteHeader(http.StatusConflict)
    return
}
if err != nil {
    web.Failure(w, r, err)
    return
}
```

For application code that joins independent errors, `IsOnly` checks `Single` before calling `errors.Is`. Use `Single` directly
before an `errors.As` check or a switch over several possible causes.
`Single` accepts ordinary wrappers and single-child joins. It declines
nil, failed rollbacks, forks, cycles and chains longer than 64 nodes.
The application still has to identify the operation that failed before
turning a database constraint into a field error.
