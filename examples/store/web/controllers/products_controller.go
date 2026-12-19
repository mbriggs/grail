package controllers

import (
	"context"
	"net/http"
	"strconv"
	"strings"

	"github.com/mbriggs/grail/examples/store/inventory"
	"github.com/mbriggs/grail/examples/store/locale"
	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/params"
	"github.com/mbriggs/grail/report"
	"github.com/mbriggs/grail/web"
)

type ProductsController struct {
	ApplicationController
	Submit, Cancel, Reload, ReloadPath string
}

type productIndex struct {
	Products []inventory.ProductSummary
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
	index  web.View[*ProductsController, *productIndex]  = "products/index.html.grail"
	editor web.View[*ProductsController, *productEditor] = "products/form.html.grail"
)

// Names are unbounded text. Keep the cookie small even for heavily escaped JSON.
func productNotice(verb string, product inventory.Product) string {
	if len(product.Name) > 96 {
		return verb + " product."
	}
	return verb + " " + product.Name + "."
}

func (c *ProductsController) Index(ctx context.Context) (web.Response, error) {
	c.Title = "Inventory"
	p := productIndex{Search: strings.TrimSpace(c.Query.Get("q"))}
	rows, err := inventory.ProductSummaries(ctx, c.DB, p.Search)
	if err != nil {
		return nil, err
	}
	p.Products = rows
	for _, product := range rows {
		p.Units += int64(product.InventoryCount)
		if product.InventoryCount == 0 {
			p.Empty++
		}
	}
	c.takeNotice()
	return web.RenderView(c, index, &p, http.StatusOK), nil
}

var productFields = params.Permit(inventory.Products.Name, inventory.Products.InventoryCount).Must()

func productForm(paths web.Paths, p inventory.Product, r *http.Request) (web.Form[inventory.Product], inventory.ProductInput) {
	f := web.Bind(productFields, paths, p.ID, r)
	input := inventory.ProductInput{
		Name:           web.Text(&f, inventory.Products.Name, "Product name", p.Name),
		InventoryCount: web.Integer(&f, inventory.Products.InventoryCount, "Inventory count", p.InventoryCount),
	}
	return f, input
}

func (c *ProductsController) New(ctx context.Context) (web.Response, error) {
	form, _ := productForm(c.Paths, inventory.Product{}, nil)
	return c.editPage(&productEditor{Form: form}, http.StatusOK), nil
}

func (c *ProductsController) editPage(p *productEditor, status int) web.Response {
	p.CanSwitchLanguage = status == http.StatusOK
	c.prepareEditor(p)
	if status == http.StatusOK {
		c.takeNotice()
	}
	return web.RenderView(c, editor, p, status)
}

func (c *ProductsController) Show(ctx context.Context, id int64) (web.Response, error) {
	product, err := inventory.Products.Find(ctx, c.DB, id)
	if err != nil {
		return nil, err
	}
	var form web.Form[inventory.Subscriber]
	if !product.InStock() {
		form, _ = subscriptionForm(c.Paths, product.ID, nil)
	}
	return c.detail(product, form, http.StatusOK), nil
}

func (*ProductsController) Filters() web.Filters[*ProductsController] {
	return web.Filters[*ProductsController]{{
		Only: []string{"New", "Create", "Edit", "Update"},
		Before: func(c *ProductsController, ctx context.Context) (web.Response, error) {
			c.Copy = locale.For(c.Query.Get("locale"))
			return nil, nil
		},
	}}
}

func (c ProductsController) Actions() web.Actions {
	return web.BindActions(c, web.Methods[*ProductsController]{
		Index:   (*ProductsController).Index,
		New:     (*ProductsController).New,
		Create:  (*ProductsController).Create,
		Show:    web.WithID((*ProductsController).Show),
		Edit:    web.WithID((*ProductsController).Edit),
		Update:  web.WithID((*ProductsController).Update),
		Destroy: web.WithID((*ProductsController).Destroy),
	})
}

func (c *ProductsController) Edit(ctx context.Context, id int64) (web.Response, error) {
	product, err := inventory.Products.Find(ctx, c.DB, id)
	if err != nil {
		return nil, err
	}
	form, _ := productForm(c.Paths, product, nil)
	return c.editPage(&productEditor{Form: form, Version: strconv.FormatInt(product.LockVersion, 10)}, http.StatusOK), nil
}

func (c *ProductsController) Create(ctx context.Context) (web.Response, error) {
	return c.save(ctx, 0, 0)
}

func (c *ProductsController) Update(ctx context.Context, id int64) (web.Response, error) {
	version, err := web.ParamInt64(c.Request, "version")
	if err != nil || version < 0 {
		return web.RenderText(c.Copy.Text("Invalid edit version.")+"\n", http.StatusBadRequest), nil
	}
	return c.save(ctx, id, version)
}

func (c *ProductsController) save(ctx context.Context, id, version int64) (web.Response, error) {
	p := productEditor{}
	form, input := productForm(c.Paths, inventory.Product{ID: id}, c.Request)
	if id != 0 {
		p.Version = strconv.FormatInt(version, 10)
	}
	if !form.Valid(input.Validate()) {
		if id != 0 {
			if _, err := inventory.Products.Find(ctx, c.DB, id); err != nil {
				return nil, err
			}
		}
		p.Form = form
		return c.editPage(&p, http.StatusUnprocessableEntity), nil
	}
	// Staff reports follow the submitting editor. Customer mail has
	// its own audience and does not inherit the editor's copy.
	env := job.CurrentEnvironment(ctx)
	env.Locale = c.Copy.Language
	if c.Copy.French() {
		env.TimeZone = "America/Toronto"
	}
	ctx, err := job.WithEnvironment(ctx, env)
	if err != nil {
		return nil, err
	}
	product, err := input.SaveIfCurrent(ctx, c.DB, id, version)
	if report.IsOnly(err, inventory.ErrStale) {
		p.Form = form
		c.Alert = c.Copy.Text("This product changed. Reload the latest version before saving.")
		return c.editPage(&p, http.StatusConflict), nil
	}
	if err != nil {
		return nil, err
	}
	if c.Copy.French() {
		return c.notices.Redirect(c.Request, c.Paths.Show(product.ID), 0, "Produit enregistré."), nil
	}
	verb := "Updated"
	if id == 0 {
		verb = "Created"
	}
	return c.notices.Redirect(c.Request, c.Paths.Show(product.ID), 0, productNotice(verb, product)), nil
}

func (c *ProductsController) Destroy(ctx context.Context, id int64) (web.Response, error) {
	version, err := web.ParamInt64(c.Request, "version")
	if err != nil || version < 0 {
		return web.RenderText("Invalid edit version.\n", http.StatusBadRequest), nil
	}
	product, err := inventory.Products.Destroy(ctx, c.DB, id, version)
	if report.IsOnly(err, inventory.ErrStale) {
		return web.RenderText("This product changed. Reload before deleting.\n", http.StatusConflict), nil
	}
	if err != nil {
		return nil, err
	}
	return c.notices.Redirect(c.Request, string(c.Paths), 0, productNotice("Deleted", product)), nil
}

func (c *ProductsController) prepareEditor(p *productEditor) {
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
