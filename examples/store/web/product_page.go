package web

import (
	"embed"
	"html/template"
	"net/http"
	"strings"

	"github.com/mbriggs/grail/examples/store/inventory"
	"github.com/mbriggs/grail/web"
)

//go:embed store.css templates/products/*.html.grail
var files embed.FS
var pages = web.Templates()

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
		c.Token = web.Token(c.Request)
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(status)
		return entry.Execute(w, c.ViewSnapshot(), c, data)
	}
}

func stylesheet(w http.ResponseWriter, r *http.Request) { http.ServeFileFS(w, r, files, "store.css") }

func (c *productsController) Submission(p *productEditor) (web.Submission, error) {
	method := http.MethodPost
	if p.Form.ID != 0 {
		method = http.MethodPatch
	}
	return (web.FormHelpers{Token: c.Token}).Submission(p.Form.Action, method)
}

func (c *productsController) Controls(f web.Form[inventory.Product]) (template.HTML, error) {
	return fragment(pages, "controls", f)
}

func fragment(t *template.Template, name string, data any) (template.HTML, error) {
	var b strings.Builder
	err := t.ExecuteTemplate(&b, name, data)
	return template.HTML(b.String()), err
}

func (c *productsController) prepareEditor(p *productEditor) {
	c.Title, c.Submit = "New product", "Create product"
	c.Cancel, c.Reload = "Cancel", "Reload latest version"
	if p.Form.ID != 0 {
		c.Title, c.Submit = "Edit product", "Save changes"
	}
	if c.Alert != "" {
		c.ReloadPath = c.Paths.Edit(p.Form.ID)
	}
	if !c.French {
		return
	}
	c.Submit, c.Cancel = "Enregistrer", "Annuler"
	c.Reload = "Recharger la dernière version"
	c.Title = "Nouveau produit"
	if p.Form.ID != 0 {
		c.Title = "Modifier le produit"
	}
	if c.Alert != "" {
		c.ReloadPath += "?locale=fr-CA"
		c.Alert = "Ce produit a changé. Rechargez la dernière version avant de sauvegarder."
	}
	p.Form.Action += "?locale=fr-CA"
	for i := range p.Form.Fields {
		field := &p.Form.Fields[i]
		switch field.Name {
		case "product[inventory_count]":
			field.Label = "Quantité en stock"
			if field.Error != "" {
				field.Error = "Entrez un nombre entier positif ou nul."
			}
		case "product[name]":
			field.Label = "Nom du produit"
			if field.Error != "" {
				field.Error = "Entrez un nom de produit valide."
			}
		}
	}
}
