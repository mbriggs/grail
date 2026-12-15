package web

import (
	"context"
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
	c.member(w, r, (*productsController).Subscribe)
}

func (c *productsController) Subscribe(ctx context.Context) (dispatch.Response, error) {
	path := c.Paths.Show(c.ID)
	restocked := func(w http.ResponseWriter) error { return dispatch.Redirect(w, c.Request, path, 0) }
	form, email := subscriptionForm(c.Paths, c.ID, c.Request.PostForm)
	var invalid model.Errors[inventory.Subscriber]
	if form.Valid(invalid) {
		err := inventory.Subscribe(ctx, c.DB, c.ID, email)
		switch {
		case err == nil:
			return c.redirectTo(c.Request, path, "You’ll get an email when this product is back in stock."), nil
		case !errtree.Single(err):
			return nil, err
		case errors.Is(err, inventory.ErrStale):
			return restocked, nil
		case !errors.As(err, &invalid):
			return nil, err
		}
		form.Valid(invalid)
	}
	product, err := c.Show(ctx)
	if err != nil {
		return nil, err
	}
	// A restock removes the form, so there is nowhere to display its errors.
	if product.InStock() {
		return restocked, nil
	}
	c.Subscription = form
	p, err := c.detail(showProduct.Entry, product)
	if err != nil {
		return nil, err
	}
	return p.response(http.StatusUnprocessableEntity), nil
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
