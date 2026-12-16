package web

import (
	"context"
	"net/http"
	"strings"

	"github.com/mbriggs/grail/examples/once/domain"
	"github.com/mbriggs/grail/params"
	"github.com/mbriggs/grail/richtext"
	"github.com/mbriggs/grail/web"
)

type Messages struct{ ApplicationController }

var messageFields = params.Permit(domain.Messages.Body, domain.Messages.ClientMessageID).Must()
var appendPost = web.View[ApplicationHelper, domain.Post]("messages/create.html.grail")

func (c Messages) actions() web.Actions {
	c.Paths = "/rooms"
	c.Views = loadViews(appendPost)
	return web.BindActions(c, web.Methods[*Messages]{Create: (*Messages).Create})
}

func (c *Messages) Create(ctx context.Context) (web.Response, error) {
	c.Header().Add("Vary", "Accept")
	format := web.Negotiate(c.Request, web.HTML, web.TurboStream)
	if format == "" {
		return status(406), nil
	}
	room, err := c.roomID()
	if err != nil {
		return nil, err
	}
	r := c.Request
	if r.MultipartForm != nil && len(r.MultipartForm.File) > 0 || !messageFields.Supplied(r.PostForm, domain.Messages.Body) {
		return status(400), nil
	}
	input, err := messageFields.Apply(domain.Message{}, r.PostForm)
	if err != nil || len(input.Body) > 64<<10 || len(input.ClientMessageID) > 128 {
		return status(400), nil
	}
	body, err := richtext.Parse(input.Body)
	if err != nil || strings.TrimSpace(body.Text) == "" {
		return status(422), nil
	}
	payload, err := domain.Publish(ctx, c.DB, room, c.UserID, body, input.ClientMessageID, func(post domain.Post) ([]byte, error) {
		rendered, err := appendPost.Render(c.ViewSnapshot(), c.ApplicationHelper, post)
		return []byte(rendered), err
	})
	if err != nil {
		return nil, err
	}
	if format == web.HTML {
		return c.Redirect(c.Paths.Show(room)), nil
	}
	return func(w http.ResponseWriter) error {
		w.Header().Set("Content-Type", web.TurboStream+"; charset=utf-8")
		_, err := w.Write(payload)
		return err
	}, nil
}
