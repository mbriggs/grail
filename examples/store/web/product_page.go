package web

import (
	"embed"
	"net/http"

	"github.com/mbriggs/grail/examples/store/inventory"
	"github.com/mbriggs/grail/web"
)

//go:embed store.css templates/products/*.html.grail
var files embed.FS

type productSummary struct {
	ShowPath, EditPath string
	ID                 int64
	Name               string
	InventoryCount     int32
	SubscriberCount    int64
}

type productIndex struct {
	Products []productSummary
	Search   string
	Units    int64
	Empty    int
}

type productEditor struct {
	CanSwitchLanguage bool
	Form              web.Form[inventory.Product]
	Version           string
}

const (
	showProduct web.View[*productsController, inventory.Product] = "templates/products/show.html.grail"
	index       web.View[*productsController, *productIndex]     = "templates/products/index.html.grail"
	editor      web.View[*productsController, *productEditor]    = "templates/products/form.html.grail"
	unsubscribe web.View[*productsController, string]            = "templates/products/unsubscribe.html.grail"
)

var productViews = loadViews(showProduct, index, editor, unsubscribe)

func loadViews(entries ...web.ViewBinding) *web.ViewSet {
	views, err := web.LoadViews(files, entries...)
	if err != nil {
		panic(err)
	}
	return views
}

func page[D any](c *productsController, entry web.View[*productsController, D], data D, status int) web.Response {
	return func(w http.ResponseWriter) error {
		if status == http.StatusOK && c.Request.Method == http.MethodGet {
			flash := c.notices.Load(c.Request)
			if n, ok := flash.Get("notice"); ok && n.Path == c.Request.URL.Path {
				c.Notice = n.Text
				if err := c.notices.Commit(w, c.Request, flash); err != nil {
					return err
				}
			}
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(status)
		return entry.Execute(w, c.ViewSnapshot(), c, data)
	}
}

func stylesheet(w http.ResponseWriter, r *http.Request) { http.ServeFileFS(w, r, files, "store.css") }

func (c *productsController) prepareEditor(p *productEditor) {
	c.Title, c.Submit = c.Copy.Text("New product"), c.Copy.Text("Create product")
	c.Cancel, c.Reload = c.Copy.Text("Cancel"), c.Copy.Text("Reload latest version")
	if p.Form.ID != 0 {
		c.Title, c.Submit = c.Copy.Text("Edit product"), c.Copy.Text("Save changes")
	}
	if c.Alert != "" {
		c.ReloadPath = c.Paths.Edit(p.Form.ID)
	}
	if !c.Copy.French() {
		return
	}
	if c.Alert != "" {
		c.ReloadPath += "?locale=fr-CA"
	}
	p.Form.Action += "?locale=fr-CA"
	p.Form.Localize(c.Copy.ProductError)
	for i := range p.Form.Fields {
		field := &p.Form.Fields[i]
		field.Label = c.Copy.Text(field.Label)
	}
}
