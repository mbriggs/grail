package web

import (
	"embed"
	"html/template"
	"net/http"

	"grail/examples/store/inventory"
	"grail/internal/dispatch"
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

func (p productPage) response(status int) dispatch.Response {
	return func(w http.ResponseWriter) error { return p.write(w, status) }
}

func (p productPage) write(w http.ResponseWriter, status int) error {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	return pages.ExecuteTemplate(w, "layout", p)
}

func stylesheet(w http.ResponseWriter, r *http.Request) { http.ServeFileFS(w, r, files, "store.css") }
