package web

import (
	"context"

	"github.com/mbriggs/grail/web"
)

type BotBoosts struct{ BotAccess }

func (*BotBoosts) Filters() web.Filters[*BotBoosts] {
	return web.Filters[*BotBoosts]{{Before: (*BotBoosts).authorizeWrite}}
}

func (c BotBoosts) actions() web.Actions {
	c.Views = loadViews(appendBoost, removeBoost)
	return web.BindActions(c, web.Methods[*BotBoosts]{Create: (*BotBoosts).Create, Destroy: (*BotBoosts).Destroy})
}

type apiBoost struct {
	ID        int64   `json:"id"`
	Content   string  `json:"content"`
	CreatedAt string  `json:"created_at"`
	Booster   apiUser `json:"booster"`
	Message   struct {
		ID  int64  `json:"id"`
		URL string `json:"url"`
	} `json:"message"`
}

func (c *BotBoosts) Create(ctx context.Context) (web.Response, error) {
	text, rejection := botText(c.Request)
	if rejection != nil {
		return rejection, nil
	}
	render := appendBoost.Renderer(c.ViewSnapshot(), ApplicationHelper{})
	r, err := c.target.Boosts().Add(ctx, c.DB, text, render)
	if err != nil {
		return botFailure(err)
	}
	b := apiBoost{ID: r.ID, Content: text, CreatedAt: r.CreatedAt.Format(apiTime)}
	b.Booster = apiUser{r.BoosterID, r.Name, "bot", c.AbsoluteURL(r.Avatar)}
	b.Message.ID = r.MessageID
	b.Message.URL = c.messageURL(r.MessageID)
	return web.RenderJSON(b, 201), nil
}

func (c *BotBoosts) Destroy(ctx context.Context) (web.Response, error) {
	id, err := web.ID(c.Request)
	if err != nil {
		return nil, err
	}
	render := removeBoost.Renderer(c.ViewSnapshot(), ApplicationHelper{})
	if err := c.target.Boosts().Remove(ctx, c.DB, id, render); err != nil {
		return botFailure(err)
	}
	return web.Head(204), nil
}
