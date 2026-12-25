package web_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/mbriggs/grail/web"
)

type noticeController struct{ web.Controller }

func (c *noticeController) Index(context.Context) (web.Response, error) {
	query := c.Request.URL.Query()
	if query.Has("filtered") {
		c.Header().Set("Cache-Control", "public, max-age=60")
		c.Header().Set("CDN-Cache-Control", "max-age=60")
		return web.RenderText(c.Notice, 200), nil
	}
	if query.Has("absent") {
		data := []byte(c.Notice)
		return web.PublicCache{MaxAge: time.Minute}.Serve(c.Request, data, func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(404)
			_, _ = w.Write(data)
		}), nil
	}
	if query.Has("stream") {
		return web.Stream(func(w http.ResponseWriter) { w.WriteHeader(503) }), nil
	}
	if query.Has("moved") {
		return c.Redirect("/items"), nil
	}
	if query.Has("public") {
		return c.RevalidatePublic("text/plain", []byte("v1"), time.Time{}, func(w io.Writer) error {
			_, err := io.WriteString(w, "["+c.Notice+"]")
			return err
		}), nil
	}
	if query.Has("fail") {
		return nil, errors.New("offline")
	}
	return c.Revalidate("text/plain", []byte("v1"), time.Time{}, func(w io.Writer) error {
		text := c.Notice
		if c.Alert != "" {
			text += "!" + c.Alert
		}
		_, err := io.WriteString(w, "["+text+"]")
		return err
	}), nil
}

func (c *noticeController) Create(context.Context) (web.Response, error) {
	saved := c.RedirectWithNotice("/items?page=2#top", c.Request.URL.Query().Get("text"))
	if c.Request.URL.Query().Has("alert") {
		return c.RedirectWithAlert("/items?page=2", c.Request.URL.Query().Get("text")), nil
	}
	if c.Request.URL.Query().Has("reject") {
		return web.RenderText("rejected", 422), nil
	}
	return saved, nil
}

func TestNotice(t *testing.T) {
	t.Parallel()
	actions := web.BindActions(noticeController{}, web.Methods[*noticeController]{
		Index: (*noticeController).Index, Show: (*noticeController).Index, Create: (*noticeController).Create,
	})
	mux := http.NewServeMux()
	web.NewRoutes(mux).Resources("items", "id", actions)
	type page struct {
		*http.Response
		body string
	}
	do := func(method, target string, cookies ...*http.Cookie) page {
		r := httptest.NewRequestWithContext(t.Context(), method, target, nil)
		for _, c := range cookies {
			r.AddCookie(c)
		}
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		return page{w.Result(), w.Body.String()} //nolint:bodyclose // A recorder has nothing to close.
	}
	sent := do("POST", "https://shop.example/items?text=Caf%C3%A9+saved.")
	if sent.StatusCode != 303 || sent.Header.Get("Location") != "/items?page=2#top" || len(sent.Cookies()) != 1 {
		t.Fatal(sent)
	}
	cookie := sent.Cookies()[0]
	if cookie.Name != "__Host-grail_notice" || !cookie.HttpOnly || !cookie.Secure || cookie.Path != "/" || cookie.MaxAge != 60 {
		t.Fatal(cookie)
	}
	shown := do("GET", "https://shop.example/items?page=2", cookie)
	if got := shown.body; got != "[Café saved.]" || shown.Header.Get("ETag") != "" || shown.Header.Get("Cache-Control") != "private, no-store" {
		t.Fatal(got, shown.Header)
	}
	if gone := shown.Cookies(); len(gone) != 1 || gone[0].Name != cookie.Name || gone[0].MaxAge >= 0 {
		t.Fatal("kept the notice", gone)
	}

	// Each of these leaves the notice for the page it was sent to.
	for _, target := range []string{"https://shop.example/items?fail", "https://shop.example/items?moved", "https://shop.example/items/3", "http://shop.example/items"} {
		if r := do("GET", target, cookie); len(r.Cookies()) != 0 || strings.Contains(r.body, "saved") {
			t.Fatal(target, r)
		}
	}
	if r := do("HEAD", "https://shop.example/items", cookie); len(r.Cookies()) != 0 {
		t.Fatal(r)
	}
	if r := do("POST", "https://shop.example/items?reject&text=Saved"); r.StatusCode != 422 || len(r.Cookies()) != 0 {
		t.Fatal("a rejected write set a notice", r)
	}
	for _, text := range []string{"", strings.Repeat("x", 1001)} {
		if r := do("POST", "https://shop.example/items?text="+text); r.StatusCode != 500 || len(r.Cookies()) != 0 {
			t.Fatalf("accepted %q: %v", text, r)
		}
	}
	// A shared cache must not keep words that one visitor put in a cookie.
	public := do("GET", "https://shop.example/items?public", cookie)
	if public.StatusCode != 200 || public.Header.Get("Cache-Control") != "private, no-store" || public.Header.Get("ETag") != "" || len(public.Cookies()) != 1 {
		t.Fatal(public.StatusCode, public.Header)
	}
	if plain := do("GET", "https://shop.example/items?public"); plain.Header.Get("Cache-Control") != "public, no-cache" || len(plain.Cookies()) != 0 {
		t.Fatal(plain.Header)
	}
	for target, left := range map[string]int{"filtered": 1, "absent": 0, "stream": 0} {
		r := do("GET", "https://shop.example/items?"+target, cookie)
		if r.Header.Get("Cache-Control") != "private, no-store" || r.Header.Get("ETag")+r.Header.Get("CDN-Cache-Control") != "" || len(r.Cookies()) != left {
			t.Error(target, r.StatusCode, r.Header)
		}
	}
	r := httptest.NewRequestWithContext(t.Context(), "POST", "https://shop.example/items", nil)
	c := web.Controller{Request: r}
	if err := c.RedirectWithNotice("/"+strings.Repeat("a", 4000), "Saved")(httptest.NewRecorder()); !errors.Is(err, web.ErrCookieOverflow) {
		t.Fatal("sent a cookie that browsers drop", err)
	}
	// An alert travels the same way, and never as a notice.
	warned := do("POST", "https://shop.example/items?alert&text=Expired")
	if warned.StatusCode != 303 || len(warned.Cookies()) != 1 {
		t.Fatal(warned)
	}
	if got := do("GET", "https://shop.example/items?page=2", warned.Cookies()[0]); got.body != "[!Expired]" || got.Header.Get("ETag") != "" || len(got.Cookies()) != 1 {
		t.Fatal(got.body, got.Header)
	}
	for _, value := range []string{"%%", "bm90IGpzb24", ""} {
		if r := do("GET", "https://shop.example/items", &http.Cookie{Name: cookie.Name, Value: value}); r.body != "[]" { //nolint:gosec // A browser sends only the pair.
			t.Fatal("showed a malformed notice")
		}
	}
}
