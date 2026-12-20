package web_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"github.com/mbriggs/grail/web"
)

type roomController struct {
	web.Controller
	notices *web.FlashStore[string]
}

func (c *roomController) Open(ctx context.Context) (web.Response, error) {
	r := c.Request
	if r.Context() != ctx {
		return nil, errors.New("wrong context")
	}
	if r.PathValue("room") != "7" {
		return c.Redirect("/login"), nil
	}
	return func(w http.ResponseWriter) error {
		flash := c.notices.Load(r)
		if r.Method == "POST" {
			flash.Set("notice", "joined")
			if err := c.notices.Commit(w, r, flash); err != nil {
				return err
			}
			return c.Redirect("/rooms/7")(w)
		}
		notice, _ := flash.Get("notice")
		if err := c.notices.Commit(w, r, flash); err != nil {
			return err
		}
		web.ServePrivate(w, r, web.HTML, []byte("room:"+notice))
		return nil
	}, nil
}

func TestActionServer(t *testing.T) {
	notices, err := web.NewFlashStore[string]("notice", time.Minute, make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	base := roomController{notices: notices}
	mux := http.NewServeMux()
	mux.HandleFunc("/rooms/{room}", web.Action(base, (*roomController).Open))
	mux.HandleFunc("/empty", web.Action(base, func(*roomController, context.Context) (web.Response, error) {
		return func(w http.ResponseWriter) error { w.WriteHeader(204); return nil }, nil
	}))
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		mux.ServeHTTP(w, r)
	}))
	defer server.Close()
	client := server.Client()
	client.Jar, err = cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	var tag string
	for _, step := range []struct {
		method, path   string
		location, body string
		status         int
	}{
		{method: "GET", path: "/rooms/8", status: 302, location: "/login", body: ""},
		{method: "POST", path: "/rooms/7", status: 303, location: "/rooms/7", body: ""},
		{method: "GET", path: "/rooms/7", status: 200, location: "", body: "room:joined"},
		{method: "GET", path: "/rooms/7", status: 200, location: "", body: "room:"},
		{method: "GET", path: "/rooms/7", status: 304, location: "", body: ""},
		{method: "GET", path: "/empty", status: 204, location: "", body: ""},
	} {
		r, err := http.NewRequestWithContext(t.Context(), step.method, server.URL+step.path, nil)
		if err != nil {
			t.Fatal(err)
		}
		if tag != "" {
			r.Header.Set("If-None-Match", tag)
		}
		res, err := client.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		b, err := io.ReadAll(res.Body)
		if closeErr := res.Body.Close(); closeErr != nil {
			t.Error(closeErr)
		}
		if err != nil || res.StatusCode != step.status || res.Header.Get("Location") != step.location || string(b) != step.body {
			t.Fatalf("%+v got %d %v %q %v", step, res.StatusCode, res.Header, b, err)
		}
		if step.status == 200 || step.status == 304 {
			tag = res.Header.Get("ETag")
			if tag == "" || !slices.Equal(res.Header.Values("Cache-Control"), []string{"private, no-cache"}) {
				t.Fatal(res.Header)
			}
		}
	}
}

func TestRenderText(t *testing.T) {
	for _, text := range []string{"", "file.abc", "<b>café & tea</b>\n"} {
		w := httptest.NewRecorder()
		w.Header().Set("Content-Type", "text/html")
		w.Header().Set("Content-Length", "100")
		w.Header().Set("Cache-Control", "private, no-store")
		if err := web.Send(t.Context(), w, web.RenderText(text, 422)); err != nil {
			t.Fatal(err)
		}
		h := w.Result().Header
		if w.Code != 422 || w.Body.String() != text || h.Get("Content-Type") != "text/plain; charset=utf-8" ||
			h.Get("Content-Length") != "" || h.Get("X-Content-Type-Options") != "nosniff" || h.Get("Cache-Control") != "private, no-store" {
			t.Fatalf("got %d %v %q", w.Code, h, w.Body)
		}
	}
}

func TestRenderJSON(t *testing.T) {
	for _, tc := range []struct {
		input any
		want  string
	}{
		{nil, "null"},
		{[]int(nil), "[]"},
		{`{"key":1}`, `"{\"key\":1}"`},
		{map[string]string{"name": "<bot>"}, `{"name":"\u003cbot\u003e"}`},
	} {
		w := httptest.NewRecorder()
		if err := web.Send(t.Context(), w, web.RenderJSON(tc.input, 201)); err != nil || w.Code != 201 || w.Header().Get("Content-Type") != web.JSON || w.Body.String() != tc.want+"\n" {
			t.Fatalf("JSON response %d %v %q: %v", w.Code, w.Header(), w.Body.String(), err)
		}
	}
	w := httptest.NewRecorder()
	w.Header().Set("Content-Type", "text/plain")
	err := web.Send(t.Context(), w, web.RenderJSON([]any{"prefix", make(chan int)}, 201))
	if err == nil || w.Code != 200 || w.Header().Get("Content-Type") != "text/plain" || w.Body.Len() != 0 {
		t.Fatal("failed encoding published a response", err)
	}
}
