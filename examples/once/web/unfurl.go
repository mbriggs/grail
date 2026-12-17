package web

import (
	"context"
	"encoding/json/v2"
	"mime"
	"net/http"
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
	var input struct {
		URL string `json:"url"`
	}
	var err error
	switch media, _, _ := mime.ParseMediaType(c.Request.Header.Get("Content-Type")); media {
	case web.JSON:
		err = json.UnmarshalRead(c.Request.Body, &input)
	case "application/x-www-form-urlencoded", "multipart/form-data":
		input.URL, err = web.FormText(c.Request, "url")
	default:
		return status(415), nil
	}
	if err != nil || strings.TrimSpace(input.URL) == "" {
		return status(400), nil
	}
	preview := opengraph.Fetch(ctx, input.URL)
	if preview == nil {
		return status(204), nil
	}
	card, err := domain.PreviewLink(ctx, c.DB, c.Request.Host, *preview)
	if err != nil {
		return nil, err
	}
	return func(w http.ResponseWriter) error {
		w.Header().Set("Content-Type", web.JSON)
		return json.MarshalWrite(w, card)
	}, nil
}
