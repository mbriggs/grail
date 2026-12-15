package web_test

import (
	"html/template"
	"testing"
	"testing/fstest"

	"example.com/shop/domain"
	shop "example.com/shop/web"
	"github.com/mbriggs/grail/cache"
	"github.com/mbriggs/grail/web"
)

type preview struct{ web.ViewContent }

// Render a public card outside an HTTP request. Only the card is shared.
func TestPreview(t *testing.T) {
	const page web.View[*preview, template.HTML] = "preview.html.grail"
	card := web.Fragment[shop.ApplicationHelper, domain.Product]{Entry: "_card.html.grail", Revision: "shop/v1"}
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
	var store web.FragmentStore = cache.NewMemory[template.HTML](4096)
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
}
