# MCP

`mcp` lets AI agents work your application through the
[Model Context Protocol](https://modelcontextprotocol.io). You declare the records that
agents can read and the changes they can make. In an application with OAuth, run

```sh
bin/grail generate mcp
```

This writes a server at `/mcp`, one example record, the cleanup job and a test. The
[generator guide](../cmd/grail/README.md#let-agents-in) lists the files. The examples
here use its `Resource`, `Write` and `Read`, which fill in the application's `User`.

## Declare a record

```go
var orders = Resource[domain.Order, orderFilter]{
    About: mcp.About{Kind: "order", Description: "An order", Key: "the order's ID", Shape: regexp.MustCompile(`\A\d+\z`)},
    Scope: "orders.read",
    Load: func(ctx context.Context, db record.DB, who User, key string) (domain.Order, error) {
        id, ok := mcp.ParseID(key)
        if !ok {
            return domain.Order{}, sql.ErrNoRows
        }
        order, err := domain.Orders.Where(domain.Orders.ID.Eq(id), domain.Orders.UserID.Eq(who.UserID)).Take(ctx, db)
        if err != nil {
            return domain.Order{}, err
        }
        return *order, nil
    },
    KeyOf:   func(o domain.Order) string { return strconv.FormatInt(o.ID, 10) },
    Summary: func(o domain.Order) any { return map[string]any{"note": o.Note} },
    Fields: func(_ context.Context, _ record.DB, _ User, o domain.Order) (any, error) {
        return map[string]any{"note": o.Note}, nil
    },
    Writes: []mcp.Action[User, domain.Order]{setNote},
}
```

Add it to the end of `mcp.New` in `agents.go`, and its scope to `Scopes`. Agents then use
one `get` tool for every record, with a ref such as `order:12`. Give a resource a `List`
and they can `find` it. Give it `State` and `Until` and they can `wait` for it, for up to
50 seconds. Set `WorkerRunning` in `agents.go` so that a wait stops early when no worker
would move the work along. A wait also ends when the web server stops. It says `timed_out`
with the states it last saw, so the agent asks again. `admin.Processes` in `job/admin` lists
workers that run under a supervisor. The generated `cmd/worker` runs without one, so it
isn't listed.

A scope says which kinds of records an agent may read. It doesn't say whose. `Load` and
`List` must leave out what the user can't see. Return `sql.ErrNoRows` for those.

Refs are logged, so a key mustn't be a personal detail such as an email address.

## Declare a change

```go
type noteArgs struct {
    Note string `json:"note" doc:"The new note" max:"200"`
}

var setNote = Write[domain.Order, noteArgs]{
    Tool:        "set_note",
    Description: "Replace an order's note",
    Safety:      mcp.Repeatable,
    Scope:       "orders.write",
    Run: func(ctx context.Context, tx record.Tx, _ User, o domain.Order, args noteArgs) (map[string]any, error) {
        _, err := domain.Orders.Update(ctx, tx, o.ID, domain.Orders.Note.Set(args.Note))
        return nil, err
    },
}
```

Add its scope to `Scopes` too. Without that no user can allow it, and the agent only reads
that it needs the scope.

The tags `json`, `doc`, `enum`, `min` and `max` describe the arguments and are checked
before your code runs. The names `request_id`, `confirm` and `expect` are taken. The
answer says whether the record changed, and an application can add more to it.

Agents repeat calls when a reply is lost, so each change says what a repeat does.

| Safety | The second call | Needs |
| --- | --- | --- |
| `Repeatable` | Changes nothing | |
| `Expects` | Is refused, because the record moved on | `Attempt`, `Lock` |
| `Once` | Returns the first answer, for two days | An ID that the agent chooses |
| `Destructive` | Shows a preview again | `Preview`, `Lock` |

`Run` is one transaction. For slow work, use `Prepare` with `Once`: only what it returns
runs in the transaction. The slow part runs again if the process dies, so make it safe to
repeat. `NoTransaction` is for a `Repeatable` change that waits for another system. What
it did before a failure stays.

Use `Refuse` for a rule about the user, and `Blocked` or `Refused` for one about the
record. An agent reads the reason, so say what would help.

None of the three sees the arguments, because they also run when an agent only reads the
record. If a tool can both retire a process and bring it back, a rule against retiring
belongs in `Run`, or it stops both.

## Ask before something is lost

A `Destructive` change asks the person first. Their client shows them its preview and
sends back their answer. The preview is worked out again before the change, and they are
asked again if it differs.

A client can ask if it speaks the protocol's version of 2026-07-28 and offers form
elicitation. Any other is refused, and the agent reads why. That includes most programs
that run with nobody there.

With `AllowAgentConfirm` in the `Settings`, the agent of a client that can't ask gets the
preview and a token, and goes on by itself. The token lasts half an hour, and using it
again within two days returns the first answer. Text in a record can talk an agent into
that, so allow it only if you could make good what these tools lose.

If the write searches for what it changes, return what the preview found and act on that:

```go
Preview: func(ctx context.Context, db record.DB, who User, _ mcp.None, a selection) (mcp.Preview, error) {
    ids, err := products.Matching(ctx, db, a) // Sorted, or the order alone starts it over.
    return mcp.Preview{
        Summary: "Archive these products?", Counts: map[string]any{"products": len(ids)},
        Targets: ids,
        Run: func(ctx context.Context, tx record.Tx) (map[string]any, error) {
            return nil, products.Archive(ctx, tx, ids)
        },
    }, err
},
```

Such a write has no `Run` of its own. For a preview without `Targets`, only the text and
the counts are compared, and a product that takes another's place goes unnoticed.

If nothing matches, return an `*mcp.Error` with the code `GuardFailed`, or empty `Targets`
and a `Run`.

`Targets` fixes which rows, not what they hold. If it matters that a product hasn't
changed owner since the person looked, put the owner or a version beside its ID, in a
struct with exported fields. Then read the rows with `ForUpdate` in the preview. The
preview that counts is made in the transaction of the change, so its locks last until
that is done. A lock taken in `Run` comes too late, unless you check the rows again there.

The client says whether the person agreed. That isn't proof that anyone clicked, so ask
in your own page when you need proof.

## Answer another question

Use `Read` for a question about no one record, such as what needs attention today. It can
return pictures with `mcp.WithImages`. If the answer names records, check that the user
has the scope for them.

## Run it

The server speaks MCP over HTTP, with one answer for each request and no session. It
refuses requests from web pages, which send `Origin`. One user can have 4 waits open, and
a process 100. Run `cmd/worker` so that old requests are deleted.

Each change is logged as `grail.mcp.write`, with the names of the fields that changed. Set
`LogValues` on a resource to log their values too.

## Test it

[`mcptest`](mcptest/README.md) calls your tools as an agent would.
