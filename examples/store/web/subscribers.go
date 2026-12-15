package web

import (
	"errors"
	"net/http"
	"net/url"

	"grail/examples/store/inventory"
	"grail/internal/dispatch"
	"grail/internal/errtree"
	"grail/model"
	"grail/params"
	"grail/web"
)

var subscriptionFields = params.Permit(inventory.Subscribers.Email)

func subscriptionForm(paths web.Paths, id int64, values url.Values) (web.Form[inventory.Subscriber], string) {
	f := web.Bind(subscriptionFields, web.Paths(paths.Show(id)+"/subscribers"), 0, values)
	email := web.Email(&f, inventory.Subscribers.Email, "Email address", "")
	return f, email
}

func (c Products) Subscribe(w http.ResponseWriter, r *http.Request) {
	id, err := web.ID(r)
	if err != nil {
		web.Failure(w, r, err)
		return
	}
	form, email := subscriptionForm(c.Paths, id, r.PostForm)
	var invalid model.Errors[inventory.Subscriber]
	if form.Valid(invalid) {
		err = inventory.Subscribe(r.Context(), c.DB, id, email)
		if err == nil {
			c.redirect(w, r, c.Paths.Show(id), "You’ll get an email when this product is back in stock.")
			return
		}
		if !errtree.Single(err) {
			web.Failure(w, r, err)
			return
		}
		if errors.Is(err, inventory.ErrStale) {
			http.Redirect(w, r, c.Paths.Show(id), 303)
			return
		}
		if !errors.As(err, &invalid) {
			web.Failure(w, r, err)
			return
		}
		form.Valid(invalid)
	}
	product, err := c.find(r)
	if err != nil {
		web.Failure(w, r, err)
		return
	}
	p := c.page(r, "show")
	p.Product = product
	controller := productsController{Controller: dispatch.Controller{Request: r}, Products: c, ID: id, Subscription: form}
	p.Body, err = showProduct.Render(productViews.Snapshot(), &controller, product)
	if err != nil {
		web.Failure(w, r, err)
		return
	}
	render(w, r, p, http.StatusUnprocessableEntity)
}

func (c Products) Unsubscribe(w http.ResponseWriter, r *http.Request) {
	s, err := inventory.Subscribers.Where(inventory.Subscribers.Token.Eq(r.PathValue("token"))).First(r.Context(), c.DB)
	if err != nil {
		web.Failure(w, r, err)
		return
	}
	if r.Method == http.MethodPost {
		if _, err := inventory.Subscribers.Destroy(r.Context(), c.DB, s.ID); err != nil {
			web.Failure(w, r, err)
			return
		}
		http.Redirect(w, r, c.Paths.Show(s.ProductID), 303)
		return
	}
	p := c.page(r, "unsubscribe")
	p.Unsubscribe = r.URL.Path
	render(w, r, p, 200)
}
