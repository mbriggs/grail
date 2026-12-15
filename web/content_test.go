package web_test

import (
	"net/http/httptest"
	"testing"

	"github.com/mbriggs/grail/web"
)

func TestPrivateValidator(t *testing.T) {
	serve := func(method, tag string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "/timeline", nil)
		r.Header.Set("If-None-Match", tag)
		w := httptest.NewRecorder()
		web.ServePrivate(w, r, "text/plain", []byte("body"))
		return w
	}
	first := serve("GET", "")
	tag := first.Header().Get("ETag")
	if first.Code != 200 || tag == "" || first.Header().Get("Cache-Control") != "private, no-cache" || first.Body.String() != "body" {
		t.Fatal(first)
	}
	for _, candidate := range []string{tag, "W/" + tag, `"other", ` + tag, "*"} {
		w := serve("GET", candidate)
		if w.Code != 304 || w.Body.Len() > 0 || w.Header().Get("ETag") != tag {
			t.Fatal(candidate, w)
		}
	}
	if w := serve("HEAD", `"other"`); w.Code != 200 || w.Body.Len() != 0 {
		t.Fatal(w)
	}
}
