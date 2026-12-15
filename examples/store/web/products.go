package web

import (
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"grail/arel"
	"grail/examples/store/inventory"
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
	var flash web.FlashMessages[notice]
	flash.Set("notice", notice{Path: path, Text: text})
	if err := c.notices.Commit(w, r, &flash); err != nil {
		web.Failure(w, r, err)
		return
	}
	http.Redirect(w, r, path, http.StatusSeeOther)
}

func (c Products) renderDestination(w http.ResponseWriter, r *http.Request, p productPage) {
	if r.Method == http.MethodGet {
		flash := c.notices.Load(r)
		if n, ok := flash.Get("notice"); ok && n.Path == r.URL.Path {
			p.Notice = n.Text
			if err := c.notices.Commit(w, r, flash); err != nil {
				web.Failure(w, r, err)
				return
			}
		}
	}
	render(w, r, p, http.StatusOK)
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
	if err := page.Render(w, status); err != nil {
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
	c.renderDestination(w, r, p)
}

func productForm(paths web.Paths, p inventory.Product, values url.Values) (web.Form[inventory.Product], inventory.ProductInput) {
	f := web.NewForm[inventory.Product]("product", paths, p.ID, values)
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

func (c Products) find(r *http.Request) (inventory.Product, error) {
	id, err := web.ID(r)
	if err != nil {
		return inventory.Product{}, err
	}
	return inventory.Products.Find(r.Context(), c.DB, id)
}

func (c Products) Show(w http.ResponseWriter, r *http.Request) {
	product, err := c.find(r)
	if err != nil {
		web.Failure(w, r, err)
		return
	}
	p := c.page(r, "show")
	p.Product = product
	p.Subscription, _ = subscriptionForm(c.Paths, product.ID, nil)
	c.renderDestination(w, r, p)
}

func (c Products) Edit(w http.ResponseWriter, r *http.Request) {
	product, err := c.find(r)
	if err != nil {
		web.Failure(w, r, err)
		return
	}
	p := c.page(r, "form")
	p.Form, _ = productForm(c.Paths, product, nil)
	p.Version = strconv.FormatInt(product.LockVersion, 10)
	render(w, r, p, http.StatusOK)
}

func (c Products) Create(w http.ResponseWriter, r *http.Request) { c.save(w, r, 0) }
func (c Products) Update(w http.ResponseWriter, r *http.Request) {
	id, err := web.ID(r)
	if err != nil {
		web.Failure(w, r, err)
		return
	}
	c.save(w, r, id)
}

func editVersion(form url.Values) (int64, bool) {
	values := form["version"]
	if len(values) != 1 {
		return 0, false
	}
	v, err := strconv.ParseInt(values[0], 10, 64)
	return v, err == nil && v >= 0
}

func (c Products) save(w http.ResponseWriter, r *http.Request, id int64) {
	p := c.page(r, "form")
	form, input := productForm(c.Paths, inventory.Product{ID: id}, r.PostForm)
	var version int64
	if id != 0 {
		parsed, ok := editVersion(r.PostForm)
		if !ok {
			http.Error(w, "Invalid edit version.", http.StatusBadRequest)
			return
		}
		version = parsed
		p.Version = strconv.FormatInt(version, 10)
	}
	if !form.Valid(input.Validate()) {
		if id != 0 {
			if _, err := inventory.Products.Find(r.Context(), c.DB, id); err != nil {
				web.Failure(w, r, err)
				return
			}
		}
		p.Form = form
		render(w, r, p, http.StatusUnprocessableEntity)
		return
	}
	product, err := input.SaveIfCurrent(r.Context(), c.DB, id, version)
	if errors.Is(err, inventory.ErrStale) {
		p.Form = form
		p.Alert = "This product changed. Reload the latest version before saving."
		render(w, r, p, http.StatusConflict)
		return
	}
	if err != nil {
		web.Failure(w, r, err)
		return
	}
	verb := "Updated"
	if id == 0 {
		verb = "Created"
	}
	c.redirect(w, r, c.Paths.Show(product.ID), productNotice(verb, product))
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
	if errors.Is(err, inventory.ErrStale) {
		http.Error(w, "This product changed. Reload before deleting.", http.StatusConflict)
		return
	}
	if err != nil {
		web.Failure(w, r, err)
		return
	}
	c.redirect(w, r, string(c.Paths), productNotice("Deleted", product))
}
