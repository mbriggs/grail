package web_test

import (
	"html/template"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/fstest"
	"time"

	"example.com/shop/domain"
	"example.com/shop/web/controllers"
	"github.com/mbriggs/grail/cache"
	"github.com/mbriggs/grail/web"
)

type preview struct{ web.ViewContent }

// Render a public card outside an HTTP request. Only the card is shared.
func TestPreview(t *testing.T) {
	c := web.Controller{Request: httptest.NewRequest("GET", "https://shop.test:8443/", nil)}
	if got := c.AbsoluteURL("/products/1?from=%2F#card"); got != "https://shop.test:8443/products/1?from=%2F#card" {
		t.Fatal(got)
	}
	const page web.View[*preview, template.HTML] = "preview.html.grail"
	card := web.Fragment[controllers.ApplicationHelper, domain.Product]{Entry: "_card.html.grail", Revision: "shop/v1"}
	files := fstest.MapFS{
		"_card.html.grail":        {Data: []byte(`<b>{{ data.Name }}</b>`)},
		"preview.html.grail":      {Data: []byte(`{{ view.Title("Preview") }}{{ data }}`)},
		"layouts/shop.html.grail": {Data: []byte(`<title>{{ view.PageTitle() }}</title>{{ data }}`)},
	}
	views, err := web.LoadViews(files, card, web.WithLayout(page, "layouts/shop"))
	if err != nil {
		t.Fatal(err)
	}
	s := views.Snapshot()
	store := cache.NewMemory[template.HTML](4096)
	for range 2 {
		body, err := card.Cached(s, store, "product/1/v1", domain.Product{Name: "A & B"})
		if err != nil {
			t.Fatal(err)
		}
		html, err := page.Render(s, &preview{}, body)
		if err != nil || html != `<title>Preview</title><b>A &amp; B</b>` {
			t.Fatal(html, err)
		}
	}

	items := []domain.Product{{Name: "A & B"}, {Name: "New"}, {Name: "A & B"}}
	cards, err := card.Collection(s, store, items, func(p domain.Product) string { return "name/" + p.Name })
	if err != nil || cards != "<b>A &amp; B</b><b>New</b><b>A &amp; B</b>" {
		t.Fatal(cards, err)
	}

	digest, err := card.Digest(s)
	if err != nil {
		t.Fatal(err)
	}
	published := time.Date(2026, 4, 12, 9, 0, 0, 0, time.UTC)
	run := func(method, tag, since, viewer string, status, calls int, want string) http.Header {
		t.Helper()
		r := httptest.NewRequest(method, "/products/1/card", nil)
		if tag != "" {
			r.Header.Set("If-None-Match", tag)
		}
		if since != "" {
			r.Header.Set("If-Modified-Since", since)
		}
		w := httptest.NewRecorder()
		rendered := 0
		controller := web.Controller{Request: r}
		revalidate := controller.Revalidate
		version := []byte(digest + "/product/1/v1/" + viewer)
		var modified time.Time
		cacheControl := "private, no-cache"
		if viewer == "" {
			revalidate = controller.RevalidatePublic
			modified = published
			cacheControl = "public, no-cache"
		}
		err := web.Send(r.Context(), w, revalidate(web.HTML, version, modified, func(out io.Writer) error {
			rendered++
			return card.Execute(out, s, controllers.ApplicationHelper{}, domain.Product{Name: "A & B" + viewer})
		}))
		h := w.Result().Header
		if err != nil || w.Code != status || rendered != calls || w.Body.String() != want || h.Get("Cache-Control") != cacheControl || h.Get("ETag") == "" || h.Get("Set-Cookie") != "" {
			t.Fatal(w, err, rendered)
		}
		return h
	}
	first := run("GET", "", "", "", 200, 1, "<b>A &amp; B</b>")
	date, tag := first.Get("Last-Modified"), first.Get("ETag")
	if date != published.Format(http.TimeFormat) {
		t.Fatal(first)
	}
	run("GET", "", date, "", 304, 0, "")
	run("HEAD", tag, "", "", 304, 0, "")
	run("GET", `"stale"`, date, "", 200, 1, "<b>A &amp; B</b>")
	alice := run("GET", tag, date, " (Alice)", 200, 1, "<b>A &amp; B (Alice)</b>")
	run("GET", alice.Get("ETag"), "", " (Alice)", 304, 0, "")
	run("GET", alice.Get("ETag"), "", " (Bob)", 200, 1, "<b>A &amp; B (Bob)</b>")
}
