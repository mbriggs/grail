package authentication

import (
	"context"

	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/web"
)

type FirstRunsController struct{ RegistrationController }

func (c FirstRunsController) actions() web.Actions {
	c.Heading = "Set up Campfire"
	show := web.Page("authentication/registration/show", (*FirstRunsController).Alert)
	c.LoadViews(show)
	return web.BindActions(c, web.Methods[*FirstRunsController]{Show: show.Run, Create: (*FirstRunsController).Create}, web.HTMLOnly)
}

func (*FirstRunsController) Filters() web.Filters[*FirstRunsController] {
	return web.Filters[*FirstRunsController]{
		{Skip: "session"},
		{Before: (*FirstRunsController).preventRepeats},
	}
}

func (c *FirstRunsController) preventRepeats(ctx context.Context) (web.Response, error) {
	exists, err := accounts.Accounts.Exists(ctx, c.Records())
	if exists {
		return c.Redirect("/", 302), nil
	}
	return nil, err
}

func (c *FirstRunsController) Create(ctx context.Context) (web.Response, error) {
	return c.register(ctx, func(input accounts.Registration) (string, error) {
		return accounts.SetUp(ctx, c.DB, input)
	})
}
