package controllers

import (
	"context"
	"net/http"

	"github.com/mbriggs/grail/examples/store/inventory"
	"github.com/mbriggs/grail/model"
	"github.com/mbriggs/grail/report"

	"github.com/mbriggs/grail/web"
)

type SubscribersController struct{ ApplicationController }

var unsubscribe = web.Page("products/unsubscribe", (*SubscribersController).Show)

func (c SubscribersController) Actions() web.Actions {
	return web.BindActions(c, web.Methods[*SubscribersController]{
		Create:  web.WithID((*SubscribersController).Create),
		Show:    unsubscribe.Run,
		Destroy: (*SubscribersController).Destroy,
	})
}

type subscriptionInput struct {
	Email string `form:"email" label:"Email address" control:"email"`
}

var subscriptionFields = web.RecordForm[inventory.Subscriber, subscriptionInput]("subscriber")

func subscriptionForm(paths web.Paths, id int64, r *http.Request) (web.Form[inventory.Subscriber], string) {
	f, in := subscriptionFields(paths.Nested(id, "subscribers").Form(0), inventory.Subscriber{}, r)
	return f, in.Email
}

func (c *SubscribersController) Create(ctx context.Context, id int64) (web.Response, error) {
	path := c.Paths.Show(id)
	restocked := c.Redirect(path)
	form, email := subscriptionForm(c.Paths, id, c.Request)
	saved, err := form.Save(model.Errors[inventory.Subscriber]{}, func() error {
		return inventory.Subscribe(ctx, c.DB, id, email)
	})
	// A failed rollback joins the reason for it. Report that, not a restock.
	if report.IsOnly(err, inventory.ErrStale) {
		return restocked, nil
	}
	if err != nil {
		return nil, err
	}
	if saved {
		return c.notices.Redirect(c.Request, path, 0, "You’ll get an email when this product is back in stock."), nil
	}
	product, err := inventory.Products.Find(ctx, c.DB, id)
	if err != nil {
		return nil, err
	}
	// A restock removes the form, so there is nowhere to display its errors.
	if product.InStock() {
		return restocked, nil
	}
	c.Title = product.Name
	return productPage.Render(&c.ApplicationController, productDetail{Product: product, Subscription: form}, http.StatusUnprocessableEntity), nil
}

func (c *SubscribersController) Show(ctx context.Context) (string, error) {
	token := c.Request.PathValue("token")
	if _, err := inventory.Subscribers.Where(inventory.Subscribers.Token.Eq(token)).Take(ctx, c.DB); err != nil {
		return "", err
	}
	c.Title = "Inventory"
	c.takeNotice()
	return c.Request.URL.Path, nil
}

func (c *SubscribersController) Destroy(ctx context.Context) (web.Response, error) {
	productID, err := inventory.Unsubscribe(ctx, c.DB, c.Request.PathValue("token"))
	if err != nil {
		return nil, err
	}
	return c.Redirect(c.Paths.Show(productID)), nil
}
