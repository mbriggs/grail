package users

import (
	"context"
	"net/http"

	"github.com/mbriggs/grail/examples/campfire/chat"
	"github.com/mbriggs/grail/examples/campfire/web/controllers"
	"github.com/mbriggs/grail/examples/campfire/web/helpers"
	"github.com/mbriggs/grail/web"
)

type SidebarsController struct {
	helpers.RoomHelper
	controllers.ApplicationController
}

var sidebar = web.View[*SidebarsController, chat.Sidebar]("users/sidebars/show.html.grail")

func (c SidebarsController) actions() web.Actions {
	c.LoadViews(sidebar)
	return web.BindActions(c, web.Methods[*SidebarsController]{Show: (*SidebarsController).Show}, web.HTMLOnly)
}

func (c *SidebarsController) Show(ctx context.Context) (web.Response, error) {
	data, err := chat.SidebarFor(ctx, c.DB, c.UserID)
	if err != nil {
		return nil, err
	}
	body, err := sidebar.Render(c, c, data)
	if err != nil {
		return nil, err
	}
	return func(w http.ResponseWriter) error {
		web.ServePrivate(w, c.Request, "text/html; charset=utf-8", []byte(body))
		return nil
	}, nil
}
