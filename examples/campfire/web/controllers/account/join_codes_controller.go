package account

import (
	"context"

	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/internal/paths"
	"github.com/mbriggs/grail/web"
)

type JoinCodesController struct{ BaseController }

func (c JoinCodesController) actions() web.Actions {
	return web.BindActions(c, web.Methods[*JoinCodesController]{Create: (*JoinCodesController).Create}, web.HTMLOnly)
}

func (*JoinCodesController) Filters() web.Filters[*JoinCodesController] {
	return web.Filters[*JoinCodesController]{{Before: (*JoinCodesController).requireAdmin}}
}

func (c *JoinCodesController) Create(ctx context.Context) (web.Response, error) {
	return c.moderated(paths.EditAccount, accounts.RotateInvite(ctx, c.DB, c.UserID))
}
