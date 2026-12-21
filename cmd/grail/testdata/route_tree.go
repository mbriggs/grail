package web_test

import (
	"net/http/httptest"
	"strings"
	"testing"

	"example.com/shop/web"
)

func TestRouteTree(t *testing.T) {
	t.Setenv("RESET_KEY", strings.Repeat("ab", 32))
	handler, err := web.Routes(nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		method, path string
		status       int
		body, allow  string
	}{
		{"GET", "/products/17/reviews/42", 200, "17/42", ""},
		{"HEAD", "/products/17/reviews/42", 200, "", ""},
		{"OPTIONS", "/products/17/reviews/42", 405, "", "GET, HEAD"},
		{"GET", "/products/17/reviews", 404, "", ""},
		{"GET", "/products/17/stock", 200, "17", ""},
		{"GET", "/products/17/Stock", 404, "", ""},
		{"GET", "/ready", 204, "", ""},
		{"POST", "/webhook", 401, "", ""},
		{"OPTIONS", "/products/17", 405, "", "DELETE, GET, HEAD, PATCH, PUT"},
		{"OPTIONS", "/passwords", 405, "", "PATCH, POST"},
		{"OPTIONS", "/session", 405, "", "DELETE, GET, HEAD, POST"},
	} {
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest(tc.method, tc.path, nil))
		if w.Code != tc.status || w.Header().Get("Allow") != tc.allow || tc.body != "" && w.Body.String() != tc.body {
			t.Errorf("%s %s: %d Allow=%q body=%q", tc.method, tc.path, w.Code, w.Header().Get("Allow"), w.Body)
		}
	}
}
