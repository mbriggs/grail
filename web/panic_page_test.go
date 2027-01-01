package web_test

import (
	"context"
	"errors"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/mbriggs/grail/report"
	"github.com/mbriggs/grail/web"
)

type panicController struct{ web.Controller }

func (c *panicController) Show(context.Context) (web.Response, error) {
	c.Header().Set("Set-Cookie", "half=done")
	c.Header().Set("Content-Length", "3")
	switch c.Request.PathValue("at") {
	case "action":
		panic("a secret")
	case "render":
		return func(w http.ResponseWriter) error {
			w.WriteHeader(http.StatusCreated)
			_, _ = io.WriteString(w, "half of it")
			panic(errors.New("a secret"))
		}, nil
	case "stream":
		return web.Stream(func(w http.ResponseWriter) {
			c.Header().Del("Content-Length")
			w.Header().Del("Content-Length")
			_, _ = io.WriteString(w, "half of it")
			_ = http.NewResponseController(w).Flush()
			panic("a secret")
		}), nil
	default:
		panic(http.ErrAbortHandler)
	}
}

// A real server, since a recorder can't show a stream that HTTP/2 resets.
func TestPanicPage(t *testing.T) {
	t.Parallel()
	const page = "<!doctype html><title>Sorry</title>"
	for _, proto := range []string{"HTTP/1.1", "HTTP/2.0"} {
		reports := make(chan report.Event, 1)
		mux := http.NewServeMux()
		actions := web.BindActions(panicController{}, web.Methods[*panicController]{Show: (*panicController).Show})
		mux.HandleFunc("GET /{at}", actions.Show)
		app := web.App{InternalServerError: page}
		handler, err := app.Handler(mux)
		if err != nil {
			t.Fatal(err)
		}
		server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ctx := report.WithSubscriber(r.Context(), "test", func(_ context.Context, e report.Event) { reports <- e })
			handler.ServeHTTP(w, r.WithContext(ctx))
		}))
		server.Config.ErrorLog = log.New(io.Discard, "", 0)
		server.EnableHTTP2 = true
		if proto == "HTTP/1.1" {
			server.Start()
		} else {
			server.StartTLS()
		}
		t.Cleanup(server.Close)
		for _, tt := range []struct {
			method, at, accept, body string
			reported                 bool
		}{
			{"GET", "action", "text/html", page, true},
			{"GET", "render", "text/html", page, true},
			{"HEAD", "action", "text/html", "", true},
			{"GET", "action", "application/json", "Could not complete the request. Please try again.\n", true},
			{"GET", "stream", "text/html", "", true},
			{"GET", "abort", "text/html", "", false},
		} {
			name := strings.Join([]string{proto, tt.method, tt.at, tt.accept}, " ")
			r, err := http.NewRequestWithContext(t.Context(), tt.method, server.URL+"/"+tt.at, nil)
			if err != nil {
				t.Fatal(err)
			}
			r.Header.Set("Accept", tt.accept)
			var got string
			resp, err := server.Client().Do(r)
			if err == nil {
				var body []byte
				body, err = io.ReadAll(resp.Body)
				got = string(body)
				_ = resp.Body.Close()
			}
			answered := tt.at == "action" || tt.at == "render"
			switch {
			case !answered && err == nil:
				t.Errorf("%s: got the whole of %q", name, got)
			case answered && err != nil:
				t.Errorf("%s: %v", name, err)
			case answered && (resp.Proto != proto || resp.StatusCode != 500 || got != tt.body || strings.Contains(resp.Header.Get("Set-Cookie"), "half")):
				t.Errorf("%s: %s %d %q %v", name, resp.Proto, resp.StatusCode, got, resp.Header)
			}
			if !tt.reported {
				continue
			}
			e := <-reports
			if e.Fields["route"] != "GET /{at}" || !strings.Contains(string(e.Stack), "panicController") || strings.Contains(e.Err.Error(), "a secret") != (tt.at == "render") {
				t.Errorf("%s: reported %v at %v\n%s", name, e.Err, e.Fields, e.Stack)
			}
		}
		if len(reports) != 0 {
			t.Error(proto, "reported a panic twice")
		}
	}
}
