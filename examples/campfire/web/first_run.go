package web

import (
	"context"

	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/web"
)

type FirstRuns struct{ Registration }

func (c FirstRuns) actions() web.Actions {
	c.Heading = "Set up Campfire"
	show := web.Page("registration/show", (*FirstRuns).alert)
	c.Views = loadViews(show)
	return web.BindActions(c, web.Methods[*FirstRuns]{Show: show.Run, Create: (*FirstRuns).Create}, web.HTMLOnly)
}

func (*FirstRuns) Filters() web.Filters[*FirstRuns] {
	return web.Filters[*FirstRuns]{
		{Skip: "session"},
		{Before: (*FirstRuns).preventRepeats},
		{Before: (*FirstRuns).userParams, Only: []string{"Create"}},
	}
}

func (c *FirstRuns) preventRepeats(ctx context.Context) (web.Response, error) {
	exists, err := accounts.Accounts.Exists(ctx, c.DB)
	if exists {
		return web.RedirectTo("/", 302), nil
	}
	return nil, err
}

func (c *FirstRuns) Create(ctx context.Context) (web.Response, error) {
	return c.registered(accounts.SetUp(ctx, c.DB, c.input))
}
