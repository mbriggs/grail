package web_test

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/mbriggs/grail/examples/once/domain"
	"github.com/mbriggs/grail/examples/once/web"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/web/webtest"
)

func TestCustomStyles(t *testing.T) {
	db, admin, member := twoReaders(t)
	app, err := web.Routes(db)
	if err != nil {
		t.Fatal(err)
	}
	const path = "/account/custom_styles"
	const edit = path + "/edit"
	const css = "body { outline-color: rgb(1, 2, 3) } </style></textarea><script>alert(1)</script>"
	guest := webtest.New(t, app, "https://campfire.example")
	if w := guest.Get(path, 200); w.Body.Len() != 0 || w.Header().Get("Set-Cookie") != "" {
		t.Fatal("expected empty public stylesheet")
	}
	guest.Get(edit, 302)
	client := webtest.New(t, app, "http://campfire.example")
	client.SetCookie(&http.Cookie{Name: "session_token", Value: admin})
	page := client.Get(edit, 200)
	if strings.Contains(page.Body.String(), path+"?v=") {
		t.Fatal("linked empty styles")
	}
	token := webtest.Token(t, page)
	fields := url.Values{"_method": {"PUT"}, "account[custom_styles]": {css}}
	client.Post(path, fields, 403)
	fields.Set("authenticity_token", token)
	if to := client.Post(path, fields, 302).Header().Get("Location"); to != edit {
		t.Fatal(to)
	}
	w := guest.Get(path, 200)
	h := w.Header()
	if w.Body.String() != css || h.Get("Content-Type") != "text/css; charset=utf-8" || h.Get("X-Content-Type-Options") != "nosniff" || h.Get("Cache-Control") != "public, max-age=300, stale-while-revalidate=604800" || h.Get("Set-Cookie") != "" || h.Get("ETag") == "" {
		t.Fatal(h, w.Body)
	}
	r := httptest.NewRequest("GET", path, nil)
	r.Header.Set("If-None-Match", h.Get("ETag"))
	if got := guest.Do(r, 304); got.Body.Len() != 0 || got.Header().Get("Set-Cookie") != "" {
		t.Fatal(got.Header())
	}
	for _, html := range []string{client.Get(edit, 200).Body.String(), guest.Get("/session/new", 200).Body.String()} {
		if strings.Count(html, path+"?v=") != 1 || strings.Contains(html, "<script>alert") {
			t.Fatal("missing stylesheet link or unescaped markup")
		}
	}
	client.SetCookie(&http.Cookie{Name: "session_token", Value: member})
	client.Get(edit, 403)
	fields.Set("authenticity_token", webtest.Token(t, client.Get("/users/me/profile", 200)))
	fields.Set("account[custom_styles]", "bad")
	client.Post(path, fields, 403)
	if err := domain.SetStyles(t.Context(), db, 2, "bad"); err != domain.ErrForbidden {
		t.Fatal(err)
	}
	if got := guest.Get(path, 200).Body.String(); got != css {
		t.Fatal(got)
	}
}

func TestBrowserCustomStyles(t *testing.T) {
	testcases.Reference(t, "GRAIL_PLAYWRIGHT")
	db, admin, _ := twoReaders(t)
	runRoomBrowser(t, db, "styles", admin)
}
