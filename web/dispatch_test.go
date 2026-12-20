package web_test

import (
	"context"
	"errors"
	"fmt"
	"html/template"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/mbriggs/grail/internal/errtree"
	"github.com/mbriggs/grail/internal/view"
	"github.com/mbriggs/grail/web"
)

type example struct {
	web.Controller
	ready   chan *example
	release chan struct{}
	entered string
}

func (c *example) Show(ctx context.Context) (string, error) {
	if c.Request.Context() != ctx || c.entered != "" {
		return "", errors.New("wrong request state")
	}
	c.entered = c.Request.URL.Path
	c.ready <- c
	<-c.release
	return c.entered, nil
}

func TestDispatchImplicit(t *testing.T) {
	var views *view.Set
	render := func(c *example, w http.ResponseWriter, entry view.Entry[*example, string], data string) error {
		if data != c.entered {
			return errors.New("wrong receiver")
		}
		html, err := entry.Render(views.Snapshot(), c, data)
		if err != nil {
			return err
		}
		_, err = io.WriteString(w, string(html))
		return err
	}
	page := Implicit("show.html.grail", (*example).Show, render)
	views = Must(view.Load(fstest.MapFS{"show.html.grail": {Data: []byte("<b>{{ data }}</b>")}}, page))
	action := page.Run
	base := example{ready: make(chan *example, 2), release: make(chan struct{})}
	done := make(chan error, 2)
	for _, path := range []string{"/one", "/two"} {
		r := httptest.NewRequestWithContext(t.Context(), "GET", path, nil)
		go func() {
			w := httptest.NewRecorder()
			err := web.Dispatch(w, r, base, action)
			if err == nil && w.Body.String() != "<b>"+path+"</b>" {
				err = fmt.Errorf("wrong body %q", w.Body)
			}
			done <- err
		}()
	}
	defer func() {
		if base.release != nil {
			close(base.release)
		}
	}()
	seen := map[*example]bool{}
	for range 2 {
		select {
		case c := <-base.ready:
			seen[c] = true
		case err := <-done:
			t.Fatalf("early completion: %v", err)
		}
	}
	close(base.release)
	base.release = nil
	for range 2 {
		if err := <-done; err != nil {
			t.Error(err)
		}
	}
	if len(seen) != 2 || base.Request != nil || base.entered != "" {
		t.Fatal("shared controller")
	}
}

func TestDispatchEmbedding(t *testing.T) {
	type app struct{ web.Controller }
	type products struct{ *app }
	type nested struct{ products }
	r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/products", nil)
	t.Run("shared parent", func(t *testing.T) {
		base := nested{products{new(app)}}
		called := false
		err := web.Dispatch(httptest.NewRecorder(), r, base, func(*nested, context.Context) (web.Response, error) {
			called = true
			return nil, nil
		})
		if err == nil || called || base.Request != nil {
			t.Fatal("wrote through shared controller", err, called, base.Request)
		}
	})
	t.Run("nil parent", func(t *testing.T) {
		err := web.Dispatch(httptest.NewRecorder(), r, products{}, func(*products, context.Context) (web.Response, error) {
			t.Fatal("reached action")
			return nil, nil
		})
		if err == nil {
			t.Fatal("accepted nil controller")
		}
	})
	t.Run("shared dependency", func(t *testing.T) {
		type service struct{}
		type orders struct {
			app
			*service
		}
		base := orders{service: new(service)}
		err := web.Dispatch(httptest.NewRecorder(), r, base, func(c *orders, _ context.Context) (web.Response, error) {
			if c.Request != r || c.service != base.service {
				t.Fatal("wrong request or dependency")
			}
			return func(http.ResponseWriter) error { return nil }, nil
		})
		if err != nil || base.Request != nil {
			t.Fatal(err, base.Request)
		}
	})
}

func TestDispatchFailure(t *testing.T) {
	failure := errors.New("stop")
	nested := template.Must(template.New("page").Funcs(template.FuncMap{"fail": func() (string, error) { return "", failure }}).Parse(
		`partial {{template "inside"}}{{define "inside"}}{{fail}}{{end}}`))
	for _, step := range []string{"before", "action", "after", "missing", "nested", "panic", "render", "success"} {
		t.Run(step, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if step == "before" {
				cancel()
			}
			r := httptest.NewRequestWithContext(ctx, "POST", "/", nil)
			w := httptest.NewRecorder()
			w.Header().Set("Set-Cookie", "middleware=kept")
			var trace string
			response := func(out http.ResponseWriter) error {
				trace += "R"
				out.Header().Set("Location", "/secret")
				out.Header().Set("X-Success", "yes")
				out.Header().Add("Set-Cookie", "flash=ok")
				out.WriteHeader(http.StatusSeeOther)
				if step == "nested" {
					return nested.Execute(out, nil)
				}
				if _, writeErr := io.WriteString(out, "body"); writeErr != nil {
					return writeErr
				}
				if step == "panic" {
					panic(failure)
				}
				if step == "render" {
					cancel()
				}
				return nil
			}
			action := func(*example, context.Context) (web.Response, error) {
				trace += "A"
				switch step {
				case "action":
					return response, failure
				case "after":
					cancel()
				case "missing":
					return nil, nil
				}
				return response, nil
			}
			var err error
			var caught any
			func() {
				defer func() { caught = recover() }()
				err = web.Dispatch(w, r, example{}, action)
			}()
			if step == "success" {
				if err != nil || caught != nil || trace != "AR" || w.Code != 303 || w.Body.String() != "body" || w.Header().Get("Location") != "/secret" || strings.Join(w.Header().Values("Set-Cookie"), ",") != "middleware=kept,flash=ok" {
					t.Fatal(err, caught, trace, w)
				}
				return
			}
			want := "AR"
			switch step {
			case "before":
				want = ""
			case "action", "after", "missing":
				want = "A"
			}
			if trace != want {
				t.Errorf("ran %q, want %q", trace, want)
			}
			switch step {
			case "panic":
				if got, ok := caught.(error); !ok || !errtree.Exact(got, failure) {
					t.Fatal(caught)
				}
			case "missing":
				if err == nil {
					t.Fatal("missing response")
				}
			case "action", "nested":
				if !errors.Is(err, failure) {
					t.Fatal(err)
				}
			default:
				if !errors.Is(err, context.Canceled) {
					t.Fatal(err)
				}
			}
			// The outer error handler must still be able to choose a failure status.
			w.WriteHeader(http.StatusInternalServerError)
			if w.Code != 500 || w.Body.Len() != 0 || len(w.Header()) != 1 || strings.Join(w.Header().Values("Set-Cookie"), ",") != "middleware=kept" {
				t.Fatal(w)
			}
		})
	}
}

type inbox struct {
	web.Controller
	views *view.Snapshot
}

const badge view.Entry[*inbox, string] = "_badge.html.grail"

func (c *inbox) Badge(label string) (template.HTML, error) {
	return badge.Render(c.views, c, label)
}

func (c *inbox) Open(_ context.Context) (web.Response, error) {
	page := view.Entry[*inbox, string]("messages.html.grail")
	if c.Request.URL.Path == "/badge" {
		page = badge
	}
	return func(w http.ResponseWriter) error {
		body, err := page.Render(c.views, c, "<new>")
		if err != nil {
			return err
		}
		_, err = io.WriteString(w, string(body))
		return err
	}, nil
}

func TestPartialFromPageHelperAndAction(t *testing.T) {
	files := fstest.MapFS{
		"messages.html.grail": {Data: []byte(`{% render "badge", data %}{{ view.Badge(data) }}`)},
		"_badge.html.grail":   {Data: []byte(`<b>{{ view.Request.Host }} {{ data }}</b>`)},
	}
	set := Must(view.Load(files, view.Entry[*inbox, string]("messages.html.grail"), badge))
	for _, path := range []string{"/badge", "/messages"} {
		r := httptest.NewRequestWithContext(t.Context(), "GET", "https://shop.test"+path, nil)
		w := httptest.NewRecorder()
		err := web.Dispatch(w, r, inbox{views: set.Snapshot()}, (*inbox).Open)
		want := "<b>shop.test &lt;new&gt;</b>"
		if path == "/messages" {
			want += want
		}
		if err != nil || w.Body.String() != want {
			t.Fatal(path, w.Body, err)
		}
	}
}
