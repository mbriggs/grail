package web_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/mbriggs/grail/examples/once/web"
	"github.com/mbriggs/grail/web/webtest"
)

func TestHealth(t *testing.T) {
	handler, err := web.ServerHandler(nil, "192.0.2.0/24")
	if err != nil {
		t.Fatal(err)
	}
	client := webtest.New(t, handler, "http://shop.example")
	for path, want := range map[string]int{"/up": http.StatusOK, "/up.json": http.StatusOK, "/": http.StatusBadRequest} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.RemoteAddr = "192.0.2.10:443"
		client.Do(req, want)
	}
}
