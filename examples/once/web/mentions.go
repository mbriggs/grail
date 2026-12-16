package web

import (
	"context"

	"github.com/mbriggs/grail/examples/once/domain"
	"github.com/mbriggs/grail/web"
)

type Mentions struct{ ApplicationController }

func (c Mentions) actions() web.Actions {
	index := web.Page("mentions/index", (*Mentions).Index).WithoutLayout()
	c.Views = loadViews(index)
	return web.BindActions(c, web.Methods[*Mentions]{Index: index.Run}, web.HTMLOnly)
}

func (c *Mentions) Index(ctx context.Context) ([]domain.Suggestion, error) {
	room, err := web.PathID(c.Request, "room")
	if err != nil {
		return nil, err
	}
	return domain.Suggestions(ctx, c.DB, c.UserID, room, c.Request.URL.Query().Get("filter"))
}
