package account

import (
	"context"
	"io/fs"

	"github.com/mbriggs/grail/examples/campfire/web/controllers"
	"github.com/mbriggs/grail/examples/campfire/web/helpers"
	"github.com/mbriggs/grail/web"
)

type BaseController struct {
	controllers.ApplicationController
	helpers.AccountHelper
	Files fs.FS
}

func (c *BaseController) loadViews(entries ...web.ViewBinding) {
	c.Views = web.MustLoadApplicationViews(c.Files, entries...)
}

func (c *BaseController) requireAdmin(context.Context) (web.Response, error) {
	if !c.Administrator {
		return web.Head(403), nil
	}
	c.Header().Set("Referrer-Policy", "no-referrer")
	return nil, nil
}

func (c *BaseController) moderated(path string, err error) (web.Response, error) {
	return controllers.PermissionResult(web.RedirectTo(path, 302), err)
}
