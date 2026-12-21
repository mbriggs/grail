# Send a sale to an open browser

Show a sales notice on a signed-in seller's account page. Leave the page open, sign out in another tab and watch the connection close.

## Check the session {#session}

Start with the SQLite shop from [Catch up on stock changes](/guides/live-stock). You’ll also need [authentication](/guides/authentication#install) and [a seller account](/guides/authentication#seller). Keep the server stopped until you have edited the routes and template.

Every seller in this shop may see the same catalog. A shop with private catalogs would need to check membership and choose a topic for that catalog.

Create `web/channels/stock_channel.go`. The server shares one listener across connections. Each connection keeps its own session token.

The browser asks for a channel called `Stock`. The server decides which messages belong there. In this shop, [SubscribeTo](https://pkg.go.dev/github.com/mbriggs/grail/actioncable#SubscribeTo) connects every authorized subscriber to the same `packing.stock` topic. Each subscription gets its own position.

```go
package channels

import (
	"context"
	"embed"
	"net/http"

	"example.com/shop/domain"
	"github.com/mbriggs/grail/actioncable"
	"github.com/mbriggs/grail/cable"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/report"
	"github.com/mbriggs/grail/web"
)

//go:embed stock.js
var scripts embed.FS

func StockScript(w http.ResponseWriter, r *http.Request) {
	http.ServeFileFS(w, r, scripts, "stock.js")
}

func Stock(db record.DB, cookie web.SessionCookie) *actioncable.Server {
	listener := &cable.Listener{Source: cable.Log{DB: db}}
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
		stock := actioncable.SubscribeTo[string](listener, domain.StockTopic, check)
		return actioncable.Connection{
			Check:    check,
			Channels: map[string]actioncable.Subscribe{"Stock": stock},
		}, nil
	}
	return &actioncable.Server{Connect: connect}
}
```

The same check runs at four points. Each answers a different question.

| When | What the check decides |
| --- | --- |
| The browser opens the socket | May this seller connect? |
| The browser subscribes to `Stock` | May the seller start watching sales? |
| A sale arrives | May this seller still receive it? |
| The server sends a heartbeat | Has the seller signed out while the shop was quiet? |

Returning `ErrUnauthorized` ends the whole connection. If a seller loses access to one catalog but can still see others, return `ErrReject` from that subscription’s check.

In `web/routes.go`, import `"example.com/shop/web/channels"` and `"example.com/shop/web/controllers"`. Add these routes inside `Routes`, just before the call to `registerResources`.

```go
mux.Handle("GET /cable", channels.Stock(db, controllers.SessionCookie))
mux.HandleFunc("GET /scripts/stock.js", channels.StockScript)
```

The scaffold blocks scripts by default. In the same file, replace `&web.ScriptPolicy{}` with this policy. Only serve trusted JavaScript under `/scripts/`. Keep uploads on a separate path.

```go
&web.ScriptPolicy{Scripts: []string{"/scripts/"}}
```

Run `go mod tidy` after adding the WebSocket dependency. Leave the default same-origin check in place. The browser sends the shop's existing cookie on the upgrade request.

## Listen from the account page {#listen}

Append this to `web/views/session/show.html.grail`. The browser opens one socket and waits for the server's welcome before subscribing. Use the confirmed state to tell a working subscription apart from a network connection.

```html
<p role="status" id="stock">Connecting…</p>
<script type="module" src="/scripts/stock.js"></script>
```

Save the listener in `web/channels/stock.js`. The channel package embeds it when the server builds.

```javascript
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
window.addEventListener("pageshow", event => {
  if (event.persisted) location.reload()
})
```

Why reload? The Back button can restore a page from memory with the old notice and a closed socket. Reloading checks the seller's session again and opens a fresh connection if they're still signed in.

Run `bin/grail server` and sign in at [the account page](http://127.0.0.1:3000/session). Wait for **Watching sales**. A product ID is sent as text so even large database IDs stay exact.

## Make a sale {#sale}

In a second terminal, open the same shop directory. Create `cmd/sell/main.go`. The command uses the same database startup check and the same domain operation as a web handler.

```go
package main

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"strconv"

	"example.com/shop/domain"
	"example.com/shop/internal/boot"
)

func main() {
	if err := sell(); err != nil {
		slog.Error("sale failed", "error", err)
		os.Exit(1)
	}
}

func sell() error {
	if len(os.Args) != 2 {
		return errors.New("usage: sell PRODUCT_ID")
	}
	id, err := strconv.ParseInt(os.Args[1], 10, 64)
	if err != nil {
		return err
	}
	ctx := context.Background()
	pool, err := boot.Database(ctx)
	if err != nil {
		return err
	}
	defer pool.Close()
	return domain.SellAndNotify(ctx, boot.Wrap(pool), id, nil)
}
```

Try `go run ./cmd/sell` without an ID first. It should print `usage: sell PRODUCT_ID` and stop before opening the database.

Use an in-stock product from your development database. For a mug at `/products/1`, run the following command once. It **decrements the real count** in that database.

```bash
go run ./cmd/sell 1
```

The page should change to **Sold product 1** without a reload. Open `/session` in another tab. The new tab should say **Watching sales**. It starts at the current position, so it misses the earlier sale.

The command and the web server run in separate processes. They share a SQLite file. The listener finds the sale on its next poll. A [local hub](/guides/live-stock#local) can wake the listener sooner only when the sale runs inside the web server.

Sign out in the second tab. The first tab should say **Disconnected** after the next heartbeat. By default the server checks every three seconds.

## Decide what to replay {#replay}

For a notice like this one, starting fresh on reload is fine. For a full stock display, wait for confirmation, fetch the current inventory and refresh affected rows when a sale arrives. Repeat that sequence on reconnect.

If the browser needs every change since a saved position, authorize the topic in a subscription handler. Call [listener.Resume(topic, after)](https://pkg.go.dev/github.com/mbriggs/grail/cable#Listener.Resume) with the last position the browser applied. Pass the subscription to [StreamFrom](https://pkg.go.dev/github.com/mbriggs/grail/actioncable#StreamFrom). Include the position in each delivery and save it only after applying the change.

The first read can still find a gap. Decide how the browser will request [a fresh inventory](/guides/live-stock#gap) if its position expires. Opening the subscription alone doesn't check the history.

For automatic reconnection and multiple channels, the [Rails Action Cable client](https://guides.rubyonrails.org/action_cable_overview.html) handles the subscription protocol. Recheck who can see the data on every connection. When serving sockets in production, call [Server.Shutdown](https://pkg.go.dev/github.com/mbriggs/grail/actioncable#Server.Shutdown) before closing the pool so running channels can finish.
