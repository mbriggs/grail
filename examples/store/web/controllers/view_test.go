package controllers

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/mbriggs/grail/examples/store/inventory"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/web"
	"github.com/mbriggs/grail/web/webtest"
)

func testAssets(t testing.TB) *web.Assets {
	t.Helper()
	assets, err := web.LoadAssets(webtest.Files(t), "assets")
	if err != nil {
		t.Fatal(err)
	}
	return assets
}

func testViews(t testing.TB, entries ...web.ViewBinding) *web.ViewSnapshot {
	t.Helper()
	return web.MustLoadApplicationViews(webtest.Files(t), "", entries...).Snapshot()
}

const editor web.View[*ProductsController, *productEditor] = "products/form.html.grail"
const index web.View[*ProductsController, *productIndex] = "products/index.html.grail"
const editorBody web.View[*ProductsController, *productEditor] = "products/_editor.html.grail"

const showProduct web.View[*ApplicationController, productDetail] = "products/show.html.grail"

var escapedValue = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;", "'", "&#39;", "\x00", "\uFFFD")

func TestEditorBlock(t *testing.T) {
	tpl := testViews(t, editorBody.WithoutLayout())
	run := testcases.Expect(t, 32)
	for _, id := range []int64{0, 7} {
		for _, invalid := range []bool{false, true} {
			for _, stale := range []bool{false, true} {
				for _, name := range []string{"Tea", "café + tea \" &'< >\x00", "", "🚲"} {
					run(fmt.Sprintf("%d/%t/%t/%q", id, invalid, stale, name), func(t *testing.T) {
						p := editFixture(t, id, invalid, stale, name)
						got, err := editorBody.Render(tpl, p.controller(), &p.productEditor)
						if err != nil {
							t.Fatal(err)
						}
						body := string(got)
						for _, want := range []string{
							`action="` + p.Form.Action + `"`,
							`name="authenticity_token" value="` + p.Token + `"`,
							`name="product[name]" type="text" value="` + escapedValue.Replace(name) + `"`,
							`name="product[inventory_count]"`,
						} {
							if !strings.Contains(body, want) {
								t.Fatalf("missing %q in %s", want, body)
							}
						}
						for fragment, required := range map[string]bool{
							`name="_method" type="hidden" value="PATCH"`:               id != 0,
							`type="hidden" name="version" value="23"`:                  id != 0,
							`aria-invalid="true"`:                                      invalid,
							`<li>Second error</li>`:                                    invalid,
							`value="oops"`:                                             invalid,
							`href="` + p.Form.EditorPath() + `">Reload latest version`: stale,
							`<button type="submit">Save changes</button>`:              !stale && id != 0,
							`<button type="submit">Create product</button>`:            !stale && id == 0,
						} {
							if strings.Contains(body, fragment) != required {
								t.Fatalf("want %q present=%t in %s", fragment, required, body)
							}
						}
					})
				}
			}
		}
	}
}

type editorFixture struct {
	Request      *http.Request
	Paths        web.Paths
	Token, Alert string
	productEditor
}

func (p editorFixture) controller() *ProductsController {
	c := &ProductsController{ApplicationController: ApplicationController{Paths: p.Paths, Alert: p.Alert}}
	c.Request = p.Request
	c.prepareEditor(&p.productEditor)
	return c
}
func editFixture(t testing.TB, id int64, invalid, stale bool, name string) editorFixture {
	p := editorFixture{Paths: "/products"}
	web.FormProtection{}.Handler(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		p.Request, p.Token = r, web.Token(r)
	})).ServeHTTP(httptest.NewRecorder(), httptest.NewRequestWithContext(t.Context(), "GET", "/products/new", nil))
	if id != 0 {
		p.Version = "23"
	}
	if stale {
		p.Alert = "Reload"
	}
	var submitted *http.Request
	if invalid {
		submitted = &http.Request{PostForm: url.Values{"product[name]": {name}, "product[inventory_count]": {"oops"}}}
	}
	f, input := productFields(p.Paths.Form(id), inventory.Product{ID: id, Name: name, InventoryCount: 9}, submitted)
	if invalid {
		f.AddErrors(input.Validate())
		f.Summary = []string{name, "Second error"}
	}
	p.Form = f
	return p
}

func BenchmarkEditorBlock(b *testing.B) {
	p := editFixture(b, 7, true, true, "<tea>")
	tpl := testViews(b, editorBody.WithoutLayout())
	b.ReportAllocs()
	for b.Loop() {
		if _, err := editorBody.Render(tpl, p.controller(), &p.productEditor); err != nil {
			b.Fatal(err)
		}
	}
}

func TestStockStatusAcrossPages(t *testing.T) {
	// The same partial receives a loop variable on Index and a record on Show.
	snapshot := testViews(t, index.WithoutLayout(), showProduct.WithoutLayout())
	c := &ProductsController{ApplicationController: ApplicationController{Paths: "/products", Assets: testAssets(t)}}
	web.FormProtection{}.Handler(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		c.Request = r
	})).ServeHTTP(httptest.NewRecorder(), httptest.NewRequestWithContext(t.Context(), "GET", "/products", nil))
	var list productIndex
	var labels []string
	for i, tc := range []struct {
		label string
		count int32
	}{{count: 0, label: "Out of stock"}, {count: 1, label: "Low stock"}, {count: 4, label: "Low stock"}, {count: 5, label: "In stock"}} {
		id := int64(i + 1)
		list.Products = append(list.Products, inventory.ProductSummary{ID: id, InventoryCount: tc.count})
		label := ">" + tc.label + "</span>"
		labels = append(labels, label)
		product := inventory.Product{ID: id, InventoryCount: tc.count}
		detail := productDetail{Product: product}
		forms := 1 // delete
		if !product.InStock() {
			detail.Subscription, _ = subscriptionForm(c.Paths, id, nil)
			forms++
		}
		body, err := showProduct.Render(snapshot, &c.ApplicationController, detail)
		if err != nil || !strings.Contains(string(body), label) {
			t.Fatal(tc, err, body)
		}
		if strings.Count(string(body), `name="authenticity_token"`) != forms || strings.Count(string(body), `name="_method" type="hidden" value="DELETE"`) != 1 {
			t.Fatal("wrong submission fields", body)
		}
	}
	body, err := index.Render(snapshot, c, &list)
	if err != nil {
		t.Fatal(err)
	}
	rows := strings.Split(string(body), "<tr>")
	if len(rows) != len(labels)+2 {
		t.Fatal(body)
	}
	for i, label := range labels {
		if !strings.Contains(rows[i+2], label) {
			t.Fatal(label, rows[i+2])
		}
	}
}

func TestSubscriptionControls(t *testing.T) {
	snapshot := testViews(t, showProduct.WithoutLayout())
	c := &ApplicationController{Paths: "/products", Assets: testAssets(t)}
	c.Request = editFixture(t, 0, false, false, "").Request
	for _, email := range []string{"a@example.org", `"><script>alert(1)</script>`} {
		form, _ := subscriptionForm("/products", 7, &http.Request{PostForm: url.Values{"subscriber[email]": {email}}})
		form.Fields[0].Error = "Invalid <address> & retry"
		form.Summary = []string{"No <script> allowed"}
		got, err := showProduct.Render(snapshot, c, productDetail{Subscription: form})
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{`type="email"`, `value="` + escapedValue.Replace(email) + `"`, `aria-invalid="true"`, `Invalid &lt;address&gt; &amp; retry`, `No &lt;script&gt; allowed`} {
			if !strings.Contains(string(got), want) {
				t.Fatalf("missing %q in %s", want, got)
			}
		}
	}
}

func TestProductFormAlternateKeys(t *testing.T) {
	for _, key := range []string{"product[inventory_count]0", "product[inventory_count][]", "product[inventory_count(1i)]", "product[other][]"} {
		values := url.Values{"product[name]": {"Tea"}, "product[inventory_count]": {"2"}, key: {"4"}}
		form, input := productFields(web.Paths("/products").Form(0), inventory.Product{}, &http.Request{PostForm: values})
		form.AddErrors(input.Validate())
		if form.OK() != (key == "product[other][]") {
			t.Fatal(key, form.Issues)
		}
	}
}
