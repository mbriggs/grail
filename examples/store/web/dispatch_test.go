package web

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"grail/web"
)

// Include invalid input conversion and rendering through the HTTP entry point.
// A nil database makes an accidental write fail the benchmark.
func BenchmarkCreateRejected(b *testing.B) {
	// Supply the masked token the editor needs to render another form.
	// Keep middleware and parsing outside the measured action.
	r := httptest.NewRequest(http.MethodPost, "/products", nil)
	web.Forms(http.HandlerFunc(func(_ http.ResponseWriter, form *http.Request) {
		r = r.WithContext(form.Context())
	})).ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/products/new", nil))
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
