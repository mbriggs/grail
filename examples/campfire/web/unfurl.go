package web

import (
	"context"
	"strings"

	"github.com/mbriggs/grail/examples/campfire/chat"
	"github.com/mbriggs/grail/examples/campfire/opengraph"
	"github.com/mbriggs/grail/web"
)

type UnfurlLinks struct{ ApplicationController }

func (c UnfurlLinks) actions() web.Actions {
	return web.BindActions(c, web.Methods[*UnfurlLinks]{Create: (*UnfurlLinks).Create})
}

func (c *UnfurlLinks) Create(ctx context.Context) (web.Response, error) {
	input, err := web.JSONOrForm(c.Request, "")
	if err != nil {
		return nil, err
	}
	address, err := web.ParamText(input, "url")
	if err != nil || strings.TrimSpace(address) == "" {
		return web.Head(400), nil
	}
	preview := opengraph.Fetch(ctx, address)
	if preview == nil {
		return web.Head(204), nil
	}
	card, err := chat.PreviewLink(ctx, c.DB, c.Request.Host, *preview)
	if err != nil {
		return nil, err
	}
	return web.RenderJSON(card, 200), nil
}
