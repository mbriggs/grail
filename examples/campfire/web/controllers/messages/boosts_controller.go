package messages

import (
	"context"

	"github.com/mbriggs/grail/examples/campfire/chat"
	"github.com/mbriggs/grail/examples/campfire/web/controllers"
	"github.com/mbriggs/grail/examples/campfire/web/helpers"
	"github.com/mbriggs/grail/params"
	"github.com/mbriggs/grail/report"
	"github.com/mbriggs/grail/web"
)

type BoostsController struct {
	controllers.ApplicationController
	helpers.MessageHelper
	target chat.BoostTarget
}

var boostFields = params.Permit(chat.Boosts.Content).Must()

func Boosts(app controllers.ApplicationController) web.Actions {
	c := BoostsController{ApplicationController: app}
	index := web.Page("boosts/index", (*BoostsController).Index).WithoutLayout()
	newBoost := web.Page("boosts/new", (*BoostsController).New).WithoutLayout()
	c.LoadViews(index, newBoost, helpers.AppendBoost, helpers.RemoveBoost)
	return web.BindActions(c, web.Methods[*BoostsController]{
		Index: index.Run, New: newBoost.Run,
		Create: (*BoostsController).Create, Destroy: web.WithID((*BoostsController).Destroy),
	}, web.HTMLOnly)
}

func (*BoostsController) Filters() web.Filters[*BoostsController] {
	return web.Filters[*BoostsController]{{Before: (*BoostsController).setMessage}}
}

func (c *BoostsController) setMessage(context.Context) (web.Response, error) {
	id, err := web.PathID(c.Request, "message")
	c.target = chat.BoostTarget{MessageID: id, Viewer: c.UserID}
	c.Paths = c.BoostPaths(id)
	return nil, err
}

func (c *BoostsController) Index(ctx context.Context) (chat.Post, error) {
	return c.target.List(ctx, c.DB)
}

func (c *BoostsController) New(ctx context.Context) (chat.Reaction, error) {
	return c.target.New(ctx, c.DB)
}

func (c *BoostsController) Create(ctx context.Context) (web.Response, error) {
	input, err := web.Permitted(c.Request, boostFields)
	if err != nil {
		return web.Head(400), nil
	}
	_, err = c.target.Add(ctx, c.DB, input.Content, web.Renderer(c, helpers.AppendBoost))
	if report.IsOnly(err, chat.ErrBoost) {
		return web.Head(422), nil
	}
	if err != nil {
		return nil, err
	}
	return c.saved(), nil
}

func (c *BoostsController) Destroy(ctx context.Context, id int64) (web.Response, error) {
	if err := c.target.Remove(ctx, c.DB, id, web.Renderer(c, helpers.RemoveBoost)); err != nil {
		return nil, err
	}
	return c.saved(), nil
}

func (c *BoostsController) saved() web.Response {
	// A subscribed room receives the committed change over Cable.
	if c.Request.Header.Get("Prefer") == "return=minimal" {
		return web.Head(204)
	}
	return c.Redirect(string(c.Paths))
}
