package users

import (
	"context"

	"github.com/mbriggs/grail/examples/campfire/chat"
	"github.com/mbriggs/grail/examples/campfire/web/controllers"
	"github.com/mbriggs/grail/web"
)

type TestNotificationsController struct {
	controllers.ApplicationController
}

func (c TestNotificationsController) actions() web.Actions {
	return web.BindActions(c, web.Methods[*TestNotificationsController]{Create: web.WithID((*TestNotificationsController).Create)})
}

func (c *TestNotificationsController) Create(ctx context.Context, id int64) (web.Response, error) {
	return c.Redirect(c.PushPath()), chat.TestNotification(ctx, c.DB, c.UserID, id)
}
