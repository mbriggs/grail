package controllers

import (
	"context"
	"errors"
	"net/http"

	"github.com/mbriggs/grail/examples/store/inventory"
	"github.com/mbriggs/grail/model"
	"github.com/mbriggs/grail/params"
	"github.com/mbriggs/grail/report"
	"github.com/mbriggs/grail/web"
)

type SubscribersController struct{ ApplicationController }

const unsubscribe web.View[*SubscribersController, string] = "products/unsubscribe.html.grail"

func (c SubscribersController) Actions() web.Actions {
	return web.BindActions(c, web.Methods[*SubscribersController]{
		Create:  web.WithID((*SubscribersController).Create),
		Show:    (*SubscribersController).Show,
		Destroy: (*SubscribersController).Destroy,
	})
}

var subscriptionFields = params.Permit(inventory.Subscribers.Email).Must()

func subscriptionForm(paths web.Paths, id int64, r *http.Request) (web.Form[inventory.Subscriber], string) {
	f := web.Bind(subscriptionFields, paths.Nested(id, "subscribers"), 0, r)
	email := web.Email(&f, inventory.Subscribers.Email, "Email address", "")
	return f, email
}

func (c *SubscribersController) Create(ctx context.Context, id int64) (web.Response, error) {
	path := c.Paths.Show(id)
	restocked := c.Redirect(path)
	form, email := subscriptionForm(c.Paths, id, c.Request)
	var invalid model.Errors[inventory.Subscriber]
	if form.Valid(invalid) {
		err := inventory.Subscribe(ctx, c.DB, id, email)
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
	product, err := inventory.Products.Find(ctx, c.DB, id)
	if err != nil {
		return nil, err
	}
	// A restock removes the form, so there is nowhere to display its errors.
	if product.InStock() {
		return restocked, nil
	}
	return c.detail(product, form, http.StatusUnprocessableEntity), nil
}

func (c *SubscribersController) Show(ctx context.Context) (web.Response, error) {
	token := c.Request.PathValue("token")
	if _, err := inventory.Subscribers.Where(inventory.Subscribers.Token.Eq(token)).Take(ctx, c.DB); err != nil {
		return nil, err
	}
	c.Title = "Inventory"
	c.takeNotice()
	return web.RenderView(c, unsubscribe, c.Request.URL.Path, http.StatusOK), nil
}

func (c *SubscribersController) Destroy(ctx context.Context) (web.Response, error) {
	productID, err := inventory.Unsubscribe(ctx, c.DB, c.Request.PathValue("token"))
	if err != nil {
		return nil, err
	}
	return c.Redirect(c.Paths.Show(productID)), nil
}
