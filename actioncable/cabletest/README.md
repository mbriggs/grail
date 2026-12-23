# Test a channel over a WebSocket

Import `github.com/mbriggs/grail/actioncable/cabletest` to connect to your
application as a browser would, with its cookies and origin.

```go
server := httptest.NewTLSServer(app)
defer server.Close()
defer app.Sockets.Shutdown(context.WithoutCancel(t.Context()))

customer := webtest.New(t, app, server.URL)
customer.SetSession(controllers.SessionCookie, token)
socket := cabletest.Dial(t, server.Client(), server.URL+"/cable", customer.Cookies("/cable")...)
if f := socket.Read(); f.Type != "welcome" {
    t.Fatal(f)
}
const stock = `{"channel":"Stock"}`
socket.Subscribe(stock)
if f := socket.Read(); f.Type != "confirm_subscription" || f.Identifier != stock {
    t.Fatal(f)
}
```

Shut the sockets down before the test ends, as above. Closing a test server
leaves open WebSockets running, and their channels would go on using a database
that the test is about to remove. Give the session the server's
own URL. Secure cookies need `NewTLSServer`.

`Read` returns every frame in order except heartbeats. A message for another
subscription can arrive before a confirmation, so check `Identifier`. Channel
data has an empty `Type` and its JSON in `Message`. `Perform` calls an action
on a confirmed channel.

To test sign-out, revoke the session, read the `disconnect` frame and call
`AssertClosed`. The client never reconnects.

Each call waits up to ten seconds and then fails the test. Call them from the
test's own goroutine. For load tests or a rejected handshake, use a WebSocket
client directly. To test a subscription's checks without a network, call the
`Subscribe` function you registered.

[Campfire](../../examples/campfire/main_test.go) checks its subscriptions while
a real server process shuts down.
