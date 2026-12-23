package web_test

import (
	"errors"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/web"
	"github.com/mbriggs/grail/examples/campfire/web/controllers"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/web/webtest"
)

func TestCustomStyles(t *testing.T) {
	t.Parallel()
	db, admin, member := twoReaders(t)
	records := sqlite.Wrap(db)
	app, err := web.Routes(records)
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
	client := signedIn(t, app, admin)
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
	r := httptest.NewRequestWithContext(t.Context(), "GET", path, nil)
	r.Header.Set("If-None-Match", h.Get("ETag"))
	if got := guest.Do(r, 304); got.Body.Len() != 0 || got.Header().Get("Set-Cookie") != "" {
		t.Fatal(got.Header())
	}
	for _, html := range []string{client.Get(edit, 200).Body.String(), guest.Get("/session/new", 200).Body.String()} {
		if strings.Count(html, path+"?v=") != 1 || strings.Contains(html, "<script>alert") {
			t.Fatal("missing stylesheet link or unescaped markup")
		}
	}
	client.SetSession(controllers.SessionCookie, member)
	client.Get(edit, 403)
	fields.Set("authenticity_token", client.GetToken("/users/me/profile"))
	fields.Set("account[custom_styles]", "bad")
	client.Post(path, fields, 403)
	if err := accounts.SetStyles(t.Context(), records, 2, "bad"); !errors.Is(err, accounts.ErrForbidden) {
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
