package bots

import (
	"context"

	"github.com/mbriggs/grail/examples/campfire/web/helpers"
	"github.com/mbriggs/grail/web"
)

type BoostsController struct{ AccessController }

func (*BoostsController) Filters() web.Filters[*BoostsController] {
	return web.Filters[*BoostsController]{{Before: (*BoostsController).authorizeWrite}}
}

func (c BoostsController) actions() web.Actions {
	return web.BindActions(c, web.Methods[*BoostsController]{
		Create:  (*BoostsController).Create,
		Destroy: web.WithID((*BoostsController).Destroy),
	})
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

func (c *BoostsController) Create(ctx context.Context) (web.Response, error) {
	text, rejection := readText(c.Request)
	if rejection != nil {
		return rejection, nil
	}
	r, err := c.target.Boosts().Add(ctx, c.Store, text, web.Renderer(c, helpers.AppendBoost))
	if err != nil {
		return failure(err)
	}
	b := apiBoost{ID: r.ID, Content: text, CreatedAt: r.CreatedAt.Format(apiTime)}
	b.Booster = apiUser{r.BoosterID, r.Name, "bot", c.AbsoluteURL(r.Avatar)}
	b.Message.ID = r.MessageID
	b.Message.URL = c.messageURL(r.MessageID)
	return web.RenderJSON(b, 201), nil
}

func (c *BoostsController) Destroy(ctx context.Context, id int64) (web.Response, error) {
	if err := c.target.Boosts().Remove(ctx, c.Store, id, web.Renderer(c, helpers.RemoveBoost)); err != nil {
		return failure(err)
	}
	return web.Head(204), nil
}
