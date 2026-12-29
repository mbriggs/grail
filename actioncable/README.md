# Action Cable

Mount a Server at `GET /cable` to accept WebSockets using Rails’ `actioncable-v1-json` subprotocol. The transport uses github.com/coder/websocket. The separate [cable package](../cable/README.md) provides shared polling, retained messages and PostgreSQL refresh signals. An application can use either package independently.

## A channel

Connect authenticates each socket and returns an explicit map of channels for that connection. This example exposes a public echo channel.

```go
func echo(ctx context.Context, params jsontext.Value) (actioncable.Channel, error) {
    return actioncable.Channel{
        Actions: map[string]actioncable.Action{
            "say": func(ctx context.Context, data jsontext.Value) (any, error) {
                return data, nil
            },
        },
    }, nil
}

func connect(r *http.Request) (actioncable.Connection, error) {
    return actioncable.Connection{
        Channels: map[string]actioncable.Subscribe{"Echo": echo},
    }, nil
}

sockets := &actioncable.Server{Connect: connect}
mux.Handle("GET /cable", sockets)
```

`bin/grail generate javascript` adds the Rails client to a
[generated app](../cmd/grail/README.md#add-turbo-stimulus-and-the-action-cable-client).
Test channels with [cabletest](cabletest/README.md). In an app with its own
JavaScript build, install the npm package. Call the action after confirmation.

```js
import { createConsumer } from "@rails/actioncable"

const consumer = createConsumer("/cable")
const echo = consumer.subscriptions.create({channel: "Echo", room_id: 7}, {
  connected() { this.perform("say", {text: "hello"}) },
  received(data) { console.log(data.text) }
})
```

The [client integration test](client_test.go) runs the sibling Rails checkout’s JavaScript bundle under Node with a real WebSocket. It skips when the bundle or Node WebSocket is unavailable. The [socket tests](server_test.go) run with Go alone.

## Several replies to one command

Return `actioncable.Replies` from a successful action for a short,
ordered series. For example, a history action can deliver a page of
messages followed by the position for the next page.

```go
return actioncable.Replies{messages, map[string]int64{"after": lastID}}, nil
```

The client receives two calls to `received` on the invoking subscription.
Returning `messages` alone sends a single JSON array. An empty
`Replies` sends nothing. A nil element sends JSON null. An action error
discards its result, including any replies.

Keep the series short. The socket finishes these writes before handling
other commands, including unsubscribe and heartbeat checks. A later
encoding or write failure cannot retract earlier frames. For live updates,
per-message authorization or a producer that needs to wait on the client,
use [Stream](#application-connections-and-channels) and its send callback.

## Application connections and channels

For an authenticated application, keep identity on one object per socket.
[Campfire](../examples/campfire/web/channels/connection.go) reads the session cookie in
`connect`, sets the remote identity and keeps the user ID and
token on the connection. Each room subscription gets a separate
[RoomSession](../examples/campfire/accounts/authentication.go). Its first
successful check records the membership ID. Leaving and rejoining
cannot revive a subscription tied to the previous membership.

When you supply both `Remote` and `Check`, the server calls `Check` before
welcome to catch a logout during setup. Set `CheckInterval: time.Minute`
to space out idle checks. Channel producers can still check the session
concurrently. If you render a message on demand, [check access again
after rendering](revocation_test.go), even on a cache hit.

Return `ErrReject` when a room loses access. The Rails client forgets the
rejected identifier and keeps the other rooms. A reconnect reloads the
remaining subscriptions. Always reauthorize, even if the caller presents
a previously signed room name. Return `ErrUnauthorized` for session loss
to stop reconnection across the entire socket.

For retained streams, decide how the client learns that it needs a new
snapshot. The [replay test](replay_test.go) rejects one stale cursor,
serves the other and lets the client resume with a known fresh position.
Campfire reconnects and reconciles its visible page with an
authorized HTTP read. Never advance past a gap without recovering the
missing application state.

## Browser origins and native clients

By default the browser must send one Origin matching the request scheme
and Host. Behind a TLS terminator that preserves Host, use
[`web.TrustProxies`](../web/proxy.go) to verify the public scheme.
Action Cable ignores X-Forwarded-Host. If the proxy rewrites Host,
set `Server.Origin` to the exact public origin, such as
`https://shop.example`.

For several frontends, use `AllowOrigin` alone. This replaces the
same-origin rule. Include the socket host explicitly if it also serves
a frontend. Configuring both origin options returns HTTP 503.

```go
sockets := &actioncable.Server{
    AllowOrigin: func(origin string) bool {
        return origin == "https://shop.example" || origin == "https://staff.example:8443"
    },
    Connect: connectSession,
    ConnectNative: connectDevice,
}
```

Leave `ConnectNative` unset for browser-only applications. When set, it
receives requests without Origin or Cookie. Authenticate the device on
each connection using a separate credential such as a bearer token
over TLS. Missing Origin alone establishes no identity. Empty, duplicate
and `null` origins fail before either callback. Both paths require
`actioncable-v1-json`.

## Lifecycle and access control

- The selected connection callback runs after the upgrade and before welcome. Return ErrUnauthorized to deny access without reconnecting. Check runs before each three-second heartbeat by default. A positive `CheckInterval` spaces heartbeat checks starting from welcome. It never delays the initial check for connections with `Remote`. Remote disconnects and channel authorization remain immediate.
- Subscribe receives the complete identifier object as JSON. Validate all parameters, authorize the channel and register any sources before returning. The server confirms only after setup succeeds. The exact identifier string distinguishes subscriptions. Duplicate subscribe commands are ignored. Unknown channels and subscriptions over the limit receive a rejection.
- Each socket serializes commands. Actions receive the JSON inside the command’s data string. The default action is receive. Only names in Actions are callable. A non-nil return value goes to that subscription. Unknown actions and messages to absent subscriptions are ignored.
- Stream starts after confirmation and can run concurrently with actions. Call `send(ctx, value)` with the context passed to the producer. Transmit marshals before handing off to the serial writer. It waits for the socket write result unless canceled. A sequential producer can then check access for the next message. Cancellation cannot retract a write in progress. Success gives no delivery acknowledgement. See the [slow subscriber tests](pressure_test.go). Returning nil ends the producer and leaves the subscription active. ErrReject removes the subscription. Other errors close the connection, with reconnect enabled unless the error is ErrUnauthorized.
- Combine independent producers with `actioncable.Streams(messages, memberships)`. Each producer keeps its own ordering. A nil return ends that producer. An error or panic cancels its peers and cleanup waits for all of them. A connection-wide denial takes precedence over a subscription rejection. See [stream cancellation tests](disconnect_test.go).
- Stop work when the subscription context is canceled. Close runs after Stream exits, including during unsubscribe and connection teardown. If Subscribe registers a source before it rejects, return a Channel with Close alongside ErrReject. Connection.Close runs after all channel cleanup.
- A server keeps 1024 connections by default, and one address an eighth of those. An IPv6 /64 network counts as one address. Set `MaxPerIP` higher if most people share an office's address. Past either limit, the upgrade gets a 503.
- Each command defaults to a 32 KiB limit. The default maximum is 64 subscriptions per connection. Writes time out after five seconds. Bound application work separately. A blocked callback can delay heartbeats, command handling and shutdown.
- A callback panic stops the socket. Grail reports the stack without formatting the panic value and requests no reconnect if the transport still accepts a disconnect frame. Return errors for expected failures. A channel cleanup panic still lets sibling channels close.
- Call Server.Shutdown with a deadline during application shutdown. It stops upgrades, requests a reconnect with the server_restart reason and waits for channel cleanup, connection cleanup and reader exit. Cancellation gives an in-flight write up to 250 ms to finish. If it succeeds, the disconnect frame and close handshake share a separate 250 ms transport deadline. A failed write ends the connection without a disconnect frame. Application callbacks must honor cancellation. HTTP server shutdown alone does not drain hijacked sockets.

### Reporting failures

A server inherits [request subscribers](../report/README.md) and falls
back to `slog.Default()`. Campfire mounts its socket inside
`web.ReportErrors`, so its ordinary request logger also sees channel
failures. Set `Logger` to replace the log subscriber for this server.
Add `OnError` to receive reports from callbacks and the server itself.

```go
sockets.Logger = logger.With("component", "chat")
sockets.OnError = func(ctx context.Context, event report.Event) {
    failures.Add(ctx, event.Source)
}
```

The callback runs synchronously and may run on several goroutines.
Keep it short. Only trusted subscribers should receive the original error
and stack. The production log omits both. Server sources begin with
`application.action_cable.` and identify the failing operation, such as
`connect`, `check`, `action`, `stream` or `panic`.

An ordinary rejection, revoked session or canceled subscription needs no
report. A rejection joined with a database failure still reports the
failure. Clients see the same protocol responses in either case.

### Returning to a page from browser history

If a page disconnects its consumer on `pagehide`, the browser can restore
that same document with the socket still closed. Handle `pageshow` with
`event.persisted` in the shared client. [Campfire](../examples/campfire/web/assets/connection.js)
reloads rooms and import progress to recheck access and fetch current data.
If you keep the document to preserve edits, reconnect and refresh the
displayed data after subscription confirmation. A fresh subscription can
miss changes made while the page was away.

## Sharing a Rails subscription

The Rails JavaScript client groups listeners by the exact identifier
string. Two components listening before confirmation both get
`connected` and receive each reply. Removing the first listener leaves
the other active. The last removal sends the unsubscribe command.

A listener added after confirmation can receive messages without a
`connected` callback. The Rails client may keep retrying its subscribe
command. If components mount at different times, keep one subscription
and share its readiness and messages in the application. Use distinct
identifiers for independent lifetimes. See the [client trace](testdata/shared.mjs).

## Forwarding a retained topic

When the server already knows the topic, register it on the connection.
The [shop](../examples/guides/web/content/stock-channel.md) uses this
subscription as the `"Stock"` entry in `Connection.Channels`.

```go
stock := actioncable.SubscribeTo[string](listener, domain.StockTopic, check)
```

The browser cannot select another topic through its identifier. Each
subscriber starts at the current head. See the [standalone SQLite
test setup](../cable/README.md#retained-messages).

If the topic depends on subscription parameters, validate them in the
handler and call `Forward` there. Campfire does this for
[room messages](../examples/campfire/web/channels/room_messages_channel.go).

```go
return actioncable.Forward[string](ctx, listener, topic, checkMembership)
```

Both forms check access before subscribing and before each delivery,
even when a single read returned several messages.
Return `nil` to allow delivery,
`actioncable.ErrReject` to revoke the subscription or
`actioncable.ErrUnauthorized` to disconnect the client. Check current
membership and session state. A captured login-time flag cannot detect
revocation. Use `string` for text or `jsontext.Value` for a JSON value
that the publisher already encoded. See [Campfire's typing channel](../examples/campfire/web/channels/typing_notifications_channel.go).

When access depends on the payload, authorize the subscription first,
then use `StreamFrom` to check each event and select what to send.
Call `listener.Subscribe` before confirmation to capture the current
position. To replay retained events after a known position, use
`listener.Resume(topic, after)` instead. Handle a retention gap by
reloading authoritative state. `StreamFrom` owns the subscription and
closes it on setup failure or channel teardown.

```go
sub, err := listener.Subscribe(ctx, topic)
if err != nil {
    return actioncable.Channel{}, err
}
return actioncable.StreamFrom(sub, func(ctx context.Context, event cable.Message) (any, error) {
    return visibleNotice(ctx, session, event.Payload)
})
```

The callback runs for each delivery, including replay. If the event
identifies mutable data, load current state and check access after the
lookup. A delivery error discards the value. Return `nil, nil` to skip one event,
`nil, actioncable.ErrReject` to revoke the subscription, or
`nil, actioncable.ErrUnauthorized` to end the connection.
See [filtering and revocation](stream_test.go).

## Switching streams

An action can change one source while the channel keeps receiving alerts
and handling commands. After authorizing the requested room, return

```go
return actioncable.StreamChange{Name: "room", Stream: roomMessages(room)}, nil
```

To stop just that source, return `actioncable.StreamChange{Name: "room"}`.
Stopping an absent source succeeds. The empty name selects the initial
`Channel.Stream`. Choose a fixed set of names in application code. Each
live slot runs a goroutine and the subscription limit counts channels.

The socket cancels the old producer and waits for it to exit. Open
resources inside the replacement producer and defer their cleanup there.
A denial from the retiring producer can prevent the replacement from
starting. Keep cleanup prompt because the socket waits to handle commands.
`Channel.Close` runs once after all producers exit on channel removal.

Use `Reply` to acknowledge a change before the first new message. For a
readiness signal, send from inside the producer after registration as in
[the watch action](switch_test.go). Broadcasts during the handoff can be
missed. Resume a retained log from a known cursor when continuity matters.

To pause every stream on this subscription, including its initial
producer, return an action result like

```go
return actioncable.StopAllStreams{Reply: "paused"}, nil
```

The server cancels all producers before it waits for any of them.
Successful cleanup sends the optional reply. The channel stays open,
so another action can start a fresh source with `StreamChange`. Repeating
the pause is safe. A pause leaves other subscriptions alone. Cleanup
failures suppress the reply. A panic or access revocation prevents
reconnection. Other connection errors take precedence over rejection of
just this subscription. Reserve `Channel.Close` for resources that last
until unsubscribe or teardown.

## Remote disconnects

Use a [retained cable log](../cable/README.md) to disconnect matching sockets across processes. Configure one shared listener per server. Use an application-defined identity derived from authenticated state. For a composite identity, include every component in a stable, unambiguous format.

```go
log := cable.Log{DB: pg.Wrap(pool)}
server.Listener = &cable.Listener{Source: log, Hub: hub}

// During Connect, before returning the authenticated connection
id := actioncable.RemoteID(fmt.Sprintf("tenant/%d/user/%d", tenantID, userID))
return actioncable.Connection{
    Remote: id, Check: c.activeSession, CheckInterval: time.Minute,
    Channels: channels,
}, nil
```

The server opens the remote subscription before welcome, rechecks the session, and closes the subscription during socket teardown. Call `id.Disconnect(ctx, log, true)` from any process to request reconnection or pass `false` to stop automatic reconnect. SQLite uses `cable.Log` with the same API and no Hub. A broadcast through a transaction becomes visible on commit. Success means the command was written. Clients do not acknowledge it.

To combine revocation with other broadcasts, prepare the command first.
Pass the batch to the log backed by the transaction changing access.

```go
command, err := id.DisconnectCommand(true)
if err != nil {
    return err
}
return log.BroadcastBatch(ctx, append(events, command))
```

Each socket follows its own cursor starting at subscribe time. The server opens the subscription after Connect returns the authenticated identity. A command cancels ongoing work and sends a disconnect frame with reason `remote`. A read error or history gap closes the socket with reconnect enabled so the next handshake can reauthorize. Schedule trimming for the log. Trimming retains one position per targeted identity.

Reserve the `action_cable/` topic prefix for server commands. The topic contains the SHA-256 digest of the identity. Anyone with write access to these topics can disconnect clients. Revoke credentials independently. A disconnect issued before subscription
falls behind the new cursor. Supply `Check` to revalidate the session
after subscribing and during long sessions. Return `ErrUnauthorized` if
the session is no longer active. See [Campfire](../examples/campfire/web/channels/connection.go).

## Scope

The reference server paths are Action Cable’s server/socket.rb, connection/base.rb, connection/subscriptions.rb and channel/base.rb. The [JavaScript test](testdata/client.mjs) exercises subscribe, reject, perform, receive and unsubscribe. Grail uses explicit Go handlers. See [Campfire’s channels](../examples/campfire/web/channels/connection.go) for signed room names, presence and typing. Applications that need delivery acknowledgements must define them.
