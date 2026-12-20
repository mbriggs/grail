package web

import (
	"net/http/httptest"
	"testing"
)

func TestScriptFreeStore(t *testing.T) {
	w := httptest.NewRecorder()
	Routes(nil).ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), "GET", "/products/new", nil))
	if got := w.Header().Get("Content-Security-Policy"); w.Code != 200 || got != "frame-ancestors 'none'; object-src 'none'; base-uri 'self'; script-src 'none'; worker-src 'none'" {
		t.Fatalf("new product response %d, policy %q", w.Code, got)
	}
}
