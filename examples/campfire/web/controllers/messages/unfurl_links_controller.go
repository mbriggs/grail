package messages

import (
	"context"
	"strings"

	"github.com/mbriggs/grail/examples/campfire/chat"
	"github.com/mbriggs/grail/examples/campfire/opengraph"
	"github.com/mbriggs/grail/examples/campfire/web/controllers"
	"github.com/mbriggs/grail/web"
)

type UnfurlLinksController struct {
	controllers.ApplicationController
}

func UnfurlLinks(app controllers.ApplicationController) web.Actions {
	c := UnfurlLinksController{app}
	return web.BindActions(c, web.Methods[*UnfurlLinksController]{Create: (*UnfurlLinksController).Create})
}

func (c *UnfurlLinksController) Create(ctx context.Context) (web.Response, error) {
	input, err := web.JSONOrForm(c.Request, "")
	if err != nil {
		return nil, err
	}
	address, err := web.ParamText(input, "url")
	if err != nil || strings.TrimSpace(address) == "" {
		return controllers.InvalidInput(err)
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
