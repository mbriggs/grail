package account

import (
	"context"

	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/web"
)

type BansController struct{ BaseController }

func (*BansController) Filters() web.Filters[*BansController] {
	return web.Filters[*BansController]{
		// An administrator whose own network got banned has to be able to lift the ban.
		{Skip: "address", Only: []string{"Destroy"}},
		{Before: (*BansController).requireAdmin},
	}
}

func (c BansController) actions() web.Actions {
	return web.BindActions(c, web.Methods[*BansController]{Create: web.WithID((*BansController).Create), Destroy: web.WithID((*BansController).Destroy)}, web.HTMLOnly)
}

func (c *BansController) Create(ctx context.Context, id int64) (web.Response, error) {
	return c.set(ctx, id, true)
}

func (c *BansController) Destroy(ctx context.Context, id int64) (web.Response, error) {
	return c.set(ctx, id, false)
}

func (c *BansController) set(ctx context.Context, id int64, ban bool) (web.Response, error) {
	err := accounts.SetBan(ctx, c.Store, c.UserID, id, ban)
	return c.moderated(c.UserPath(id), err)
}
