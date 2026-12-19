package web

import (
	"context"
	"errors"
	"net/http"
	"net/url"

	"github.com/mbriggs/grail/examples/store/inventory"

	"github.com/mbriggs/grail/model"
	"github.com/mbriggs/grail/params"
	"github.com/mbriggs/grail/report"
	"github.com/mbriggs/grail/web"
)

var subscriptionFields = params.Permit(inventory.Subscribers.Email).Must()

func subscriptionForm(paths web.Paths, id int64, values url.Values) (web.Form[inventory.Subscriber], string) {
	f := web.Bind(subscriptionFields, paths.Nested(id, "subscribers"), 0, values)
	email := web.Email(&f, inventory.Subscribers.Email, "Email address", "")
	return f, email
}

func (c *productsController) Subscribe(ctx context.Context) (web.Response, error) {
	path := c.Paths.Show(c.ResourceID)
	restocked := c.Redirect(path)
	form, email := subscriptionForm(c.Paths, c.ResourceID, c.Request.PostForm)
	form.CheckMultipart(c.Request.MultipartForm)
	var invalid model.Errors[inventory.Subscriber]
	if form.Valid(invalid) {
		err := inventory.Subscribe(ctx, c.DB, c.ResourceID, email)
		switch {
		case err == nil:
			return c.notices.Redirect(c.Request, path, 0, "You’ll get an email when this product is back in stock."), nil
		case !report.Single(err):
			return nil, err
		case errors.Is(err, inventory.ErrStale):
			return restocked, nil
		case !errors.As(err, &invalid):
			return nil, err
		}
		form.Valid(invalid)
	}
	product, err := c.findProduct(ctx)
	if err != nil {
		return nil, err
	}
	// A restock removes the form, so there is nowhere to display its errors.
	if product.InStock() {
		return restocked, nil
	}
	c.Subscription = form
	return c.detail(product, http.StatusUnprocessableEntity), nil
}

func (c *productsController) Unsubscribe(ctx context.Context) (web.Response, error) {
	r := c.Request
	token := r.PathValue("token")
	if r.Method == http.MethodPost {
		productID, err := inventory.Unsubscribe(ctx, c.DB, token)
		if err != nil {
			return nil, err
		}
		return c.Redirect(c.Paths.Show(productID)), nil
	}
	if _, err := inventory.Subscribers.Where(inventory.Subscribers.Token.Eq(token)).Take(ctx, c.DB); err != nil {
		return nil, err
	}
	c.Title = "Inventory"
	return page(c, unsubscribe, r.URL.Path, http.StatusOK), nil
}
