package web

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"testing"

	"github.com/mbriggs/grail/internal/failurehook"
)

type productActions struct{ Controller }

func (c *productActions) read(_ context.Context, id int64) (Response, error) {
	return func(w http.ResponseWriter) error {
		_, err := w.Write([]byte(strconv.FormatInt(id, 10)))
		return err
	}, nil
}

func (c *productActions) index(context.Context) (Response, error) {
	return func(w http.ResponseWriter) error {
		_, err := w.Write([]byte("index:" + c.Request.PathValue("id")))
		return err
	}, nil
}

func TestRequireID(t *testing.T) {
	original := httptest.NewRequestWithContext(t.Context(), "GET", "/99", nil)
	original.SetPathValue("id", "99")
	base := productActions{Controller{Request: original}}
	actions := BindActions(base, Methods[*productActions]{Index: (*productActions).index, Show: WithID((*productActions).read)})
	for _, id := range []string{"", "0", "-1", "abc", "9223372036854775808", "42"} {
		r := httptest.NewRequestWithContext(t.Context(), "GET", "/?id=17", nil)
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
		if w.Code != 200 || w.Body.String() != "index:"+id || base.Request != original || original.PathValue("id") != "99" {
			t.Fatalf("unexpected request for id %q in index or base: %v %v", id, w, base.Request)
		}
	}
}

func BenchmarkRouteFilter(b *testing.B) {
	actions := BindActions(productActions{}, Methods[*productActions]{Show: WithID((*productActions).read)})
	for _, id := range []string{"42", "bad"} {
		b.Run(id, func(b *testing.B) {
			r := httptest.NewRequestWithContext(b.Context(), "GET", "/", nil)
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
	// The Show binding would return 404 for the missing path ID if reached.
	actions := BindActions(productActions{}, Methods[*productActions]{Show: WithID((*productActions).read)})
	for _, raw := range []string{"before=%ZZ", "before=3&after=%", "key=1;key=2", "%ff=x", "name=one&name=%ff", "%00=val", "key=%00"} {
		r := httptest.NewRequestWithContext(t.Context(), "GET", "/?"+raw, nil)
		w := httptest.NewRecorder()
		actions.Show(w, r)
		if w.Code != 400 || w.Body.Len() != 0 {
			t.Errorf("query %q returned %d %q", raw, w.Code, w.Body)
		}
	}
	for _, raw := range []string{"q=red+tea&id=1&id=2&extra=a%3Bb", ""} {
		r := httptest.NewRequestWithContext(t.Context(), "POST", "/?"+raw, nil)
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

type memberActions struct{ Controller }

func (*memberActions) Filters() Filters[*memberActions] {
	return Filters[*memberActions]{{Before: func(c *memberActions, ctx context.Context) (Response, error) {
		if !c.Query.Has("allowed") {
			return Head(403), nil
		}
		return nil, nil
	}}}
}

func TestWithID(t *testing.T) {
	var calls int
	member := WithID(func(c *memberActions, ctx context.Context, id int64) (Response, error) {
		calls++
		if id != 42 || ctx != c.Request.Context() {
			t.Fatal("wrong path or request context", id)
		}
		return Head(204), nil
	})
	actions := BindActions(memberActions{}, Methods[*memberActions]{Destroy: member})
	for _, tc := range []struct {
		path, id string
		status   int
	}{
		{"/bad", "bad", 403}, {"/bad?allowed&id=42", "bad", 404}, {"/42?allowed&id=3", "42", 204},
	} {
		r := httptest.NewRequestWithContext(t.Context(), "DELETE", tc.path, nil)
		r.SetPathValue("id", tc.id)
		r.PostForm = map[string][]string{"id": {"4"}}
		w := httptest.NewRecorder()
		actions.Destroy(w, r)
		if w.Code != tc.status {
			t.Errorf("%s: %d", tc.path, w.Code)
		}
	}
	if calls != 1 {
		t.Fatalf("action ran %d times", calls)
	}
}

func TestNarrowID(t *testing.T) {
	member := WithPathID("venue", func(_ *memberActions, _ context.Context, id int32) (int32, error) { return id, nil })
	for raw, want := range map[string]int32{"7": 7, "2147483647": 2147483647, "2147483648": 0, "4294967303": 0, "9223372036854775807": 0, "-1": 0, "x": 0} {
		r := httptest.NewRequestWithContext(t.Context(), "GET", "/", nil)
		r.SetPathValue("venue", raw)
		id, err := member(&memberActions{Controller{Request: r}}, t.Context())
		if want == 0 && !errors.Is(err, sql.ErrNoRows) || want != 0 && (err != nil || id != want) {
			t.Error(raw, id, err)
		}
	}
}

func TestWithIDNil(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Error("accepted nil member action")
		}
	}()
	WithID[*memberActions, Response, int64](nil)
}

func TestNamedMemberMiddleware(t *testing.T) {
	var trace []string
	wrap := func(label string) func(http.HandlerFunc) http.HandlerFunc {
		return func(next http.HandlerFunc) http.HandlerFunc {
			return func(w http.ResponseWriter, r *http.Request) {
				trace = append(trace, label)
				next(w, r)
				trace = append(trace, "/"+label)
			}
		}
	}
	actions := BindActions(productActions{}, Methods[*productActions]{Show: WithPathID("room", (*productActions).read)}, wrap("outer"), wrap("inner"))
	for _, tc := range []struct {
		room   string
		status int
	}{{"42", 200}, {"0", 404}, {"", 404}} {
		trace = nil
		r := httptest.NewRequestWithContext(t.Context(), "GET", "/?room=3", nil)
		r.SetPathValue("id", "9")
		r.SetPathValue("room", tc.room)
		w := httptest.NewRecorder()
		actions.Show(w, r)
		if w.Code != tc.status || tc.status == 200 && w.Body.String() != "42" || !slices.Equal(trace, []string{"outer", "inner", "/inner", "/outer"}) {
			t.Fatal(w.Code, w.Body.String(), trace)
		}
	}
}

func TestMissingPathParameter(t *testing.T) {
	read := func(_ *memberActions, _ context.Context, _ int64) (Response, error) { return Head(204), nil }
	for _, tc := range []struct {
		pattern, path, name string
		status              int
	}{
		{"/products/{product}", "/products/7", "id", 500},
		{"/products/{id}", "/products/7", "id", 204},
		{"/products/{id}", "/products/zero", "id", 404},
		{"/files/{id...}", "/files/", "id", 404},
		{"/products/{id}/reviews/{review}", "/products/7/reviews/8", "review", 204},
	} {
		var failure error
		mux := http.NewServeMux()
		mux.HandleFunc(tc.pattern, BindActions(memberActions{}, Methods[*memberActions]{Show: WithPathID(tc.name, read)}).Show)
		r := httptest.NewRequestWithContext(t.Context(), "GET", tc.path+"?allowed", nil)
		r = r.WithContext(failurehook.With(r.Context(), func(err error) { failure = err }))
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		if w.Code != tc.status {
			t.Errorf("%s returned %d, want %d", tc.path, w.Code, tc.status)
		}
		if tc.status == 500 && (failure == nil || failure.Error() != `web: route "/products/{product}" has no {id} parameter`) {
			t.Error(failure)
		}
	}
}

func TestWithIDs(t *testing.T) {
	func() {
		defer func() {
			if recover() == nil {
				t.Error("accepted one name twice")
			}
		}()
		WithIDs("id", "id", func(*memberActions, context.Context, int64, int64) (Response, error) { return Head(204), nil })
	}()
	mux := http.NewServeMux()
	action := WithIDs("id", "review", func(_ *memberActions, _ context.Context, parent, child int64) (Response, error) {
		return RenderText(fmt.Sprint(parent, " ", child), 200), nil
	})
	mux.HandleFunc("/products/{id}/reviews/{review}", BindActions(memberActions{}, Methods[*memberActions]{Show: action}).Show)
	for path, want := range map[string]string{"/products/3/reviews/4": "3 4", "/products/x/reviews/4": "", "/products/3/reviews/0": ""} {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), "GET", path+"?allowed", nil))
		if want != "" && w.Body.String() != want || want == "" && w.Code != 404 {
			t.Error(path, w.Code, w.Body)
		}
	}
}
