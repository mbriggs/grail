package web

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
)

// Include invalid input conversion and rendering through the HTTP entry point.
// A nil database makes an accidental write fail the benchmark.
func BenchmarkCreateRejected(b *testing.B) {
	r := httptest.NewRequest(http.MethodPost, "/products", nil)
	r.PostForm = url.Values{"product[name]": {" "}, "product[inventory_count]": {"twelve"}}
	products := Products{Paths: "/products"}
	b.ReportAllocs()
	for b.Loop() {
		w := httptest.NewRecorder()
		products.Create(w, r)
		if w.Code != http.StatusUnprocessableEntity {
			b.Fatal(w.Code)
		}
	}
}
