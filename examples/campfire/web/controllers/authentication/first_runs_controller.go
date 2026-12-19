package authentication

import (
	"context"
	"io/fs"

	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/web"
)

type FirstRunsController struct{ RegistrationController }

func (c FirstRunsController) actions(files fs.FS) web.Actions {
	c.Heading = "Set up Campfire"
	show := web.Page("authentication/registration/show", (*FirstRunsController).Alert)
	c.Views = web.MustLoadApplicationViews(files, show)
	return web.BindActions(c, web.Methods[*FirstRunsController]{Show: show.Run, Create: (*FirstRunsController).Create}, web.HTMLOnly)
}

func (*FirstRunsController) Filters() web.Filters[*FirstRunsController] {
	return web.Filters[*FirstRunsController]{
		{Skip: "session"},
		{Before: (*FirstRunsController).preventRepeats},
	}
}

func (c *FirstRunsController) preventRepeats(ctx context.Context) (web.Response, error) {
	exists, err := accounts.Accounts.Exists(ctx, c.DB)
	if exists {
		return web.RedirectTo("/", 302), nil
	}
	return nil, err
}

func (c *FirstRunsController) Create(ctx context.Context) (web.Response, error) {
	return c.register(func(input accounts.Registration) (string, error) {
		return accounts.SetUp(ctx, c.DB, input)
	})
}
