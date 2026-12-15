package web

import (
	"context"
	"errors"
	"html/template"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"grail/arel"
	"grail/examples/store/inventory"
	"grail/internal/dispatch"
	"grail/internal/errtree"
	"grail/internal/view"
	"grail/params"
	"grail/record"
	"grail/web"
)

type Products struct {
	DB      record.DB
	notices *web.FlashStore[notice]
	web.Paths
}

type productsController struct {
	dispatch.Controller
	Products
	ID                          int64
	Title, Notice, Alert, Token string
	Subscription                web.Form[inventory.Subscriber]
}

type notice struct {
	Path string
	Text string
}

// A redirect can race a request from another tab. Only the destination
// consumes the notice, and a new successful write supersedes an older one.
func (c Products) redirectTo(r *http.Request, path, text string) dispatch.Response {
	return func(w http.ResponseWriter) error {
		var flash web.FlashMessages[notice]
		flash.Set("notice", notice{Path: path, Text: text})
		if err := c.notices.Commit(w, r, &flash); err != nil {
			return err
		}
		return dispatch.Redirect(w, r, path, 0)
	}
}

// Names are unbounded text. Keep the cookie small even for heavily escaped JSON.
func productNotice(verb string, product inventory.Product) string {
	if len(product.Name) > 96 {
		return verb + " product."
	}
	return verb + " " + product.Name + "."
}

func (c *productsController) Index(ctx context.Context) (dispatch.Response, error) {
	c.Title = "Inventory"
	p := productIndex{Search: strings.TrimSpace(c.Request.URL.Query().Get("q"))}
	products := inventory.Products
	q := products.Order(products.Name.Asc(), products.ID.Asc())
	if p.Search != "" {
		term := arel.EscapeLike(p.Search)
		q = q.Where(products.Name.ILike("%" + term + "%"))
	}
	// Count the child key so a product without subscribers contributes zero.
	q = q.Join(products.Subscribers.Join("s").Left()).GroupBy(products.ID)
	count := arel.Ref[*inventory.Product]("s", inventory.Subscribers.ID).Count()
	rows, err := record.Pluck(ctx, c.DB, arel.SelectInto(q,
		arel.Into(products.ID, func(p *productSummary) *int64 { return &p.ID }),
		arel.Into(products.Name, func(p *productSummary) *string { return &p.Name }),
		arel.Into(products.InventoryCount, func(p *productSummary) *int32 { return &p.InventoryCount }),
		arel.Into(count, func(p *productSummary) *int64 { return &p.SubscriberCount }),
	))
	if err != nil {
		return nil, err
	}
	p.Products = rows
	for i := range rows {
		product := &rows[i]
		product.ShowPath = c.Paths.Show(product.ID)
		product.EditPath = c.Paths.Edit(product.ID)
		p.Units += int64(product.InventoryCount)
		if product.InventoryCount == 0 {
			p.Empty++
		}
	}
	return page(c, index, &p, http.StatusOK), nil
}

var productFields = params.Permit(inventory.Products.Name, inventory.Products.InventoryCount)

func productForm(paths web.Paths, p inventory.Product, values url.Values) (web.Form[inventory.Product], inventory.ProductInput) {
	f := web.Bind(productFields, paths, p.ID, values)
	input := inventory.ProductInput{
		Name:           web.Text(&f, inventory.Products.Name, "Product name", p.Name),
		InventoryCount: web.Integer(&f, inventory.Products.InventoryCount, "Inventory count", p.InventoryCount),
	}
	return f, input
}

func (c *productsController) New(ctx context.Context) (dispatch.Response, error) {
	form, _ := productForm(c.Paths, inventory.Product{}, nil)
	return c.editPage(&productEditor{Form: form}, http.StatusOK), nil
}

func (c *productsController) editPage(p *productEditor, status int) dispatch.Response {
	c.Title = "New product"
	if p.Form.ID != 0 {
		c.Title = "Edit product"
	}
	return page(c, editor, p, status)
}

func (c *productsController) Show(ctx context.Context) (inventory.Product, error) {
	return inventory.Products.Find(ctx, c.DB, c.ID)
}

func (c *productsController) Low(n int32) bool { return n < 5 }
func (c *productsController) Fields() (template.HTML, error) {
	return fragment(pages, "fields", c.Subscription)
}

func (c *productsController) showPage(w http.ResponseWriter, entry view.Entry[*productsController, inventory.Product], product inventory.Product) error {
	if !product.InStock() {
		c.Subscription, _ = subscriptionForm(c.Paths, product.ID, nil)
	}
	return c.detail(entry, product, http.StatusOK)(w)
}

func (c *productsController) detail(entry view.Entry[*productsController, inventory.Product], product inventory.Product, status int) dispatch.Response {
	c.Title = product.Name
	return page(c, entry, product, status)
}

var showProduct = dispatch.Implicit("templates/products/show.view", (*productsController).Show, (*productsController).showPage)

func (c Products) action(action func(*productsController, context.Context) (dispatch.Response, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if err := dispatch.Run(w, r, productsController{Products: c}, action); err != nil {
			web.Failure(w, r, err)
		}
	}
}

func (c Products) member(action func(*productsController, context.Context) (dispatch.Response, error)) http.HandlerFunc {
	return c.action(func(controller *productsController, ctx context.Context) (dispatch.Response, error) {
		id, err := web.ID(controller.Request)
		if err != nil {
			return nil, err
		}
		controller.ID = id
		return action(controller, ctx)
	})
}

func (c *productsController) Edit(ctx context.Context) (dispatch.Response, error) {
	product, err := c.Show(ctx)
	if err != nil {
		return nil, err
	}
	form, _ := productForm(c.Paths, product, nil)
	return c.editPage(&productEditor{Form: form, Version: strconv.FormatInt(product.LockVersion, 10)}, http.StatusOK), nil
}

func editVersion(form url.Values) (int64, bool) {
	values := form["version"]
	if len(values) != 1 {
		return 0, false
	}
	v, err := strconv.ParseInt(values[0], 10, 64)
	return v, err == nil && v >= 0
}

func (c *productsController) Create(ctx context.Context) (dispatch.Response, error) {
	return c.save(ctx, 0)
}

func (c *productsController) Update(ctx context.Context) (dispatch.Response, error) {
	version, ok := editVersion(c.Request.PostForm)
	if !ok {
		return reject(http.StatusBadRequest, "Invalid edit version."), nil
	}
	return c.save(ctx, version)
}

func (c *productsController) save(ctx context.Context, version int64) (dispatch.Response, error) {
	p := productEditor{}
	form, input := productForm(c.Paths, inventory.Product{ID: c.ID}, c.Request.PostForm)
	if c.ID != 0 {
		p.Version = strconv.FormatInt(version, 10)
	}
	if !form.Valid(input.Validate()) {
		if c.ID != 0 {
			if _, err := inventory.Products.Find(ctx, c.DB, c.ID); err != nil {
				return nil, err
			}
		}
		p.Form = form
		return c.editPage(&p, http.StatusUnprocessableEntity), nil
	}
	product, err := input.SaveIfCurrent(ctx, c.DB, c.ID, version)
	if errtree.Single(err) && errors.Is(err, inventory.ErrStale) {
		p.Form = form
		c.Alert = "This product changed. Reload the latest version before saving."
		return c.editPage(&p, http.StatusConflict), nil
	}
	if err != nil {
		return nil, err
	}
	verb := "Updated"
	if c.ID == 0 {
		verb = "Created"
	}
	return c.redirectTo(c.Request, c.Paths.Show(product.ID), productNotice(verb, product)), nil
}

func reject(status int, message string) dispatch.Response {
	return func(w http.ResponseWriter) error {
		http.Error(w, message, status)
		return nil
	}
}

func (c *productsController) Destroy(ctx context.Context) (dispatch.Response, error) {
	version, ok := editVersion(c.Request.PostForm)
	if !ok {
		return reject(http.StatusBadRequest, "Invalid edit version."), nil
	}
	product, err := inventory.Products.Destroy(ctx, c.DB, c.ID, version)
	if errtree.Single(err) && errors.Is(err, inventory.ErrStale) {
		return reject(http.StatusConflict, "This product changed. Reload before deleting."), nil
	}
	if err != nil {
		return nil, err
	}
	return c.redirectTo(c.Request, string(c.Paths), productNotice("Deleted", product)), nil
}
