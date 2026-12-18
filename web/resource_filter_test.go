package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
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

func TestControllerQuery(t *testing.T) {
	// The Show filter would return 404 for the missing path ID if reached.
	actions := BindActions(productActions{}, Methods[*productActions]{Show: (*productActions).read})
	for _, raw := range []string{"before=%ZZ", "before=3&after=%", "key=1;key=2", "%ff=x", "name=one&name=%ff", "%00=val", "key=%00"} {
		r := httptest.NewRequest("GET", "/?"+raw, nil)
		w := httptest.NewRecorder()
		actions.Show(w, r)
		if w.Code != 400 || w.Body.Len() != 0 {
			t.Errorf("query %q returned %d %q", raw, w.Code, w.Body)
		}
	}
	for _, raw := range []string{"q=red+tea&id=1&id=2&extra=a%3Bb", ""} {
		r := httptest.NewRequest("POST", "/?"+raw, nil)
		r.SetPathValue("id", "7")
		r.PostForm = map[string][]string{"id": {"8"}}
		w := httptest.NewRecorder()
		base := Controller{Query: map[string][]string{"id": {"base"}}}
		err := Dispatch(w, r, base, func(c *Controller, _ context.Context) (Response, error) {
			if raw == "" {
				if len(c.Query) != 0 {
					t.Error(c.Query)
				}
			} else if c.Query.Get("q") != "red tea" || c.Query.Get("extra") != "a;b" || !slices.Equal(c.Query["id"], []string{"1", "2"}) {
				t.Error(c.Query)
			}
			return Head(204), nil
		})
		if err != nil || w.Code != 204 || base.Query.Get("id") != "base" {
			t.Fatal(w.Code, err, base.Query)
		}
	}
}
