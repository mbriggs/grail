// Package controllers handles Store product edits and notification subscriptions.
package controllers

import (
	"io/fs"
	"net/http"

	"github.com/mbriggs/grail/examples/store/inventory"
	"github.com/mbriggs/grail/examples/store/locale"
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

func New(db record.DB, notices *web.FlashStore[string], paths web.Paths, files fs.FS) ApplicationController {
	views := web.MustLoadApplicationViews(files, index, editor, showProduct, unsubscribe)
	return ApplicationController{Controller: web.Controller{Views: views}, DB: db, notices: notices, Paths: paths, Copy: locale.For("en")}
}

func (c *ApplicationController) takeNotice() {
	c.Notice, _ = c.notices.Take(c, c.Request)
}

type productDetail struct {
	inventory.Product
	Subscription web.Form[inventory.Subscriber]
}

const showProduct web.View[*ApplicationController, productDetail] = "products/show.html.grail"

func (c *ApplicationController) detail(product inventory.Product, form web.Form[inventory.Subscriber], status int) web.Response {
	c.Title = product.Name
	if status == http.StatusOK {
		c.takeNotice()
	}
	return web.RenderView(c, showProduct, productDetail{Product: product, Subscription: form}, status)
}
