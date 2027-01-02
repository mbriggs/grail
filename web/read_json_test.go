package web_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/mbriggs/grail/web"
	"github.com/mbriggs/grail/web/webtest"
)

type deviceController struct{ web.Controller }

func (*deviceController) Filters() web.Filters[*deviceController] {
	return web.Filters[*deviceController]{
		{Rescue: func(_ *deviceController, _ context.Context, err error) (web.Response, error) {
			if errors.Is(err, errOffline) {
				return web.RenderText("offline", 503), nil
			}
			return nil, err
		}},
		{Rescue: web.JSONErrors[*deviceController], Except: []string{"Update"}}, // The last one is asked first.
	}
}

var errOffline = errors.New("the device is offline")

// severalFaults can't be compared, and neither can model.Errors.
type severalFaults []string

func (f severalFaults) Error() string { return strings.Join(f, ", ") }

type subscription struct {
	Endpoint string `json:"endpoint"`
	Keys     struct {
		Auth string `json:"auth"`
	} `json:"keys"`
}

func (c *deviceController) Create(context.Context) (web.Response, error) {
	in, err := web.ReadJSON[subscription](c.Request, 100)
	return web.RenderText(in.Endpoint+" "+in.Keys.Auth, 200), err
}

func (*deviceController) Destroy(context.Context) (web.Response, error) {
	return nil, errors.New("disk is full")
}

func (*deviceController) Show(context.Context) (web.Response, error) { return nil, errOffline }

func (*deviceController) Edit(context.Context) (web.Response, error) {
	return nil, severalFaults{"disk is full"}
}

func TestReadJSON(t *testing.T) {
	t.Parallel()
	mux := http.NewServeMux()
	create := (*deviceController).Create
	web.NewRoutes(mux).Resource("device", web.BindActions(deviceController{}, web.Methods[*deviceController]{Create: create, Update: create, Destroy: (*deviceController).Destroy, Show: (*deviceController).Show, Edit: (*deviceController).Edit}))
	client := webtest.New(t, mux, "https://shop.example")
	send := func(method, media, body string, status int) string {
		t.Helper()
		r := httptest.NewRequestWithContext(t.Context(), method, "/device", strings.NewReader(body))
		r.Header.Set("Content-Type", media)
		return strings.TrimSpace(client.Do(r, status).Body.String())
	}
	const body = `{"endpoint":"a","keys":{"auth":"b"},"extra":[1]}`
	if got := send("POST", "application/json; charset=utf-8", body, 200); got != "a b" {
		t.Error(got)
	}
	if got := send("POST", "application/json", `{"endpoint":"\\u0000"}`, 200); got != "\\u0000" {
		t.Errorf("refused an escaped backslash: %q", got)
	}
	for _, bad := range []string{"", "null", "[]", "{", body + "{}", `{"endpoint":1}`, `{"keys":{"auth":"a","auth":"b"}}`, `{"keys":{"auth":"a\u0000"}}`} {
		if got := send("POST", "application/json", bad, 400); got != `{"error":"The request isn't valid."}` {
			t.Error(bad, got)
		}
	}
	if got := send("POST", "application/json", body+strings.Repeat(" ", 100), 413); !strings.Contains(got, "too large") {
		t.Error(got)
	}
	if got := send("POST", "text/plain", body, 415); !strings.Contains(got, "application/json") {
		t.Error(got)
	}
	// Without the filter the statuses are the same.
	if got := send("PATCH", "application/json", "{", 400); strings.Contains(got, "error") {
		t.Error(got)
	}
	const failed = `{"error":"Something went wrong. Try again."}`
	if got := send("DELETE", "", "", 500); got != failed {
		t.Error("a failure of the application's own", got)
	}
	if got := strings.TrimSpace(client.Get("/device/edit", 500).Body.String()); got != failed {
		t.Error("an error that can't be compared", got)
	}
	if got := strings.TrimSpace(client.Get("/device", 503).Body.String()); got != "offline" {
		t.Error("an earlier Rescue, like a parent's, didn't get the error", got)
	}
	bare := httptest.NewRequestWithContext(t.Context(), "POST", "/", nil)
	bare.Header.Set("Content-Type", "application/json")
	bare.Body = nil
	if _, err := web.ReadJSON[subscription](bare, 9); web.ErrorStatus(err) != 400 {
		t.Error("no body", err)
	}
	if _, err := web.ReadJSON[subscription](httptest.NewRequestWithContext(t.Context(), "POST", "/", nil), 0); err == nil || web.ErrorStatus(err) != 500 {
		t.Error("read without a limit", err)
	}
}
