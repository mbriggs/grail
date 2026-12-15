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

type notice struct {
	Path string
	Text string
}

// A redirect can race a request from another tab. Only the destination
// consumes the notice, and a new successful write supersedes an older one.
func (c Products) redirect(w http.ResponseWriter, r *http.Request, path, text string) {
	if err := dispatch.Send(r.Context(), w, c.redirectTo(r, path, text)); err != nil {
		web.Failure(w, r, err)
	}
}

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

func (c Products) destination(r *http.Request, p productPage) dispatch.Response {
	return func(w http.ResponseWriter) error {
		if r.Method == http.MethodGet {
			flash := c.notices.Load(r)
			if n, ok := flash.Get("notice"); ok && n.Path == r.URL.Path {
				p.Notice = n.Text
				if err := c.notices.Commit(w, r, flash); err != nil {
					return err
				}
			}
		}
		return p.write(w, http.StatusOK)
	}
}

// Names are unbounded text. Keep the cookie small even for heavily escaped JSON.
func productNotice(verb string, product inventory.Product) string {
	if len(product.Name) > 96 {
		return verb + " product."
	}
	return verb + " " + product.Name + "."
}

func (c Products) page(r *http.Request, screen string) productPage {
	return productPage{Paths: c.Paths, Screen: screen, Token: web.Token(r)}
}

func render(w http.ResponseWriter, r *http.Request, page productPage, status int) {
	if err := dispatch.Send(r.Context(), w, page.response(status)); err != nil {
		web.Failure(w, r, err)
	}
}

func (c Products) Index(w http.ResponseWriter, r *http.Request) {
	p := c.page(r, "index")
	p.Search = strings.TrimSpace(r.URL.Query().Get("q"))
	products := inventory.Products
	q := products.Order(products.Name.Asc(), products.ID.Asc())
	if p.Search != "" {
		term := arel.EscapeLike(p.Search)
		q = q.Where(products.Name.ILike("%" + term + "%"))
	}
	// Count the child key so a product without subscribers contributes zero.
	q = q.Join(products.Subscribers.Join("s").Left()).GroupBy(products.ID)
	count := arel.Ref[*inventory.Product]("s", inventory.Subscribers.ID).Count()
	rows, err := record.Pluck(r.Context(), c.DB, arel.SelectInto(q,
		arel.Into(products.ID, func(p *productSummary) *int64 { return &p.ID }),
		arel.Into(products.Name, func(p *productSummary) *string { return &p.Name }),
		arel.Into(products.InventoryCount, func(p *productSummary) *int32 { return &p.InventoryCount }),
		arel.Into(count, func(p *productSummary) *int64 { return &p.SubscriberCount }),
	))
	if err != nil {
		web.Failure(w, r, err)
		return
	}
	p.Products = rows
	for _, product := range rows {
		p.Units += int64(product.InventoryCount)
		if product.InventoryCount == 0 {
			p.Empty++
		}
	}
	if err := dispatch.Send(r.Context(), w, c.destination(r, p)); err != nil {
		web.Failure(w, r, err)
	}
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

func (c Products) New(w http.ResponseWriter, r *http.Request) {
	p := c.page(r, "form")
	p.Form, _ = productForm(c.Paths, inventory.Product{}, nil)
	render(w, r, p, http.StatusOK)
}

type productsController struct {
	dispatch.Controller
	Products
	ID           int64
	Subscription web.Form[inventory.Subscriber]
}

func (c *productsController) Show(ctx context.Context) (inventory.Product, error) {
	return inventory.Products.Find(ctx, c.DB, c.ID)
}

func (c *productsController) Token() string { return web.Token(c.Request) }
func (c *productsController) Stock(n int32) (template.HTML, error) {
	return fragment(pages, "stock", n)
}
func (c *productsController) Fields() (template.HTML, error) {
	return fragment(pages, "fields", c.Subscription)
}

func (c *productsController) showPage(w http.ResponseWriter, entry view.Entry[*productsController, inventory.Product], product inventory.Product) error {
	if !product.InStock() {
		c.Subscription, _ = subscriptionForm(c.Paths, product.ID, nil)
	}
	p, err := c.detail(entry, product)
	if err != nil {
		return err
	}
	return c.destination(c.Request, p)(w)
}

func (c *productsController) detail(entry view.Entry[*productsController, inventory.Product], product inventory.Product) (productPage, error) {
	p := c.page(c.Request, "show")
	p.Product = product
	var err error
	p.Body, err = entry.Render(productViews.Snapshot(), c, product)
	return p, err
}

var showProduct = dispatch.Implicit("templates/products/show.view", (*productsController).Show, (*productsController).showPage)

func (c Products) Show(w http.ResponseWriter, r *http.Request) {
	c.member(w, r, showProduct.Run)
}

func (c Products) member(w http.ResponseWriter, r *http.Request, action func(*productsController, context.Context) (dispatch.Response, error)) {
	id, err := web.ID(r)
	if err == nil {
		err = dispatch.Run(w, r, productsController{Products: c, ID: id}, action)
	}
	if err != nil {
		web.Failure(w, r, err)
	}
}

func (c Products) Edit(w http.ResponseWriter, r *http.Request) {
	c.member(w, r, (*productsController).Edit)
}

func (c *productsController) Edit(ctx context.Context) (dispatch.Response, error) {
	product, err := c.Show(ctx)
	if err != nil {
		return nil, err
	}
	p := c.page(c.Request, "form")
	p.Form, _ = productForm(c.Paths, product, nil)
	p.Version = strconv.FormatInt(product.LockVersion, 10)
	return p.response(http.StatusOK), nil
}

func (c Products) Create(w http.ResponseWriter, r *http.Request) {
	if err := dispatch.Run(w, r, productsController{Products: c}, (*productsController).Create); err != nil {
		web.Failure(w, r, err)
	}
}

func (c Products) Update(w http.ResponseWriter, r *http.Request) {
	c.member(w, r, (*productsController).Update)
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
		return func(w http.ResponseWriter) error {
			http.Error(w, "Invalid edit version.", http.StatusBadRequest)
			return nil
		}, nil
	}
	return c.save(ctx, version)
}

func (c *productsController) save(ctx context.Context, version int64) (dispatch.Response, error) {
	p := c.page(c.Request, "form")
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
		return p.response(http.StatusUnprocessableEntity), nil
	}
	product, err := input.SaveIfCurrent(ctx, c.DB, c.ID, version)
	if errtree.Single(err) && errors.Is(err, inventory.ErrStale) {
		p.Form = form
		p.Alert = "This product changed. Reload the latest version before saving."
		return p.response(http.StatusConflict), nil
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

func (c Products) Destroy(w http.ResponseWriter, r *http.Request) {
	id, err := web.ID(r)
	if err != nil {
		web.Failure(w, r, err)
		return
	}
	version, ok := editVersion(r.PostForm)
	if !ok {
		http.Error(w, "Invalid edit version.", http.StatusBadRequest)
		return
	}
	product, err := inventory.Products.Destroy(r.Context(), c.DB, id, version)
	if errtree.Single(err) && errors.Is(err, inventory.ErrStale) {
		http.Error(w, "This product changed. Reload before deleting.", http.StatusConflict)
		return
	}
	if err != nil {
		web.Failure(w, r, err)
		return
	}
	c.redirect(w, r, string(c.Paths), productNotice("Deleted", product))
}
