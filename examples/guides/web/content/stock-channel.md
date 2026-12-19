# Send a sale to an open browser

Show a sales notice on a signed-in seller's account page. Leave the page open, sign out in another tab and watch the connection close.

## Check the session {#session}

Start with the SQLite shop from [Catch up on stock changes](/guides/live-stock). Keep the server stopped until you have edited the routes and template. Every seller in this shop may see the same catalog. A shop with private catalogs would need to check membership and choose a topic for that catalog.

Create `web/channels/stock_channel.go`. The server shares one listener across connections. Each connection closes over its own session token. Only the server chooses the stock topic.

```go
package channels

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"

	"example.com/shop/domain"
	"github.com/mbriggs/grail/actioncable"
	"github.com/mbriggs/grail/cable"
	"github.com/mbriggs/grail/report"
	"github.com/mbriggs/grail/web"
)

func Stock(db *sql.DB, cookie web.SessionCookie) *actioncable.Server {
	listener := cable.Stream{Source: cable.SQLite{DB: db}}.Shared()
	connect := func(r *http.Request) (actioncable.Connection, error) {
		token := cookie.Token(r)
		check := func(ctx context.Context) error {
			_, err := domain.Resume(ctx, db, token)
			if report.IsOnly(err, domain.ErrUnauthorized) {
				return actioncable.ErrUnauthorized
			}
			return err
		}
		if err := check(r.Context()); err != nil {
			return actioncable.Connection{}, err
		}
		subscribe := func(ctx context.Context, _ json.RawMessage) (actioncable.Channel, error) {
			return actioncable.Forward[string](ctx, listener, domain.StockTopic, check)
		}
		return actioncable.Connection{
			Check:    check,
			Channels: map[string]actioncable.Subscribe{"Stock": subscribe},
		}, nil
	}
	return &actioncable.Server{Connect: connect}
}
```

The first check controls admission. `Connection.Check` catches sign-out even when no products sell. `Forward` checks access at subscription and before forwarding each sale. Returning `ErrUnauthorized` ends the whole connection. For loss of access to just one subscription, return `ErrReject` from its authorization callback.

In `web/routes.go`, import `"example.com/shop/web/channels"`. Add this line inside `Routes`, just above `// grail:resources`.

```go
mux.Handle("GET /cable", channels.Stock(db, controllers.SessionCookie))
```

Run `go mod tidy` after adding the WebSocket dependency. Leave the default same-origin check in place. The browser sends the shop's existing cookie on the upgrade request.

## Listen from the account page {#listen}

Append this to `web/views/session/show.html.grail`. The browser opens one socket and waits for the server's welcome before subscribing. Use the confirmed state to tell a working subscription apart from a network connection.

```html
<p role="status" id="stock">Connecting…</p>
<script type="module">
  const status = document.querySelector("#stock")
  const socket = new WebSocket("/cable", "actioncable-v1-json")
  const identifier = JSON.stringify({channel: "Stock"})
  socket.onmessage = event => {
    const frame = JSON.parse(event.data)
    if (frame.type === "welcome") {
      socket.send(JSON.stringify({command: "subscribe", identifier}))
    } else if (frame.identifier === identifier) {
      if (frame.type === "confirm_subscription") status.textContent = "Watching sales"
      if (frame.type === "reject_subscription") status.textContent = "Access denied"
      if (frame.message) status.textContent = "Sold product " + frame.message
    }
  }
  socket.onclose = () => { status.textContent = "Disconnected" }
  window.addEventListener("pagehide", () => socket.close())
</script>
```

Run `bin/grail server` and sign in at [the account page](http://127.0.0.1:3000/session). Wait for **Watching sales**. A product ID is sent as text so even large database IDs stay exact.

## Make a sale {#sale}

In a second terminal, open the same shop directory. Create `cmd/sell/main.go`. The command uses the same database startup check and the same domain operation as a web handler.

```go
package main

import (
	"context"
	"log"
	"os"
	"strconv"

	"example.com/shop/domain"
	"example.com/shop/internal/boot"
)

func main() {
	if len(os.Args) != 2 {
		log.Fatal("usage: sell PRODUCT_ID")
	}
	id, err := strconv.ParseInt(os.Args[1], 10, 64)
	if err != nil {
		log.Fatal(err)
	}
	ctx := context.Background()
	db, err := boot.Database(ctx)
	if err != nil {
		log.Fatal(err)
	}
	err = domain.SellAndNotify(ctx, db, id)
	db.Close()
	if err != nil {
		log.Fatal(err)
	}
}
```

Use an in-stock product from your development database. For a mug at `/products/1`, run the following command once. It **decrements the real count** in that database.

```bash
go run ./cmd/sell 1
```

The page should change to **Sold product 1** without a reload. Open `/session` in another tab and sign out. The first tab should say **Disconnected** after the next heartbeat.

## Decide what to replay {#replay}

This notice only covers sales after confirmation. Reloading starts a new subscription. To rebuild a full stock display, fetch authorized inventory after subscribing and refresh affected rows on new events. For a durable cursor, use the [reconnect and gap policy](/guides/live-stock#reconnect) with [StreamFrom](https://pkg.go.dev/github.com/mbriggs/grail/actioncable#StreamFrom).

For automatic reconnection and multiple channels, the [Rails Action Cable client](https://guides.rubyonrails.org/action_cable_overview.html) handles the subscription protocol. Recheck who can see the data on every connection. When serving sockets in production, call [Server.Shutdown](https://pkg.go.dev/github.com/mbriggs/grail/actioncable#Server.Shutdown) before closing the pool so running channels can finish.
