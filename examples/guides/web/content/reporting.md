# Trace a failed request

A buyer sees a server error on an order page. Use the request ID to find the failure without asking them to send you the order link.

## Start with the generated routes {#routes}

Open the shop's `web/routes.go`. The generated application already wraps the mux in `web.ReportErrors` and puts `web.RequestIDs` outside it. The outer handler assigns an ID, sets the `X-Request-ID` response header and adds the ID to the reporting context. The inner handler starts a fresh reporting scope.

When a controller returns an unexpected error, Grail reports it. With no subscriber configured, the request logger includes the matched route pattern and request ID. A pattern such as `GET /orders/{reference}` tells you which handler failed without including the buyer's order reference.

## Check the actual log line {#log}

In either shop, save this in `web/reporting_test.go`. This test installs a subscriber for one request so you can inspect its output without replacing the process logger.

```go
package web_test

import (
	"bytes"
	"encoding/json"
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
	ctx := report.WithSubscriber(t.Context(), "orders", report.Log(logger, "request_id", "route"))
	mux := http.NewServeMux()
	mux.HandleFunc("GET /orders/{reference}", func(w http.ResponseWriter, r *http.Request) {
		web.Failure(w, r, errors.New("failed order lookup for private-customer"))
	})
	handler := web.RequestIDs(web.ReportErrors(mux))
	req := httptest.NewRequestWithContext(ctx, "GET", "/orders/private-reference", nil)
	res := httptest.NewRecorder()
	handler.ServeHTTP(res, req)

	id := res.Header().Get("X-Request-ID")
	if res.Code != http.StatusInternalServerError || id == "" {
		t.Fatalf("status %d, request ID %q", res.Code, id)
	}
	var entry map[string]any
	if err := json.Unmarshal(logs.Bytes(), &entry); err != nil {
		t.Fatal(err)
	}
	if entry["request_id"] != id || entry["route"] != "GET /orders/{reference}" || entry["handled"] != false {
		t.Fatalf("unexpected report %v", entry)
	}
	if strings.Contains(logs.String()+res.Body.String(), "private-") {
		t.Fatal("private value in log or response")
	}
}
```

```bash
go test -count=1 -v ./web -run '^TestOrderFailure$'
```

The test expects one JSON object. It fails if the order reference appears, if the handler leaks the error message or if the two IDs differ. A response ID is useful only if someone can search the service logs for it.

## Choose fields deliberately {#fields}

Installing a subscriber takes over from the fallback logger. `report.Log` records severity, source, disposition and error type. It includes only the extra fields you name. This example controls the only handler that supplies `route`. In a shared subscriber, another producer could put a full URL under that key. Check the source before including it or leave the field out.

If the application recovers from a failure, such as serving an older quote, use [report.Send](https://pkg.go.dev/github.com/mbriggs/grail/report#Send) for a handled warning. If the operation must fail, return the error to the dispatcher. Reporting a handled warning first can suppress the subsequent failure report in the same scope.

Subscribers run synchronously and can receive simultaneous calls from different requests. Keep them short. A custom subscriber receives raw errors and stacks, so choose what leaves the process before forwarding an event.
