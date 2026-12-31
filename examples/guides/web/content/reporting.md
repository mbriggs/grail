# Trace a failed request

The carrier’s tracking service is down. One buyer can still see the last update for a parcel. Another sees an error page. Find both requests in the logs without recording either buyer’s order number.

## Start with the generated routes {#routes}

Open the shop’s `web/routes.go`. Follow `Routes` down to [web.App](https://pkg.go.dev/github.com/mbriggs/grail/web#App). Its handler assigns a fresh request ID, sends it in the `X-Request-ID` response header and adds it to the reporting context. Requests that reach the router each get their own reporting scope.

When a controller returns an unexpected error, Grail reports it. With no subscriber configured, the request logger includes the matched route pattern and request ID. A pattern such as `GET /orders/{reference}` tells you which handler failed without including the buyer’s order reference.

## Decide whether the request can succeed {#fallback}

Suppose the shop saves the last tracking update for each parcel. If it has one, show it with a **Last known status** label. Call [report.Send](https://pkg.go.dev/github.com/mbriggs/grail/report#Send) to record the outage as a handled warning.

If the shop has no update, return the error from the action. The dispatcher calls `web.Failure`, which reports the failure and sends a 500 response. A plain HTTP handler calls `web.Failure` directly.

Report the outcome you know. The shop can use the same error object for both buyers because each request has its own scope. Within one request Grail suppresses duplicate warnings. If that error later causes the request to fail, the unhandled failure still gets its own report.

## Check the actual log line {#log}

In either shop, save this in `web/reporting_test.go`. The test stands in for the carrier with one error and keeps a single tracking update in memory. It sends both requests through the same handler. A subscriber writes JSON to a buffer so you can inspect the log without changing the process logger.

```go
package web_test

import (
	"bytes"
	"encoding/json/v2"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/mbriggs/grail/report"
	"github.com/mbriggs/grail/web"
)

func TestOrderFailure(t *testing.T) {
	var logs bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logs, nil))
	log := report.Log(logger, "request_id", "route")
	ctx := report.WithSubscriber(t.Context(), "orders", log)
	offline := errors.New("carrier offline for private-customer")
	updates := map[string]string{"private-known": "In transit"}
	track := func(w http.ResponseWriter, r *http.Request) {
		status := updates[r.PathValue("reference")]
		if status == "" {
			web.Failure(w, r, offline)
			return
		}
		opts := report.Options{Source: "shop.tracking"}
		report.Send(r.Context(), offline, opts)
		if _, err := w.Write([]byte("Last known status: " + status)); err != nil {
			t.Error(err)
		}
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /orders/{reference}", track)
	handler, err := web.App{}.Handler(mux)
	if err != nil {
		t.Fatal(err)
	}

	get := func(ref string, want int) map[string]any {
		t.Helper()
		logs.Reset()
		req := httptest.NewRequestWithContext(ctx, "GET", "/orders/"+ref, nil)
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, req)
		if res.Code != want {
			t.Fatalf("status %d, want %d", res.Code, want)
		}
		if want == 200 && res.Body.String() != "Last known status: In transit" {
			t.Fatal("missing tracking update")
		}
		if strings.Contains(logs.String()+res.Body.String(), "private-") {
			t.Fatal("private value in log or response")
		}
		t.Log(logs.String())
		var entry map[string]any
		if err := json.Unmarshal(logs.Bytes(), &entry); err != nil {
			t.Fatal(err)
		}
		id := res.Header().Get("X-Request-ID")
		if id == "" || entry["request_id"] != id {
			t.Fatal("cannot trace response to log")
		}
		return entry
	}

	known := get("private-known", 200)
	if known["level"] != "WARN" || known["handled"] != true ||
		known["source"] != "shop.tracking" {
		t.Fatal(known)
	}
	missing := get("private-missing", 500)
	if missing["level"] != "ERROR" || missing["handled"] != false ||
		missing["route"] != "GET /orders/{reference}" {
		t.Fatal(missing)
	}
	if known["request_id"] == missing["request_id"] {
		t.Fatal("requests share an ID")
	}
}
```

```bash
go test -count=1 -v ./web -run '^TestOrderFailure$'
```

Each response has a different ID. Search the service logs for the buyer’s `X-Request-ID` and check what the shop did.

| Response | Log entry | What the buyer saw |
| --- | --- | --- |
| 200 | `WARN`, `handled=true`, `source=shop.tracking` | The previous tracking update |
| 500 | `ERROR`, `handled=false`, `route=GET /orders/{reference}` | An error page |

Move the two lines starting with `opts :=` and `report.Send` above the empty-status check. Rerun the test and look at the second request. You’ll see both `WARN` and `ERROR` with the same ID. The test fails because it expects one JSON object per request. Move the lines back below the early return and confirm the test passes.

## Read the error on your machine {#debug}

What if all the log tells you is `error_type=*errors.errorString`?
Reproduce the request with test data in a private development shop.
Under `bin/grail server`, the browser shows the message, route and request
ID in place of the error page. A panic also shows the failing line. If the request was a form, check what the
shop saved before you submit it again.

Jobs, JSON clients and Turbo Frames have no page to show. For those, start
the server with `--debug-errors` and look up the request ID in the
terminal. The `error` field now includes the message. In production the log
still has the types of the wrapped errors in `cause_types`, and PostgreSQL’s
`sqlstate` or SQLite’s `error_code` for database errors.

The flag applies to the server and any worker it starts. Error messages
can include customer data or credentials. Restart without the flag before
sharing logs. Grail rejects the flag outside development.

## Choose fields deliberately {#fields}

Installing a subscriber takes over from the fallback logger. `report.Log` records severity, source, disposition and error type. It includes only the extra fields you name. This example controls the only handler that supplies `route`. In a shared subscriber, another producer could put a full URL under that key. Check the source before including it or leave the field out.

Subscribers run synchronously and can receive simultaneous calls from different requests. Keep them short. A custom subscriber receives raw errors and stacks, so choose what leaves the process before forwarding an event.
