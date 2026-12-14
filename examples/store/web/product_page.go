package web

import (
	"bytes"
	"embed"
	"html/template"
	"net/http"

	"grail/examples/store/inventory"
	"grail/web"
)

//go:embed store.css templates/*.html templates/products/*.html
var files embed.FS
var pages = template.Must(web.Templates().ParseFS(files, "templates/*.html", "templates/products/*.html"))

type productSummary struct {
	ID              int64
	Name            string
	InventoryCount  int32
	SubscriberCount int64
}

type productPage struct {
	Paths        web.Paths
	Token        string
	Screen       string
	Product      inventory.Product
	Form         web.Form[inventory.Product]
	Version      string
	Subscription web.Form[inventory.Subscriber]
	Unsubscribe  string
	Notice       string
	Alert        string
	Products     []productSummary
	Search       string
	Units        int64
	Empty        int
}

func (p productPage) Render(w http.ResponseWriter, status int) error {
	var buf bytes.Buffer
	if err := pages.ExecuteTemplate(&buf, "layout", p); err != nil {
		return err
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_, err := w.Write(buf.Bytes())
	return err
}

func stylesheet(w http.ResponseWriter, r *http.Request) { http.ServeFileFS(w, r, files, "store.css") }
