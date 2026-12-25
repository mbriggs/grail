// Package controllers handles Store product edits and notification subscriptions.
package controllers

import (
	"context"
	"io/fs"

	"github.com/mbriggs/grail/examples/store/inventory"
	"github.com/mbriggs/grail/examples/store/locale"
	"github.com/mbriggs/grail/examples/store/ui"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/web"
)

type ApplicationController struct {
	web.Controller
	DB      record.DB
	notices *web.FlashStore[string]
	web.Paths
	Copy                 locale.Messages
	Title, Notice, Alert string
}

func New(db record.DB, notices *web.FlashStore[string], paths web.Paths, files fs.FS, devDir string) ApplicationController {
	views := web.MustLoadApplicationViews(files, devDir, indexPage, productForms.New, productForms.Edit, productPage, unsubscribe, stockCountPage)
	return ApplicationController{Controller: web.Controller{Views: views}, DB: db, notices: notices, Paths: paths, Copy: locale.For("en")}
}

// PageHelper adds Stockroom's components to Grail's helpers.
type PageHelper struct {
	web.PageHelper
	ui.Components
}

// Helpers supplies every page's helpers.
func (c *ApplicationController) Helpers() PageHelper {
	return PageHelper{PageHelper: c.Controller.Helpers()}
}

func (c *ApplicationController) takeNotice() {
	c.Notice, _ = c.notices.Take(c, c.Request)
}

type productDetail struct {
	inventory.Product
	Subscription web.Form[inventory.Subscriber]
}

var productPage = web.Page("products/show", web.WithID((*ApplicationController).productDetail))

func (c *ApplicationController) productDetail(ctx context.Context, id int64) (productDetail, error) {
	product, err := inventory.Products.Find(ctx, c.DB, id)
	if err != nil {
		return productDetail{}, err
	}
	c.Title = product.Name
	c.takeNotice()
	detail := productDetail{Product: product}
	if !product.InStock() {
		detail.Subscription, _ = subscriptionForm(c.Paths, product.ID, nil)
	}
	return detail, nil
}
