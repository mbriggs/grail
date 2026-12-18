package web

import (
	"context"
	"errors"

	"github.com/mbriggs/grail/examples/once/chat"
	"github.com/mbriggs/grail/params"
	"github.com/mbriggs/grail/report"
	"github.com/mbriggs/grail/web"
)

type Boosts struct {
	ApplicationController
	target chat.BoostTarget
}

var boostFields = params.Permit(chat.Boosts.Content).Must()
var appendBoost = web.View[ApplicationHelper, chat.Reaction]("boosts/create.html.grail")
var removeBoost = web.View[ApplicationHelper, chat.Reaction]("boosts/destroy.html.grail")

func (c Boosts) actions() web.Actions {
	index := web.Page("boosts/index", (*Boosts).Index).WithoutLayout()
	newBoost := web.Page("boosts/new", (*Boosts).New).WithoutLayout()
	c.Views = loadViews(index, newBoost, appendBoost, removeBoost)
	return web.BindActions(c, web.Methods[*Boosts]{
		Index: index.Run, New: newBoost.Run,
		Create: (*Boosts).Create, Destroy: (*Boosts).Destroy,
	}, web.HTMLOnly)
}

func (*Boosts) Filters() web.Filters[*Boosts] {
	return web.Filters[*Boosts]{{Before: (*Boosts).setMessage}}
}

func (c *Boosts) setMessage(context.Context) (web.Response, error) {
	id, err := web.PathID(c.Request, "message")
	c.target = chat.BoostTarget{MessageID: id, Viewer: c.UserID}
	c.Paths = web.Paths("/messages").Nested(id, "boosts")
	return nil, err
}

func (c *Boosts) Index(ctx context.Context) (chat.Post, error) {
	return c.target.List(ctx, c.DB)
}

func (c *Boosts) New(ctx context.Context) (chat.Reaction, error) {
	return c.target.New(ctx, c.DB)
}

func (c *Boosts) Create(ctx context.Context) (web.Response, error) {
	input, err := web.Permitted(c.Request, boostFields)
	if err != nil {
		return web.Head(400), nil
	}
	render := appendBoost.Renderer(c.ViewSnapshot(), c.ApplicationHelper)
	_, err = c.target.Add(ctx, c.DB, input.Content, render)
	if report.Single(err) && errors.Is(err, chat.ErrBoost) {
		return web.Head(422), nil
	}
	if err != nil {
		return nil, err
	}
	return c.saved(), nil
}

func (c *Boosts) Destroy(ctx context.Context) (web.Response, error) {
	id, err := web.ID(c.Request)
	if err != nil {
		return nil, err
	}
	render := removeBoost.Renderer(c.ViewSnapshot(), c.ApplicationHelper)
	if err := c.target.Remove(ctx, c.DB, id, render); err != nil {
		return nil, err
	}
	return c.saved(), nil
}

func (c *Boosts) saved() web.Response {
	// A subscribed room receives the committed change over Cable.
	if c.Request.Header.Get("Prefer") == "return=minimal" {
		return web.Head(204)
	}
	return c.Redirect(string(c.Paths))
}

type reaction struct{ Emoji, Name string }

func (ApplicationHelper) Reactions() []reaction {
	return []reaction{
		{"👍", "Thumbs up"}, {"👏", "Clapping"}, {"👋", "Waving hand"}, {"💪", "Muscle"},
		{"❤️", "Red heart"}, {"😂", "Face with tears of joy"}, {"🎉", "Party popper"}, {"🔥", "Fire"},
	}
}
