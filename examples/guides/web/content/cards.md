# Reuse a product card

A seller opens the catalog, searches for tea and returns to the catalog. How often should the shop render the same product card?

## Give the card an identity {#identity}

There are two separate decisions. Can the server reuse HTML it rendered for another page? Can the browser reuse the response it received last time?

| Cache | What it keeps | How it checks for a change |
| --- | --- | --- |
| Server | HTML for one card | Look up the product revision and template digest in the fragment store. |
| Browser | The response to a GET | Send the previous ETag in `If-None-Match` and wait for the server to confirm it. |

Start with the product ID and a revision that changes whenever the visible data changes. A price change matters if the card shows prices. It can leave a name-only card alone. In this test the product stays the same and the designer changes bold text to italics. Both caches need to notice.

[Fragment](https://pkg.go.dev/github.com/mbriggs/grail/web#Fragment) includes the template and its literal partials in the cache key. The browser also needs that digest in its version. If a Go helper changes what the card displays, bump the fragment’s `Revision`.

## Check a returning browser {#revalidate}

Add `web/card_test.go` in the [shop](/guides/shop). This test uses an in-memory filesystem so you can edit a template between two requests. The card is the entire response here. If you serve a page of cards, its ETag must also account for their order, the layout and any other visible content.

```go
package web_test

import (
	"html/template"
	"io"
	"net/http/httptest"
	"testing"
	"testing/fstest"
	"time"

	"example.com/shop/domain"
	"github.com/mbriggs/grail/cache/memory"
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
	store := memory.New[template.HTML](4096)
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
		controller := web.Controller{Request: r}
		response := controller.Revalidate(web.HTML, version, time.Time{}, func(out io.Writer) error {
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
	// A second browser has no ETag. Make a fresh render easy to spot.
	item.Name = "Rendered again"
	other := get("")
	if other.Code != 200 || other.Body.String() != first.Body.String() {
		t.Fatal(other)
	}
	item.Name = "Tea & coffee"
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

Follow the four requests.

1. The first GET returns 200. The template escapes the ampersand, the store keeps the rendered HTML and the browser receives an ETag.
2. A second browser has no ETag. To prove the server reused the fragment, the test changes the name to “Rendered again” but deliberately keeps the key. The second browser still gets “Tea & coffee”. In the shop, a real rename must advance the product revision.
3. The first browser sends its tag back. Grail returns 304 with an empty body. It can skip even the lookup in the fragment store.
4. The designer edits the template. The browser sends its old tag again. This time the digest has changed, so the server renders the new markup and returns 200.

Try changing `version` to `[]byte(key)` and removing the now unused digest lookup. Run the test again. The last request gets a 304 even though the template changed. The browser would keep showing the old bold text. Restore the digest before continuing.

## Decide what can be shared {#sharing}

Check access before looking up a card or comparing ETags. Imagine a seller signs out and another person opens the same URL in that browser. A matching tag tells you which bytes the browser has. It says nothing about who may see them.

`Controller.Revalidate` sends `Cache-Control: private, no-cache`. The browser can keep a copy and must check with the server before using it again. Shared caches cannot keep that response. For a [private portrait](/guides/portrait), the shop goes further and uses `no-store` to tell browsers to discard the response.

The fragment store has its own rules. Keep account controls and form tokens outside shared markup. Only trusted renderers should write to a store of `template.HTML`. Include locale and currency in the key if they change the output.

For a page that every visitor can see unchanged, the Guides site uses [PublicCache.Bytes](https://pkg.go.dev/github.com/mbriggs/grail/web#PublicCache.Bytes). It passes the final HTML, including the [stylesheet URL](/guides/assets#caching), so editing the stylesheet also changes the page’s ETag. Serve these pages outside form protection. Grail rejects a public response that tries to set a cookie.

If you cannot reliably version every input, render the response first and use [ServePrivate](https://pkg.go.dev/github.com/mbriggs/grail/web#ServePrivate) to calculate an ETag from the final bytes. A [cached quote](/guides/cache) has its own lifetime. The carrier can change its rate even when the parcel stays the same. If the card shows a quote, include the displayed price and currency in both the fragment key and the response version.
