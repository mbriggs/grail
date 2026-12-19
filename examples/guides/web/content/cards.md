# Reuse a product card

A catalog and a search page can share the same rendered card. A returning browser may already have that exact card. Avoid the work twice.

## Give the card an identity {#identity}

Start with a product ID and a revision that changes whenever the visible data changes. The card below shows only the name. The exercise changes its template without touching the product. The browser should get the new markup immediately.

[Fragment](https://pkg.go.dev/github.com/mbriggs/grail/web#Fragment) includes the template and its literal partials in the cache key. The browser also needs that digest in its version. If a Go helper changes what the card displays, bump the fragment’s `Revision`.

## Check a returning browser {#revalidate}

Add `web/card_test.go` in the [shop](/guides/getting-started). This test uses an in-memory filesystem so you can edit a template between two requests.

```go
package web_test

import (
	"html/template"
	"io"
	"net/http/httptest"
	"testing"
	"testing/fstest"

	"example.com/shop/domain"
	"github.com/mbriggs/grail/cache"
	"github.com/mbriggs/grail/web"
)

type CardHelper struct{}

func TestProductCard(t *testing.T) {
	card := web.Fragment[CardHelper, domain.Product]{
		Entry: "_card.html.grail", Revision: "catalog/v1",
	}
	files := fstest.MapFS{
		"_card.html.grail": {Data: []byte(`<b>{{ data.Name }}</b>`)},
	}
	views, err := web.LoadViews(files, card)
	if err != nil {
		t.Fatal(err)
	}
	store := cache.NewMemory[template.HTML](4096)
	item := domain.Product{ID: 1, Name: "Tea & coffee"}
	const key = "product/1/revision/7"

	get := func(tag string) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest("GET", "/cards/1", nil)
		if tag != "" {
			r.Header.Set("If-None-Match", tag)
		}
		snapshot := views.Snapshot()
		digest, err := card.Digest(snapshot)
		if err != nil {
			t.Fatal(err)
		}
		version := []byte(digest + "/" + key)
		response := web.Private(r, web.HTML, version, func(out io.Writer) error {
			body, err := card.Cached(snapshot, store, key, item)
			if err != nil {
				return err
			}
			_, err = io.WriteString(out, string(body))
			return err
		})
		w := httptest.NewRecorder()
		if err := web.Send(r.Context(), w, response); err != nil {
			t.Fatal(err)
		}
		return w
	}

	first := get("")
	tag := first.Header().Get("ETag")
	if tag == "" || first.Code != 200 || first.Body.String() != "<b>Tea &amp; coffee</b>" {
		t.Fatal(first)
	}
	if same := get(tag); same.Code != 304 || same.Body.Len() != 0 {
		t.Fatal(same)
	}
	files["_card.html.grail"].Data = []byte(`<em>{{ data.Name }}</em>`)
	if err := views.Reload(files); err != nil {
		t.Fatal(err)
	}
	edited := get(tag)
	if edited.Code != 200 || edited.Body.String() != "<em>Tea &amp; coffee</em>" {
		t.Fatal(edited)
	}
}
```

```bash
go test -count=1 -v ./web -run '^TestProductCard$'
```

The first request escapes the ampersand. On the second request the ETag matches, so Grail can return 304 before calling the renderer. The last request uses a new digest for both caches. Try leaving the digest out of `version`. The browser will keep showing the old card.

## Decide what can be shared {#sharing}

Check access before looking up a card or evaluating a browser validator. Keep account controls and form tokens outside shared markup. Only trusted renderers should write to a store of `template.HTML`. Include locale and currency if they change the output.

If you cannot reliably version every input, render the response first and use [ServePrivate](https://pkg.go.dev/github.com/mbriggs/grail/web#ServePrivate) to calculate an ETag from the final bytes. A [cached quote](/guides/cache) has its own lifetime. Include its revision if the card shows a price.
