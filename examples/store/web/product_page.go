package web

import (
	"embed"
	"html/template"
	"net/http"
	"strings"

	"grail/examples/store/inventory"
	"grail/internal/dispatch"
	"grail/internal/view"
	"grail/web"
)

//go:embed store.css templates/*.html templates/products/*.html templates/products/*.view
var files embed.FS
var pages = template.Must(web.Templates().ParseFS(files, "templates/*.html", "templates/products/*.html"))

type productSummary struct {
	ID              int64
	Name            string
	InventoryCount  int32
	SubscriberCount int64
}

type productPage struct {
	Paths       web.Paths
	Token       string
	Screen      string
	Product     inventory.Product
	Form        web.Form[inventory.Product]
	Version     string
	Body        template.HTML
	Unsubscribe string
	Notice      string
	Alert       string
	Products    []productSummary
	Search      string
	Units       int64
	Empty       int
}

func (p productPage) response(status int) dispatch.Response {
	return func(w http.ResponseWriter) error { return p.write(w, status) }
}

func (p productPage) write(w http.ResponseWriter, status int) error {
	if p.Screen == "form" {
		body, err := editor.Render(productViews.Snapshot(), editorView{}, &p)
		if err != nil {
			return err
		}
		p.Body = body
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	return pages.ExecuteTemplate(w, "layout", p)
}

func stylesheet(w http.ResponseWriter, r *http.Request) { http.ServeFileFS(w, r, files, "store.css") }

const editor view.Entry[editorView, *productPage] = "templates/products/form.view"

var productViews *view.Set

func init() {
	productViews = dispatch.Must(view.Load(files, showProduct, editor))
}

type editorView struct{}

func (editorView) Submission(p *productPage) (dispatch.Submission, error) {
	method := http.MethodPost
	if p.Form.ID != 0 {
		method = http.MethodPatch
	}
	return (dispatch.Forms{Token: p.Token}).Submission(p.Form.Action, method)
}

func (v editorView) Fields(f web.Form[inventory.Product]) (template.HTML, error) {
	return fragment(pages, "controls", f)
}

func fragment(t *template.Template, name string, data any) (template.HTML, error) {
	var b strings.Builder
	err := t.ExecuteTemplate(&b, name, data)
	return template.HTML(b.String()), err
}
