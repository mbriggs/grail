package web

import (
	"context"
	"encoding/json/v2"
	"strings"

	"github.com/mbriggs/grail/examples/once/domain"
	"github.com/mbriggs/grail/examples/once/opengraph"
	"github.com/mbriggs/grail/web"
)

type UnfurlLinks struct{ ApplicationController }

func (c UnfurlLinks) actions() web.Actions {
	return web.BindActions(c, web.Methods[*UnfurlLinks]{Create: (*UnfurlLinks).Create})
}

func (c *UnfurlLinks) Create(ctx context.Context) (web.Response, error) {
	object, err := web.JSONOrForm(c.Request, "")
	if err != nil {
		return nil, err
	}
	var address string
	if object != nil {
		err = json.Unmarshal(object["url"], &address)
	} else {
		address, err = web.FormText(c.Request, "url")
	}
	if err != nil || strings.TrimSpace(address) == "" {
		return web.Head(400), nil
	}
	preview := opengraph.Fetch(ctx, address)
	if preview == nil {
		return web.Head(204), nil
	}
	card, err := domain.PreviewLink(ctx, c.DB, c.Request.Host, *preview)
	if err != nil {
		return nil, err
	}
	return web.RenderJSON(card, 200), nil
}
