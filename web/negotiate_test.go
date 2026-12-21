package web

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/mbriggs/grail/internal/testcases"
)

func FuzzQuotedParameter(f *testing.F) {
	f.Add("x,application/json,z")
	f.Add(`a\",application/json,x`)
	f.Fuzz(func(t *testing.T, value string) {
		escaped := strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(value)
		html := `text/html;profile="` + escaped + `"`
		r := &http.Request{Header: http.Header{"Accept": {html}}}
		if negotiate(r, HTML, JSON) == JSON {
			t.Fatal("quoted text selected JSON")
		}
		r.Header.Set("Accept", html+";q=0.2, application/json;q=0.8")
		if negotiate(r, HTML, JSON) != JSON {
			t.Fatal("quoted text hid JSON")
		}
	})
}

func TestNegotiate(t *testing.T) {
	const csv = "text/csv"
	for _, tc := range []struct {
		want   string
		header []string
	}{
		{header: nil, want: HTML},
		{header: []string{""}, want: ""},
		{header: []string{"invalid, , /, */json, image/png"}, want: ""},
		{header: []string{"text/*;q=0", "*/*;q=0"}, want: ""},
		{header: []string{"text/*;q=0", "*/*"}, want: JSON},
		{header: []string{"text/*;q=0, text/csv;q=0.1"}, want: csv},
		{header: []string{"TEXT/*;Q=0.99, */*;q=0.9"}, want: HTML},
		{header: []string{"text/html;q=0.501, application/json;q=0.509"}, want: JSON},
		{header: []string{"text/html;q=1.000, application/json;q=0.999"}, want: HTML},
		{header: []string{"text/csv;q=0.001"}, want: csv},
		{header: []string{"application/json;q=0.1234, text/html;q=1.01"}, want: ""},
		{header: []string{"application/json;q=+1, text/html;q=1e0, text/csv;q=NaN"}, want: ""},
		{header: []string{"application/json;q=0.3, text/*;q=0.5", "text/csv;q=0.4"}, want: HTML},
		{header: []string{"application/json;q=0.5, text/*;q=0.5"}, want: JSON},
		{header: []string{"*/*, text/*, text/csv"}, want: csv},
		{header: []string{"text/csv", "text/html"}, want: csv},
		{header: []string{"text/csv;q=0.3, text/html;q=0.4, text/csv;q=0.5"}, want: csv},
		{header: []string{"application/json;q=0, application/*;q=1"}, want: ""},
		{header: []string{"application/json;q=0.8, */*;q=1"}, want: HTML},
		{header: []string{"text/html;q=0.1, */*;q=0.9"}, want: JSON},
		{header: []string{"text/html;q=0.1, text/*;q=0.9, */*;q=0.8"}, want: csv},
	} {
		r := &http.Request{Header: http.Header{"Accept": tc.header}}
		if got := negotiate(r, HTML, JSON, csv); got != tc.want {
			t.Errorf("%q got %q want %q", tc.header, got, tc.want)
		}
	}
	r := &http.Request{}
	if negotiate(r) != "" || negotiate(r, csv, HTML) != csv {
		t.Fatal("missing Accept must follow the offered order")
	}
}

func TestHealthExplicitJSON(t *testing.T) {
	r := httptest.NewRequestWithContext(t.Context(), "GET", "/up.json", nil)
	r.Header.Set("Accept", "text/html")
	w := httptest.NewRecorder()
	w.Header().Set("Vary", "Origin")
	health(w, r)
	if w.Header().Get("Content-Type") != JSON || strings.Join(w.Header().Values("Vary"), ",") != "Origin" {
		t.Fatal(w.Header())
	}
}

func FuzzNegotiate(f *testing.F) {
	f.Add("text/html;q=0, */*")
	f.Add("application/json;profile=\"a,b\"")
	f.Add("text/*;q=0.15")
	f.Fuzz(func(t *testing.T, raw string) {
		r := &http.Request{Header: http.Header{"Accept": {raw}}}
		got := negotiate(r, HTML, JSON)
		if got != "" && got != HTML && got != JSON {
			t.Fatal(got)
		}
		// A separate header line can't be swallowed by an unfinished quote.
		r.Header.Add("Accept", JSON)
		if negotiate(r, JSON) != JSON {
			t.Fatal("explicit JSON lost")
		}
	})
}

// An exact range gives each offer its own weight, independent of where
// the wildcard appears. A tie goes to the earlier exact range.
func TestAcceptWeights(t *testing.T) {
	weights := []string{"0", "0.001", "0.009", "0.5", "1"}
	for h, html := range weights {
		for j, json := range weights {
			for _, any := range weights {
				parts := []string{"text/html;q=" + html, "application/json;q=" + json, "*/*;q=" + any}
				for _, order := range [][3]int{{0, 1, 2}, {0, 2, 1}, {1, 0, 2}, {1, 2, 0}, {2, 0, 1}, {2, 1, 0}} {
					header := []string{parts[order[0]], parts[order[1]], parts[order[2]]}
					r := &http.Request{Header: http.Header{"Accept": header}}
					want := HTML
					switch {
					case h == 0 && j == 0:
						want = ""
					case j > h || j == h && (order[0] == 1 || order[2] == 0):
						want = JSON
					}
					if got := negotiate(r, HTML, JSON); got != want {
						t.Fatalf("%v got %q, want %q", header, got, want)
					}
				}
			}
		}
	}
}

func TestCustomFormats(t *testing.T) {
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Add("Vary", "Accept")
		format := negotiate(r, HTML, JSON, TurboStream, "text/csv", "image/avif")
		if format == "" {
			w.WriteHeader(http.StatusNotAcceptable)
			return
		}
		w.Header().Set("Content-Type", format)
	})
	for accept, status := range map[string]int{"image/avif": http.StatusOK, "image/png": http.StatusNotAcceptable} {
		r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/file.json", nil)
		r.Header.Set("Accept", accept)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != status || w.Header().Get("Vary") != "Accept" || status == http.StatusOK && w.Header().Get("Content-Type") != accept {
			t.Fatal(w.Code, w.Header())
		}
	}
}

func BenchmarkNegotiate(b *testing.B) {
	for _, tc := range []struct{ name, accept, want string }{
		{"json", "application/json", JSON},
		{"browser", "text/html, application/xhtml+xml, application/xml;q=0.9, */*;q=0.8", HTML},
		{"weighted", "application/json;q=0.9, text/html;q=0.5", JSON},
	} {
		b.Run(tc.name, func(b *testing.B) {
			r := &http.Request{Header: http.Header{"Accept": {tc.accept}}}
			b.ReportAllocs()
			for b.Loop() {
				if got := negotiate(r, HTML, JSON); got != tc.want {
					b.Fatalf("got %q, want %q", got, tc.want)
				}
			}
		})
	}
}

func TestNegotiatedVary(t *testing.T) {
	for _, tc := range []struct {
		before, want []string
	}{
		{nil, []string{"Accept"}},
		{[]string{"Accept-Language"}, []string{"Accept-Language", "Accept"}},
		{[]string{"Origin", "Accept-Encoding, aCCept "}, []string{"Origin", "Accept-Encoding, aCCept "}},
		{[]string{"*"}, []string{"*"}},
	} {
		r := httptest.NewRequestWithContext(t.Context(), "GET", "/", nil)
		r.Header.Set("Accept", JSON)
		w := httptest.NewRecorder()
		for _, value := range tc.before {
			w.Header().Add("Vary", value)
		}
		HTMLOnly(func(http.ResponseWriter, *http.Request) { t.Fatal("unexpected dispatch") })(w, r)
		if w.Code != 406 || !slices.Equal(w.Result().Header.Values("Vary"), tc.want) {
			t.Errorf("HTMLOnly: got %d %v, want 406 %v", w.Code, w.Header(), tc.want)
		}
		w = httptest.NewRecorder()
		w.Header()["Vary"] = slices.Clone(tc.before)
		err := Dispatch(w, r, Controller{}, func(c *Controller, _ context.Context) (Response, error) {
			if c.Negotiate(HTML) != "" || c.Negotiate(HTML, JSON) != JSON {
				t.Fatal("changed negotiation result")
			}
			return func(w http.ResponseWriter) error { w.WriteHeader(204); return nil }, nil
		})
		if err != nil || !slices.Equal(w.Result().Header.Values("Vary"), tc.want) {
			t.Errorf("controller: got %v %v, want %v", w.Header(), err, tc.want)
		}
	}
	w := httptest.NewRecorder()
	r := httptest.NewRequestWithContext(t.Context(), "GET", "/", nil)
	failed := errors.New("failed render")
	err := Dispatch(w, r, Controller{}, func(c *Controller, _ context.Context) (Response, error) {
		if c.Negotiate(HTML, JSON) != HTML {
			t.Fatal("lost default")
		}
		return nil, failed
	})
	if !errors.Is(err, failed) || w.Header().Get("Vary") != "" {
		t.Fatalf("leaked headers %v, err %v", w.Header(), err)
	}
}

func TestHTMLOnly(t *testing.T) {
	for accept, want := range map[string]int{
		"": 204,
		TurboStream + ", text/html, application/xhtml+xml": 204,
		TurboStream:          406,
		"text/html;q=0, */*": 406,
	} {
		called := false
		r := httptest.NewRequestWithContext(t.Context(), "POST", "/", nil)
		r.Header.Set("Accept", accept)
		if accept == "" {
			r.Header.Del("Accept")
		}
		w := httptest.NewRecorder()
		w.Header().Set("Vary", "Origin")
		HTMLOnly(func(w http.ResponseWriter, r *http.Request) {
			called = true
			w.WriteHeader(204)
		})(w, r)
		if called != (want == 204) || w.Code != want || strings.Join(w.Header().Values("Vary"), ",") != "Origin,Accept" {
			t.Errorf("Accept %q: called=%v, status=%d, headers=%v", accept, called, w.Code, w.Header())
		}
	}
}

func TestSensitiveHTML(t *testing.T) {
	for accept, want := range map[string]int{HTML: 500, JSON: 406} {
		w := httptest.NewRecorder()
		w.Header().Set("Referrer-Policy", "strict-origin-when-cross-origin")
		w.Header().Set("Cache-Control", "public")
		r := httptest.NewRequestWithContext(t.Context(), "GET", "/reset/token", nil)
		r.Header.Set("Accept", accept)
		SensitiveHTML(func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "failed", 500)
		})(w, r)
		res := w.Result()
		testcases.Close(t, res.Body)
		if res.StatusCode != want || res.Header.Get("Vary") != "Accept" ||
			res.Header.Get("Referrer-Policy") != "no-referrer" || res.Header.Get("Cache-Control") != "no-store" {
			t.Errorf("Accept %q got %d %v", accept, res.StatusCode, res.Header)
		}
	}
}
