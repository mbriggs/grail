package web

import (
	"context"

	"github.com/mbriggs/grail/examples/once/domain"
	"github.com/mbriggs/grail/web"
)

type Mentions struct{ ApplicationController }

func (c Mentions) actions() web.Actions {
	c.Views = loadViews(web.View[*Mentions, []domain.Suggestion]("mentions/index.html.grail"))
	return web.BindActions(c, web.Methods[*Mentions]{Index: (*Mentions).Index}, web.HTMLOnly)
}

func (c *Mentions) Index(ctx context.Context) (web.Response, error) {
	room, err := c.roomID()
	if err != nil {
		return nil, err
	}
	list, err := domain.Suggestions(ctx, c.DB, c.UserID, room, c.Request.URL.Query().Get("filter"))
	if err != nil {
		return nil, err
	}
	return web.Render(c, "mentions/index", list, 200), nil
}
