package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
)

type productActions struct{ Controller }

func (*productActions) Filters() Filters[*productActions] {
	return Filters[*productActions]{{Before: (*productActions).RequireID, Only: []string{"Show"}}}
}

func (c *productActions) read(context.Context) (Response, error) {
	return func(w http.ResponseWriter) error {
		_, err := w.Write([]byte(strconv.FormatInt(c.ResourceID, 10)))
		return err
	}, nil
}

func TestRequireID(t *testing.T) {
	base := productActions{Controller{ResourceID: 99}}
	actions := BindActions(base, Methods[*productActions]{Index: (*productActions).read, Show: (*productActions).read})
	for _, id := range []string{"", "0", "-1", "abc", "9223372036854775808", "42"} {
		r := httptest.NewRequest("GET", "/?id=17", nil)
		r.SetPathValue("id", id)
		w := httptest.NewRecorder()
		actions.Show(w, r)
		if id == "42" {
			if w.Code != 200 || w.Body.String() != id {
				t.Fatal(w)
			}
		} else if w.Code != 404 {
			t.Errorf("id %q got %d", id, w.Code)
		}
		w = httptest.NewRecorder()
		actions.Index(w, r)
		if w.Code != 200 || w.Body.String() != "0" || base.ResourceID != 99 {
			t.Fatalf("id %q leaked into index or base: %v %d", id, w, base.ResourceID)
		}
	}
}

func BenchmarkRouteFilter(b *testing.B) {
	actions := BindActions(productActions{}, Methods[*productActions]{Show: (*productActions).read})
	for _, id := range []string{"42", "bad"} {
		b.Run(id, func(b *testing.B) {
			r := httptest.NewRequest("GET", "/", nil)
			r.SetPathValue("id", id)
			b.ReportAllocs()
			for b.Loop() {
				w := httptest.NewRecorder()
				actions.Show(w, r)
				if id == "42" && w.Body.String() != id || id == "bad" && w.Code != 404 {
					b.Fatal(w)
				}
			}
		})
	}
}
