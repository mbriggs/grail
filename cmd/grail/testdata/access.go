package web_test

import (
	"net/http/httptest"
	"testing"

	"example.com/shop/web"
)

// No connection is needed to present an empty draft or reject a guest.
func TestCatalogAccess(t *testing.T) {
	handler, err := web.Routes(nil)
	if err != nil {
		t.Fatal(err)
	}
	const want = 200
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, httptest.NewRequest("GET", "/products/new", nil))
	if w.Code != want || want == 302 && w.Header().Get("Location") != "/session/new?return_to=%2Fproducts%2Fnew" {
		t.Fatal(w.Code, w.Header(), w.Body)
	}
}
